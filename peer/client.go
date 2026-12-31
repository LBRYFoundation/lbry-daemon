package peer

import (
	"bufio"
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"lbry/daemon/blob"
	"lbry/daemon/dht"
	"net"
	"strconv"
	"time"
)

type PeerClient struct {
	blobManager blob.BlobManager
}

func NewPeerClient(blobManager blob.BlobManager) *PeerClient {
	return &PeerClient{
		blobManager: blobManager,
	}
}

func (peerClient *PeerClient) Download(blobHashes []string) []string {
	// TODO: Implement reflecting
	return []string{}
}

// DownloadBlob downloads a single blob from a peer by TCP.
// Returns the raw (encrypted) blob bytes.
func DownloadBlob(ip net.IP, tcpPort int, blobHash string) ([]byte, error) {
	addr := net.JoinHostPort(ip.String(), strconv.Itoa(tcpPort))
	conn, err := net.DialTimeout("tcp", addr, ConnectTimeout)
	if err != nil {
		return nil, fmt.Errorf("blob: connect %s: %w", addr, err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(DownloadTimeout))

	blobDataPaymentRate := 0.0

	// Send request
	req := BlobRequest{
		RequestedBlobs:      &[]string{blobHash},
		BlobDataPaymentRate: &blobDataPaymentRate,
		RequestedBlob:       &blobHash,
	}
	reqBytes, _ := json.Marshal(req)
	if _, err := conn.Write(reqBytes); err != nil {
		return nil, fmt.Errorf("blob: write request: %w", err)
	}

	// Read response: first read JSON header, then read exact blob bytes
	reader := bufio.NewReaderSize(conn, 65536)

	// Read until we find the complete JSON response (closing brace)
	var jsonBuf bytes.Buffer
	depth := 0
	inString := false
	escaped := false
	jsonDone := false

	for !jsonDone {
		b, err := reader.ReadByte()
		if err != nil {
			return nil, fmt.Errorf("blob: read response: %w", err)
		}
		jsonBuf.WriteByte(b)

		if escaped {
			escaped = false
			continue
		}
		if b == '\\' && inString {
			escaped = true
			continue
		}
		if b == '"' {
			inString = !inString
			continue
		}
		if !inString {
			if b == '{' {
				depth++
			} else if b == '}' {
				depth--
				if depth == 0 {
					jsonDone = true
				}
			}
		}
	}

	// Parse JSON response
	var resp BlobResponse
	if err := json.Unmarshal(jsonBuf.Bytes(), &resp); err != nil {
		return nil, fmt.Errorf("blob: parse response: %w", err)
	}

	if resp.Error != "" {
		return nil, fmt.Errorf("blob: peer error: %s", resp.Error)
	}

	if resp.IncomingBlob == nil {
		return nil, fmt.Errorf("blob: peer has no data for %s", blobHash[:12])
	}

	// The length is the peer's word: more than a blob can hold is not a blob.
	if resp.IncomingBlob.Length <= 0 || resp.IncomingBlob.Length > MaxBlobSize {
		return nil, fmt.Errorf("blob: peer announced %d bytes for %s", resp.IncomingBlob.Length, blobHash[:12])
	}

	// Read exact number of blob bytes
	blobData := make([]byte, resp.IncomingBlob.Length)
	_, err = io.ReadFull(reader, blobData)
	if err != nil {
		return nil, fmt.Errorf("blob: read blob data: %w", err)
	}

	// Verify hash
	h := sha512.New384()
	h.Write(blobData)
	actualHash := hex.EncodeToString(h.Sum(nil))
	if actualHash != blobHash {
		return nil, fmt.Errorf("blob: hash mismatch for %s", blobHash[:12])
	}

	return blobData, nil
}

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
