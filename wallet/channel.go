package wallet

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"google.golang.org/protobuf/encoding/protowire"
)

// A channel signs its claims with its own key, a secp256k1 key that is not derived from the account's seed. The
// wallet file keeps it in the account's certificates as lbry-sdk does: a PKCS#8 PEM, under the address of its
// public key.

// The DER that goes before the 65 bytes of an uncompressed public key (SubjectPublicKeyInfo of secp256k1), and
// before and after the 32 bytes of a private key (PKCS#8 holding an ECPrivateKey with the public key in it).
var (
	publicKeyPrefix  = mustHex("3056301006072a8648ce3d020106052b8104000a034200")
	privateKeyPrefix = mustHex("308184020100301006072a8648ce3d020106052b8104000a046d306b0201010420")
	privateKeyMiddle = mustHex("a144034200")
)

// ChannelKey is the signing key of a channel.
type ChannelKey struct {
	key *secp256k1.PrivateKey
}

// NewChannelKey makes a key that nobody has.
func NewChannelKey() (*ChannelKey, error) {
	key, err := secp256k1.GeneratePrivateKey()
	if err != nil {
		return nil, err
	}
	return &ChannelKey{key}, nil
}

// ParseChannelKey reads a key from the PEM the wallet file keeps it in.
func ParseChannelKey(encoded string) (*ChannelKey, error) {
	block, _ := pem.Decode([]byte(encoded))
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("the channel key is not a PEM private key")
	}
	der := block.Bytes
	if len(der) != len(privateKeyPrefix)+32+len(privateKeyMiddle)+65 || !bytes.HasPrefix(der, privateKeyPrefix) {
		return nil, errors.New("the channel key is not a secp256k1 key")
	}
	key := secp256k1.PrivKeyFromBytes(der[len(privateKeyPrefix) : len(privateKeyPrefix)+32])
	return &ChannelKey{key}, nil
}

