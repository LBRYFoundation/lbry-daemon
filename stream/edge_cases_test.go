package stream

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lbry/daemon/blob"
)

func TestCreateFromFileRandomErrors(t *testing.T) {
	path, _ := writeFile(t, 100)

	// No random bytes for the stream key.
	if _, err := CreateFromFile(path, nil, bytes.NewReader(nil)); err == nil {
		t.Error("accepted a stream with no key")
	}
	// Only enough for the key, not the first blob's IV.
	if _, err := CreateFromFile(path, nil, bytes.NewReader(make([]byte, aes.BlockSize))); err == nil {
		t.Error("accepted a stream with no blob IV")
	}
	// Enough for the key and the content blob IV, not the terminator IV.
	if _, err := CreateFromFile(path, nil, bytes.NewReader(make([]byte, 2*aes.BlockSize))); err == nil {
		t.Error("accepted a stream with no terminator IV")
	}
}

func TestCreateFromFileStoreErrors(t *testing.T) {
	path, _ := writeFile(t, 100)
	random := rand.New(rand.NewSource(3))
	storeErr := errors.New("store failed")

	// Failing to store a content blob.
	calls := 0
	if _, err := CreateFromFile(path, func(string, []byte, bool) error {
		calls++
		return storeErr
	}, random); !errors.Is(err, storeErr) {
		t.Errorf("content store error = %v, want %v", err, storeErr)
	}
	if calls != 1 {
		t.Errorf("content store called %d times, want 1", calls)
	}

	// Content blobs store fine, descriptor fails.
	calls = 0
	if _, err := CreateFromFile(path, func(_ string, _ []byte, isDescriptor bool) error {
		calls++
		if isDescriptor {
			return storeErr
		}
		return nil
	}, rand.New(rand.NewSource(4))); !errors.Is(err, storeErr) {
		t.Errorf("descriptor store error = %v, want %v", err, storeErr)
	}
	if calls != 2 {
		t.Errorf("store called %d times, want 2", calls)
	}
}

