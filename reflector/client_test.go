package reflector

import (
	"encoding/json"
	"io"
	"lbry/daemon/blob"
	"net"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"
)

const clientTestTimeout = 2 * time.Second

func seedBlob(t *testing.T, manager blob.BlobManager, hash string, data []byte) {
	t.Helper()
	if err := manager.Set(hash, data); err != nil {
		t.Fatal(err)
	}
}

func seedStream(t *testing.T, manager blob.BlobManager, stream testStream, contentIndexes ...int) {
	t.Helper()
	seedBlob(t, manager, stream.sdHash, stream.sdBlob)
	if len(contentIndexes) == 0 {
		for i, data := range stream.contents {
			seedBlob(t, manager, stream.contentIDs[i], data)
		}
		return
	}
	for _, i := range contentIndexes {
		seedBlob(t, manager, stream.contentIDs[i], stream.contents[i])
	}
}

func sortedHashes(hashes []string) []string {
	result := append([]string{}, hashes...)
	sort.Strings(result)
	return result
}

func startReflectorTarget(t *testing.T, manager blob.BlobManager) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := NewReflectorServer(manager)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go server.handleConnection(conn)
		}
	}()
	t.Cleanup(func() { listener.Close() })
	return listener.Addr().String()
}

// fakeReflectorServer is a legacy version-0 reflector: handshake with version 0,
// then accept blob uploads directly.
type fakeReflectorServer struct {
	mu       sync.Mutex
	versions map[int]int
	received []string
	blobs    map[string][]byte
}

func startFakeReflectorServer(t *testing.T, rejectVersionOne bool) (string, *fakeReflectorServer) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeReflectorServer{
		versions: map[int]int{},
		blobs:    map[string][]byte{},
	}
	nextConnection := 0
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			index := nextConnection
			nextConnection++
			go fake.handleConnection(conn, index, rejectVersionOne)
		}
	}()
	t.Cleanup(func() { listener.Close() })
	return listener.Addr().String(), fake
}

func (fake *fakeReflectorServer) handleConnection(conn net.Conn, index int, rejectVersionOne bool) {
	defer conn.Close()
	decoder := json.NewDecoder(conn)
	encoder := json.NewEncoder(conn)

	var versionRequest VersionRequest
	if err := decoder.Decode(&versionRequest); err != nil || versionRequest.Version == nil {
		return
	}
	version := *versionRequest.Version
	fake.mu.Lock()
	fake.versions[index] = version
	fake.mu.Unlock()

	if rejectVersionOne && index == 0 {
		// Answering with the older version makes the version-1 handshake fail.
		legacy := versionClientLegacy
		_ = encoder.Encode(VersionResponse{Version: &legacy})
		return
	}
	if version != versionClientLegacy {
		serverVersion := versionServer
		_ = encoder.Encode(VersionResponse{Version: &serverVersion})
		return
	}
	legacy := versionClientLegacy
	if err := encoder.Encode(VersionResponse{Version: &legacy}); err != nil {
		return
	}

	for {
		var request BlobHashRequest
		if err := decoder.Decode(&request); err != nil {
			return
		}
		if request.BlobHash == nil || request.BlobSize == nil {
			return
		}
		hash := *request.BlobHash
		fake.mu.Lock()
		_, alreadyHave := fake.blobs[hash]
		fake.mu.Unlock()
		send := !alreadyHave
		if err := encoder.Encode(BlobHashResponse{SendBlob: &send}); err != nil {
			return
		}
		if !send {
			continue
		}
		data := make([]byte, *request.BlobSize)
		if _, err := io.ReadFull(conn, data); err != nil {
			return
		}
		if !blob.ValidateBlobHash(data, hash) {
			_ = encoder.Encode(ReceivedBlobResponse{ReceivedBlob: false})
			return
		}
		fake.mu.Lock()
		fake.blobs[hash] = data
		fake.received = append(fake.received, hash)
		fake.mu.Unlock()
		if err := encoder.Encode(ReceivedBlobResponse{ReceivedBlob: true}); err != nil {
			return
		}
	}
}

func (fake *fakeReflectorServer) snapshot() (map[int]int, []string) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	versions := make(map[int]int, len(fake.versions))
	for index, version := range fake.versions {
		versions[index] = version
	}
	received := append([]string{}, fake.received...)
	return versions, received
}

func newClientForAddress(manager blob.BlobManager, address string) *ReflectorClient {
	client := NewReflectorClient(manager)
	client.Address = address
	client.Timeout = clientTestTimeout
	return client
}

