package wallet

import (
	"os"
	"strings"
	"testing"

	"lbry/daemon/crypto"
)

func transferAccount(name, publicKey, seed string) string {
	return `{"name": "` + name + `", "public_key": "` + publicKey + `", "seed": "` + seed + `", "private_key": "PRIV-` + name + `", "encrypted": false, "ledger": "lbc_mainnet", "address_generator": {"name": "deterministic-chain"}}`
}

func transferWallet(accounts string, preferences string) string {
	return `{"version": 1, "name": "W", "preferences": ` + preferences + `, "accounts": [` + accounts + `]}`
}

func TestExportIsTheWalletFile(t *testing.T) {
	content := transferWallet(transferAccount("one", publicKeyG, "SEED"), `{"shared": {"ts": 5, "value": {"following": ["a"]}}}`)
	manager, _ := savedManager(t, content)
	exported, err := manager.Export(manager.Read(nil, "w"))
	if err != nil || string(exported) != content {
		t.Fatalf("got %q, %v", exported, err)
	}
	if _, err := manager.Export(&Wallet{ID: "w"}); err == nil {
		t.Error("a wallet that is not loaded must not export")
	}
}

func TestImportMovesAWalletToAnotherDevice(t *testing.T) {
	oldDevice, _ := savedManager(t, transferWallet(
		transferAccount("one", publicKeyG, "SEED-ONE")+","+transferAccount("two", publicKeyTwoReal, "SEED-TWO"),
		`{"shared": {"ts": 50, "value": {"following": ["a", "b"]}}, "local": {"ts": 1, "value": {}}}`))
	exported, err := oldDevice.Export(oldDevice.Read(nil, "w"))
	if err != nil {
		t.Fatal(err)
	}

	// The new device has the one account the daemon starts with, and older preferences.
	newDevice, path := savedManager(t, transferWallet(transferAccount("one", publicKeyG, "SEED-ONE"),
		`{"shared": {"ts": 10, "value": {"following": []}}, "local": {"ts": 9, "value": {"mine": true}}}`))
	wallet := newDevice.Read(nil, "w")
	result, err := newDevice.Import(wallet, exported, "")
	if err != nil {
		t.Fatal(err)
	}
	if result != (Imported{AccountsAdded: 1, AccountsSkipped: 1, PreferencesUpdated: 1}) {
		t.Errorf("result %+v", result)
	}

	saved := readObject(t, path)
	accounts := saved["accounts"].([]any)
	if len(accounts) != 2 || accounts[1].(map[string]any)["seed"] != "SEED-TWO" {
		t.Errorf("accounts %v", accounts)
	}
	preferences := saved["preferences"].(map[string]any)
	following := preferences["shared"].(map[string]any)["value"].(map[string]any)["following"].([]any)
	if len(following) != 2 {
		t.Errorf("the newer following was not taken: %v", preferences["shared"])
	}
	if preferences["local"].(map[string]any)["value"].(map[string]any)["mine"] != true {
		t.Errorf("a newer local preference was overwritten: %v", preferences["local"])
	}
	if wallet.Accounts[1].ID == "" || len(wallet.Accounts) != 2 {
		t.Errorf("the loaded wallet was not updated: %+v", wallet.Accounts)
	}

	// Doing it again changes nothing.
	again, err := newDevice.Import(wallet, exported, "")
	if err != nil || again != (Imported{AccountsSkipped: 2}) {
		t.Errorf("again: %+v %v", again, err)
	}
}

func TestImportRefusesBadDataAndChangesNothing(t *testing.T) {
	original := transferWallet(transferAccount("one", publicKeyG, "SEED"), `{}`)
	for name, data := range map[string]string{
		"not json":          `nope`,
		"not a wallet":      `{"hello": 1}`,
		"no public key":     transferWallet(`{"name": "x"}`, `{}`),
		"bad public key":    transferWallet(transferAccount("bad", "pub-bad", "S"), `{}`),
		"second one is bad": transferWallet(transferAccount("two", publicKeyTwoReal, "S")+","+transferAccount("bad", "pub-bad", "S"), `{"p": {"ts": 1, "value": 1}}`),
	} {
		manager, path := savedManager(t, original)
		before, _ := os.ReadFile(path)
		wallet := manager.Read(nil, "w")
		if _, err := manager.Import(wallet, []byte(data), ""); err == nil {
			t.Errorf("%s: expected an error", name)
		}
		after, _ := os.ReadFile(path)
		if string(before) != string(after) || len(wallet.Accounts) != 1 || len(wallet.Preferences) != 0 {
			t.Errorf("%s: something changed: %d accounts, %v", name, len(wallet.Accounts), wallet.Preferences)
		}
	}
}

func TestImportDecryptsEncryptedAccountsWithThePassword(t *testing.T) {
	iv, _ := crypto.NewIV()
	locked := `{"name": "lock", "public_key": "` + publicKeyTwoReal + `", "seed": "` + crypto.Encrypt("hunter2", "SECRET SEED", iv[:]) +
		`", "private_key": "", "encrypted": true, "ledger": "lbc_mainnet", "address_generator": {"name": "deterministic-chain"}}`
	data := []byte(transferWallet(locked, `{}`))

	for name, password := range map[string]string{"no password": "", "wrong password": "nope"} {
		manager, _ := savedManager(t, transferWallet(transferAccount("one", publicKeyG, "SEED"), `{}`))
		wallet := manager.Read(nil, "w")
		if _, err := manager.Import(wallet, data, password); err == nil || len(wallet.Accounts) != 1 {
			t.Errorf("%s: %v, %d accounts", name, err, len(wallet.Accounts))
		}
	}

	manager, path := savedManager(t, transferWallet(transferAccount("one", publicKeyG, "SEED"), `{}`))
	wallet := manager.Read(nil, "w")
	result, err := manager.Import(wallet, data, "hunter2")
	if err != nil || result.AccountsAdded != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	added := readObject(t, path)["accounts"].([]any)[1].(map[string]any)
	if added["seed"] != "SECRET SEED" || added["encrypted"] != false {
		t.Errorf("the account was not added decrypted: %v", added)
	}
}

func TestImportIntoAnEncryptedWalletIsRefused(t *testing.T) {
	iv, _ := crypto.NewIV()
	lockedOne := `{"name": "one", "public_key": "` + publicKeyG + `", "seed": "` + crypto.Encrypt("pw", "S", iv[:]) +
		`", "private_key": "", "encrypted": true, "ledger": "lbc_mainnet", "address_generator": {"name": "deterministic-chain"}}`
	manager, path := savedManager(t, transferWallet(lockedOne, `{}`))
	before, _ := os.ReadFile(path)
	wallet := manager.Read(nil, "w")
	if _, err := manager.Import(wallet, []byte(transferWallet(transferAccount("two", publicKeyTwoReal, "S"), `{}`)), ""); err == nil || !strings.Contains(err.Error(), "encrypted") {
		t.Errorf("got %v", err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Error("the file changed")
	}
}
