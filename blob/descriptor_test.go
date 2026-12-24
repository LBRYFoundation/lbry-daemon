package blob

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

var descriptorTestKey = []byte("0123456789abcdef")
var descriptorTestIV = []byte("fedcba9876543210")

func encryptTestBlob(t *testing.T, plaintext, key, iv []byte) []byte {
	t.Helper()
	padding := aes.BlockSize - len(plaintext)%aes.BlockSize
	padded := append(append([]byte{}, plaintext...), bytes.Repeat([]byte{byte(padding)}, padding)...)
	return encryptTestBlocks(t, padded, key, iv)
}

func encryptTestBlocks(t *testing.T, blocks, key, iv []byte) []byte {
	t.Helper()
	if len(blocks) == 0 || len(blocks)%aes.BlockSize != 0 {
		t.Fatalf("blocks length %d is not a positive multiple of %d", len(blocks), aes.BlockSize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	encrypted := make([]byte, len(blocks))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(encrypted, blocks)
	return encrypted
}

func TestParseDescriptor(t *testing.T) {
	data := []byte(`{
		"stream_name": "68656c6c6f",
		"key": "30313233343536373839616263646566",
		"suggested_file_name": "766964656f2e6d7034",
		"stream_hash": "stream-hash",
		"stream_type": "lbryfile",
		"unknown_field": {"ignored": true},
		"blobs": [
			{"blob_hash": "blob-0", "blob_num": 0, "iv": "iv-0", "length": 1048576},
			{"blob_hash": "blob-1", "blob_num": 1, "iv": "iv-1", "length": 12},
			{"blob_num": 2, "iv": "iv-2", "length": 0}
		]
	}`)
	got, err := ParseDescriptor(data)
	if err != nil {
		t.Fatalf("ParseDescriptor: %v", err)
	}
	want := &StreamDescriptor{
		StreamName:        "68656c6c6f",
		Key:               "30313233343536373839616263646566",
		SuggestedFileName: "766964656f2e6d7034",
		StreamHash:        "stream-hash",
		StreamType:        "lbryfile",
		Blobs: []*BlobInfo{
			{BlobHash: "blob-0", BlobNum: 0, IV: "iv-0", Length: 1048576},
			{BlobHash: "blob-1", BlobNum: 1, IV: "iv-1", Length: 12},
			{BlobNum: 2, IV: "iv-2", Length: 0},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseDescriptor = %+v, want %+v", got, want)
	}
	if content := got.ContentBlobs(); len(content) != 2 {
		t.Errorf("ContentBlobs returns %d blobs, want 2", len(content))
	}
	if size := got.TotalSize(); size != 1048576+12 {
		t.Errorf("TotalSize = %d, want %d", size, 1048576+12)
	}
}

func TestParseDescriptorAcceptsMinimalDescriptor(t *testing.T) {
	got, err := ParseDescriptor([]byte(`{"key": "k", "blobs": [{"length": 0}]}`))
	if err != nil {
		t.Fatalf("ParseDescriptor: %v", err)
	}
	if got.Key != "k" || len(got.Blobs) != 1 || got.Blobs[0].Length != 0 {
		t.Errorf("ParseDescriptor = %+v", got)
	}
}

func TestParseDescriptorRejectsInvalidDescriptors(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
	}{
		{"not JSON", `{`},
		{"not an object", `[]`},
		{"wrong blobs type", `{"key": "k", "blobs": "nope"}`},
		{"null", `null`},
		{"missing key", `{"blobs": [{"length": 0}]}`},
		{"empty key", `{"key": "", "blobs": [{"length": 0}]}`},
		{"missing blobs", `{"key": "k"}`},
		{"empty blobs", `{"key": "k", "blobs": []}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ParseDescriptor([]byte(tc.data)); err == nil {
				t.Errorf("ParseDescriptor = %+v, want an error", got)
			}
		})
	}
}

func TestContentBlobsKeepsOnlyDataBlobsInOrder(t *testing.T) {
	first := &BlobInfo{BlobHash: "a", BlobNum: 0, Length: 10}
	second := &BlobInfo{BlobHash: "b", BlobNum: 1, Length: 1}
	sd := &StreamDescriptor{Blobs: []*BlobInfo{
		first,
		{BlobHash: "", BlobNum: 2, Length: 10},
		{BlobHash: "zero-with-hash", BlobNum: 3, Length: 0},
		second,
		{BlobNum: 4, Length: 0},
	}}
	got := sd.ContentBlobs()
	if len(got) != 2 || got[0] != first || got[1] != second {
		t.Errorf("ContentBlobs = %+v, want [%+v %+v]", got, first, second)
	}
}

func TestContentBlobsIsEmptyWithoutDataBlobs(t *testing.T) {
	for _, sd := range []*StreamDescriptor{
		{},
		{Blobs: []*BlobInfo{}},
		{Blobs: []*BlobInfo{{BlobHash: "terminator", Length: 0}}},
		{Blobs: []*BlobInfo{{BlobHash: "", Length: 100}}},
	} {
		if got := sd.ContentBlobs(); len(got) != 0 {
			t.Errorf("ContentBlobs = %+v, want empty", got)
		}
		if got := sd.TotalSize(); got != 0 {
			t.Errorf("TotalSize = %d, want 0", got)
		}
	}
}

func TestTotalSizeSumsContentBlobsOnly(t *testing.T) {
	sd := &StreamDescriptor{Blobs: []*BlobInfo{
		{BlobHash: "a", Length: 10},
		{BlobHash: "b", Length: 32},
		{BlobHash: "", Length: 1000},  // no hash: not a content blob
		{BlobHash: "bad", Length: -5}, // negative length is not a content blob
		{Length: 0},                   // terminator
	}}
	if got := sd.TotalSize(); got != 42 {
		t.Errorf("TotalSize = %d, want 42", got)
	}
}

func TestDecryptBlobRoundTrip(t *testing.T) {
	keyHex := hex.EncodeToString(descriptorTestKey)
	ivHex := hex.EncodeToString(descriptorTestIV)
	for _, tc := range []struct {
		name      string
		plaintext []byte
	}{
		{"empty", []byte{}},
		{"short", []byte("hello")},
		{"exact block", []byte("0123456789abcdef")},
		{"multiple blocks", []byte("a longer value that spans several AES blocks")},
		{"binary with zero bytes", []byte{0x00, 0xff, 0x00, 0x01, 0x02, 0x00, 0x80}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encrypted := encryptTestBlob(t, tc.plaintext, descriptorTestKey, descriptorTestIV)
			got, err := DecryptBlob(encrypted, keyHex, ivHex)
			if err != nil {
				t.Fatalf("DecryptBlob: %v", err)
			}
			if !bytes.Equal(got, tc.plaintext) {
				t.Errorf("DecryptBlob = %x, want %x", got, tc.plaintext)
			}
		})
	}
}

func TestDecryptBlobRejectsBadInput(t *testing.T) {
	keyHex := hex.EncodeToString(descriptorTestKey)
	ivHex := hex.EncodeToString(descriptorTestIV)
	validEncrypted := encryptTestBlob(t, []byte("data"), descriptorTestKey, descriptorTestIV)

	for _, tc := range []struct {
		name      string
		encrypted []byte
		keyHex    string
		ivHex     string
		wantError string
	}{
		{"invalid key hex", validEncrypted, "not-hex", ivHex, "key"},
		{"odd key hex", validEncrypted, "abc", ivHex, "key"},
		{"short key", validEncrypted, strings.Repeat("00", 15), ivHex, "16"},
		{"long key", validEncrypted, strings.Repeat("00", 17), ivHex, "16"},
		{"AES-256 key", validEncrypted, strings.Repeat("00", 32), ivHex, "16"},
		{"invalid iv hex", validEncrypted, keyHex, "not-hex", "iv"},
		{"odd iv hex", validEncrypted, keyHex, "abc", "iv"},
		{"short iv", validEncrypted, keyHex, strings.Repeat("00", 15), "16"},
		{"long iv", validEncrypted, keyHex, strings.Repeat("00", 17), "16"},
		{"empty encrypted data", []byte{}, keyHex, ivHex, "aligned"},
		{"one byte encrypted data", []byte{1}, keyHex, ivHex, "aligned"},
		{"short encrypted data", bytes.Repeat([]byte{1}, 15), keyHex, ivHex, "aligned"},
		{"unaligned encrypted data", bytes.Repeat([]byte{1}, 17), keyHex, ivHex, "aligned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := DecryptBlob(tc.encrypted, tc.keyHex, tc.ivHex); err == nil {
				t.Errorf("DecryptBlob = %x, want an error", got)
			} else if !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("error = %q, want it to mention %q", err, tc.wantError)
			}
		})
	}
}

func TestDecryptBlobRejectsInconsistentPadding(t *testing.T) {
	keyHex := hex.EncodeToString(descriptorTestKey)
	ivHex := hex.EncodeToString(descriptorTestIV)
	for _, tc := range []struct {
		name   string
		blocks []byte
	}{
		{"zero padding", bytes.Repeat([]byte{0}, aes.BlockSize)},
		{"padding too large", append(bytes.Repeat([]byte{0}, aes.BlockSize-1), aes.BlockSize+1)},
		{"consistent byte but wrong count", append(bytes.Repeat([]byte{0}, aes.BlockSize-1), 3)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encrypted := encryptTestBlocks(t, tc.blocks, descriptorTestKey, descriptorTestIV)
			if got, err := DecryptBlob(encrypted, keyHex, ivHex); err == nil {
				t.Errorf("DecryptBlob = %x, want an error", got)
			} else if !strings.Contains(err.Error(), "padding") {
				t.Errorf("error = %q, want it to mention padding", err)
			}
		})
	}
}

func TestPKCS7Unpad(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		want []byte
	}{
		{"full padding block", bytes.Repeat([]byte{16}, 16), []byte{}},
		{"one byte padding", append([]byte("0123456789abcde"), 1), []byte("0123456789abcde")},
		{"five bytes padding", append([]byte("abc"), bytes.Repeat([]byte{5}, 5)...), []byte("abc")},
		{"data ending in a valid pad byte", append([]byte("a"), bytes.Repeat([]byte{4}, 4)...), []byte("a")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pkcs7Unpad(tc.data)
			if err != nil {
				t.Fatalf("pkcs7Unpad: %v", err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Errorf("pkcs7Unpad = %q, want %q", got, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"empty", []byte{}},
		{"zero padding length", []byte{1, 2, 3, 0}},
		{"padding longer than block", []byte{1, 2, 3, 17}},
		{"padding longer than data", []byte{5}},
		{"inconsistent padding", []byte{1, 2, 3, 4, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := pkcs7Unpad(tc.data); err == nil {
				t.Errorf("pkcs7Unpad = %v, want an error", got)
			}
		})
	}
}
