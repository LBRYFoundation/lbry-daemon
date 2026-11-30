package blob

import "crypto/sha512"
import "encoding/hex"
import "fmt"
import "lbry/daemon/dht"
import "net"
import "os"
import "path/filepath"
import "runtime"
import "strings"
import "sync"
import "time"

// BlobManager keeps blobs as files in a directory. A blob's file name is its
// 96 character hex SHA-384 hash, the same layout lbrynet uses, so the blobs of
// an existing install are found.
type BlobManager struct {
	directory    string
	maximumBytes int64 // 0 means no limit

	mutex     sync.RWMutex
	index     map[string]*blobEntry
	totalSize int64
}

type blobEntry struct {
	size     int64
	lastUsed time.Time
}

// NewBlobManager returns a manager for the directory. It never fails and does
// not touch the disk, call Load for that. A maximumBytes of 0 means no limit.
func NewBlobManager(directory string, maximumBytes int64) *BlobManager {
	return &BlobManager{
		directory:    directory,
		maximumBytes: maximumBytes,
		index:        map[string]*blobEntry{},
	}
}

// DefaultDirectory is the blob directory of the Python SDK for this platform.
func DefaultDirectory() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "LBRY", "blobfiles"), nil
	case "windows":
		return filepath.Join(os.Getenv("APPDATA"), "lbrynet", "blobfiles"), nil
	}
	return filepath.Join(home, ".local", "share", "lbry", "lbrynet", "blobfiles"), nil
}

// Load creates the directory and indexes the blobs already in it. Files that
// are not blobs (wrong name, temporary files) are ignored.
func (blobManager *BlobManager) Load() error {
	err := os.MkdirAll(blobManager.directory, 0o700)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(blobManager.directory)
	if err != nil {
		return err
	}

	blobManager.mutex.Lock()
	defer blobManager.mutex.Unlock()
	blobManager.index = map[string]*blobEntry{}
	blobManager.totalSize = 0
	for _, entry := range entries {
		if entry.IsDir() || !validBlobHash(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		blobManager.index[entry.Name()] = &blobEntry{size: info.Size(), lastUsed: info.ModTime()}
		blobManager.totalSize += info.Size()
	}
	return nil
}

// Count is the number of blobs held, Size the bytes they use.
func (blobManager *BlobManager) Count() int {
	blobManager.mutex.RLock()
	defer blobManager.mutex.RUnlock()
	return len(blobManager.index)
}

func (blobManager *BlobManager) Size() int64 {
	blobManager.mutex.RLock()
	defer blobManager.mutex.RUnlock()
	return blobManager.totalSize
}

// Clean evicts the least recently used blobs until the size limit is met.
func (blobManager *BlobManager) Clean() bool {
	blobManager.mutex.Lock()
	defer blobManager.mutex.Unlock()
	blobManager.evict("")
	return true
}

func (blobManager *BlobManager) Reflect(blobHashes []string) []string {
	// TODO: Implement
	return []string{}
}

func (blobManager *BlobManager) ReflectAll() bool {
	// TODO: Implement
	return false
}

// Has tells whether the blob is on the disk. It never goes to the network.
func (blobManager *BlobManager) Has(blobHash string) bool {
	blobManager.mutex.RLock()
	defer blobManager.mutex.RUnlock()
	_, ok := blobManager.index[blobHash]
	return ok
}

// Local returns a blob from the disk only. Serving other peers uses this, so a
// request for a blob we do not hold never makes us download it.
func (blobManager *BlobManager) Local(blobHash string) ([]byte, bool) {
	if !validBlobHash(blobHash) {
		return nil, false
	}
	// A write lock because the use time changes, and so that the file is
	// never read while Set is evicting it.
	blobManager.mutex.Lock()
	defer blobManager.mutex.Unlock()
	entry, ok := blobManager.index[blobHash]
	if !ok {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(blobManager.directory, blobHash))
	if err != nil {
		// The file went away behind our back.
		blobManager.totalSize -= entry.size
		delete(blobManager.index, blobHash)
		return nil, false
	}
	entry.lastUsed = time.Now()
	return data, true
}

// Get returns the blob from the disk, or downloads and keeps it.
func (blobManager *BlobManager) Get(blobHash string) ([]byte, bool) {
	blobData, ok := blobManager.Local(blobHash)
	if ok {
		return blobData, true
	}
	if !validBlobHash(blobHash) {
		return nil, false
	}
	blobData, err := downloadBlob(blobHash)
	if err != nil {
		return nil, false
	}
	if blobManager.Set(blobHash, blobData, false) != nil {
		return nil, false
	}
	return blobData, true
}

// Set keeps a blob after checking that its bytes match the hash. The file is
// written to a temporary name first, so a crash never leaves half a blob.
func (blobManager *BlobManager) Set(blobHash string, blobData []byte, isStreamDescriptor bool) error {
	if !validBlobHash(blobHash) {
		return fmt.Errorf("blob: invalid hash")
	}
	if len(blobData) == 0 || len(blobData) > MaxBlobSize {
		return fmt.Errorf("blob: invalid size %d", len(blobData))
	}
	sum := sha512.Sum384(blobData)
	if hex.EncodeToString(sum[:]) != blobHash {
		return fmt.Errorf("blob: data does not match hash %s", blobHash[:12])
	}

	blobManager.mutex.Lock()
	defer blobManager.mutex.Unlock()

	if entry, ok := blobManager.index[blobHash]; ok {
		entry.lastUsed = time.Now()
		return nil
	}

	temporary, err := os.CreateTemp(blobManager.directory, ".blob-*")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	_, err = temporary.Write(blobData)
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temporaryName, filepath.Join(blobManager.directory, blobHash))
	}
	if err != nil {
		os.Remove(temporaryName)
		return err
	}

	blobManager.index[blobHash] = &blobEntry{size: int64(len(blobData)), lastUsed: time.Now()}
	blobManager.totalSize += int64(len(blobData))
	blobManager.evict(blobHash)
	return nil
}

