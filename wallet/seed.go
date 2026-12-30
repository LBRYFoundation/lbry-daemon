package wallet

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"golang.org/x/crypto/pbkdf2"
)

// The BIP39 English word list, which lbry-sdk also takes its seed words from.
//
//go:embed english.txt
var englishWords string

var seedWords = strings.Fields(englishWords)

const LEDGER_MAINNET = "lbc_mainnet"

// NewSeedPhrase makes a new recovery phrase: twelve words from 128 random bits and their checksum, as BIP39
// writes them. lbry-sdk reads any phrase as a seed, so it restores from these too.
func NewSeedPhrase() (string, error) {
	entropy := make([]byte, 16)
	if _, err := rand.Read(entropy); err != nil {
		return "", err
	}
	return phraseOf(entropy)
}

// phraseOf writes entropy as words: the entropy, then the first bits of its SHA-256 (one for every 32 bits of
// entropy), eleven bits a word.
func phraseOf(entropy []byte) (string, error) {
	if len(seedWords) != 2048 {
		return "", errors.New("the word list is not complete")
	}
	if len(entropy) < 16 || len(entropy) > 32 || len(entropy)%4 != 0 {
		return "", errors.New("the entropy must be 16 to 32 bytes, a multiple of 4")
	}
	checksum := sha256.Sum256(entropy)
	bits := append(append([]byte{}, entropy...), checksum[0])
	count := (len(entropy)*8 + len(entropy)/4) / 11
	words := make([]string, 0, count)
	for i := 0; i < count; i++ {
		index := 0
		for bit := i * 11; bit < (i+1)*11; bit++ {
			index = index<<1 | int(bits[bit/8]>>(7-bit%8)&1)
		}
		words = append(words, seedWords[index])
	}
	return strings.Join(words, " "), nil
}

// RootKeyOfSeed is the account's private key for a recovery phrase, like lbry-sdk's
// Account.get_private_key_from_seed: the phrase is stretched with PBKDF2 (HMAC-SHA512, salt "lbryum", 2048
// rounds) and the result is the seed of a BIP32 master key.
//
// The phrase is lower-cased and its whitespace collapsed. lbry-sdk also strips accents and the spaces between
// CJK characters, which the English words never have.
func RootKeyOfSeed(phrase string) (*ExtendedPrivateKey, error) {
	normalized := strings.Join(strings.Fields(strings.ToLower(phrase)), " ")
	if normalized == "" {
		return nil, errors.New("the recovery phrase is empty")
	}
	seed := pbkdf2.Key([]byte(normalized), []byte("lbryum"), 2048, 64, sha512.New)

	mac := hmac.New(sha512.New, []byte("Bitcoin seed"))
	mac.Write(seed)
	sum := mac.Sum(nil)

	var scalar secp256k1.ModNScalar
	if overflow := scalar.SetByteSlice(sum[:32]); overflow || scalar.IsZero() {
		return nil, errors.New("the recovery phrase does not make a valid key")
	}
	key := &ExtendedPrivateKey{key: *secp256k1.NewPrivateKey(&scalar)}
	copy(key.chainCode[:], sum[32:])
	return key, nil
}

// Public is the extended public key of a master key (depth 0), the `public_key` field of a wallet account.
func (key *ExtendedPrivateKey) Public() *ExtendedPublicKey {
	public := &ExtendedPublicKey{chainCode: key.chainCode}
	copy(public.key[:], key.PublicKey())
	return public
}

// NewAccount makes an account with a new recovery phrase, like lbry-sdk's Account.generate. With singleKey
// the account has one address for everything; otherwise it has the usual chains of addresses.
func NewAccount(singleKey bool) (*Account, error) {
	phrase, err := NewSeedPhrase()
	if err != nil {
		return nil, err
	}
	return AccountOfSeed(phrase, singleKey)
}

// AccountOfSeed makes the account of a recovery phrase.
func AccountOfSeed(phrase string, singleKey bool) (*Account, error) {
	root, err := RootKeyOfSeed(phrase)
	if err != nil {
		return nil, err
	}
	account := &Account{
		Seed:         phrase,
		PrivateKey:   root.String(),
		PublicKey:    root.Public().String(),
		Ledger:       LEDGER_MAINNET,
		ModifiedOn:   time.Now().Unix(),
		Certificates: map[string]json.RawMessage{},
	}
	if singleKey {
		account.AddressGenerator = AddressGenerator{Name: ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS}
	} else {
		// lbry-sdk's defaults for a new account.
		account.AddressGenerator = AddressGenerator{
			Name:      ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN,
			Receiving: AddressGeneratorChain{Gap: 20, MaximumUsesPerAddress: 1},
			Change:    AddressGeneratorChain{Gap: 6, MaximumUsesPerAddress: 1},
		}
	}
	if err := account.CalculateID(); err != nil {
		return nil, err
	}
	// Like lbry-sdk, which names an account after its address when it is given no name.
	account.Name = fmt.Sprintf("Account #%s", account.ID)
	return account, nil
}
