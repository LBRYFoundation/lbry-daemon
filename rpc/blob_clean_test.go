package rpc

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"lbry/daemon/blob"
)

func TestBlobCleanKeepsEverythingWithoutALimit(t *testing.T) {
	server, _ := walletCreateServer(t)
	for _, digit := range []string{"a", "b", "c"} {
		server.blobManager.Set(strings.Repeat(digit, 96), bytes.Repeat([]byte{1}, 1000))
	}
	_, reply := callMethod(t, server, "blob_clean", `{}`)
	if reply["result"] != true {
		t.Fatalf("blob_clean: %v", reply)
	}
	if left := server.blobManager.List(); len(left) != 3 {
		t.Errorf("blob_clean with no limit deleted blobs: %d left", len(left))
	}
}

func TestBlobsOverLimit(t *testing.T) {
	directory := t.TempDir()
	manager := blob.NewFileBlobManager(directory)
	// Four blobs of 1 MiB, stored a minute apart: a is the oldest.
	hashes := []string{}
	for i, digit := range []string{"a", "b", "c", "d"} {
		hash := strings.Repeat(digit, 96)
		hashes = append(hashes, hash)
		if err := manager.Set(hash, make([]byte, megabyte)); err != nil {
			t.Fatal(err)
		}
		at := time.Unix(1_700_000_000+int64(i)*60, 0)
		if err := os.Chtimes(filepath.Join(directory, hash), at, at); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		limit int64
		want  []string
	}{
		"no limit":             {0, nil},
		"a negative limit":     {-1, nil},
		"more than is used":    {5, nil},
		"exactly what is used": {4, nil},
		"one over":             {3, hashes[:1]},
		"three over":           {1, hashes[:3]},
	} {
		if got := blobsOverLimit(manager, tc.limit); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, wanted %v", name, got, tc.want)
		}
	}

	// A blob manager that tells no sizes or ages is measured by reading, and trimmed by hash.
	memory := blob.NewMemoryBlobManager()
	for _, hash := range hashes {
		memory.Set(hash, make([]byte, megabyte))
	}
	if got := blobsOverLimit(plainManager{memory}, 3); !slices.Equal(got, hashes[:1]) {
		t.Errorf("without Stat: %v", got)
	}
}

// plainManager is a blob manager with the interface and nothing more.
type plainManager struct{ blob.BlobManager }