// evict removes the least recently used blobs while over the limit. The blob
// named by keep is never removed. The caller holds the write lock.
func (blobManager *BlobManager) evict(keep string) {
	if blobManager.maximumBytes <= 0 {
		return
	}
	for blobManager.totalSize > blobManager.maximumBytes {
		oldest := ""
		for hash, entry := range blobManager.index {
			if hash == keep {
				continue
			}
			if oldest == "" || entry.lastUsed.Before(blobManager.index[oldest].lastUsed) {
				oldest = hash
			}
		}
		if oldest == "" {
			return
		}
		os.Remove(filepath.Join(blobManager.directory, oldest))
		blobManager.totalSize -= blobManager.index[oldest].size
		delete(blobManager.index, oldest)
	}
}

// validBlobHash accepts only 96 lower case hex characters. The hash becomes a
// file name and peers choose it, so nothing else may get through.
func validBlobHash(blobHash string) bool {
	if len(blobHash) != BlobHashLength {
		return false
	}
	for i := 0; i < len(blobHash); i++ {
		c := blobHash[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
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

func guessMIME(suggestedName, streamName string) string {
	name := suggestedName
	if name == "" {
		name = streamName
	}
	// Decode hex-encoded name
	if decoded, err := decodeHex(name); err == nil {
		name = string(decoded)
	}

	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".mp4"):
		return "video/mp4"
	case strings.HasSuffix(lower, ".webm"):
		return "video/webm"
	case strings.HasSuffix(lower, ".mkv"):
		return "video/x-matroska"
	case strings.HasSuffix(lower, ".mp3"):
		return "audio/mpeg"
	case strings.HasSuffix(lower, ".flac"):
		return "audio/flac"
	case strings.HasSuffix(lower, ".ogg"):
		return "audio/ogg"
	case strings.HasSuffix(lower, ".m4a"):
		return "audio/mp4"
	case strings.HasSuffix(lower, ".png"):
		return "image/png"
	case strings.HasSuffix(lower, ".jpg"), strings.HasSuffix(lower, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(lower, ".gif"):
		return "image/gif"
	case strings.HasSuffix(lower, ".webp"):
		return "image/webp"
	case strings.HasSuffix(lower, ".pdf"):
		return "application/pdf"
	default:
		return "application/octet-stream"
	}
}
