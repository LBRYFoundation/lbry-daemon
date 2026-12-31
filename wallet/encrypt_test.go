package wallet

import (
	"encoding/json"
	"lbry/daemon/crypto"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// newWallet is a manager with one wallet made from lbry-sdk's test phrase, and the wallet's file.
func newWallet(t *testing.T) (*DefaultWalletManager, *Wallet, string) {
	t.Helper()
	dir := t.TempDir()
	manager := NewDefaultWalletManager(dir).(*DefaultWalletManager)
	account, err := AccountOfSeed(sdkSeed, false)
	if err != nil {
		t.Fatal(err)
	}
	created := &Wallet{ID: DEFAULT_WALLET, Accounts: []*Account{account}}
	if err := manager.Add(created); err != nil {
		t.Fatal(err)
	}
	return manager, created, filepath.Join(dir, DEFAULT_WALLET)
}

func savedAccount(t *testing.T, path string) map[string]any {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Accounts []map[string]any `json:"accounts"`
	}
	if err := json.Unmarshal(content, &file); err != nil || len(file.Accounts) != 1 {
		t.Fatalf("file: %s", content)
	}
	return file.Accounts[0]
}

func TestEncryptWritesTheSecretsEncryptedAndStaysUnlocked(t *testing.T) {
	manager, created, path := newWallet(t)
	if err := manager.Encrypt(created, "hunter2"); err != nil {
		t.Fatal(err)
	}
	content, _ := os.ReadFile(path)
	if strings.Contains(string(content), "carbon") || strings.Contains(string(content), sdkPrivate) {
		t.Fatal("a secret is in the file in the clear")
	}
	saved := savedAccount(t, path)
	if saved["encrypted"] != true || saved["public_key"] != sdkPublic || saved["name"] != created.Accounts[0].Name {
		t.Errorf("account: %v", saved)
	}
	if seed, err := crypto.Decrypt("hunter2", saved["seed"].(string)); err != nil || seed != sdkSeed {
		t.Errorf("the seed in the file: %q, %v", seed, err)
	}
	if key, err := crypto.Decrypt("hunter2", saved["private_key"].(string)); err != nil || key != sdkPrivate {
		t.Errorf("the private key in the file: %q, %v", key, err)
	}

	// In memory nothing is locked, and now it can be.
	if !created.IsEncrypted() || created.IsLocked() || created.Accounts[0].Seed != sdkSeed {
		t.Errorf("after encrypt: encrypted %v, locked %v", created.IsEncrypted(), created.IsLocked())
	}
	if !created.Lock() || !created.IsLocked() || created.Unlock("wrong") || !created.Unlock("hunter2") {
		t.Error("lock and unlock with the new password")
	}

	// A save of something else leaves the secrets encrypted.
	created.Preferences["local"] = &Preference{Value: "kept"}
	if !manager.Update(nil, created) {
		t.Fatal("save failed")
	}
	if savedAccount(t, path)["encrypted"] != true {
		t.Error("a save took the encryption off")
	}

	// After a restart the wallet is locked, and the password opens it.
	again := NewDefaultWalletManager(filepath.Dir(path)).(*DefaultWalletManager)
	if err := again.Load(); err != nil {
		t.Fatal(err)
	}
	loaded := again.Read(nil, DEFAULT_WALLET)
	if !loaded.IsLocked() || !loaded.Unlock("hunter2") || loaded.Accounts[0].Seed != sdkSeed || loaded.Accounts[0].PrivateKey != sdkPrivate {
		t.Error("the encrypted wallet does not load and unlock")
	}
	if _, has := loaded.Preferences["local"]; !has {
		t.Error("the preferences were lost")
	}
}

func TestEncryptAgainChangesThePassword(t *testing.T) {
	manager, created, path := newWallet(t)
	if err := manager.Encrypt(created, "first"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Encrypt(created, "second"); err != nil {
		t.Fatal(err)
	}
	saved := savedAccount(t, path)
	if _, err := crypto.Decrypt("first", saved["seed"].(string)); err == nil {
		t.Error("the old password still opens the seed")
	}
	if seed, _ := crypto.Decrypt("second", saved["seed"].(string)); seed != sdkSeed {
		t.Error("the new password does not open the seed")
	}
	if !created.Lock() || created.Unlock("first") || !created.Unlock("second") {
		t.Error("the wallet does not lock under the new password")
	}
}

func TestDecryptWritesTheSecretsInTheClear(t *testing.T) {
	manager, created, path := newWallet(t)
	if err := manager.Encrypt(created, "hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Decrypt(created); err != nil {
		t.Fatal(err)
	}
	saved := savedAccount(t, path)
	if saved["encrypted"] != false || saved["seed"] != sdkSeed || saved["private_key"] != sdkPrivate {
		t.Errorf("account: %v", saved)
	}
	if created.IsEncrypted() || created.IsLocked() || created.Lock() {
		t.Error("the wallet still has a password")
	}
	// A wallet without a password is left as it is.
	before, _ := os.ReadFile(path)
	if err := manager.Decrypt(created); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Error("decrypting a wallet without a password changed its file")
	}
}

