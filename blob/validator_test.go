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

func TestDecodeBlobHash(t *testing.T) {
	data := []byte("some blob bytes")
	sum := sha512.Sum384(data)
	hash := hex.EncodeToString(sum[:])

	decoded, err := DecodeBlobHash(hash)
	if err != nil {
		t.Fatalf("DecodeBlobHash(valid): %v", err)
	}
	if !bytes.Equal(decoded, sum[:]) {
		t.Errorf("DecodeBlobHash = %x, want %x", decoded, sum)
	}

	for _, tc := range []struct {
		name string
		hash string
	}{
		{"uppercase hash", strings.ToUpper(hash)},
		{"non-hex hash", strings.Repeat("z", 96)},
		{"comma in hash", hash[:48] + "," + hash[49:]},
		{"odd-length hash", hash[:95]},
		{"short hash", hash[:94]},
		{"long hash", hash + "00"},
		{"empty hash", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := DecodeBlobHash(tc.hash); err == nil {
				t.Errorf("DecodeBlobHash = %x, want an error", got)
			}
		})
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
		{"matching uppercase hash", data, strings.ToUpper(hash), false},
		{"empty blob", []byte{}, hex.EncodeToString(CalculateBlobHash([]byte{})), true},
		{"nil blob", nil, hex.EncodeToString(CalculateBlobHash(nil)), true},
		{"different data", []byte("other bytes"), hash, false},
		{"different hash", data, otherHash, false},
		{"non-hex hash of right length", data, strings.Repeat("z", 96), false},
		{"comma in hash", data, hash[:48] + "," + hash[49:], false},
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
