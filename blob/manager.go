package blob

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// MemoryBlobManager A blob manager that only keeps the blobs in memory
type MemoryBlobManager struct {
	Blobs map[string][]byte
}

// FileBlobManager A blob manager that saves each blob in a file with the blob hash as file name
type FileBlobManager struct {
	Path string
}

var _ BlobManager = (*MemoryBlobManager)(nil)
var _ BlobManager = (*FileBlobManager)(nil)

func NewMemoryBlobManager() BlobManager {
	return &MemoryBlobManager{
		Blobs: make(map[string][]byte),
	}
}

func NewFileBlobManager() BlobManager {
	return &MemoryBlobManager{
		Blobs: make(map[string][]byte),
	}
}

func (blobManager *MemoryBlobManager) Delete(blobHash string) error {
	if blobManager.Has(blobHash) {
		delete(blobManager.Blobs, blobHash)
		return nil
	}
	return errors.New("blob does not exist")
}

func (blobManager *MemoryBlobManager) Get(blobHash string) []byte {
	if blobManager.Has(blobHash) {
		return blobManager.Blobs[blobHash]
	}
	return nil
}

func (blobManager *MemoryBlobManager) Has(blobHash string) bool {
	_, ok := blobManager.Blobs[blobHash]
	return ok
}

func (blobManager *MemoryBlobManager) List() []string {
	return slices.Collect(maps.Keys(blobManager.Blobs))
}

func (blobManager *MemoryBlobManager) Set(blobHash string, blobData []byte) error {
	blobManager.Blobs[blobHash] = blobData
	return nil
}

func (blobManager *FileBlobManager) Delete(blobHash string) error {
	if blobManager.Has(blobHash) {
		err := os.Remove(filepath.Join(blobManager.Path, blobHash))
		if err == nil {
			return nil
		}
		return err
	}
	return errors.New("blob does not exist")
}

func (blobManager *FileBlobManager) Get(blobHash string) []byte {
	if blobManager.Has(blobHash) {
		data, err := os.ReadFile(filepath.Join(blobManager.Path, blobHash))
		if err == nil {
			return data
		}
		return nil
	}
	return nil
}

func (blobManager *FileBlobManager) Has(blobHash string) bool {
	_, err := os.Stat(filepath.Join(blobManager.Path, blobHash))
	if err == nil {
		return true
	}
	return false
}

func (blobManager *FileBlobManager) List() []string {
	blobHashes := make([]string, 0)
	entries, err := os.ReadDir(blobManager.Path)
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				blobHashes = append(blobHashes, entry.Name())
			}
		}
	}
	return blobHashes
}

func (blobManager *FileBlobManager) Set(blobHash string, blobData []byte) error {
	err := os.WriteFile(filepath.Join(blobManager.Path, blobHash), blobData, 644)
	if err == nil {
		return nil
	}
	return err
}

func Reflect(blobManager BlobManager, blobHashes []string) []string {
	// TODO: Move and implement
	return []string{}
}

func ReflectAll(blobManager BlobManager) bool {
	// TODO: Move and implement
	return false
}