// PEM is the key as the wallet file keeps it.
func (key *ChannelKey) PEM() string {
	public := key.key.PubKey().SerializeUncompressed()
	der := append([]byte{}, privateKeyPrefix...)
	der = append(der, key.key.Serialize()...)
	der = append(der, privateKeyMiddle...)
	der = append(der, public...)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// PublicKey is the public key as a channel claim holds it: the DER of a SubjectPublicKeyInfo.
func (key *ChannelKey) PublicKey() []byte {
	return append(append([]byte{}, publicKeyPrefix...), key.key.PubKey().SerializeUncompressed()...)
}

// Address is the address of the public key, which names the key in the wallet's certificates.
func (key *ChannelKey) Address() string {
	return base58CheckEncode(append([]byte{pubkeyAddressPrefix}, hash160(key.key.PubKey().SerializeCompressed())...))
}

// PublicKeyAddress is the address a channel's public key (as a channel claim holds it) is kept under.
func PublicKeyAddress(public []byte) (string, error) {
	if len(public) != len(publicKeyPrefix)+65 || !bytes.HasPrefix(public, publicKeyPrefix) {
		return "", errors.New("the public key is not a secp256k1 key")
	}
	point, err := secp256k1.ParsePubKey(public[len(publicKeyPrefix):])
	if err != nil {
		return "", err
	}
	return base58CheckEncode(append([]byte{pubkeyAddressPrefix}, hash160(point.SerializeCompressed())...)), nil
}

// AddChannelKey keeps the key in the account's certificates. It does not write the wallet file.
func (account *Account) AddChannelKey(key *ChannelKey) error {
	encoded, err := json.Marshal(key.PEM())
	if err != nil {
		return err
	}
	if account.Certificates == nil {
		account.Certificates = map[string]json.RawMessage{}
	}
	account.Certificates[key.Address()] = encoded
	return nil
}

// RemoveChannelKey forgets the key, for when what it was made for did not happen.
func (account *Account) RemoveChannelKey(key *ChannelKey) {
	delete(account.Certificates, key.Address())
}

// ChannelDetails is what a channel claim says about the channel besides its key.
type ChannelDetails struct {
	Title        string
	Description  string
	Tags         []string
	Email        string
	WebsiteURL   string
	ThumbnailURL string
	CoverURL     string
}

// sourceURL is lbry-sdk's Source message holding only a url.
func sourceURL(url string) []byte {
	return protowire.AppendString(protowire.AppendTag(nil, 5, protowire.BytesType), url)
}

// ChannelClaimValue is the value of a channel claim, as it goes in the script: a zero byte (not signed) and the
// protobuf of lbry-sdk's claim.proto, whose fields are numbered 1 stream, 2 channel, 3 collection, 4 repost, then
// 8 title, 9 description, 10 thumbnail and 11 tags; and, in a channel, 1 public_key, 2 email, 3 website_url, 4 cover.
func ChannelClaimValue(public []byte, details ChannelDetails) ([]byte, error) {
	if _, err := PublicKeyAddress(public); err != nil {
		return nil, err
	}
	var channel []byte
	channel = protowire.AppendTag(channel, 1, protowire.BytesType)
	channel = protowire.AppendBytes(channel, public)
	if details.Email != "" {
		channel = protowire.AppendTag(channel, 2, protowire.BytesType)
		channel = protowire.AppendString(channel, details.Email)
	}
	if details.WebsiteURL != "" {
		channel = protowire.AppendTag(channel, 3, protowire.BytesType)
		channel = protowire.AppendString(channel, details.WebsiteURL)
	}
	if details.CoverURL != "" {
		channel = protowire.AppendTag(channel, 4, protowire.BytesType)
		channel = protowire.AppendBytes(channel, sourceURL(details.CoverURL))
	}
	value := protowire.AppendTag(nil, 2, protowire.BytesType)
	value = protowire.AppendBytes(value, channel)
	if details.Title != "" {
		value = protowire.AppendTag(value, 8, protowire.BytesType)
		value = protowire.AppendString(value, details.Title)
	}
	if details.Description != "" {
		value = protowire.AppendTag(value, 9, protowire.BytesType)
		value = protowire.AppendString(value, details.Description)
	}
	if details.ThumbnailURL != "" {
		value = protowire.AppendTag(value, 10, protowire.BytesType)
		value = protowire.AppendBytes(value, sourceURL(details.ThumbnailURL))
	}
	for _, tag := range details.Tags {
		value = protowire.AppendTag(value, 11, protowire.BytesType)
		value = protowire.AppendString(value, tag)
	}
	return append([]byte{0}, value...), nil
}

// ValidChannelName tells whether the name can be a channel's: an @ and a name without the characters that have a
// meaning in a URL.
func ValidChannelName(name string) error {
	if !strings.HasPrefix(name, "@") || len(name) < 2 {
		return errors.New("a channel name starts with @ and has a name after it")
	}
	if len(name) > 255 {
		return errors.New("the name is too long")
	}
	if strings.ContainsAny(name[1:], "=&#:$@%?;/\\\"<>{}|^~[]` \t\r\n") {
		return fmt.Errorf("%q has characters a name cannot have", name)
	}
	return nil
}

// ClaimNameOutput is a new claim: the amount held under the name, with the value, paid to the address:
// OP_CLAIM_NAME <name> <value> OP_2DROP OP_DROP followed by the payment script.
func ClaimNameOutput(amount int64, name string, value []byte, address string) (TxOutput, error) {
	if amount <= 0 {
		return TxOutput{}, errors.New("the amount must be more than zero")
	}
	if name == "" || len(name) > 255 {
		return TxOutput{}, errors.New("the claim name is not valid")
	}
	pay, err := ScriptForAddress(address)
	if err != nil {
		return TxOutput{}, err
	}
	script := append([]byte{opClaimName}, pushBytes([]byte(name))...)
	script = append(script, pushBytes(value)...)
	script = append(script, 0x6d, 0x75) // OP_2DROP OP_DROP
	return TxOutput{amount: amount, script: append(script, pay...)}, nil
}

func mustHex(encoded string) []byte {
	decoded, err := hex.DecodeString(encoded)
	if err != nil {
		panic(err)
	}
	return decoded
}

// ChannelKeyOf is the key of the channel with the public key (as its claim holds it), if the account has it.
func (account *Account) ChannelKeyOf(public []byte) (*ChannelKey, error) {
	address, err := PublicKeyAddress(public)
	if err != nil {
		return nil, err
	}
	raw, has := account.Certificates[address]
	if !has {
		return nil, errors.New("this wallet does not have the key of the channel")
	}
	var encoded string
	if err := json.Unmarshal(raw, &encoded); err != nil {
		return nil, errors.New("the channel's key is not kept as lbry-sdk keeps it")
	}
	key, err := ParseChannelKey(encoded)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(key.PublicKey(), public) {
		return nil, errors.New("the key kept for the channel is not the channel's")
	}
	return key, nil
}

// RepostClaimValue is the value of a claim that reposts the claim with the id (as it is shown): a ClaimReference,
// field 4 of claim.proto, holding the id as a script writes it, and the title, description, thumbnail and tags.
func RepostClaimValue(claimID string, details ChannelDetails) ([]byte, error) {
	id, err := hex.DecodeString(claimID)
	if err != nil || len(id) != 20 {
		return nil, fmt.Errorf("%q is not a claim id", claimID)
	}
	slices.Reverse(id)
	reference := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), id)
	value := protowire.AppendBytes(protowire.AppendTag(nil, 4, protowire.BytesType), reference)
	if details.Title != "" {
		value = protowire.AppendString(protowire.AppendTag(value, 8, protowire.BytesType), details.Title)
	}
	if details.Description != "" {
		value = protowire.AppendString(protowire.AppendTag(value, 9, protowire.BytesType), details.Description)
	}
	if details.ThumbnailURL != "" {
		value = protowire.AppendBytes(protowire.AppendTag(value, 10, protowire.BytesType), sourceURL(details.ThumbnailURL))
	}
	for _, tag := range details.Tags {
		value = protowire.AppendString(protowire.AppendTag(value, 11, protowire.BytesType), tag)
	}
	return append([]byte{0}, value...), nil
}