func TestReflectorClientVersionOneUploadsSDThenContent(t *testing.T) {
	stream := newTestStream(t, []byte("first content"), []byte("second content"))
	source := blob.NewMemoryBlobManager()
	seedStream(t, source, stream)
	target := blob.NewMemoryBlobManager()
	client := newClientForAddress(source, startReflectorTarget(t, target))

	// The content hash comes first in the input, but the client must upload the SD blob first.
	reflected := client.Reflect([]string{stream.contentIDs[0], stream.sdHash, stream.contentIDs[1]})
	want := []string{stream.sdHash, stream.contentIDs[0], stream.contentIDs[1]}
	if !reflect.DeepEqual(sortedHashes(reflected), sortedHashes(want)) {
		t.Fatalf("reflected = %v, want %v", reflected, want)
	}
	for _, item := range []struct {
		hash string
		data []byte
	}{
		{stream.sdHash, stream.sdBlob},
		{stream.contentIDs[0], stream.contents[0]},
		{stream.contentIDs[1], stream.contents[1]},
	} {
		if !target.Has(item.hash) || !reflect.DeepEqual(target.Get(item.hash), item.data) {
			t.Errorf("target does not have blob %s", item.hash)
		}
	}
}

func TestReflectorClientVersionOneSendsNeededContent(t *testing.T) {
	stream := newTestStream(t, []byte("present"), []byte("missing"))
	source := blob.NewMemoryBlobManager()
	seedStream(t, source, stream)

	// The reflector already has the SD blob and the first content blob.
	target := blob.NewMemoryBlobManager()
	seedStream(t, target, stream, 0)
	client := newClientForAddress(source, startReflectorTarget(t, target))

	reflected := client.Reflect([]string{stream.sdHash, stream.contentIDs[0], stream.contentIDs[1]})
	want := []string{stream.contentIDs[1]}
	if !reflect.DeepEqual(sortedHashes(reflected), sortedHashes(want)) {
		t.Fatalf("reflected = %v, want %v", reflected, want)
	}
	if !target.Has(stream.contentIDs[1]) || !reflect.DeepEqual(target.Get(stream.contentIDs[1]), stream.contents[1]) {
		t.Fatal("target did not receive the missing content blob")
	}
}

func TestReflectorClientFindsSDForContentBlob(t *testing.T) {
	stream := newTestStream(t, []byte("content"))
	source := blob.NewMemoryBlobManager()
	seedStream(t, source, stream)
	target := blob.NewMemoryBlobManager()
	client := newClientForAddress(source, startReflectorTarget(t, target))

	reflected := client.Reflect([]string{stream.contentIDs[0]})
	if !reflect.DeepEqual(reflected, []string{stream.contentIDs[0]}) {
		t.Fatalf("reflected = %v, want [%s]", reflected, stream.contentIDs[0])
	}
	if !target.Has(stream.sdHash) || !target.Has(stream.contentIDs[0]) {
		t.Fatal("the SD blob and content blob must be sent")
	}
}

func TestReflectorClientFallsBackToVersionZero(t *testing.T) {
	stream := newTestStream(t, []byte("content"))
	source := blob.NewMemoryBlobManager()
	seedStream(t, source, stream)
	address, fake := startFakeReflectorServer(t, true)
	client := newClientForAddress(source, address)

	hashes := []string{stream.sdHash, stream.contentIDs[0]}
	reflected := client.Reflect(hashes)
	if !reflect.DeepEqual(sortedHashes(reflected), sortedHashes(hashes)) {
		t.Fatalf("reflected = %v, want %v", reflected, hashes)
	}

	versions, received := fake.snapshot()
	if versions[0] != versionClient || versions[1] != versionClientLegacy {
		t.Errorf("handshake versions = %v, want version 1 then version 0", versions)
	}
	if !reflect.DeepEqual(sortedHashes(received), sortedHashes(hashes)) {
		t.Errorf("received = %v, want %v", received, hashes)
	}
}

func TestReflectorClientVersionZeroSendsBlobsDirectly(t *testing.T) {
	first := []byte("first blob")
	second := []byte("second blob")
	firstHash, secondHash := testHash(first), testHash(second)
	source := blob.NewMemoryBlobManager()
	seedBlob(t, source, firstHash, first)
	seedBlob(t, source, secondHash, second)
	address, fake := startFakeReflectorServer(t, false)
	client := newClientForAddress(source, address)

	reflected := client.Reflect([]string{firstHash, secondHash})
	if !reflect.DeepEqual(sortedHashes(reflected), sortedHashes([]string{firstHash, secondHash})) {
		t.Fatalf("reflected = %v", reflected)
	}
	versions, received := fake.snapshot()
	if len(versions) != 1 || versions[0] != versionClientLegacy {
		t.Errorf("handshake versions = %v, want only version 0", versions)
	}
	if !reflect.DeepEqual(sortedHashes(received), sortedHashes([]string{firstHash, secondHash})) {
		t.Errorf("received = %v", received)
	}
}
