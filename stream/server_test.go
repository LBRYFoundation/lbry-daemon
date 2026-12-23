package stream

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// testStream builds an encrypted stream of the given plaintext the way the SDK does: chunks of 2 MiB - 1 bytes, each
// padded with PKCS7 to a full block, and a descriptor listing them.
type testStream struct {
	plain  []byte
	sdHash string
	blobs  map[string][]byte

	mu      sync.Mutex
	fetched []string
	missing map[string]bool
}

func newTestStream(t *testing.T, size int, fileName string) *testStream {
	t.Helper()
	plain := make([]byte, size)
	for i := range plain {
		plain[i] = byte(i*7 + i/251)
	}

	key := bytes.Repeat([]byte{0x11}, 16)
	stream := &testStream{plain: plain, sdHash: "sd", blobs: map[string][]byte{}, missing: map[string]bool{}}
	var infos []map[string]any

	for n, offset := 0, 0; offset < size; n, offset = n+1, offset+chunkSize {
		end := min(offset+chunkSize, size)
		chunk := append([]byte(nil), plain[offset:end]...)
		pad := aes.BlockSize - len(chunk)%aes.BlockSize
		chunk = append(chunk, bytes.Repeat([]byte{byte(pad)}, pad)...)

		iv := bytes.Repeat([]byte{byte(n + 1)}, aes.BlockSize)
		block, err := aes.NewCipher(key)
		if err != nil {
			t.Fatal(err)
		}
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(chunk, chunk)

		hash := fmt.Sprintf("blob%d", n)
		stream.blobs[hash] = chunk
		infos = append(infos, map[string]any{"blob_hash": hash, "blob_num": n, "iv": hex.EncodeToString(iv), "length": len(chunk)})
	}
	infos = append(infos, map[string]any{"blob_num": len(infos), "iv": hex.EncodeToString(bytes.Repeat([]byte{9}, 16)), "length": 0})

	descriptor, err := json.Marshal(map[string]any{
		"stream_name":         hex.EncodeToString([]byte(fileName)),
		"suggested_file_name": hex.EncodeToString([]byte(fileName)),
		"key":                 hex.EncodeToString(key),
		"stream_hash":         "x",
		"stream_type":         "lbryfile",
		"blobs":               infos,
	})
	if err != nil {
		t.Fatal(err)
	}
	stream.blobs[stream.sdHash] = descriptor
	return stream
}

func (s *testStream) fetch(hash string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fetched = append(s.fetched, hash)
	if s.missing[hash] {
		return nil, false
	}
	data, ok := s.blobs[hash]
	return data, ok
}

