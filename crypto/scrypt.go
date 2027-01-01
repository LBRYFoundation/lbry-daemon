package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"strconv"

	"golang.org/x/crypto/scrypt"
)

// The scrypt parameters lbry-sdk writes (lbry.crypto.crypt.scrypt's defaults).
const (
	scryptN = 1 << 13
	scryptR = 16
	scryptP = 1
)

// maxScryptMemory bounds what the parameters in a value to decrypt may ask for (scrypt takes 128*N*r bytes):
// they come with the value, and lbry-sdk's own take 16 MiB.
const maxScryptMemory = 256 << 20

// EncryptScrypt mirrors lbry-sdk's lbry.crypto.crypt.better_aes_encrypt, which protects wallet sync data: the
// key is scrypt of the password with the IV as its salt, and the result is
// base64("s:8192:16:1:" || iv || AES-256-CBC(PKCS7(value))). iv must be 16 bytes.
func EncryptScrypt(password string, value []byte, iv []byte) (string, error) {
	if len(iv) != aes.BlockSize {
		return "", errors.New("the IV must be 16 bytes")
	}
	key, err := scrypt.Key([]byte(password), iv, scryptN, scryptR, scryptP, 32)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	pad := aes.BlockSize - len(value)%aes.BlockSize
	padded := append(append([]byte{}, value...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)

	header := "s:" + strconv.Itoa(scryptN) + ":" + strconv.Itoa(scryptR) + ":" + strconv.Itoa(scryptP) + ":"
	return base64.StdEncoding.EncodeToString(append(append([]byte(header), iv...), out...)), nil
}

// DecryptScrypt is the inverse of EncryptScrypt (lbry-sdk better_aes_decrypt). The scrypt parameters are read
// from the value. A wrong password, like a value that is not of this form, gives ErrInvalidPassword.
func DecryptScrypt(password string, value string) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, ErrInvalidPassword
	}
	parts := bytes.SplitN(data, []byte(":"), 5)
	if len(parts) != 5 {
		return nil, ErrInvalidPassword
	}
	n, errN := strconv.Atoi(string(parts[1]))
	r, errR := strconv.Atoi(string(parts[2]))
	p, errP := strconv.Atoi(string(parts[3]))
	if errN != nil || errR != nil || errP != nil || n < 2 || r < 1 || p < 1 || p > 16 ||
		n > maxScryptMemory/128 || r > maxScryptMemory/128/n {
		return nil, ErrInvalidPassword
	}
	rest := parts[4]
	if len(rest) < 2*aes.BlockSize || len(rest)%aes.BlockSize != 0 {
		return nil, ErrInvalidPassword
	}
	iv, ciphertext := rest[:aes.BlockSize], rest[aes.BlockSize:]
	key, err := scrypt.Key([]byte(password), iv, n, r, p, 32)
	if err != nil {
		return nil, ErrInvalidPassword
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)

	pad := int(plain[len(plain)-1])
	if pad == 0 || pad > aes.BlockSize {
		return nil, ErrInvalidPassword
	}
	for _, b := range plain[len(plain)-pad:] {
		if int(b) != pad {
			return nil, ErrInvalidPassword
		}
	}
	return plain[:len(plain)-pad], nil
}
