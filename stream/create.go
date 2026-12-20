package stream

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// MaxBlobSize is the most an encrypted blob holds. A blob of plaintext is one byte less, so that with the padding
// (at least one byte) it fills the blob exactly.
const MaxBlobSize = 2097152

// Created is a file made into a stream: the claim that publishes it needs the hash of the stream descriptor and
// what the descriptor says about the file.
type Created struct {
	SDHash    string // of the stream descriptor blob, hex
	FileHash  []byte // sha384 of the file
	Size      int64
	FileName  string
	MediaType string
	BlobCount int
}

// Store is where the blobs go as they are made, the stream descriptor last. A nil Store keeps nothing, which is how
// a preview learns the hash without keeping a copy of the file.
type Store func(hash string, data []byte, isStreamDescriptor bool) error

func sha384Hex(parts ...[]byte) string {
	hash := sha512.New384()
	for _, part := range parts {
		hash.Write(part)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// descriptorBlob is one entry of the descriptor's list of blobs. The last has no hash and no length: it ends the
// stream.
type descriptorBlob struct {
	hash   string
	number int
	iv     string
	length int
}

// blobHashsum is what one blob adds to the stream hash: its hash (not for the last), its number, its iv, its length.
func blobHashsum(blob descriptorBlob) []byte {
	hash := sha512.New384()
	if blob.length != 0 {
		hash.Write([]byte(blob.hash))
	}
	hash.Write([]byte(strconv.Itoa(blob.number)))
	hash.Write([]byte(blob.iv))
	hash.Write([]byte(strconv.Itoa(blob.length)))
	return hash.Sum(nil)
}

// streamHash identifies the stream: its name, key and suggested name, and the sum of its blobs.
func streamHash(hexName string, key string, hexSuggested string, blobs []descriptorBlob) string {
	sums := sha512.New384()
	for _, blob := range blobs {
		sums.Write(blobHashsum(blob))
	}
	return sha384Hex([]byte(hexName), []byte(key), []byte(hexSuggested), sums.Sum(nil))
}

// descriptorJSON writes the descriptor as lbry-sdk does (Python's json.dumps with sorted keys), so that the hash of
// the blob is the one any other client would make for the same descriptor.
func descriptorJSON(hexName string, key string, hexSuggested string, blobs []descriptorBlob) []byte {
	var out bytes.Buffer
	out.WriteString(`{"blobs": [`)
	for i, blob := range blobs {
		if i > 0 {
			out.WriteString(", ")
		}
		out.WriteString("{")
		if blob.length != 0 {
			fmt.Fprintf(&out, `"blob_hash": "%s", `, blob.hash)
		}
		fmt.Fprintf(&out, `"blob_num": %d, "iv": "%s", "length": %d}`, blob.number, blob.iv, blob.length)
	}
	fmt.Fprintf(&out, `], "key": "%s", "stream_hash": "%s", "stream_name": "%s", "stream_type": "lbryfile", "suggested_file_name": "%s"}`,
		key, streamHash(hexName, key, hexSuggested, blobs), hexName, hexSuggested)
	return out.Bytes()
}

func pad(data []byte) []byte {
	padding := aes.BlockSize - len(data)%aes.BlockSize
	return append(append([]byte{}, data...), bytes.Repeat([]byte{byte(padding)}, padding)...)
}

// CreateFromFile makes a stream of the file: it is cut in pieces, each encrypted with a key of the stream and an iv
// of its own, and each piece is a blob named by the hash of what is encrypted. The descriptor lists them. The
// random source is crypto/rand unless a test gives another.
func CreateFromFile(path string, store Store, random io.Reader) (*Created, error) {
	if random == nil {
		random = rand.Reader
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("the path is not a file")
	}
	if info.Size() == 0 {
		return nil, errors.New("the file is empty")
	}

	keyBytes := make([]byte, 16)
	if _, err := io.ReadFull(random, keyBytes); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(keyBytes)
	if err != nil {
		return nil, err
	}
	key := hex.EncodeToString(keyBytes)

	name := filepath.Base(path)
	hexName := hex.EncodeToString([]byte(name))
	fileHash := sha512.New384()
	var blobs []descriptorBlob
	chunk := make([]byte, MaxBlobSize-1)
	newIV := func() ([]byte, error) {
		iv := make([]byte, aes.BlockSize)
		_, err := io.ReadFull(random, iv)
		return iv, err
	}
	for {
		n, err := io.ReadFull(file, chunk)
		if n > 0 {
			fileHash.Write(chunk[:n])
			iv, ivErr := newIV()
			if ivErr != nil {
				return nil, ivErr
			}
			encrypted := pad(chunk[:n])
			cipher.NewCBCEncrypter(block, iv).CryptBlocks(encrypted, encrypted)
			hash := sha384Hex(encrypted)
			blobs = append(blobs, descriptorBlob{hash, len(blobs), hex.EncodeToString(iv), len(encrypted)})
			if store != nil {
				if err := store(hash, encrypted, false); err != nil {
					return nil, err
				}
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	iv, err := newIV()
	if err != nil {
		return nil, err
	}
	blobs = append(blobs, descriptorBlob{number: len(blobs), iv: hex.EncodeToString(iv)})

	descriptor := descriptorJSON(hexName, key, hexName, blobs)
	sdHash := sha384Hex(descriptor)
	if store != nil {
		if err := store(sdHash, descriptor, true); err != nil {
			return nil, err
		}
	}
	mediaType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	if cut := strings.Index(mediaType, ";"); cut >= 0 {
		mediaType = mediaType[:cut]
	}
	return &Created{SDHash: sdHash, FileHash: fileHash.Sum(nil), Size: info.Size(), FileName: name, MediaType: mediaType, BlobCount: len(blobs) - 1}, nil
}
