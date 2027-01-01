package wallet

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"lbry/daemon/crypto"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const syncPassword = "hunter2"

func syncFixture(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "sync", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(content))
}

// syncWallet loads a copy of the wallet file lbrynet wrote.
func syncWallet(t *testing.T) (*DefaultWalletManager, *Wallet, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, DEFAULT_WALLET)
	if err := os.WriteFile(path, []byte(syncFixture(t, "wallet_before")), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := NewDefaultWalletManager(dir).(*DefaultWalletManager)
	if err := manager.Load(); err != nil {
		t.Fatal(err)
	}
	wallet := manager.Read(nil, DEFAULT_WALLET)
	if wallet == nil {
		t.Fatal("the fixture wallet did not load")
	}
	return manager, wallet, path
}

func hashOf(t *testing.T, wallet *Wallet) string {
	t.Helper()
	hash, err := wallet.Hash()
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(hash)
}

func TestSyncHashIsLbrynets(t *testing.T) {
	_, wallet, _ := syncWallet(t)
	if got, want := hashOf(t, wallet), syncFixture(t, "hash_before.txt"); got != want {
		t.Errorf("hash %s, lbrynet gives %s", got, want)
	}
}

func TestSyncHashChangesWithTheWallet(t *testing.T) {
	_, wallet, _ := syncWallet(t)
	before := hashOf(t, wallet)
	if again := hashOf(t, wallet); again != before {
		t.Error("the hash of an unchanged wallet moved")
	}
	changes := map[string]func(){
		"a preference":        func() { wallet.Preferences["theme"].SetNewValue("light") },
		"a new preference":    func() { wallet.Preferences["new"] = &Preference{TimeStamp: 1, Value: true} },
		"the account's name":  func() { wallet.Accounts[0].Name = "Other" },
		"a channel key":       func() { wallet.Accounts[0].Certificates["bExtra"] = json.RawMessage(`"x"`) },
		"the account's gap":   func() { wallet.Accounts[0].AddressGenerator.Receiving.Gap = 21 },
		"the wallet password": func() { wallet.password = "secret" },
	}
	seen := map[string]string{before: "the wallet as it was"}
	for name, change := range changes {
		change()
		hash := hashOf(t, wallet)
		if other, has := seen[hash]; has {
			t.Errorf("changing %s gave the hash of %s", name, other)
		}
		seen[hash] = name
	}
}

func TestSyncHashOfALockedWallet(t *testing.T) {
	manager, wallet, _ := syncWallet(t)
	if err := manager.Encrypt(wallet, "secret"); err != nil {
		t.Fatal(err)
	}
	unlocked := hashOf(t, wallet)
	if !wallet.Lock() {
		t.Fatal("the wallet did not lock")
	}
	if _, err := wallet.Hash(); !errors.Is(err, ErrWalletLocked) {
		t.Errorf("hash of a locked wallet: %v", err)
	}
	if _, err := wallet.Pack(syncPassword); !errors.Is(err, ErrWalletLocked) {
		t.Errorf("pack of a locked wallet: %v", err)
	}
	if !wallet.Unlock("secret") {
		t.Fatal("the wallet did not unlock")
	}
	if again := hashOf(t, wallet); again != unlocked {
		t.Error("locking and unlocking changed the hash")
	}
}

func TestPackWritesWhatLbrynetWrites(t *testing.T) {
	_, wallet, _ := syncWallet(t)
	text, err := wallet.packedText()
	if err != nil {
		t.Fatal(err)
	}
	if want := syncFixture(t, "packed_before.json"); string(text) != want {
		t.Errorf("packed text:\n%s\nlbrynet packed:\n%s", text, want)
	}
}

