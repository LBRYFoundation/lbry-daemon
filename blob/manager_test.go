package blob

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func testBlobHash(hexDigit string) string {
	return strings.Repeat(hexDigit, 96)
}

type blobManagerFactory struct {
	name string
	open func(t *testing.T) BlobManager
}

var blobManagers = []blobManagerFactory{
	{"memory", func(t *testing.T) BlobManager {
		return &MemoryBlobManager{Blobs: map[string][]byte{}}
	}},
	{"file", func(t *testing.T) BlobManager {
		return &FileBlobManager{Path: t.TempDir()}
	}},
}

func sortedList(manager BlobManager) []string {
	hashes := manager.List()
	slices.Sort(hashes)
	return hashes
}

func TestNewMemoryBlobManager(t *testing.T) {
	manager, ok := NewMemoryBlobManager().(*MemoryBlobManager)
	if !ok {
		t.Fatalf("NewMemoryBlobManager returned %T", manager)
	}
	hash := testBlobHash("a")
	if err := manager.Set(hash, []byte("data")); err != nil {
		t.Fatal(err)
	}
	if got := manager.Get(hash); !bytes.Equal(got, []byte("data")) {
		t.Errorf("Get returned %q, want %q", got, "data")
	}
}

func TestNewFileBlobManager(t *testing.T) {
	path := t.TempDir()
	manager, ok := NewFileBlobManager(path).(*FileBlobManager)
	if !ok {
		t.Fatalf("NewFileBlobManager returned %T", manager)
	}
	if manager.Path != path {
		t.Errorf("Path = %q, want %q", manager.Path, path)
	}
}

func TestBlobManagersStartEmpty(t *testing.T) {
	for _, factory := range blobManagers {
		t.Run(factory.name, func(t *testing.T) {
			manager := factory.open(t)
			missing := testBlobHash("f")
			if manager.Has(missing) {
				t.Error("Has reported a missing blob as present")
			}
			if got := manager.Get(missing); got != nil {
				t.Errorf("Get of a missing blob = %v, want nil", got)
			}
			if hashes := manager.List(); len(hashes) != 0 {
				t.Errorf("List = %v, want empty", hashes)
			}
			if err := manager.Delete(missing); err == nil {
				t.Error("Delete of a missing blob must fail")
			}
		})
	}
}

func TestBlobManagersSetGetHasListAndOverwrite(t *testing.T) {
	for _, factory := range blobManagers {
		t.Run(factory.name, func(t *testing.T) {
			manager := factory.open(t)
			first := []byte("first\x00blob")
			second := []byte{0xff, 0x00, 0x01, 0x02}
			hashA := testBlobHash("a")
			hashB := testBlobHash("b")
			emptyHash := testBlobHash("e")

			if err := manager.Set(hashA, first); err != nil {
				t.Fatal(err)
			}
			if err := manager.Set(hashB, second); err != nil {
				t.Fatal(err)
			}
			if !manager.Has(hashA) || !manager.Has(hashB) {
				t.Error("Has did not report stored blobs")
			}
			if got := manager.Get(hashA); !bytes.Equal(got, first) {
				t.Errorf("Get(a) = %v, want %v", got, first)
			}
			if got := manager.Get(hashB); !bytes.Equal(got, second) {
				t.Errorf("Get(b) = %v, want %v", got, second)
			}
			if hashes := sortedList(manager); !slices.Equal(hashes, []string{hashA, hashB}) {
				t.Errorf("List = %v, want [a b]", hashes)
			}

			replacement := []byte("replacement")
			if err := manager.Set(hashA, replacement); err != nil {
				t.Fatal(err)
			}
			if got := manager.Get(hashA); !bytes.Equal(got, replacement) {
				t.Errorf("Get(a) after overwrite = %v, want %v", got, replacement)
			}
			if hashes := sortedList(manager); !slices.Equal(hashes, []string{hashA, hashB}) {
				t.Errorf("List after overwrite = %v, want [a b]", hashes)
			}

			if err := manager.Set(emptyHash, []byte{}); err != nil {
				t.Fatal(err)
			}
			if !manager.Has(emptyHash) {
				t.Error("Has did not report an empty blob")
			}
			if got := manager.Get(emptyHash); len(got) != 0 {
				t.Errorf("Get(empty) = %v, want empty", got)
			}
		})
	}
}

