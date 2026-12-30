package wallet

import (
	"encoding/hex"
	"strings"
	"testing"
)

// From lbry-sdk tests/unit/wallet/test_account.py.
const (
	sdkSeed    = "carbon smart garage balance margin twelve chest sword toast envelope bottom stomach absent"
	sdkPrivate = "xprv9s21ZrQH143K42ovpZygnjfHdAqSd9jo7zceDfPRogM7bkkoNVv7DRNLEoB8HoirMgH969NrgL8jNzLEegqFzPRWM37GXd4uE8uuRkx4LAe"
	sdkPublic  = "xpub661MyMwAqRbcGWtPvbWh9sc2BCfw2cTeVDYF23o3N1t6UZ5wv3EMmDgp66FxHuDtWdft3B5eL5xQtyzAtkdmhhC95gjRjLzSTdkho95asu9"
)

func TestRootKeyOfSeedIsTheKeyLbrySdkMakes(t *testing.T) {
	for _, phrase := range []string{sdkSeed, "  CARBON smart\tgarage balance margin twelve chest sword toast envelope bottom stomach\n absent "} {
		root, err := RootKeyOfSeed(phrase)
		if err != nil {
			t.Fatal(err)
		}
		if root.String() != sdkPrivate {
			t.Errorf("private key of %q: %s", phrase, root.String())
		}
		if root.Public().String() != sdkPublic {
			t.Errorf("public key of %q: %s", phrase, root.Public().String())
		}
	}
	if _, err := RootKeyOfSeed(" \n"); err == nil {
		t.Error("an empty phrase made a key")
	}
}

// The reference vectors of BIP39.
func TestPhraseOfMatchesBIP39(t *testing.T) {
	for entropy, want := range map[string]string{
		"00000000000000000000000000000000":                                 "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about",
		"7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f":                                 "legal winner thank year wave sausage worth useful legal winner thank yellow",
		"ffffffffffffffffffffffffffffffff":                                 "zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo wrong",
		"8080808080808080808080808080808080808080808080808080808080808080": "letter advice cage absurd amount doctor acoustic avoid letter advice cage absurd amount doctor acoustic avoid letter advice cage absurd amount doctor acoustic bless",
	} {
		raw, _ := hex.DecodeString(entropy)
		got, err := phraseOf(raw)
		if err != nil || got != want {
			t.Errorf("%s: %q, %v", entropy, got, err)
		}
	}
	if _, err := phraseOf(make([]byte, 15)); err == nil {
		t.Error("15 bytes of entropy made a phrase")
	}
}

func TestNewSeedPhraseIsTwelveWordsAndNew(t *testing.T) {
	first, err := NewSeedPhrase()
	if err != nil {
		t.Fatal(err)
	}
	second, _ := NewSeedPhrase()
	if len(strings.Fields(first)) != 12 || first == second {
		t.Errorf("phrases: %q, %q", first, second)
	}
}

func TestNewAccount(t *testing.T) {
	account, err := NewAccount(false)
	if err != nil {
		t.Fatal(err)
	}
	root, err := RootKeyOfSeed(account.Seed)
	if err != nil {
		t.Fatal(err)
	}
	if account.PrivateKey != root.String() || account.PublicKey != root.Public().String() {
		t.Error("the keys are not those of the account's phrase")
	}
	if _, err := ParseExtendedPrivateKey(account.PrivateKey); err != nil {
		t.Error(err)
	}
	if account.ID == "" || account.Name != "Account #"+account.ID || account.Ledger != "lbc_mainnet" || account.Locked {
		t.Errorf("account: %+v", account)
	}
	if account.UsesSingleAddress() || account.Gap(ReceivingChain) != 20 || account.Gap(ChangeChain) != 6 {
		t.Errorf("address generator: %+v", account.AddressGenerator)
	}
	// The addresses come from the public key, and the private key signs for them.
	addresses, err := account.Addresses(ReceivingChain, 1)
	if err != nil || len(addresses) != 1 {
		t.Fatal(err)
	}
	key, err := root.Derive(ReceivingChain, 0)
	if err != nil || AddressFromPublicKey(key.PublicKey()) != addresses[0] {
		t.Errorf("first address %s is not the private key's", addresses[0])
	}

	single, err := NewAccount(true)
	if err != nil || !single.UsesSingleAddress() {
		t.Errorf("single key account: %+v, %v", single, err)
	}
}