func TestUnpackReadsLbrynetsData(t *testing.T) {
	text, err := unpack(syncPassword, syncFixture(t, "packed_before.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if want := syncFixture(t, "packed_before.json"); string(text) != want {
		t.Errorf("unpacked:\n%s\nwant:\n%s", text, want)
	}
	for _, password := range []string{"", "Hunter2", "hunter2 "} {
		if _, err := unpack(password, syncFixture(t, "packed_before.txt")); !errors.Is(err, crypto.ErrInvalidPassword) {
			t.Errorf("unpack with the password %q: %v", password, err)
		}
	}
}

func TestPackRoundTrip(t *testing.T) {
	_, wallet, _ := syncWallet(t)
	for _, password := range []string{syncPassword, "", "pässwörd 🔑"} {
		first, err := wallet.Pack(password)
		if err != nil {
			t.Fatal(err)
		}
		second, _ := wallet.Pack(password)
		if first == second {
			t.Error("two packs of the same wallet are the same text: the IV is not random")
		}
		text, err := unpack(password, first)
		if err != nil {
			t.Fatalf("unpack with the password %q: %v", password, err)
		}
		if want, _ := wallet.packedText(); string(text) != string(want) {
			t.Errorf("unpacked text differs from what was packed")
		}
	}
}

// fileAccounts reads the accounts and preferences of a wallet file for comparison.
func fileContent(t *testing.T, content string) (accounts []map[string]any, preferences map[string]any) {
	t.Helper()
	var file struct {
		Accounts    []map[string]any `json:"accounts"`
		Preferences map[string]any   `json:"preferences"`
	}
	if err := json.Unmarshal([]byte(content), &file); err != nil {
		t.Fatal(err)
	}
	return file.Accounts, file.Preferences
}

func TestApplySyncDoesWhatLbrynetDoes(t *testing.T) {
	manager, wallet, path := syncWallet(t)
	result, err := manager.ApplySync(wallet, syncPassword, syncFixture(t, "incoming.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.AccountsAdded) != 1 || len(result.AccountsMerged) != 1 {
		t.Errorf("added %d, merged %d", len(result.AccountsAdded), len(result.AccountsMerged))
	}
	if got, want := hashOf(t, wallet), syncFixture(t, "hash_after.txt"); got != want {
		t.Errorf("hash after the merge %s, lbrynet gives %s", got, want)
	}

	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	gotAccounts, gotPreferences := fileContent(t, string(saved))
	wantAccounts, wantPreferences := fileContent(t, syncFixture(t, "wallet_after"))
	if !reflect.DeepEqual(gotPreferences, wantPreferences) {
		t.Errorf("preferences in the file:\n%v\nlbrynet's:\n%v", gotPreferences, wantPreferences)
	}
	if len(gotAccounts) != len(wantAccounts) {
		t.Fatalf("%d accounts in the file, lbrynet has %d", len(gotAccounts), len(wantAccounts))
	}
	for i, want := range wantAccounts {
		got := gotAccounts[i]
		// lbrynet leaves the chains out of a single-address account; this daemon writes them as zero.
		if generator, _ := want["address_generator"].(map[string]any); generator["name"] == ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS {
			got["address_generator"] = map[string]any{"name": got["address_generator"].(map[string]any)["name"]}
		}
		if _, has := got["certificates"]; !has {
			got["certificates"] = map[string]any{}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("account %d in the file:\n%v\nlbrynet's:\n%v", i, got, want)
		}
	}

	// A wallet read back from the file is the merged one.
	reloaded := NewDefaultWalletManager(filepath.Dir(path)).(*DefaultWalletManager)
	if err := reloaded.Load(); err != nil {
		t.Fatal(err)
	}
	if got, want := hashOf(t, reloaded.Read(nil, DEFAULT_WALLET)), syncFixture(t, "hash_after.txt"); got != want {
		t.Errorf("hash after a reload %s, want %s", got, want)
	}

	// Applying the same data again changes nothing.
	if _, err := manager.ApplySync(wallet, syncPassword, syncFixture(t, "incoming.txt")); err != nil {
		t.Fatal(err)
	}
	if got, want := hashOf(t, wallet), syncFixture(t, "hash_after.txt"); got != want {
		t.Errorf("applying the data twice moved the hash to %s", got)
	}
}

// packedFor makes sync data out of a wallet written as JSON.
func packedFor(t *testing.T, password string, text string) string {
	t.Helper()
	packed, err := packText(password, []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return packed
}

func TestApplySyncRefusesWithoutChangingAnything(t *testing.T) {
	const phrase = "legal winner thank year wave sausage worthy useful legal winner thank yellow"
	cases := map[string]string{
		"not a wallet":                 `[1, 2, 3]`,
		"no accounts":                  `{"preferences": {"theme": {"ts": 9999999999, "value": "x"}}}`,
		"an encrypted account":         `{"preferences": {"theme": {"ts": 9999999999, "value": "x"}}, "accounts": [{"encrypted": true, "seed": "abc", "public_key": "xpub"}]}`,
		"an account without any key":   `{"preferences": {"theme": {"ts": 9999999999, "value": "x"}}, "accounts": [{"name": "empty"}]}`,
		"an empty account":             `{"preferences": {"theme": {"ts": 9999999999, "value": "x"}}, "accounts": [null]}`,
		"an unknown generator":         `{"accounts": [{"seed": "` + phrase + `", "address_generator": {"name": "other"}}]}`,
		"a key that is not a key":      `{"accounts": [{"private_key": "xprvNotAKey"}]}`,
		"a good account then a bad":    `{"accounts": [{"seed": "` + phrase + `"}, {"name": "empty"}]}`,
		"another generator, and newer": `{"accounts": [{"seed": "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about", "modified_on": 1900000000, "name": "x", "address_generator": {"name": "single-address"}}]}`,
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			manager, wallet, path := syncWallet(t)
			before := hashOf(t, wallet)
			fileBefore, _ := os.ReadFile(path)
			if _, err := manager.ApplySync(wallet, syncPassword, packedFor(t, syncPassword, text)); err == nil {
				t.Fatal("the data was applied")
			}
			if hashOf(t, wallet) != before || len(wallet.Accounts) != 1 {
				t.Error("the wallet changed")
			}
			if fileAfter, _ := os.ReadFile(path); string(fileAfter) != string(fileBefore) {
				t.Error("the file changed")
			}
		})
	}

	t.Run("a wrong password", func(t *testing.T) {
		manager, wallet, _ := syncWallet(t)
		_, err := manager.ApplySync(wallet, "wrong", syncFixture(t, "incoming.txt"))
		if !errors.Is(err, crypto.ErrInvalidPassword) {
			t.Errorf("error: %v", err)
		}
	})
	t.Run("text that is not sync data", func(t *testing.T) {
		manager, wallet, _ := syncWallet(t)
		for _, data := range []string{"", "not base64 !!", "aGVsbG8=", syncFixture(t, "incoming.txt")[:40]} {
			if _, err := manager.ApplySync(wallet, syncPassword, data); !errors.Is(err, crypto.ErrInvalidPassword) {
				t.Errorf("data %q: %v", data, err)
			}
		}
	})
	t.Run("a locked wallet", func(t *testing.T) {
		manager, wallet, _ := syncWallet(t)
		if err := manager.Encrypt(wallet, "secret"); err != nil {
			t.Fatal(err)
		}
		wallet.Lock()
		if _, err := manager.ApplySync(wallet, syncPassword, syncFixture(t, "incoming.txt")); !errors.Is(err, ErrWalletLocked) {
			t.Errorf("error: %v", err)
		}
	})
}

func TestApplySyncKeepsTheOlderSide(t *testing.T) {
	manager, wallet, _ := syncWallet(t)
	const phrase = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
	// Older than the wallet's account (1700000000): the name and gaps stay, the channel keys still come over.
	older := `{"preferences": {"theme": {"ts": 1, "value": "ancient"}}, "accounts": [{"seed": "` + phrase + `",
		"name": "Old name", "modified_on": 1600000000,
		"address_generator": {"name": "deterministic-chain", "receiving": {"gap": 99, "maximum_uses_per_address": 9}},
		"certificates": {"bSomeOtherChannel": "not a pem"}}]}`
	result, err := manager.ApplySync(wallet, syncPassword, packedFor(t, syncPassword, older))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.AccountsAdded) != 0 || len(result.AccountsMerged) != 1 {
		t.Fatalf("added %d, merged %d", len(result.AccountsAdded), len(result.AccountsMerged))
	}
	account := wallet.Accounts[0]
	if account.Name != "Test account" || account.ModifiedOn != 1700000000 || account.AddressGenerator.Receiving.Gap != 20 {
		t.Errorf("the older data changed the account: %q %d %+v", account.Name, account.ModifiedOn, account.AddressGenerator)
	}
	if len(account.Certificates) != 2 {
		t.Errorf("channel keys after the merge: %d, want the wallet's and the data's", len(account.Certificates))
	}
	if wallet.Preferences["theme"].Value != "dark" {
		t.Errorf("the older preference replaced the newer: %v", wallet.Preferences["theme"].Value)
	}
}