func TestBlobManagersDelete(t *testing.T) {
	for _, factory := range blobManagers {
		t.Run(factory.name, func(t *testing.T) {
			manager := factory.open(t)
			hashA := testBlobHash("a")
			hashB := testBlobHash("b")
			if err := manager.Set(hashA, []byte("a")); err != nil {
				t.Fatal(err)
			}
			if err := manager.Set(hashB, []byte("b")); err != nil {
				t.Fatal(err)
			}

			if err := manager.Delete(hashA); err != nil {
				t.Fatalf("Delete(a): %v", err)
			}
			if manager.Has(hashA) {
				t.Error("Has(a) is still true after Delete")
			}
			if got := manager.Get(hashA); got != nil {
				t.Errorf("Get(a) after Delete = %v, want nil", got)
			}
			if hashes := sortedList(manager); !slices.Equal(hashes, []string{hashB}) {
				t.Errorf("List after Delete = %v, want [b]", hashes)
			}
			if err := manager.Delete(hashA); err == nil {
				t.Error("deleting an already deleted blob must fail")
			}
			if got := manager.Get(hashB); !bytes.Equal(got, []byte("b")) {
				t.Errorf("deleting a removed another blob: %v", got)
			}
		})
	}
}

func TestFileBlobManagerStoresBlobsBelowItsPath(t *testing.T) {
	dir := t.TempDir()
	manager := &FileBlobManager{Path: dir}
	data := []byte("descriptor or content blob")
	hash := testBlobHash("a")

	if err := manager.Set(hash, data); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(filepath.Join(dir, hash))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, data) {
		t.Errorf("file contents = %v, want %v", stored, data)
	}

	reopened := &FileBlobManager{Path: dir}
	if !reopened.Has(hash) {
		t.Error("a file blob manager must see blobs written by another instance")
	}
	if got := reopened.Get(hash); !bytes.Equal(got, data) {
		t.Errorf("reopened Get = %v, want %v", got, data)
	}
	if hashes := reopened.List(); !slices.Equal(hashes, []string{hash}) {
		t.Errorf("reopened List = %v, want [blobhash]", hashes)
	}
	if err := reopened.Delete(hash); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, hash)); !os.IsNotExist(err) {
		t.Errorf("deleted blob file still exists: %v", err)
	}
}

