package blob

import (
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// MemoryBlobManager A blob manager that only keeps the blobs in memory
type MemoryBlobManager struct {
	Blobs map[string][]byte
}

// FileBlobManager A blob manager that saves each blob in a file with the blob hash as file name.
// The hashes come from the network, so one that is not a plain file name is never looked up or written.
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

func NewFileBlobManager(path string) BlobManager {
	return &FileBlobManager{
		Path: path,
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

func (blobManager *FileBlobManager) getFilePath(blobHash string) (string, bool) {
	_, err := DecodeBlobHash(blobHash)
	if err != nil {
		return "", false
	}
	return filepath.Join(blobManager.Path, blobHash), true
}

func (blobManager *FileBlobManager) Delete(blobHash string) error {
	filePath, ok := blobManager.getFilePath(blobHash)
	if ok && blobManager.Has(blobHash) {
		return os.Remove(filePath)
	}
	return errors.New("blob does not exist")
}

func (blobManager *FileBlobManager) Get(blobHash string) []byte {
	filePath, ok := blobManager.getFilePath(blobHash)
	if !ok {
		return nil
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil
	}
	return data
}

func (blobManager *FileBlobManager) Has(blobHash string) bool {
	filePath, ok := blobManager.getFilePath(blobHash)
	if !ok {
		return false
	}
	_, err := os.Stat(filePath)
	return err == nil
}

// List leaves out the directories and the temporary files of blobs that are still being written.
func (blobManager *FileBlobManager) List() []string {
	blobHashes := make([]string, 0)
	entries, err := os.ReadDir(blobManager.Path)
	if err == nil {
		for _, entry := range entries {
			_, err = DecodeBlobHash(entry.Name())
			if !entry.IsDir() && err == nil {
				blobHashes = append(blobHashes, entry.Name())
			}
		}
	}
	return blobHashes
}

// Set writes through a temporary file, so a crash or a full disk never leaves half a blob under its hash:
// the peer and reflector servers would offer it to others as the whole blob.
func (blobManager *FileBlobManager) Set(blobHash string, blobData []byte) error {
	filePath, ok := blobManager.getFilePath(blobHash)
	if !ok {
		return errors.New("blob hash is not a file name")
	}
	temporary, err := os.CreateTemp(blobManager.Path, ".blob-*")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	_, err = temporary.Write(blobData)
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(temporaryName, 0o644)
	}
	if err == nil {
		err = os.Rename(temporaryName, filePath)
	}
	if err != nil {
		os.Remove(temporaryName)
	}
	return err
}

// Head returns the first bytes of a blob, at most length of them, without reading the rest: it is how a stream
// descriptor is told from a content blob of 2 MiB.
func (blobManager *MemoryBlobManager) Head(blobHash string, length int) []byte {
	data := blobManager.Blobs[blobHash]
	return data[:min(len(data), max(length, 0))]
}

func (blobManager *FileBlobManager) Head(blobHash string, length int) []byte {
	filePath, ok := blobManager.getFilePath(blobHash)
	if !ok || length <= 0 {
		return nil
	}
	file, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer file.Close()
	head := make([]byte, length)
	read, err := io.ReadFull(file, head)
	if err != nil && err != io.ErrUnexpectedEOF {
		return nil
	}
	return head[:read]
}

// ModTime is when the blob was stored, or the zero time when it is not there.
func (blobManager *FileBlobManager) ModTime(blobHash string) time.Time {
	filePath, ok := blobManager.getFilePath(blobHash)
	if !ok {
		return time.Time{}
	}
	info, err := os.Stat(filePath)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}
