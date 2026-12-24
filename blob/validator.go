package blob

import (
	"bytes"
	"crypto/sha512"
	"encoding/hex"
)

func CalculateBlobHash(blobData []byte) []byte {
	blobHash := sha512.Sum384(blobData)
	return blobHash[:]
}

func ValidateBlobHash(blobData []byte, blobHash string) bool {
	blobHashBytes, err := hex.DecodeString(blobHash)
	if err != nil {
		return false
	}
	if len(blobHashBytes) != sha512.Size384 {
		return false
	}
	return bytes.Equal(CalculateBlobHash(blobData), blobHashBytes)
}
