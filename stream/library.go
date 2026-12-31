package stream

import (
	"encoding/hex"
	"sort"
	"sync"
	"time"

	"lbry/daemon/blob"
)

// Stored is a stream the blob manager has the descriptor of: what the daemon knows as a file.
type Stored struct {
	SDHash     string
	Descriptor *blob.StreamDescriptor
	// Blobs are the hashes of the content blobs, in order, and Have how many of them the blob manager has.
	Blobs []string
	Have  int
	// AddedOn is when the descriptor was stored, in unix time, or 0 when the blob manager does not say.
	AddedOn int64
}

// Complete says whether every content blob is there, so that the whole file can be served.
func (stored *Stored) Complete() bool { return stored.Have == len(stored.Blobs) }

// Name and SuggestedFileName are the names of the descriptor, which holds them in hexadecimal.
func (stored *Stored) Name() string { return unhex(stored.Descriptor.StreamName) }

func (stored *Stored) SuggestedFileName() string { return unhex(stored.Descriptor.SuggestedFileName) }

// MIMEType is the content type the stream is served with.
func (stored *Stored) MIMEType() string {
	return guessMIME(stored.Descriptor.SuggestedFileName, stored.Descriptor.StreamName)
}

// Size is the least and the most the file can be, in bytes: the last blob is padded by 1 to 16 bytes, and how
// many is only known by decrypting it. This is lbry-sdk's lower and upper bound.
func (stored *Stored) Size() (lower int64, upper int64) {
	content := stored.Descriptor.ContentBlobs()
	if len(content) == 0 {
		return 0, 0
	}
	for _, info := range content[:len(content)-1] {
		lower += int64(info.Length) - 1
	}
	lower += int64(content[len(content)-1].Length) - 16
	return max(lower, 0), max(lower, 0) + 16
}

func unhex(name string) string {
	if decoded, err := hex.DecodeString(name); err == nil {
		return string(decoded)
	}
	return name
}

// Library finds the streams among the blobs of a blob manager. The blob manager keeps no list of them, so
// each blob is looked at once to see whether it is a stream descriptor; a blob never changes under its hash,
// so the answer is kept for as long as the blob is there.
type Library struct {
	// manager gives the blob manager each time, so that the library follows it when it is replaced.
	manager func() blob.BlobManager

	mutex sync.Mutex
	known map[string]*blob.StreamDescriptor // blob hash -> its descriptor, or nil when it is not one
}

// NewLibrary is the library of one blob manager.
func NewLibrary(manager blob.BlobManager) *Library {
	return NewLibraryOf(func() blob.BlobManager { return manager })
}

// NewLibraryOf is the library of whatever blob manager the function gives when it is asked.
func NewLibraryOf(manager func() blob.BlobManager) *Library {
	return &Library{manager: manager, known: map[string]*blob.StreamDescriptor{}}
}

// header and modTime are what a blob manager may offer besides the interface: the first bytes of a blob without
// reading all of it, and when it was stored.
type header interface {
	Head(blobHash string, length int) []byte
}

type modTime interface {
	ModTime(blobHash string) time.Time
}

// descriptorOf reads the blob as a stream descriptor, or returns nil. A descriptor is JSON, so a blob that does
// not start with a brace is not read further: content blobs are 2 MiB each.
func descriptorOf(manager blob.BlobManager, blobHash string) *blob.StreamDescriptor {
	if peek, can := manager.(header); can {
		if head := peek.Head(blobHash, 1); len(head) != 1 || head[0] != '{' {
			return nil
		}
	}
	data := manager.Get(blobHash)
	if len(data) == 0 || data[0] != '{' {
		return nil
	}
	descriptor, err := blob.ParseDescriptor(data)
	if err != nil {
		return nil
	}
	return descriptor
}

// Streams are the streams the blob manager has the descriptor of, the one stored last first, and by hash where
// that is not known.
func (library *Library) Streams() []*Stored {
	manager := library.manager()
	hashes := manager.List()
	present := make(map[string]bool, len(hashes))
	for _, blobHash := range hashes {
		present[blobHash] = true
	}

	library.mutex.Lock()
	defer library.mutex.Unlock()
	for blobHash := range library.known {
		if !present[blobHash] {
			delete(library.known, blobHash)
		}
	}
	streams := []*Stored{}
	for _, blobHash := range hashes {
		descriptor, looked := library.known[blobHash]
		if !looked {
			descriptor = descriptorOf(manager, blobHash)
			library.known[blobHash] = descriptor
		}
		if descriptor == nil {
			continue
		}
		stored := &Stored{SDHash: blobHash, Descriptor: descriptor}
		for _, info := range descriptor.ContentBlobs() {
			stored.Blobs = append(stored.Blobs, info.BlobHash)
			if present[info.BlobHash] {
				stored.Have++
			}
		}
		if times, can := manager.(modTime); can {
			if at := times.ModTime(blobHash); !at.IsZero() {
				stored.AddedOn = at.Unix()
			}
		}
		streams = append(streams, stored)
	}
	sort.SliceStable(streams, func(i, j int) bool {
		if streams[i].AddedOn != streams[j].AddedOn {
			return streams[i].AddedOn > streams[j].AddedOn
		}
		return streams[i].SDHash < streams[j].SDHash
	})
	return streams
}

// Delete removes the stream from the blob manager: its descriptor, and the content blobs no other stream that
// is there uses. It returns the hashes it removed.
func (library *Library) Delete(stored *Stored) []string {
	shared := map[string]bool{}
	for _, other := range library.Streams() {
		if other.SDHash == stored.SDHash {
			continue
		}
		for _, blobHash := range other.Blobs {
			shared[blobHash] = true
		}
	}
	manager := library.manager()
	removed := []string{}
	for _, blobHash := range append([]string{stored.SDHash}, stored.Blobs...) {
		if shared[blobHash] || !manager.Has(blobHash) {
			continue
		}
		if manager.Delete(blobHash) == nil {
			removed = append(removed, blobHash)
		}
	}
	return removed
}
