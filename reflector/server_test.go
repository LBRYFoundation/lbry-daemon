package reflector

import (
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"lbry/daemon/blob"
	"net"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testTimeout = 2 * time.Second

func testHash(data []byte) string {
	sum := sha512.Sum384(data)
	return hex.EncodeToString(sum[:])
}

type testStream struct {
	sdBlob     []byte
	sdHash     string
	contents   [][]byte
	contentIDs []string
}

// newTestStream builds a valid SD blob with one content blob per entry, plus the terminator.
func newTestStream(t *testing.T, contents ...[]byte) testStream {
	t.Helper()
	if len(contents) == 0 {
		contents = [][]byte{[]byte("content")}
	}
	stream := testStream{contents: contents, contentIDs: make([]string, len(contents))}
	blobs := make([]*blob.BlobInfo, 0, len(contents)+1)
	for i, data := range contents {
		id := testHash(data)
		stream.contentIDs[i] = id
		blobs = append(blobs, &blob.BlobInfo{
			BlobHash: id,
			BlobNum:  i,
			IV:       strings.Repeat("00", 16),
			Length:   len(data),
		})
	}
	blobs = append(blobs, &blob.BlobInfo{
		BlobNum: len(contents),
		IV:      strings.Repeat("00", 16),
		Length:  0,
	})
	descriptor := blob.StreamDescriptor{
		StreamName:        "68656c6c6f",
		Key:               "30313233343536373839616263646566",
		SuggestedFileName: "66696c65",
		StreamHash:        "stream-hash",
		StreamType:        "lbryfile",
		Blobs:             blobs,
	}
	data, err := json.Marshal(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	stream.sdBlob = data
	stream.sdHash = testHash(data)
	return stream
}

type testPeer struct {
	t       *testing.T
	conn    net.Conn
	decoder *json.Decoder
}

func newTestPeer(t *testing.T, manager blob.BlobManager) *testPeer {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	server := NewReflectorServer(manager)
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.handleConnection(serverConn)
	}()
	t.Cleanup(func() {
		clientConn.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			serverConn.Close()
			t.Errorf("connection handler did not stop")
		}
	})
	return &testPeer{t: t, conn: clientConn, decoder: json.NewDecoder(clientConn)}
}

func (p *testPeer) writeJSON(value any) {
	p.t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		p.t.Fatal(err)
	}
	p.writeRaw(data)
}

func (p *testPeer) writeRaw(data []byte) {
	p.t.Helper()
	p.conn.SetWriteDeadline(time.Now().Add(testTimeout))
	if _, err := p.conn.Write(data); err != nil {
		p.t.Fatalf("write: %v", err)
	}
}

func (p *testPeer) readJSON() map[string]any {
	p.t.Helper()
	p.conn.SetReadDeadline(time.Now().Add(testTimeout))
	var response map[string]any
	if err := p.decoder.Decode(&response); err != nil {
		p.t.Fatalf("read response: %v", err)
	}
	return response
}

func (p *testPeer) expectClosed() {
	p.t.Helper()
	p.conn.SetReadDeadline(time.Now().Add(time.Second))
	var response map[string]any
	err := p.decoder.Decode(&response)
	if err == nil {
		p.t.Fatalf("expected the connection to close, got %v", response)
	}
	if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
		p.t.Fatal("connection stayed open")
	}
}

func handshake(t *testing.T, p *testPeer) {
	t.Helper()
	p.writeJSON(map[string]any{"version": 1})
	response := p.readJSON()
	if response["version"] != float64(1) {
		t.Fatalf("handshake response = %v, want version 1", response)
	}
}

func sdRequest(stream testStream) map[string]any {
	return map[string]any{
		"sd_blob_hash": stream.sdHash,
		"sd_blob_size": len(stream.sdBlob),
	}
}

func contentRequest(hash string, size int) map[string]any {
	return map[string]any{
		"blob_hash": hash,
		"blob_size": size,
	}
}

func requireBool(t *testing.T, response map[string]any, key string, want bool) {
	t.Helper()
	got, ok := response[key].(bool)
	if !ok || got != want {
		t.Fatalf("%s = %v, want %v (response %v)", key, response[key], want, response)
	}
}

