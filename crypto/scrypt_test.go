package crypto

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

// Made with lbry-sdk's better_aes_encrypt("hunter2", b"wallet sync test vector").
const scryptVector = "czo4MTkyOjE2OjE6/6BW7sjooFylBc8AedOVBwVzg+7QocyUMfEtKMKUq+jgUYBVLfXf/KVr9pNvm+R5"

func TestDecryptScryptReadsLbrySdk(t *testing.T) {
	plain, err := DecryptScrypt("hunter2", scryptVector)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != "wallet sync test vector" {
		t.Errorf("decrypted %q", plain)
	}
	if _, err := DecryptScrypt("hunter3", scryptVector); !errors.Is(err, ErrInvalidPassword) {
		t.Errorf("a wrong password: %v", err)
	}
}

func TestEncryptScryptIsLbrySdks(t *testing.T) {
	// With the IV of the vector, the same text comes out.
	raw, _ := base64.StdEncoding.DecodeString(scryptVector)
	iv := raw[len("s:8192:16:1:") : len("s:8192:16:1:")+16]
	got, err := EncryptScrypt("hunter2", []byte("wallet sync test vector"), iv)
	if err != nil {
		t.Fatal(err)
	}
	if got != scryptVector {
		t.Errorf("encrypted %s, lbry-sdk gives %s", got, scryptVector)
	}
}

func TestScryptRoundTrip(t *testing.T) {
	iv := bytes.Repeat([]byte{7}, 16)
	for _, size := range []int{0, 1, 15, 16, 17, 1000} {
		value := bytes.Repeat([]byte{0xab}, size)
		for _, password := range []string{"", "pw", "pässwörd 🔑"} {
			encrypted, err := EncryptScrypt(password, value, iv)
			if err != nil {
				t.Fatal(err)
			}
			decrypted, err := DecryptScrypt(password, encrypted)
			if err != nil || !bytes.Equal(decrypted, value) {
				t.Errorf("%d bytes with the password %q: %v", size, password, err)
			}
		}
	}
	if _, err := EncryptScrypt("pw", []byte("x"), []byte("short")); err == nil {
		t.Error("an IV that is not 16 bytes was taken")
	}
}

func TestDecryptScryptRefuses(t *testing.T) {
	encode := func(raw string) string { return base64.StdEncoding.EncodeToString([]byte(raw)) }
	body := strings.Repeat("x", 32)
	cases := map[string]string{
		"not base64":                   "***",
		"empty":                        "",
		"no header":                    encode(body),
		"too few fields":               encode("s:8192:16:" + body),
		"N that is not a number":       encode("s:abc:16:1:" + body),
		"N of zero":                    encode("s:0:16:1:" + body),
		"N that is not a power of two": encode("s:1000:16:1:" + body),
		"a huge N":                     encode("s:1073741824:16:1:" + body),
		"a huge r":                     encode("s:8192:100000:1:" + body),
		"a huge p":                     encode("s:8192:16:1000:" + body),
		"r of zero":                    encode("s:8192:0:1:" + body),
		"nothing after the IV":         encode("s:8192:16:1:" + body[:16]),
		"a length off the block":       encode("s:8192:16:1:" + body + "x"),
	}
	for name, value := range cases {
		if _, err := DecryptScrypt("pw", value); !errors.Is(err, ErrInvalidPassword) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
