package blob

import (
	"errors"
	"fmt"
	"lbry/daemon/dht"
	"maps"
	"net"
	"slices"
)

type MemoryBlobManager struct {
	Blobs map[string][]byte
}

type FileBlobManager struct{}

var _ BlobManager = (*MemoryBlobManager)(nil)

//var _ BlobManager = (*FileBlobManager)(nil)

func NewDefaultAuthManager() BlobManager {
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

////////////////////////////////

// downloadBlob finds peers via DHT and downloads the blob.
func downloadBlob(blobHash string) ([]byte, error) {
	hashBytes, err := hexToHash(blobHash)
	if err != nil {
		return nil, err
	}

	// Find peers that have this blob
	//blobPeers, _ = m.dhtNode.FindValue(hashBytes)
	blobPeers := []dht.Peer{}

	// Static peers
	blobPeers = append(blobPeers, dht.Peer{
		ID:      hashBytes, //[48]byte{},
		IP:      net.ParseIP("51.210.220.149"),
		TCPPort: 5567,
	})

	if len(blobPeers) == 0 {
		return nil, fmt.Errorf("no peers found for blob %s", blobHash[:12])
	}

	// Try each peer until one works
	var lastErr error
	for _, peer := range blobPeers {
		if peer.TCPPort <= 0 {
			continue
		}
		data, err := DownloadBlob(peer.IP, peer.TCPPort, blobHash)
		if err != nil {
			lastErr = err
			continue
		}
		return data, nil
	}

	return nil, fmt.Errorf("all peers failed for blob %s: %v", blobHash[:12], lastErr)
}

func hexToHash(s string) ([dht.HashSize]byte, error) {
	var h [dht.HashSize]byte
	b, err := decodeHex(s)
	if err != nil {
		return h, err
	}
	if len(b) != dht.HashSize {
		return h, fmt.Errorf("hash must be %d bytes", dht.HashSize)
	}
	copy(h[:], b)
	return h, nil
}

func decodeHex(s string) ([]byte, error) {
	// Hex-encoded stream/file names
	b := make([]byte, len(s)/2)
	_, err := hexDecode(b, []byte(s))
	if err != nil {
		return nil, err
	}
	return b, nil
}

func hexDecode(dst, src []byte) (int, error) {
	if len(src)%2 != 0 {
		return 0, fmt.Errorf("odd hex length")
	}
	for i := 0; i < len(src)/2; i++ {
		a := unhex(src[i*2])
		b := unhex(src[i*2+1])
		if a > 15 || b > 15 {
			return 0, fmt.Errorf("invalid hex byte")
		}
		dst[i] = (a << 4) | b
	}
	return len(src) / 2, nil
}

func unhex(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10
	default:
		return 255
	}
}

//func (blobManager *MemoryBlobManager) Clean() bool {
//	// TODO: Implement
//	return false
//}

func Reflect(blobManager BlobManager, blobHashes []string) []string {
	// TODO: Implement
	return []string{}
}

func ReflectAll(blobManager BlobManager) bool {
	// TODO: Implement
	return false
}