func TestCreateFromFileMediaTypes(t *testing.T) {
	dir := t.TempDir()

	unknown := filepath.Join(dir, "file.zzzzunknown")
	if err := os.WriteFile(unknown, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := CreateFromFile(unknown, nil, rand.New(rand.NewSource(5)))
	if err != nil {
		t.Fatal(err)
	}
	if created.MediaType != "application/octet-stream" {
		t.Errorf("unknown extension MediaType = %q", created.MediaType)
	}

	// TypeByExtension includes a charset parameter for html, which must be stripped.
	html := filepath.Join(dir, "page.html")
	if err := os.WriteFile(html, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err = CreateFromFile(html, nil, rand.New(rand.NewSource(6)))
	if err != nil {
		t.Fatal(err)
	}
	if created.MediaType != "text/html" {
		t.Errorf("html MediaType = %q", created.MediaType)
	}
}

func TestGuessMIME(t *testing.T) {
	hexName := hex.EncodeToString([]byte("video.mp4"))
	if got := guessMIME("", hexName); got != "video/mp4" {
		t.Errorf("guessMIME with empty suggested name = %q", got)
	}
	if got := guessMIME(hexName, ""); got != "video/mp4" {
		t.Errorf("guessMIME with suggested name = %q", got)
	}
	if got := guessMIME("", ""); got != "application/octet-stream" {
		t.Errorf("guessMIME with empty names = %q", got)
	}
	if got := guessMIME(hex.EncodeToString([]byte("file.unknown")), ""); got != "application/octet-stream" {
		t.Errorf("guessMIME with unknown extension = %q", got)
	}
	if got := guessMIME("not-hex-name", ""); got != "application/octet-stream" {
		t.Errorf("guessMIME with non-hex name = %q", got)
	}
	if got := guessMIME(hex.EncodeToString([]byte("MOVIE.MP4")), ""); got != "video/mp4" {
		t.Errorf("guessMIME with uppercase extension = %q", got)
	}
}

func TestNewBlobReaderRejectsBadDescriptors(t *testing.T) {
	ctx := context.Background()
	key := strings.Repeat("00", 16)
	noFetch := func(string) ([]byte, bool) { return nil, false }

	// Only a terminator blob: no content at all.
	if _, err := newBlobReader(ctx, &blob.StreamDescriptor{
		Key:   key,
		Blobs: []*blob.BlobInfo{{BlobNum: 0, Length: 0}},
	}, noFetch); err == nil {
		t.Error("accepted a descriptor with no content blobs")
	}

	// A non-last blob that is not full-sized.
	if _, err := newBlobReader(ctx, &blob.StreamDescriptor{
		Key: key,
		Blobs: []*blob.BlobInfo{
			{BlobHash: "a", BlobNum: 0, Length: 100, IV: strings.Repeat("00", 16)},
			{BlobHash: "b", BlobNum: 1, Length: 50, IV: strings.Repeat("00", 16)},
		},
	}, noFetch); err == nil {
		t.Error("accepted a short non-last blob")
	}
}

func TestBlobReaderPlaintextContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	unblock := make(chan struct{})
	reader := &blobReader{
		ctx: ctx,
		key: strings.Repeat("00", 16),
		blobs: []*blob.BlobInfo{{
			BlobHash: "blob",
			BlobNum:  0,
			IV:       strings.Repeat("00", 16),
			Length:   32,
		}},
		fetch: func(string) ([]byte, bool) {
			<-unblock
			return nil, false
		},
		futures: map[int]*blobFuture{},
	}

	if _, err := reader.plaintext(0); !errors.Is(err, context.Canceled) {
		t.Fatalf("plaintext error = %v, want context.Canceled", err)
	}

	reader.mu.Lock()
	future := reader.futures[0]
	reader.mu.Unlock()
	close(unblock)
	<-future.done
}

func TestBlobReaderReadDecryptErrors(t *testing.T) {
	key := bytes.Repeat([]byte{0x11}, aes.BlockSize)

	// A blob that fails to decrypt.
	stream := newTestStream(t, 2*chunkSize+5, "video.mp4")
	descriptor, err := blob.ParseDescriptor(stream.blobs[stream.sdHash])
	if err != nil {
		t.Fatal(err)
	}
	stream.blobs["blob0"] = []byte("garbage")
	reader, err := newBlobReader(context.Background(), descriptor, stream.fetch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Read(make([]byte, 10)); err == nil {
		t.Error("read a blob that does not decrypt")
	}

	// A full non-last blob whose plaintext is shorter than a chunk.
	stream = newTestStream(t, 2*chunkSize+5, "video.mp4")
	descriptor, err = blob.ParseDescriptor(stream.blobs[stream.sdHash])
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	short := pad([]byte("short"))
	iv := bytes.Repeat([]byte{1}, aes.BlockSize)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(short, short)
	stream.blobs["blob0"] = short
	reader, err = newBlobReader(context.Background(), descriptor, stream.fetch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Read(make([]byte, 10)); err == nil {
		t.Error("accepted a short non-last blob")
	}
}

func TestBlobReaderReadAndSeekEdgeCases(t *testing.T) {
	stream := newTestStream(t, 10, "small.txt")
	descriptor, err := blob.ParseDescriptor(stream.blobs[stream.sdHash])
	if err != nil {
		t.Fatal(err)
	}
	reader, err := newBlobReader(context.Background(), descriptor, stream.fetch)
	if err != nil {
		t.Fatal(err)
	}

	// A zero-length read at the start returns nothing and no error.
	if n, err := reader.Read(nil); n != 0 || err != nil {
		t.Errorf("zero-length read = %d, %v", n, err)
	}

	// SeekCurrent.
	if pos, err := reader.Seek(3, io.SeekStart); err != nil || pos != 3 {
		t.Fatalf("SeekStart = %d, %v", pos, err)
	}
	if pos, err := reader.Seek(2, io.SeekCurrent); err != nil || pos != 5 {
		t.Errorf("SeekCurrent = %d, %v, want 5", pos, err)
	}

	// Reading at the end returns EOF.
	if pos, err := reader.Seek(0, io.SeekEnd); err != nil || pos != 10 {
		t.Fatalf("SeekEnd = %d, %v", pos, err)
	}
	if n, err := reader.Read(make([]byte, 4)); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("read at end = %d, %v, want 0, EOF", n, err)
	}

	// Invalid whence and negative positions.
	if _, err := reader.Seek(0, 99); err == nil {
		t.Error("accepted an invalid seek whence")
	}
	if _, err := reader.Seek(-1, io.SeekStart); err == nil {
		t.Error("accepted a negative seek position")
	}

	// A position inside the advertised size but past the decrypted bytes.
	reader.size = 100
	if _, err := reader.Seek(20, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if n, err := reader.Read(make([]byte, 4)); n != 0 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("read past decrypted data = %d, %v, want 0, ErrUnexpectedEOF", n, err)
	}
}

type fakeBlobManager struct {
	blobs map[string][]byte
	has   map[string]bool
}

func (m *fakeBlobManager) Delete(string) error { return nil }
func (m *fakeBlobManager) Get(hash string) []byte {
	return m.blobs[hash]
}
func (m *fakeBlobManager) Has(hash string) bool {
	if m.has != nil {
		return m.has[hash]
	}
	_, ok := m.blobs[hash]
	return ok
}
func (m *fakeBlobManager) List() []string { return nil }
func (m *fakeBlobManager) Set(hash string, data []byte) error {
	m.blobs[hash] = data
	return nil
}

func TestNewContentServerFetch(t *testing.T) {
	manager := &fakeBlobManager{
		blobs: map[string][]byte{
			"present": []byte("data"),
			"nil":     nil,
		},
		has: map[string]bool{
			"present": true,
			"nil":     true,
		},
	}
	server := NewContentServer(manager)

	data, ok := server.fetch("present")
	if !ok || string(data) != "data" {
		t.Errorf("fetch(present) = %q, %v", data, ok)
	}
	if data, ok := server.fetch("nil"); ok || data != nil {
		t.Errorf("fetch(nil) = %q, %v, want nil, false", data, ok)
	}
	if data, ok := server.fetch("missing"); ok || data != nil {
		t.Errorf("fetch(missing) = %q, %v, want nil, false", data, ok)
	}
}

func TestStartWithClosedListener(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	server := newServer(func(string) ([]byte, bool) { return nil, false })
	// Serve on a closed listener returns an error other than ErrServerClosed.
	server.Start(listener)
}

func TestStartStopsOnServerClose(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := newServer(func(string) ([]byte, bool) { return nil, false })
	done := make(chan struct{})
	go func() {
		server.Start(listener)
		close(done)
	}()
	if err := server.httpServer.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
}

func TestStreamOptions(t *testing.T) {
	stream := newTestStream(t, 10, "a.mp3")
	response, body := stream.get(t, "OPTIONS", "")
	if response.StatusCode != http.StatusNoContent {
		t.Errorf("status %d, want 204", response.StatusCode)
	}
	if len(body) != 0 {
		t.Errorf("body = %q, want empty", body)
	}
}

func TestContentServerServesThroughNewContentServer(t *testing.T) {
	stream := newTestStream(t, 100, "a.mp3")
	manager := &fakeBlobManager{blobs: map[string][]byte{}}
	for hash, data := range stream.blobs {
		manager.blobs[hash] = data
	}
	server := httptest.NewServer(NewContentServer(manager).httpServer.Handler)
	t.Cleanup(server.Close)

	response, err := http.Get(server.URL + "/stream/" + stream.sdHash)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || !bytes.Equal(body, stream.plain) {
		t.Errorf("status %d, body %d bytes", response.StatusCode, len(body))
	}
	if got := response.Header.Get("Server"); !strings.HasPrefix(got, "LBRYd/") {
		t.Errorf("Server header = %q", got)
	}
}
