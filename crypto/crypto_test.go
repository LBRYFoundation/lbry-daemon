package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
)

var testIV = []byte("0123456789abcdef")

func TestRoundTrip(t *testing.T) {
	for _, value := range []string{
		"a",
		"exactly16bytes!!",
		"a longer value that spans several blocks",
		"",
		"\x00\xffbinary\x00value",
		"héllo 世界",
	} {
		out, err := Decrypt("pw", Encrypt("pw", value, testIV))
		if err != nil || out != value {
			t.Fatalf("round trip of %q gave %q, %v", value, out, err)
		}
	}
}

// Produced by lbry-sdk's lbry.crypto.crypto.aes_encrypt("hunter2", "seed words", iv=b"0123456789abcdef").
func TestPythonVector(t *testing.T) {
	out, err := Decrypt("hunter2", "MDEyMzQ1Njc4OWFiY2RlZoNseIwLAkeUPKSB6Wmt4vU=")
	if err != nil || out != "seed words" {
		t.Fatalf("got %q, %v", out, err)
	}
	if Encrypt("hunter2", "seed words", testIV) != "MDEyMzQ1Njc4OWFiY2RlZoNseIwLAkeUPKSB6Wmt4vU=" {
		t.Fatal("Encrypt does not match the Python output")
	}
}

func TestWrongPassword(t *testing.T) {
	if _, err := Decrypt("wrong", Encrypt("right", "secret value", testIV)); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("expected ErrInvalidPassword, got %v", err)
	}
}

func TestDecryptRejectsMalformedValues(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
	}{
		{"empty", ""},
		{"invalid base64", "!!!"},
		{"shorter than IV and one block", base64.StdEncoding.EncodeToString(make([]byte, 2*aes.BlockSize-1))},
		{"not block aligned", base64.StdEncoding.EncodeToString(make([]byte, 2*aes.BlockSize+1))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Decrypt("pw", tc.value); !errors.Is(err, ErrInvalidPassword) {
				t.Errorf("Decrypt = %v, want ErrInvalidPassword", err)
			}
		})
	}
}

// encryptTestBlocks encrypts whole AES blocks without adding padding, so tests can craft bad padding.
func encryptTestBlocks(t *testing.T, password string, iv, blocks []byte) string {
	t.Helper()
	if len(iv) != aes.BlockSize {
		t.Fatalf("iv length %d, want %d", len(iv), aes.BlockSize)
	}
	if len(blocks) == 0 || len(blocks)%aes.BlockSize != 0 {
		t.Fatalf("blocks length %d is not a positive multiple of %d", len(blocks), aes.BlockSize)
	}
	first := sha256.Sum256([]byte(password))
	key := sha256.Sum256(first[:])
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	ciphertext := make([]byte, len(blocks))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, blocks)
	return base64.StdEncoding.EncodeToString(append(append([]byte{}, iv...), ciphertext...))
}

func TestDecryptRejectsInvalidPadding(t *testing.T) {
	tooLarge := append(bytes.Repeat([]byte{0}, aes.BlockSize-1), aes.BlockSize+1)
	inconsistent := append(bytes.Repeat([]byte{0}, aes.BlockSize-1), 3)
	for _, tc := range []struct {
		name   string
		blocks []byte
	}{
		{"zero padding length", make([]byte, aes.BlockSize)},
		{"padding longer than block", tooLarge},
		{"inconsistent padding", inconsistent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := encryptTestBlocks(t, "pw", testIV, tc.blocks)
			if _, err := Decrypt("pw", value); !errors.Is(err, ErrInvalidPassword) {
				t.Errorf("Decrypt = %v, want ErrInvalidPassword", err)
			}
		})
	}
}

func TestNewIV(t *testing.T) {
	first, err := NewIV()
	if err != nil {
		t.Fatalf("NewIV: %v", err)
	}
	second, err := NewIV()
	if err != nil {
		t.Fatalf("NewIV: %v", err)
	}
	if len(first) != aes.BlockSize {
		t.Errorf("NewIV length = %d, want %d", len(first), aes.BlockSize)
	}
	if first == second {
		t.Error("NewIV returned the same IV twice")
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("random source failed")
}

func TestNewIVReportsRandomFailure(t *testing.T) {
	original := crand.Reader
	crand.Reader = failingReader{}
	t.Cleanup(func() { crand.Reader = original })

	if iv, err := NewIV(); err == nil {
		t.Fatalf("NewIV = %v, want an error", iv)
	}
}
