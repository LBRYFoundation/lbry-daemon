package wallet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lbry/daemon/crypto"
)

// A wallet file with fields the daemon does not model, as another version of lbry-sdk writes it.
const savedFixture = `{
    "version": 1,
    "name": "My Wallet",
    "extra_wallet_field": {"keep": [1, 2]},
    "preferences": {"local": {"ts": 1, "value": {"a": 1}}},
    "accounts": [
        {"name": "one", "public_key": "pub-one", "seed": "SEED-ONE", "private_key": "PRIV-ONE", "encrypted": false, "ledger": "lbc_mainnet",
         "extra_account_field": "keep", "certificates": {"addr": "pem"}, "address_generator": {"name": "deterministic-chain"}},
        {"name": "two", "public_key": "pub-two", "seed": "SEED-TWO", "private_key": "PRIV-TWO", "encrypted": false, "ledger": "lbc_mainnet"}
    ]
}`

func savedManager(t *testing.T, content string) (*DefaultWalletManager, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "w"), []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	manager := NewDefaultWalletManager(dir).(*DefaultWalletManager)
	if err := manager.Load(); err != nil {
		t.Fatal(err)
	}
	return manager, filepath.Join(dir, "w")
}

func readObject(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	object := map[string]any{}
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("the saved wallet is not JSON: %v\n%s", err, raw)
	}
	return object
}

func TestSaveKeepsWhatTheDaemonDoesNotKnow(t *testing.T) {
	manager, path := savedManager(t, savedFixture)
	wallet := manager.Read(nil, "w")
	wallet.Accounts[0].Name = "renamed"
	wallet.Accounts[0].ModifiedOn = 99
	wallet.Accounts[0].Certificates["new"] = json.RawMessage(`"new pem"`)
	wallet.Preferences["local"].SetNewValue("changed")

	if !manager.Update(nil, wallet) {
		t.Fatal("the update failed")
	}
	saved := readObject(t, path)
	if saved["version"] != float64(1) || saved["extra_wallet_field"] == nil {
		t.Errorf("wallet fields were lost: %v", saved)
	}
	accounts := saved["accounts"].([]any)
	one := accounts[0].(map[string]any)
	if one["name"] != "renamed" || one["modified_on"] != float64(99) || one["extra_account_field"] != "keep" {
		t.Errorf("account one: %v", one)
	}
	if certificates := one["certificates"].(map[string]any); certificates["addr"] != "pem" || certificates["new"] != "new pem" {
		t.Errorf("certificates: %v", certificates)
	}
	if saved["preferences"].(map[string]any)["local"].(map[string]any)["value"] != "changed" {
		t.Errorf("preferences: %v", saved["preferences"])
	}
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", info.Mode())
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("a temporary file was left: %v", entries)
	}
}

func TestSaveFollowsTheOrderOfTheAccounts(t *testing.T) {
	manager, path := savedManager(t, savedFixture)
	wallet := manager.Read(nil, "w")
	wallet.Accounts[0], wallet.Accounts[1] = wallet.Accounts[1], wallet.Accounts[0]
	if !manager.Update(nil, wallet) {
		t.Fatal("the update failed")
	}
	accounts := readObject(t, path)["accounts"].([]any)
	first, second := accounts[0].(map[string]any), accounts[1].(map[string]any)
	if first["name"] != "two" || first["seed"] != "SEED-TWO" || second["name"] != "one" || second["extra_account_field"] != "keep" {
		t.Errorf("accounts: %v", accounts)
	}
}

// Unlocking an encrypted wallet decrypts it in memory. That must never be written back.
func TestSaveNeverWritesDecryptedSecrets(t *testing.T) {
	encrypted := `{"name": "Secret", "accounts": [{"name": "enc", "public_key": "pub", "encrypted": true, "seed": "` +
		crypto.Encrypt("hunter2", "seed words", testIV) + `", "private_key": "` + crypto.Encrypt("hunter2", "xprv-secret", testIV) + `"}]}`
	manager, path := savedManager(t, encrypted)
	wallet := manager.Read(nil, "w")
	if !wallet.Unlock("hunter2") {
		t.Fatal("could not unlock")
	}
	wallet.Accounts[0].ModifiedOn = 5
	if !manager.Update(nil, wallet) {
		t.Fatal("the update failed")
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "seed words") || strings.Contains(string(raw), "xprv-secret") {
		t.Fatalf("decrypted secrets reached the file:\n%s", raw)
	}
	account := readObject(t, path)["accounts"].([]any)[0].(map[string]any)
	if account["encrypted"] != true || account["modified_on"] != float64(5) {
		t.Errorf("account: %v", account)
	}
}

func TestSaveRefusesToAddAnAccountToAnEncryptedWallet(t *testing.T) {
	manager, path := savedManager(t, `{"name": "Secret", "accounts": [{"name": "enc", "public_key": "pub", "encrypted": true, "seed": "x", "private_key": "y"}]}`)
	before, _ := os.ReadFile(path)
	wallet := manager.Read(nil, "w")
	wallet.Accounts = append(wallet.Accounts, &Account{Name: "new", PublicKey: "pub-new", Seed: "plain", PrivateKey: "plain"})
	if manager.Update(nil, wallet) {
		t.Fatal("an account was added to an encrypted wallet")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("the file changed")
	}
}

func TestSaveAddsAnAccountToAPlainWallet(t *testing.T) {
	manager, path := savedManager(t, savedFixture)
	wallet := manager.Read(nil, "w")
	wallet.Accounts = append(wallet.Accounts, &Account{Name: "three", PublicKey: "pub-three", Seed: "s3", PrivateKey: "p3"})
	if !manager.Update(nil, wallet) {
		t.Fatal("the update failed")
	}
	accounts := readObject(t, path)["accounts"].([]any)
	if len(accounts) != 3 || accounts[2].(map[string]any)["seed"] != "s3" {
		t.Errorf("accounts: %v", accounts)
	}
}

func TestSaveFailureLeavesTheFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions do not prevent writes on Windows")
	}
	manager, path := savedManager(t, savedFixture)
	wallet := manager.Read(nil, "w")
	wallet.Accounts[0].Name = "changed"
	// A directory that cannot be written to: the temporary file cannot be created.
	if err := os.Chmod(filepath.Dir(path), 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Dir(path), 0o700)
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	before, _ := os.ReadFile(path)
	if manager.Update(nil, wallet) {
		t.Fatal("the update did not fail")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("the file changed")
	}
}

func TestSaveOnlyWritesLoadedWallets(t *testing.T) {
	manager, _ := savedManager(t, savedFixture)
	if manager.Update(nil, &Wallet{ID: "w"}) || manager.Update(nil, &Wallet{ID: "../escape"}) {
		t.Fatal("a wallet that was not loaded was written")
	}
}

func TestLoadSkipsTemporaryFiles(t *testing.T) {
	manager, path := savedManager(t, savedFixture)
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), ".w.tmp-1"), []byte(savedFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manager.Load(); err != nil || len(manager.ReadList(nil)) != 1 {
		t.Fatalf("wallets: %v, err %v", manager.ReadList(nil), err)
	}
}
