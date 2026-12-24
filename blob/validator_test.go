package blob

import (
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"strings"
	"testing"
)

func TestCalculateBlobHash(t *testing.T) {
	if got := CalculateBlobHash(nil); !bytes.Equal(got, CalculateBlobHash([]byte{})) {
		t.Errorf("nil and empty input hashed differently: %x vs %x", got, CalculateBlobHash([]byte{}))
	}

	got := CalculateBlobHash([]byte("abc"))
	sum := sha512.Sum384([]byte("abc"))
	if !bytes.Equal(got, sum[:]) {
		t.Errorf("CalculateBlobHash(abc) = %x, want %x", got, sum)
	}
	const abcSHA384 = "cb00753f45a35e8bb5a03d699ac65007272c32ab0eded1631a8b605a43ff5bed" +
		"8086072ba1e7cc2358baeca134c825a7"
	if hex.EncodeToString(got) != abcSHA384 {
		t.Errorf("CalculateBlobHash(abc) = %s, want %s", hex.EncodeToString(got), abcSHA384)
	}
}

func TestValidateBlobHash(t *testing.T) {
	data := []byte("some blob bytes")
	hashBytes := sha512.Sum384(data)
	hash := hex.EncodeToString(hashBytes[:])
	otherHash := hex.EncodeToString(CalculateBlobHash([]byte("other bytes")))

	for _, tc := range []struct {
		name string
		data []byte
		hash string
		want bool
	}{
		{"matching hash", data, hash, true},
		{"matching uppercase hash", data, strings.ToUpper(hash), true},
		{"empty blob", []byte{}, hex.EncodeToString(CalculateBlobHash([]byte{})), true},
		{"nil blob", nil, hex.EncodeToString(CalculateBlobHash(nil)), true},
		{"different data", []byte("other bytes"), hash, false},
		{"different hash", data, otherHash, false},
		{"non-hex hash of right length", data, strings.Repeat("z", 96), false},
		{"odd-length hex hash", data, hash[:95], false},
		{"short hash", data, hash[:94], false},
		{"long hash", data, hash + "00", false},
		{"empty hash", data, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidateBlobHash(tc.data, tc.hash); got != tc.want {
				t.Errorf("ValidateBlobHash = %v, want %v", got, tc.want)
			}
		})
	}
}
