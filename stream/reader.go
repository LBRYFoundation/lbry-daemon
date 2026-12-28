package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"lbry/daemon/blob"
	"sync"
)

const (
	// A stream is cut into blobs of at most 2 MiB. Every blob but the last is full, and its plaintext is one byte
	// shorter than that because encryption always adds padding.
	maxBlobSize = 2 * 1024 * 1024
	chunkSize   = maxBlobSize - 1

	// How many blobs after the one being read are fetched ahead, so playback does not wait on every blob in turn.
	lookahead = 3
)

// blobFuture is a blob being fetched and decrypted.
type blobFuture struct {
	done chan struct{}
	data []byte
	err  error
}

// blobReader reads the decrypted content of a stream, one blob at a time as it is needed. It is an io.ReadSeeker so
// that http.ServeContent can answer Range requests: a player asking for the middle of a video gets just those blobs.
type blobReader struct {
	ctx   context.Context
	key   string
	blobs []*blob.BlobInfo
	fetch func(blobHash string) ([]byte, bool)
	size  int64
	pos   int64

	mu      sync.Mutex
	futures map[int]*blobFuture
}

// newBlobReader prepares a reader. It fetches the last blob, because only its padding tells the exact size.
func newBlobReader(ctx context.Context, descriptor *blob.StreamDescriptor, fetch func(string) ([]byte, bool)) (*blobReader, error) {
	blobs := descriptor.ContentBlobs()
	if len(blobs) == 0 {
		return nil, errors.New("stream has no content blobs")
	}
	for _, info := range blobs[:len(blobs)-1] {
		if info.Length != maxBlobSize {
			return nil, fmt.Errorf("blob %d is %d bytes, only full blobs are supported before the last", info.BlobNum, info.Length)
		}
	}

	reader := &blobReader{
		ctx:     ctx,
		key:     descriptor.Key,
		blobs:   blobs,
		fetch:   fetch,
		futures: map[int]*blobFuture{},
	}

	last, err := reader.plaintext(len(blobs) - 1)
	if err != nil {
		return nil, err
	}
	reader.size = int64(len(blobs)-1)*chunkSize + int64(len(last))
	return reader, nil
}

// plaintext returns the decrypted data of blob i, starting the download when nobody has.
func (reader *blobReader) plaintext(i int) ([]byte, error) {
	future := reader.start(i)
	select {
	case <-future.done:
		return future.data, future.err
	case <-reader.ctx.Done():
		return nil, reader.ctx.Err()
	}
}

func (reader *blobReader) start(i int) *blobFuture {
	reader.mu.Lock()
	defer reader.mu.Unlock()

	if future, ok := reader.futures[i]; ok {
		return future
	}
	future := &blobFuture{done: make(chan struct{})}
	reader.futures[i] = future

	go func() {
		defer close(future.done)
		info := reader.blobs[i]
		encrypted, ok := reader.fetch(info.BlobHash)
		if !ok {
			future.err = fmt.Errorf("cannot retrieve blob %d", info.BlobNum)
			return
		}
		decrypted, err := blob.DecryptBlob(encrypted, reader.key, info.IV)
		if err != nil {
			future.err = fmt.Errorf("blob %d: %w", info.BlobNum, err)
			return
		}
		if i < len(reader.blobs)-1 && len(decrypted) != chunkSize {
			future.err = fmt.Errorf("blob %d decrypts to %d bytes, expected %d", info.BlobNum, len(decrypted), chunkSize)
			return
		}
		future.data = decrypted
	}()
	return future
}

// advance fetches the blobs after i ahead of time and lets go of the ones already behind.
func (reader *blobReader) advance(i int) {
	for next := i + 1; next <= i+lookahead && next < len(reader.blobs); next++ {
		reader.start(next)
	}

	reader.mu.Lock()
	defer reader.mu.Unlock()
	for index := range reader.futures {
		if index < i-1 || index > i+lookahead {
			delete(reader.futures, index)
		}
	}
}

func (reader *blobReader) Read(p []byte) (int, error) {
	if reader.pos >= reader.size {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}

	i := int(reader.pos / chunkSize)
	data, err := reader.plaintext(i)
	if err != nil {
		return 0, err
	}
	offset := int(reader.pos - int64(i)*chunkSize)
	if offset >= len(data) {
		return 0, io.ErrUnexpectedEOF
	}

	n := copy(p, data[offset:])
	reader.pos += int64(n)
	reader.advance(i)
	return n, nil
}

func (reader *blobReader) Seek(offset int64, whence int) (int64, error) {
	var target int64
	switch whence {
	case io.SeekStart:
		target = offset
	case io.SeekCurrent:
		target = reader.pos + offset
	case io.SeekEnd:
		target = reader.size + offset
	default:
		return 0, errors.New("invalid seek whence")
	}
	if target < 0 {
		return 0, errors.New("negative seek position")
	}
	reader.pos = target
	return target, nil
}
