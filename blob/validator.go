package blob

import (
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"strconv"
)

func CalculateBlobHash(blobData []byte) []byte {
	blobHash := sha512.Sum384(blobData)
	return blobHash[:]
}

func DecodeBlobHash(blobHash string) ([]byte, error) {
	if len(blobHash) != sha512.Size384*2 {
		return nil, errors.New("blob hash length is " + strconv.Itoa(len(blobHash)))
	}
	for i := 0; i < len(blobHash); i++ {
		c := blobHash[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return nil, errors.New("blob hash contains non-lowercase-hex characters")
		}
	}
	return hex.DecodeString(blobHash)
}

func ValidateBlobHash(blobData []byte, blobHash string) bool {
	blobHashBytes, err := DecodeBlobHash(blobHash)
	if err != nil {
		return false
	}
	return bytes.Equal(CalculateBlobHash(blobData), blobHashBytes)
}
