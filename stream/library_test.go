package stream

import (
	"bytes"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"lbry/daemon/blob"
)

// storeStream makes a file of the size into a stream in the blob manager and returns it.
func storeStream(t *testing.T, manager blob.BlobManager, name string, size int) *Created {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	content := make([]byte, size)
	rand.Read(content)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := CreateFromFile(path, func(hash string, data []byte, _ bool) error { return manager.Set(hash, data) }, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func hashOf(data []byte) string {
	sum := sha512.Sum384(data)
	return hex.EncodeToString(sum[:])
}

func TestLibraryFindsTheStreamsAmongTheBlobs(t *testing.T) {
	manager := blob.NewMemoryBlobManager()
	library := NewLibrary(manager)
	if streams := library.Streams(); len(streams) != 0 {
		t.Fatalf("an empty blob manager has streams: %v", streams)
	}

	// Two blobs and a bit, and a small one.
	big := storeStream(t, manager, "Big Video.mp4", 2*(MaxBlobSize-1)+1234)
	small := storeStream(t, manager, "notes.txt", 100)
	// Blobs that are not descriptors: one that is not JSON at all, one that starts like JSON, and JSON that
	// is not a descriptor.
	for _, other := range [][]byte{bytes.Repeat([]byte{7}, 64), []byte("{ not json"), []byte(`{"key": ""}`)} {
		manager.Set(hashOf(other), other)
	}

	streams := library.Streams()
	if len(streams) != 2 {
		t.Fatalf("streams %v", streams)
	}
	byHash := map[string]*Stored{}
	for _, stored := range streams {
		byHash[stored.SDHash] = stored
	}
	got := byHash[big.SDHash]
	if got == nil || len(got.Blobs) != 3 || got.Have != 3 || !got.Complete() || got.Name() != "Big Video.mp4" ||
		got.SuggestedFileName() != "Big Video.mp4" || got.MIMEType() != "video/mp4" {
		t.Fatalf("the big stream: %+v", got)
	}
	if lower, upper := got.Size(); lower > big.Size || upper < big.Size || upper-lower != 16 {
		t.Errorf("the size is between %d and %d, the file is %d", lower, upper, big.Size)
	}
	if got := byHash[small.SDHash]; got == nil || len(got.Blobs) != 1 || got.Name() != "notes.txt" {
		t.Fatalf("the small stream: %+v", got)
	} else if lower, upper := got.Size(); lower > 100 || upper < 100 {
		t.Errorf("the size is between %d and %d, the file is 100", lower, upper)
	}

	// A content blob that goes missing is counted, and the stream is no longer whole.
	manager.Delete(got.Blobs[1])
	for _, stored := range library.Streams() {
		if stored.SDHash == big.SDHash && (stored.Have != 2 || stored.Complete()) {
			t.Errorf("after a blob went: %+v", stored)
		}
	}
	// A descriptor that goes is no longer a stream.
	manager.Delete(small.SDHash)
	if streams = library.Streams(); len(streams) != 1 || streams[0].SDHash != big.SDHash {
		t.Errorf("after a descriptor went: %v", streams)
	}
}

func TestLibraryDeleteKeepsWhatAnotherStreamUses(t *testing.T) {
	manager := blob.NewMemoryBlobManager()
	library := NewLibrary(manager)
	first := storeStream(t, manager, "a.bin", 100)
	other := storeStream(t, manager, "b.bin", 100)
	// A second descriptor of the first stream's blobs: the same file under another name.
	twin := bytes.Replace(manager.Get(first.SDHash), []byte(`"stream_name": "`), []byte(`"stream_name": "00`), 1)
	if bytes.Equal(twin, manager.Get(first.SDHash)) {
		t.Fatal("the descriptor was not changed")
	}
	manager.Set(hashOf(twin), twin)

	streams := map[string]*Stored{}
	for _, stored := range library.Streams() {
		streams[stored.SDHash] = stored
	}
	if len(streams) != 3 {
		t.Fatalf("streams %v", streams)
	}
	content := streams[first.SDHash].Blobs[0]

	if removed := library.Delete(streams[first.SDHash]); !slices.Equal(removed, []string{first.SDHash}) {
		t.Errorf("removed %v, wanted only the descriptor", removed)
	}
	if !manager.Has(content) {
		t.Fatal("the content the twin uses was removed")
	}
	if removed := library.Delete(streams[hashOf(twin)]); len(removed) != 2 || manager.Has(content) {
		t.Errorf("removed %v, and the content is there: %v", removed, manager.Has(content))
	}
	if left := library.Streams(); len(left) != 1 || left[0].SDHash != other.SDHash || !left[0].Complete() {
		t.Errorf("left %v", left)
	}
}

func TestLibraryOfAFileBlobManagerPutsTheNewestFirst(t *testing.T) {
	directory := t.TempDir()
	manager := blob.NewFileBlobManager(directory)
	library := NewLibrary(manager)
	older := storeStream(t, manager, "older.bin", 10)
	newer := storeStream(t, manager, "newer.bin", 10)
	then := int64(1_700_000_000)
	for hash, at := range map[string]int64{older.SDHash: then, newer.SDHash: then + 60} {
		when := timeAt(at)
		if err := os.Chtimes(filepath.Join(directory, hash), when, when); err != nil {
			t.Fatal(err)
		}
	}
	streams := library.Streams()
	if len(streams) != 2 || streams[0].SDHash != newer.SDHash || streams[0].AddedOn != then+60 || streams[1].AddedOn != then {
		t.Errorf("streams %+v", streams)
	}
}

func timeAt(unix int64) time.Time { return time.Unix(unix, 0) }