func TestReflectorHandshakeRepliesVersionOne(t *testing.T) {
	for _, clientVersion := range []int{0, 1, 2} {
		t.Run("version "+strconv.Itoa(clientVersion), func(t *testing.T) {
			p := newTestPeer(t, blob.NewMemoryBlobManager())
			p.writeJSON(map[string]any{"version": clientVersion})
			response := p.readJSON()
			if response["version"] != float64(1) {
				t.Fatalf("handshake response = %v, want version 1", response)
			}
		})
	}
}

func TestReflectorClosesWithoutVersionFirst(t *testing.T) {
	p := newTestPeer(t, blob.NewMemoryBlobManager())
	stream := newTestStream(t)
	p.writeJSON(sdRequest(stream))
	p.expectClosed()
}

func TestReflectorUploadsNewStream(t *testing.T) {
	manager := blob.NewMemoryBlobManager()
	stream := newTestStream(t, []byte("first content blob"))
	p := newTestPeer(t, manager)
	handshake(t, p)

	p.writeJSON(sdRequest(stream))
	response := p.readJSON()
	requireBool(t, response, "send_sd_blob", true)
	p.writeRaw(stream.sdBlob)
	response = p.readJSON()
	requireBool(t, response, "received_sd_blob", true)
	if !manager.Has(stream.sdHash) || !reflect.DeepEqual(manager.Get(stream.sdHash), stream.sdBlob) {
		t.Fatal("the SD blob was not stored")
	}

	p.writeJSON(contentRequest(stream.contentIDs[0], len(stream.contents[0])))
	response = p.readJSON()
	requireBool(t, response, "send_blob", true)
	p.writeRaw(stream.contents[0])
	response = p.readJSON()
	requireBool(t, response, "received_blob", true)
	if !manager.Has(stream.contentIDs[0]) || !reflect.DeepEqual(manager.Get(stream.contentIDs[0]), stream.contents[0]) {
		t.Fatal("the content blob was not stored")
	}
}