func TestEncryptAndDecryptRefuse(t *testing.T) {
	manager, created, path := newWallet(t)
	before, _ := os.ReadFile(path)
	if err := manager.Encrypt(created, ""); err == nil {
		t.Error("an empty password was accepted")
	}
	if err := manager.Encrypt(&Wallet{ID: DEFAULT_WALLET}, "hunter2"); err == nil {
		t.Error("a wallet that is not loaded was encrypted")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || created.IsEncrypted() {
		t.Error("a refused call changed the wallet")
	}

	// A locked wallet: the secrets in memory are the encrypted ones, so writing them would lose the keys.
	if err := manager.Encrypt(created, "hunter2"); err != nil {
		t.Fatal(err)
	}
	created.Lock()
	locked, _ := os.ReadFile(path)
	if err := manager.Encrypt(created, "other"); err == nil {
		t.Error("a locked wallet was encrypted again")
	}
	if err := manager.Decrypt(created); err == nil {
		t.Error("a locked wallet was decrypted")
	}
	after, _ = os.ReadFile(path)
	if string(locked) != string(after) {
		t.Error("a refused call changed the file")
	}
}

func TestEncryptKeepsWhatItDoesNotKnow(t *testing.T) {
	manager, created, path := newWallet(t)
	// Fields of other versions of lbry-sdk, in the wallet and in the account.
	content, _ := os.ReadFile(path)
	var file map[string]any
	json.Unmarshal(content, &file)
	file["future"] = "kept"
	file["accounts"].([]any)[0].(map[string]any)["future"] = "kept too"
	changed, _ := json.Marshal(file)
	os.WriteFile(path, changed, 0o600)

	if err := manager.Encrypt(created, "hunter2"); err != nil {
		t.Fatal(err)
	}
	content, _ = os.ReadFile(path)
	json.Unmarshal(content, &file)
	if file["future"] != "kept" || savedAccount(t, path)["future"] != "kept too" {
		t.Errorf("unknown fields were lost: %s", content)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("the file has mode %v", info.Mode().Perm())
		}
	}
}

func TestOpenAndDelete(t *testing.T) {
	manager, created, path := newWallet(t)
	if _, err := manager.Open(DEFAULT_WALLET); err == nil || !strings.Contains(err.Error(), "already loaded") {
		t.Errorf("opening a loaded wallet: %v", err)
	}
	if !manager.Delete(nil, DEFAULT_WALLET) || manager.Read(nil, DEFAULT_WALLET) != nil || manager.Delete(nil, DEFAULT_WALLET) {
		t.Error("the wallet is still loaded")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("removing a wallet deleted its file")
	}
	// It is not loaded any more, so it cannot be saved.
	if manager.Update(nil, created) {
		t.Error("a removed wallet was saved")
	}

	opened, err := manager.Open(DEFAULT_WALLET)
	if err != nil || opened.Accounts[0].ID != created.Accounts[0].ID || manager.Read(nil, DEFAULT_WALLET) != opened {
		t.Fatalf("open: %+v, %v", opened, err)
	}

	if _, err := manager.Open("missing"); err == nil || !strings.Contains(err.Error(), "was not found") {
		t.Errorf("opening a file that is not there: %v", err)
	}
	os.WriteFile(filepath.Join(filepath.Dir(path), "junk"), []byte("not json"), 0o600)
	if _, err := manager.Open("junk"); err == nil {
		t.Error("a file that is not a wallet was opened")
	}
	for _, id := range []string{"", "..", "../" + DEFAULT_WALLET, ".hidden", "a/b"} {
		if _, err := manager.Open(id); err == nil {
			t.Errorf("%q was opened", id)
		}
	}
	if len(manager.ReadList(nil)) != 1 {
		t.Errorf("wallets: %d", len(manager.ReadList(nil)))
	}
}
