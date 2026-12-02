package wallet

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
)

var extendedPrivateKeyPrefix = []byte{0x04, 0x88, 0xad, 0xe4}

// ExtendedPrivateKey is a BIP32 extended private key, which signs what the wallet spends. It only derives
// non-hardened children, like ExtendedPublicKey: an account's addresses are those.
type ExtendedPrivateKey struct {
	chainCode [32]byte
	key       secp256k1.PrivateKey
}

// ParseExtendedPrivateKey reads an `xprv...` string with the LBRY version bytes, the `private_key` field of a
// wallet account.
func ParseExtendedPrivateKey(extended string) (*ExtendedPrivateKey, error) {
	payload, err := base58CheckDecode(extended)
	if err != nil {
		return nil, err
	}
	if len(payload) != 78 || string(payload[:4]) != string(extendedPrivateKeyPrefix) || payload[45] != 0 {
		return nil, errors.New("not a LBRY extended private key")
	}
	var scalar secp256k1.ModNScalar
	if overflow := scalar.SetByteSlice(payload[46:78]); overflow || scalar.IsZero() {
		return nil, errors.New("invalid private key")
	}
	key := &ExtendedPrivateKey{key: *secp256k1.NewPrivateKey(&scalar)}
	copy(key.chainCode[:], payload[13:45])
	return key, nil
}

// PublicKey is the compressed public key of the private key.
func (key *ExtendedPrivateKey) PublicKey() []byte {
	return key.key.PubKey().SerializeCompressed()
}

// Child derives the non-hardened child n (BIP32 CKDpriv).
func (key *ExtendedPrivateKey) Child(n uint32) (*ExtendedPrivateKey, error) {
	if n >= hardenedKeyStart {
		return nil, errors.New("invalid BIP32 private key child number")
	}
	mac := hmac.New(sha512.New, key.chainCode[:])
	mac.Write(key.PublicKey())
	mac.Write(binary.BigEndian.AppendUint32(nil, n))
	sum := mac.Sum(nil)

	var tweak secp256k1.ModNScalar
	if overflow := tweak.SetByteSlice(sum[:32]); overflow || tweak.IsZero() {
		return nil, errors.New("invalid child key, try the next index")
	}
	var parent secp256k1.ModNScalar
	parent.Set(&key.key.Key)
	tweak.Add(&parent)
	if tweak.IsZero() {
		return nil, errors.New("invalid child key, try the next index")
	}
	child := &ExtendedPrivateKey{key: *secp256k1.NewPrivateKey(&tweak)}
	copy(child.chainCode[:], sum[32:])
	return child, nil
}

// Derive is the key of an address of the account: chain, then index.
func (key *ExtendedPrivateKey) Derive(chain uint32, index uint32) (*ExtendedPrivateKey, error) {
	chainKey, err := key.Child(chain)
	if err != nil {
		return nil, err
	}
	return chainKey.Child(index)
}

// Sign signs a 32-byte hash and returns the DER signature (low S, deterministic).
func (key *ExtendedPrivateKey) Sign(hash []byte) []byte {
	return ecdsa.Sign(&key.key, hash).Serialize()
}

// VerifySignature checks a DER signature of a hash against a compressed public key.
func VerifySignature(publicKey []byte, hash []byte, der []byte) error {
	parsed, err := secp256k1.ParsePubKey(publicKey)
	if err != nil {
		return err
	}
	signature, err := ecdsa.ParseDERSignature(der)
	if err != nil {
		return err
	}
	if !signature.Verify(hash, parsed) {
		return fmt.Errorf("the signature does not match")
	}
	return nil
}

// String writes the key as an `xprv...` string, like the `private_key` field of a wallet account. The depth, parent
// and child number are not kept, so they are written as zero: nothing here reads them.
func (key *ExtendedPrivateKey) String() string {
	payload := append([]byte{}, extendedPrivateKeyPrefix...)
	payload = append(payload, make([]byte, 9)...)
	payload = append(payload, key.chainCode[:]...)
	payload = append(payload, 0)
	scalar := key.key.Key.Bytes()
	payload = append(payload, scalar[:]...)
	return base58CheckEncode(payload)
}