func TestReflectorRejectsInvalidSDBlob(t *testing.T) {
	stream := newTestStream(t)
	tampered := append(append([]byte{}, stream.sdBlob...), ' ') // valid JSON, different bytes/hash
	for _, tc := range []struct {
		name      string
		data      []byte
		claimHash string
	}{
		{"hash mismatch", tampered, stream.sdHash},
		{"invalid descriptor", []byte("{not a descriptor"), testHash([]byte("{not a descriptor"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager := blob.NewMemoryBlobManager()
			p := newTestPeer(t, manager)
			handshake(t, p)

			request := map[string]any{
				"sd_blob_hash": tc.claimHash,
				"sd_blob_size": len(tc.data),
			}
			p.writeJSON(request)
			requireBool(t, p.readJSON(), "send_sd_blob", true)
			p.writeRaw(tc.data)
			requireBool(t, p.readJSON(), "received_sd_blob", false)
			if manager.Has(tc.claimHash) {
				t.Fatal("an invalid SD blob was stored")
			}
		})
	}
}

func TestReflectorExistingSDReturnsNeededBlobs(t *testing.T) {
	stream := newTestStream(t, []byte("present"), []byte("missing"))
	manager := blob.NewMemoryBlobManager()
	if err := manager.Set(stream.sdHash, stream.sdBlob); err != nil {
		t.Fatal(err)
	}
	if err := manager.Set(stream.contentIDs[0], stream.contents[0]); err != nil {
		t.Fatal(err)
	}
	p := newTestPeer(t, manager)
	handshake(t, p)

	p.writeJSON(sdRequest(stream))
	response := p.readJSON()
	requireBool(t, response, "send_sd_blob", false)
	needed, ok := response["needed_blobs"].([]any)
	if !ok || !reflect.DeepEqual(needed, []any{stream.contentIDs[1]}) {
		t.Fatalf("needed_blobs = %v, want [%s]", response["needed_blobs"], stream.contentIDs[1])
	}
}

func TestReflectorExistingBlobIsNotRequested(t *testing.T) {
	stream := newTestStream(t, []byte("one"), []byte("two"))
	manager := blob.NewMemoryBlobManager()
	for _, blobData := range []struct {
		hash string
		data []byte
	}{
		{stream.sdHash, stream.sdBlob},
		{stream.contentIDs[0], stream.contents[0]},
		{stream.contentIDs[1], stream.contents[1]},
	} {
		if err := manager.Set(blobData.hash, blobData.data); err != nil {
			t.Fatal(err)
		}
	}
	p := newTestPeer(t, manager)
	handshake(t, p)

	p.writeJSON(sdRequest(stream))
	requireBool(t, p.readJSON(), "send_sd_blob", false)

	// Both answers must be send_blob:false without the server trying to read blob bytes:
	// the next request must still be decoded normally.
	p.writeJSON(contentRequest(stream.contentIDs[0], len(stream.contents[0])))
	requireBool(t, p.readJSON(), "send_blob", false)
	p.writeJSON(contentRequest(stream.contentIDs[1], len(stream.contents[1])))
	requireBool(t, p.readJSON(), "send_blob", false)
}

func TestReflectorRejectsContentHashMismatch(t *testing.T) {
	stream := newTestStream(t, []byte("expected"))
	manager := blob.NewMemoryBlobManager()
	if err := manager.Set(stream.sdHash, stream.sdBlob); err != nil {
		t.Fatal(err)
	}
	p := newTestPeer(t, manager)
	handshake(t, p)

	p.writeJSON(sdRequest(stream))
	response := p.readJSON()
	requireBool(t, response, "send_sd_blob", false)
	needed, _ := response["needed_blobs"].([]any)
	if !reflect.DeepEqual(needed, []any{stream.contentIDs[0]}) {
		t.Fatalf("needed_blobs = %v, want [%s]", response["needed_blobs"], stream.contentIDs[0])
	}

	p.writeJSON(contentRequest(stream.contentIDs[0], len(stream.contents[0])))
	requireBool(t, p.readJSON(), "send_blob", true)
	wrong := []byte("wrong...")
	p.writeRaw(wrong)
	requireBool(t, p.readJSON(), "received_blob", false)
	if manager.Has(stream.contentIDs[0]) {
		t.Fatal("a blob with the wrong hash was stored")
	}
}

func TestReflectorRejectsContentBeforeSD(t *testing.T) {
	content := []byte("content")
	hash := testHash(content)
	p := newTestPeer(t, blob.NewMemoryBlobManager())
	handshake(t, p)

	p.writeJSON(contentRequest(hash, len(content)))
	p.expectClosed()
}

func TestReflectorRejectsBlobNotInDescriptor(t *testing.T) {
	stream := newTestStream(t, []byte("expected"))
	manager := blob.NewMemoryBlobManager()
	if err := manager.Set(stream.sdHash, stream.sdBlob); err != nil {
		t.Fatal(err)
	}
	p := newTestPeer(t, manager)
	handshake(t, p)

	p.writeJSON(sdRequest(stream))
	requireBool(t, p.readJSON(), "send_sd_blob", false)

	unknown := testHash([]byte("unrelated"))
	p.writeJSON(contentRequest(unknown, 9))
	requireBool(t, p.readJSON(), "send_blob", false)
}

func TestReflectorRejectsInvalidHashFormat(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request map[string]any
	}{
		{"content hash", contentRequest(strings.Repeat("z", 96), 10)},
		{"SD hash", map[string]any{"sd_blob_hash": strings.Repeat("z", 96), "sd_blob_size": 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newTestPeer(t, blob.NewMemoryBlobManager())
			handshake(t, p)
			p.writeJSON(tc.request)
			p.expectClosed()
		})
	}
}

func TestReflectorLegacyVersionZeroUploadsBlobWithoutSD(t *testing.T) {
	manager := blob.NewMemoryBlobManager()
	data := []byte("legacy content blob")
	hash := testHash(data)
	p := newTestPeer(t, manager)
	p.writeJSON(map[string]any{"version": 0})
	if response := p.readJSON(); response["version"] != float64(1) {
		t.Fatalf("handshake response = %v, want version 1", response)
	}

	p.writeJSON(contentRequest(hash, len(data)))
	requireBool(t, p.readJSON(), "send_blob", true)
	p.writeRaw(data)
	requireBool(t, p.readJSON(), "received_blob", true)
	if !manager.Has(hash) || !reflect.DeepEqual(manager.Get(hash), data) {
		t.Fatal("the legacy content blob was not stored")
	}
}

func TestReflectorClosesOnMalformedJSON(t *testing.T) {
	p := newTestPeer(t, blob.NewMemoryBlobManager())
	p.writeRaw([]byte(`{not json}`))
	p.expectClosed()
}
