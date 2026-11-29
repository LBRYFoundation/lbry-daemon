package wallet

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func base58Encode(data []byte) string {
	number := new(big.Int).SetBytes(data)
	base := big.NewInt(58)
	var out []byte
	for number.Sign() > 0 {
		mod := new(big.Int)
		number.DivMod(number, base, mod)
		out = append(out, base58Alphabet[mod.Int64()])
	}
	for _, b := range data {
		if b != 0 {
			break
		}
		out = append(out, base58Alphabet[0])
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

// exportOf is what channel_export gives for a channel held at the receiving address n of the account.
func exportOf(t *testing.T, account *Account, n uint32) (*ChannelExport, string) {
	t.Helper()
	keys, err := DeriveKeys(account.PublicKey, ReceivingChain, n, 1)
	if err != nil {
		t.Fatal(err)
	}
	export := &ChannelExport{
		Name:              "@creator",
		ChannelID:         strings.Repeat("ab", 20),
		HoldingAddress:    keys[0].Address(),
		HoldingPublicKey:  keys[0].String(),
		SigningPrivateKey: sec1PEM(t, throwawayKey(t)),
	}
	encoded, _ := json.Marshal(export)
	return export, base58Encode(encoded)
}

func holder(t *testing.T) *Account {
	t.Helper()
	account := &Account{Name: "holder", PublicKey: publicKeyG, Ledger: "lbc_mainnet"}
	if err := account.CalculateID(); err != nil {
		t.Fatal(err)
	}
	return account
}

func throwawayAddress(t *testing.T) string {
	t.Helper()
	publicKey, _ := hex.DecodeString(throwawayPublicKey)
	return AddressFromPublicKey(publicKey)
}

func TestDecodeChannelExport(t *testing.T) {
	want, encoded := exportOf(t, holder(t), 3)
	got, err := DecodeChannelExport(encoded)
	if err != nil || *got != *want {
		t.Fatalf("export = %+v, err = %v", got, err)
	}
	for _, bad := range []string{"", "0OIl", base58Encode([]byte("not json")), base58Encode([]byte(`{"name":"x"}`))} {
		if _, err := DecodeChannelExport(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestImportChannelIntoTheAccountThatHoldsIt(t *testing.T) {
	account := holder(t)
	wallet := &Wallet{Accounts: []*Account{account}}
	export, _ := exportOf(t, account, 3)

	if _, err := wallet.ImportChannel(export, ""); err != nil {
		t.Fatal(err)
	}
	if len(wallet.Accounts) != 1 {
		t.Fatalf("an account was added: %d", len(wallet.Accounts))
	}
	publicKey, _ := hex.DecodeString(throwawayPublicKey)
	if key, err := account.ChannelPrivateKey(publicKey); err != nil || key == nil {
		t.Fatalf("the key was not added: %v, %v", key, err)
	}
}

func TestImportChannelMakesAHoldingAccount(t *testing.T) {
	wallet := &Wallet{Accounts: []*Account{holder(t)}}
	// A channel held by an address of an account this wallet does not have: the export brings the public key.
	other := &Account{PublicKey: ExtendedKeyForTest(t, 9)}
	export, _ := exportOf(t, other, 0)

	undo, err := wallet.ImportChannel(export, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(wallet.Accounts) != 2 {
		t.Fatalf("accounts: %d", len(wallet.Accounts))
	}
	added := wallet.Accounts[1]
	if added.Name != "Holding Account For Channel @creator" || !added.UsesSingleAddress() || added.PublicKey != export.HoldingPublicKey || added.ID != export.HoldingAddress {
		t.Errorf("holding account: %+v", added)
	}
	if wallet.AccountForAddress(export.HoldingAddress) != added {
		t.Error("the holding account does not have its address")
	}
	if _, has := added.Certificates[throwawayAddress(t)]; !has {
		t.Error("no certificate")
	}
	undo()
	if len(wallet.Accounts) != 1 {
		t.Error("undo left the account")
	}
}

func TestImportChannelThatMoved(t *testing.T) {
	account := holder(t)
	wallet := &Wallet{Accounts: []*Account{account}}
	other := &Account{PublicKey: ExtendedKeyForTest(t, 9)}
	export, _ := exportOf(t, other, 0)

	// Now at an address of this wallet: the key goes to that account.
	keys, _ := DeriveKeys(account.PublicKey, ReceivingChain, 5, 1)
	if _, err := wallet.ImportChannel(export, keys[0].Address()); err != nil || len(wallet.Accounts) != 1 {
		t.Fatalf("moved into the wallet: %v, %d accounts", err, len(wallet.Accounts))
	}
	// Now at an address nobody here has: it cannot be managed.
	stranger, _ := DeriveKeys(ExtendedKeyForTest(t, 11), ReceivingChain, 0, 1)
	wallet = &Wallet{Accounts: []*Account{account}}
	if _, err := wallet.ImportChannel(export, stranger[0].Address()); err == nil || !strings.Contains(err.Error(), "has changed") || len(wallet.Accounts) != 1 {
		t.Fatalf("moved away: %v", err)
	}
}

func TestImportChannelRejectsWhatDoesNotFit(t *testing.T) {
	wallet := &Wallet{Accounts: []*Account{holder(t)}}
	other := &Account{PublicKey: ExtendedKeyForTest(t, 9)}

	export, _ := exportOf(t, other, 0)
	export.HoldingPublicKey = ExtendedKeyForTest(t, 10) // not the key of the holding address
	if _, err := wallet.ImportChannel(export, ""); err == nil {
		t.Error("a public key that is not the holding address's was accepted")
	}
	export, _ = exportOf(t, other, 0)
	export.SigningPrivateKey = "not pem"
	if _, err := wallet.ImportChannel(export, ""); err == nil {
		t.Error("a signing key that is not PEM was accepted")
	}
	if len(wallet.Accounts) != 1 {
		t.Error("a rejected import changed the wallet")
	}
}

func TestImportedChannelIsSavedAndSigns(t *testing.T) {
	dir := t.TempDir()
	account := holder(t)
	account.Seed, account.PrivateKey = "seed", "xprv"
	writeWallet(t, dir, "w", Wallet{Name: stringPtr("W"), Accounts: []*Account{account}})
	manager := NewDefaultWalletManager(dir).(*DefaultWalletManager)
	if err := manager.Load(); err != nil {
		t.Fatal(err)
	}
	loaded := manager.Read(nil, "w")
	other := &Account{PublicKey: ExtendedKeyForTest(t, 9)}
	export, _ := exportOf(t, other, 0)
	if _, err := loaded.ImportChannel(export, ""); err != nil || !manager.Update(nil, loaded) {
		t.Fatalf("import or save failed: %v", err)
	}

	again := NewDefaultWalletManager(dir).(*DefaultWalletManager)
	if err := again.Load(); err != nil {
		t.Fatal(err)
	}
	reloaded := again.Read(nil, "w")
	if len(reloaded.Accounts) != 2 || !reloaded.Accounts[1].UsesSingleAddress() {
		t.Fatalf("accounts after reload: %+v", reloaded.Accounts)
	}
	publicKey, _ := hex.DecodeString(throwawayPublicKey)
	if key, err := reloaded.Accounts[1].ChannelPrivateKey(publicKey); err != nil || key == nil {
		t.Fatalf("the reloaded wallet cannot sign: %v, %v", key, err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "w"))
	if !strings.Contains(string(raw), `"single-address"`) {
		t.Errorf("file: %s", raw)
	}
}