func TestFileBlobManagerListSkipsDirectoriesAndMissingPath(t *testing.T) {
	dir := t.TempDir()
	manager := &FileBlobManager{Path: dir}
	hash := testBlobHash("a")
	if err := manager.Set(hash, []byte("data")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if hashes := manager.List(); !slices.Equal(hashes, []string{hash}) {
		t.Errorf("List = %v, want [blob]", hashes)
	}

	missing := &FileBlobManager{Path: filepath.Join(t.TempDir(), "missing")}
	if missing.Has(hash) {
		t.Error("Has on a missing directory must be false")
	}
	if got := missing.Get(hash); got != nil {
		t.Errorf("Get on a missing directory = %v, want nil", got)
	}
	if hashes := missing.List(); len(hashes) != 0 {
		t.Errorf("List on a missing directory = %v, want empty", hashes)
	}
}

func TestFileBlobManagerSetReportsWriteFailure(t *testing.T) {
	manager := &FileBlobManager{Path: filepath.Join(t.TempDir(), "missing")}
	if err := manager.Set(testBlobHash("a"), []byte("data")); err == nil {
		t.Fatal("Set into a missing directory must fail")
	}
}

func TestFileBlobManagerGetReturnsNilWhenReadFails(t *testing.T) {
	dir := t.TempDir()
	manager := &FileBlobManager{Path: dir}
	hash := testBlobHash("a")
	if err := os.Mkdir(filepath.Join(dir, hash), 0o700); err != nil {
		t.Fatal(err)
	}
	if !manager.Has(hash) {
		t.Fatal("Has must report the entry as present")
	}
	if got := manager.Get(hash); got != nil {
		t.Errorf("Get with a read failure = %v, want nil", got)
	}
}

func TestFileBlobManagerDeleteReportsRemoveFailure(t *testing.T) {
	dir := t.TempDir()
	manager := &FileBlobManager{Path: dir}
	hash := testBlobHash("a")
	blobDir := filepath.Join(dir, hash)
	if err := os.Mkdir(blobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(blobDir, "child")
	if err := os.WriteFile(child, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !manager.Has(hash) {
		t.Fatal("Has must report the entry as present")
	}
	if err := manager.Delete(hash); err == nil {
		t.Fatal("Delete of a non-empty directory must fail")
	}
	if _, err := os.Stat(child); err != nil {
		t.Errorf("failed Delete removed the entry: %v", err)
	}
}

func TestFileBlobManagerRefusesHashesThatAreNotFileNames(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "blobfiles")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(parent, "wallet")
	secret := []byte("not a blob")
	if err := os.WriteFile(outside, secret, 0o600); err != nil {
		t.Fatal(err)
	}
	manager := &FileBlobManager{Path: dir}

	for _, hash := range []string{"", ".", "..", "../wallet", filepath.Join("..", "wallet"), outside, "sub/blob", `sub\blob`, ".hidden"} {
		if manager.Has(hash) {
			t.Errorf("Has(%q) is true", hash)
		}
		if got := manager.Get(hash); got != nil {
			t.Errorf("Get(%q) = %q, want nil", hash, got)
		}
		if err := manager.Set(hash, []byte("overwritten")); err == nil {
			t.Errorf("Set(%q) must fail", hash)
		}
		if err := manager.Delete(hash); err == nil {
			t.Errorf("Delete(%q) must fail", hash)
		}
	}

	if got, err := os.ReadFile(outside); err != nil || !bytes.Equal(got, secret) {
		t.Errorf("the file outside of the blob directory is now %q (%v)", got, err)
	}
	if hashes := manager.List(); len(hashes) != 0 {
		t.Errorf("List = %v, want empty", hashes)
	}
}

func TestFileBlobManagerSetRemovesTemporaryFileAfterFailure(t *testing.T) {
	dir := t.TempDir()
	manager := &FileBlobManager{Path: dir}
	hash := testBlobHash("a")
	if err := os.Mkdir(filepath.Join(dir, hash), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := manager.Set(hash, []byte("data")); err == nil {
		t.Fatal("Set over a directory must fail")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != hash {
		t.Errorf("the directory holds %v, want only the target directory", entries)
	}
}

func TestFileBlobManagerSetLeavesNoTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	manager := &FileBlobManager{Path: dir}
	hash := testBlobHash("a")
	if err := manager.Set(hash, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := manager.Set(hash, []byte("second")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != hash {
		t.Errorf("the directory holds %v, want only the blob", entries)
	}
	info, err := os.Stat(filepath.Join(dir, hash))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o644 {
		t.Errorf("the blob file has mode %v, want 0644", info.Mode().Perm())
	}
}

func TestFileBlobManagerListSkipsBlobsStillBeingWritten(t *testing.T) {
	dir := t.TempDir()
	manager := &FileBlobManager{Path: dir}
	if err := os.WriteFile(filepath.Join(dir, ".blob-123"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	hash := testBlobHash("a")
	if err := manager.Set(hash, []byte("data")); err != nil {
		t.Fatal(err)
	}
	if hashes := manager.List(); !slices.Equal(hashes, []string{hash}) {
		t.Errorf("List = %v, want [blob]", hashes)
	}
}

func TestBlobManagersHead(t *testing.T) {
	for _, factory := range blobManagers {
		t.Run(factory.name, func(t *testing.T) {
			manager := factory.open(t)
			head, can := manager.(interface {
				Head(blobHash string, length int) []byte
			})
			if !can {
				t.Fatal("the blob manager has no Head")
			}
			hash := testBlobHash("a")
			if err := manager.Set(hash, []byte("{data}")); err != nil {
				t.Fatal(err)
			}
			for length, want := range map[int]string{1: "{", 3: "{da", 6: "{data}", 100: "{data}", 0: "", -1: ""} {
				if got := head.Head(hash, length); string(got) != want {
					t.Errorf("Head(%d) = %q, want %q", length, got, want)
				}
			}
			if got := head.Head(testBlobHash("b"), 1); len(got) != 0 {
				t.Errorf("Head of a blob that is not there = %q", got)
			}
			if got := head.Head("../"+hash, 1); len(got) != 0 {
				t.Errorf("Head of a name that is not a hash = %q", got)
			}
		})
	}
}

func TestFileBlobManagerModTime(t *testing.T) {
	manager := &FileBlobManager{Path: t.TempDir()}
	hash := testBlobHash("a")
	if !manager.ModTime(hash).IsZero() || !manager.ModTime("../x").IsZero() {
		t.Error("a blob that is not there has a time")
	}
	if err := manager.Set(hash, []byte("data")); err != nil {
		t.Fatal(err)
	}
	if manager.ModTime(hash).IsZero() {
		t.Error("a stored blob has no time")
	}
}