func TestApplySyncTakesTheKeysSideOfTheAccount(t *testing.T) {
	// The data names someone else's public key next to its own phrase: the account is the phrase's.
	manager, wallet, _ := syncWallet(t)
	other, err := AccountOfSeed("letter advice cage absurd amount doctor acoustic avoid letter advice cage above", false)
	if err != nil {
		t.Fatal(err)
	}
	text := `{"accounts": [{"seed": "legal winner thank year wave sausage worthy useful legal winner thank yellow", "public_key": "` + other.PublicKey + `"}]}`
	result, err := manager.ApplySync(wallet, syncPassword, packedFor(t, syncPassword, text))
	if err != nil {
		t.Fatal(err)
	}
	added := result.AccountsAdded[0]
	if added.ID != "bWE1a4zLJDNbJN9SPGzufjipS7SPoVhCeU" || added.PublicKey == other.PublicKey {
		t.Errorf("the account is %s with the public key %s", added.ID, added.PublicKey)
	}
	if added.Name != "Account #"+added.ID {
		t.Errorf("name %q", added.Name)
	}
}

func TestApplySyncIntoAWalletWithAPassword(t *testing.T) {
	manager, wallet, path := syncWallet(t)
	if err := manager.Encrypt(wallet, "secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ApplySync(wallet, syncPassword, syncFixture(t, "incoming.txt")); err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(path)
	for _, secret := range []string{"legal winner", "abandon abandon", "xprv"} {
		if strings.Contains(string(saved), secret) {
			t.Errorf("the file of an encrypted wallet has %q in the clear", secret)
		}
	}

	reloaded := NewDefaultWalletManager(filepath.Dir(path)).(*DefaultWalletManager)
	if err := reloaded.Load(); err != nil {
		t.Fatal(err)
	}
	again := reloaded.Read(nil, DEFAULT_WALLET)
	if !again.IsLocked() || len(again.Accounts) != 2 {
		t.Fatalf("reloaded: locked %v, %d accounts", again.IsLocked(), len(again.Accounts))
	}
	if again.Unlock("wrong") {
		t.Error("a wrong password unlocked the wallet")
	}
	if !again.Unlock("secret") {
		t.Fatal("the wallet's password does not unlock the account that was added")
	}
	if !strings.HasPrefix(again.Accounts[1].Seed, "legal winner") {
		t.Error("the added account's phrase did not come back")
	}
	if hashOf(t, again) != hashOf(t, wallet) {
		t.Error("the reloaded wallet hashes differently")
	}
}

func TestMigratedCertificates(t *testing.T) {
	_, wallet, _ := syncWallet(t)
	var pem json.RawMessage
	for _, value := range wallet.Accounts[0].Certificates {
		pem = value
	}
	migrated := migratedCertificates(map[string]json.RawMessage{
		"oldclaim:0": pem,
		"junk":       json.RawMessage(`"not a key"`),
		"number":     json.RawMessage(`5`),
	})
	// The address is the one lbrynet filed the same key under.
	if _, has := migrated["bPeqU4sUznK4t3Tt7gvZZNaXgGD5zNqiUL"]; !has || len(migrated) != 3 {
		t.Errorf("migrated: %v", reflect.ValueOf(migrated).MapKeys())
	}
	if _, has := migrated["junk"]; !has {
		t.Error("an entry that is not a key was dropped")
	}
}

func TestPythonJSON(t *testing.T) {
	cases := []struct {
		value any
		want  string
	}{
		{nil, `null`},
		{true, `true`},
		{float64(3), `3`},
		{float64(-2), `-2`},
		{0.5, `0.5`},
		{1e-7, `1e-07`},
		{float64(1700000000123), `1700000000123`},
		{int64(7), `7`},
		{"plain", `"plain"`},
		{"café", `"caf\u00e9"`},
		{"😀", `"\ud83d\ude00"`},
		{"a\"b\\c\nd\te\x01\x7f", `"a\"b\\c\nd\te\u0001\u007f"`},
		{"</script>&", `"</script>&"`},
		{[]any{}, `[]`},
		{[]any{float64(1), "two", nil}, `[1, "two", null]`},
		{map[string]any{}, `{}`},
		{map[string]any{"b": float64(1), "a": []any{true}}, `{"a": [true], "b": 1}`},
		{orderedObject{{"z", 1}, {"a", orderedObject{}}}, `{"z": 1, "a": {}}`},
		{json.RawMessage(`{"k":"v","a":[1,2]}`), `{"a": [1, 2], "k": "v"}`},
	}
	for _, c := range cases {
		if got := string(pythonJSON(c.value)); got != c.want {
			t.Errorf("pythonJSON(%#v) = %s, want %s", c.value, got, c.want)
		}
	}
}
