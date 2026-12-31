package wallet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAddMakesTheDirectoryAndTheFile(t *testing.T) {
	// A new computer: the wallet directory is not there yet.
	dir := filepath.Join(t.TempDir(), "lbryum", "wallets")
	manager := NewDefaultWalletManager(dir).(*DefaultWalletManager)
	if err := manager.Load(); err != nil {
		t.Fatal(err)
	}
	account, err := AccountOfSeed(sdkSeed, false)
	if err != nil {
		t.Fatal(err)
	}
	created := &Wallet{ID: DEFAULT_WALLET, Accounts: []*Account{account}}
	if err := manager.Add(created); err != nil {
		t.Fatal(err)
	}
	if manager.Read(nil, DEFAULT_WALLET) != created || *created.Name != "Wallet" {
		t.Errorf("the wallet is not loaded: %+v", manager.ReadList(nil))
	}

	path := filepath.Join(dir, DEFAULT_WALLET)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if info.Mode().Perm() != 0o600 {
			t.Errorf("the wallet file has mode %v", info.Mode().Perm())
		}
		if folder, _ := os.Stat(dir); folder.Mode().Perm() != 0o700 {
			t.Errorf("the wallet directory has mode %v", folder.Mode().Perm())
		}
	}
	content, _ := os.ReadFile(path)
	var file struct {
		Version     int                        `json:"version"`
		Name        string                     `json:"name"`
		Preferences map[string]json.RawMessage `json:"preferences"`
		Accounts    []map[string]any           `json:"accounts"`
	}
	if err := json.Unmarshal(content, &file); err != nil {
		t.Fatal(err)
	}
	if file.Version != 1 || file.Name != "Wallet" || file.Preferences == nil || len(file.Accounts) != 1 {
		t.Fatalf("file: %s", content)
	}
	saved := file.Accounts[0]
	if saved["seed"] != sdkSeed || saved["private_key"] != sdkPrivate || saved["public_key"] != sdkPublic ||
		saved["encrypted"] != false || saved["ledger"] != "lbc_mainnet" {
		t.Errorf("account: %v", saved)
	}

	// What was written loads again as the same wallet.
	again := NewDefaultWalletManager(dir).(*DefaultWalletManager)
	if err := again.Load(); err != nil {
		t.Fatal(err)
	}
	loaded := again.Read(nil, DEFAULT_WALLET)
	if loaded == nil || len(loaded.Accounts) != 1 || loaded.Accounts[0].ID != account.ID || loaded.IsEncrypted() {
		t.Errorf("loaded: %+v", loaded)
	}
	// And is saved like any other.
	loaded.Preferences["local"] = &Preference{Value: "kept"}
	if !again.Update(nil, loaded) {
		t.Error("the new wallet could not be saved")
	}
}

func TestAddWithoutAccounts(t *testing.T) {
	dir := t.TempDir()
	manager := NewDefaultWalletManager(dir).(*DefaultWalletManager)
	if err := manager.Add(&Wallet{ID: "empty"}); err != nil {
		t.Fatal(err)
	}
	content, _ := os.ReadFile(filepath.Join(dir, "empty"))
	if !strings.Contains(string(content), `"accounts": []`) {
		t.Errorf("file: %s", content)
	}
}

func TestAddNeverWritesOverAWallet(t *testing.T) {
	manager := fixture(t).(*DefaultWalletManager)
	dir := manager.directory
	before, _ := os.ReadFile(filepath.Join(dir, DEFAULT_WALLET))

	if err := manager.Add(&Wallet{ID: DEFAULT_WALLET}); err == nil || !strings.Contains(err.Error(), "already loaded") {
		t.Errorf("a loaded wallet: %v", err)
	}
	// "junk" is a file in the directory that did not load as a wallet.
	if err := manager.Add(&Wallet{ID: "junk"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("a file that is there: %v", err)
	}
	if manager.Create(nil, &Wallet{ID: "junk"}) != nil {
		t.Error("Create gave a wallet for a file that is there")
	}
	after, _ := os.ReadFile(filepath.Join(dir, DEFAULT_WALLET))
	junk, _ := os.ReadFile(filepath.Join(dir, "junk"))
	if string(after) != string(before) || string(junk) != "not json" {
		t.Error("a file was changed")
	}
	if len(manager.ReadList(nil)) != 2 {
		t.Errorf("wallets: %d", len(manager.ReadList(nil)))
	}
}

func TestAddRefusesIDsThatAreNotFileNames(t *testing.T) {
	dir := t.TempDir()
	manager := NewDefaultWalletManager(filepath.Join(dir, "wallets")).(*DefaultWalletManager)
	for _, id := range []string{"", ".", "..", ".hidden", "../outside", "a/b", `a\b`, "/etc/passwd"} {
		if err := manager.Add(&Wallet{ID: id}); err == nil {
			t.Errorf("%q made a wallet", id)
		}
	}
	if err := manager.Add(nil); err == nil {
		t.Error("nil made a wallet")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("something was written: %v", entries)
	}
}

func TestAddRefusesAnEncryptedAccount(t *testing.T) {
	manager := NewDefaultWalletManager(t.TempDir()).(*DefaultWalletManager)
	account, _ := AccountOfSeed(sdkSeed, false)
	if err := account.Lock("hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Add(&Wallet{ID: "locked", Accounts: []*Account{account}}); err == nil {
		t.Error("an encrypted account made a wallet")
	}
}
