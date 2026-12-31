package blob

import (
	"os"
	"time"
)

// Stat is the size of a blob in bytes and when it was stored, without reading it. The time is zero when the
// blob manager does not keep it. ok is false when the blob is not there.

func (blobManager *MemoryBlobManager) Stat(blobHash string) (size int64, stored time.Time, ok bool) {
	data, has := blobManager.Blobs[blobHash]
	return int64(len(data)), time.Time{}, has
}

func (blobManager *FileBlobManager) Stat(blobHash string) (size int64, stored time.Time, ok bool) {
	filePath, valid := blobManager.getFilePath(blobHash)
	if !valid {
		return 0, time.Time{}, false
	}
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
		return 0, time.Time{}, false
	}
	return info.Size(), info.ModTime(), true
}