func (s *testStream) get(t *testing.T, method, rangeHeader string) (*http.Response, []byte) {
	t.Helper()
	server := httptest.NewServer(newServer(s.fetch).httpServer.Handler)
	t.Cleanup(server.Close)

	request, err := http.NewRequest(method, server.URL+"/stream/"+s.sdHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rangeHeader != "" {
		request.Header.Set("Range", rangeHeader)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response, body
}

func TestStreamServesTheWholeFile(t *testing.T) {
	// Three blobs, the last one short.
	stream := newTestStream(t, 2*chunkSize+12345, "video.mp4")
	response, body := stream.get(t, "GET", "")

	if response.StatusCode != http.StatusOK {
		t.Fatalf("status %d", response.StatusCode)
	}
	if !bytes.Equal(body, stream.plain) {
		t.Fatalf("body differs: got %d bytes, want %d", len(body), len(stream.plain))
	}
	if got := response.Header.Get("Content-Type"); got != "video/mp4" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := response.Header.Get("Accept-Ranges"); got != "bytes" {
		t.Errorf("Accept-Ranges = %q", got)
	}
}

func TestStreamAnswersRangeAcrossBlobs(t *testing.T) {
	stream := newTestStream(t, 3*chunkSize+500, "video.mp4")
	start, end := chunkSize-10, chunkSize+20
	response, body := stream.get(t, "GET", fmt.Sprintf("bytes=%d-%d", start, end))

	if response.StatusCode != http.StatusPartialContent {
		t.Fatalf("status %d", response.StatusCode)
	}
	if !bytes.Equal(body, stream.plain[start:end+1]) {
		t.Fatalf("range body differs")
	}
	want := fmt.Sprintf("bytes %d-%d/%d", start, end, len(stream.plain))
	if got := response.Header.Get("Content-Range"); got != want {
		t.Errorf("Content-Range = %q, want %q", got, want)
	}
}

func TestStreamAnswersOpenAndSuffixRanges(t *testing.T) {
	stream := newTestStream(t, 2*chunkSize+777, "clip.webm")

	response, body := stream.get(t, "GET", fmt.Sprintf("bytes=%d-", chunkSize*2))
	if response.StatusCode != http.StatusPartialContent || !bytes.Equal(body, stream.plain[chunkSize*2:]) {
		t.Errorf("open range: status %d, %d bytes", response.StatusCode, len(body))
	}

	response, body = stream.get(t, "GET", "bytes=-100")
	if response.StatusCode != http.StatusPartialContent || !bytes.Equal(body, stream.plain[len(stream.plain)-100:]) {
		t.Errorf("suffix range: status %d, %d bytes", response.StatusCode, len(body))
	}
}

func TestStreamRejectsRangePastTheEnd(t *testing.T) {
	stream := newTestStream(t, chunkSize+10, "a.mp3")
	response, _ := stream.get(t, "GET", fmt.Sprintf("bytes=%d-", len(stream.plain)+5))
	if response.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("status %d", response.StatusCode)
	}
}

func TestStreamHeadReportsTheSize(t *testing.T) {
	stream := newTestStream(t, chunkSize+4321, "a.mp3")
	response, body := stream.get(t, "HEAD", "")
	if response.StatusCode != http.StatusOK || len(body) != 0 {
		t.Fatalf("status %d, %d bytes", response.StatusCode, len(body))
	}
	if got := response.Header.Get("Content-Length"); got != fmt.Sprint(len(stream.plain)) {
		t.Errorf("Content-Length = %q, want %d", got, len(stream.plain))
	}
}

// The first bytes must not wait for the whole file: a request for the start touches only the first blobs.
func TestStreamStartDoesNotFetchTheWholeFile(t *testing.T) {
	stream := newTestStream(t, 12*chunkSize+1, "video.mp4")
	response, body := stream.get(t, "GET", "bytes=0-99")
	if response.StatusCode != http.StatusPartialContent || !bytes.Equal(body, stream.plain[:100]) {
		t.Fatalf("status %d", response.StatusCode)
	}

	stream.mu.Lock()
	defer stream.mu.Unlock()
	// The descriptor, the last blob (for the size), the first blob, and the few read ahead.
	if limit := 2 + 1 + lookahead; len(stream.fetched) > limit {
		t.Errorf("fetched %d blobs (%v), want at most %d", len(stream.fetched), stream.fetched, limit)
	}
}

func TestStreamFailsCleanlyWhenTheLastBlobIsMissing(t *testing.T) {
	stream := newTestStream(t, 2*chunkSize+5, "video.mp4")
	stream.missing["blob2"] = true
	response, _ := stream.get(t, "GET", "")
	if response.StatusCode != http.StatusBadGateway {
		t.Errorf("status %d", response.StatusCode)
	}
}

func TestStreamUnknownDescriptorIsNotFound(t *testing.T) {
	stream := newTestStream(t, 10, "a.mp3")
	stream.sdHash = "nope"
	response, _ := stream.get(t, "GET", "")
	if response.StatusCode != http.StatusNotFound {
		t.Errorf("status %d", response.StatusCode)
	}
}

func TestStreamMalformedDescriptor(t *testing.T) {
	stream := newTestStream(t, 10, "a.mp3")
	stream.blobs["sd"] = []byte("not json")
	response, _ := stream.get(t, "GET", "")
	if response.StatusCode != http.StatusInternalServerError {
		t.Errorf("status %d", response.StatusCode)
	}
}

func TestStreamRejectsOtherMethods(t *testing.T) {
	stream := newTestStream(t, 10, "a.mp3")
	response, _ := stream.get(t, "POST", "")
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status %d", response.StatusCode)
	}
}
