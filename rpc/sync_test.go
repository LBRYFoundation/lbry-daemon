package rpc

import (
	"lbry/daemon/auth"
	"lbry/daemon/blob"
	"lbry/daemon/settings"
	"lbry/daemon/wallet"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixtures are lbrynet's own answers for a wallet made for the purpose: see wallet/testdata/sync.
func syncFixture(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "wallet", "testdata", "sync", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(content))
}

// syncServer is a daemon with the wallet file lbrynet wrote as its default wallet.
func syncServer(t *testing.T) (*RPCServer, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "wallets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, wallet.DEFAULT_WALLET)
	if err := os.WriteFile(path, []byte(syncFixture(t, "wallet_before")), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := wallet.NewDefaultWalletManager(dir)
	if err := manager.(*wallet.DefaultWalletManager).Load(); err != nil {
		t.Fatal(err)
	}
	return NewRPCServer(settings.InitializeConfiguration(), &auth.DefaultAuthManager{}, blob.NewMemoryBlobManager(), nil, manager), path
}

func syncErrorOf(reply map[string]any) string {
	failure, _ := reply["error"].(map[string]any)
	message, _ := failure["message"].(string)
	return message
}

func TestSyncHash(t *testing.T) {
	server, _ := syncServer(t)
	_, reply := callMethod(t, server, "sync_hash", `{}`)
	if reply["result"] != syncFixture(t, "hash_before.txt") {
		t.Errorf("sync_hash: %v, lbrynet gives %s", reply, syncFixture(t, "hash_before.txt"))
	}
	// Without params at all, like the app calls it.
	if _, reply := callMethod(t, server, "sync_hash", `null`); reply["result"] != syncFixture(t, "hash_before.txt") {
		t.Errorf("sync_hash without params: %v", reply)
	}
	if _, reply := callMethod(t, server, "sync_hash", `{"wallet_id":"default_wallet"}`); reply["result"] != syncFixture(t, "hash_before.txt") {
		t.Errorf("sync_hash with the wallet named: %v", reply)
	}
	if _, reply := callMethod(t, server, "sync_hash", `{"wallet_id":"missing"}`); syncErrorOf(reply) != "Wallet does not exist." {
		t.Errorf("sync_hash of a wallet that is not there: %v", reply)
	}

	// It follows the wallet.
	if _, reply := callMethod(t, server, "preference_set", `{"key":"theme","value":"light"}`); reply["error"] != nil {
		t.Fatalf("preference_set: %v", reply)
	}
	if _, reply := callMethod(t, server, "sync_hash", `{}`); reply["result"] == syncFixture(t, "hash_before.txt") || reply["result"] == nil {
		t.Errorf("sync_hash after a preference changed: %v", reply)
	}
}

func TestSyncHashOnANewComputer(t *testing.T) {
	server, _ := walletCreateServer(t)
	if _, reply := callMethod(t, server, "sync_hash", `{}`); syncErrorOf(reply) != "Wallet does not exist." {
		t.Errorf("sync_hash without a wallet: %v", reply)
	}
	if _, reply := callMethod(t, server, "sync_apply", `{"password":""}`); syncErrorOf(reply) != "Wallet does not exist." {
		t.Errorf("sync_apply without a wallet: %v", reply)
	}
}

func TestSyncApplyWithoutData(t *testing.T) {
	server, path := syncServer(t)
	before, _ := os.ReadFile(path)
	_, reply := callMethod(t, server, "sync_apply", `{"password":"hunter2"}`)
	result, _ := reply["result"].(map[string]any)
	if result["hash"] != syncFixture(t, "hash_before.txt") {
		t.Fatalf("sync_apply: %v", reply)
	}
	data, _ := result["data"].(string)
	if data == "" || data == syncFixture(t, "packed_before.txt") {
		t.Fatalf("data: %q", data)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("sync_apply without data wrote the wallet file")
	}

	// What comes out goes back in, here and into another daemon, and changes nothing.
	for _, target := range []*RPCServer{server, first(syncServer(t))} {
		_, reply := callMethod(t, target, "sync_apply", `{"password":"hunter2","data":"`+data+`","blocking":true}`)
		result, _ := reply["result"].(map[string]any)
		if result["hash"] != syncFixture(t, "hash_before.txt") {
			t.Errorf("applying the wallet's own data: %v", reply)
		}
	}
	// Null data is no data, as lbrynet takes it.
	if _, reply := callMethod(t, server, "sync_apply", `{"password":"hunter2","data":null}`); reply["error"] != nil {
		t.Errorf("sync_apply with null data: %v", reply)
	}
}

func first(server *RPCServer, _ string) *RPCServer { return server }

func TestSyncApplyLbrynetsData(t *testing.T) {
	server, _ := syncServer(t)
	// lbrynet's own packed wallet: the same wallet, so the hash stays.
	_, reply := callMethod(t, server, "sync_apply", `{"password":"hunter2","data":"`+syncFixture(t, "packed_before.txt")+`"}`)
	if result, _ := reply["result"].(map[string]any); result["hash"] != syncFixture(t, "hash_before.txt") {
		t.Fatalf("applying lbrynet's pack of the same wallet: %v", reply)
	}

	// Data from another device: lbrynet's hash after the same merge.
	_, reply = callMethod(t, server, "sync_apply", `{"password":"hunter2","data":"`+syncFixture(t, "incoming.txt")+`"}`)
	result, _ := reply["result"].(map[string]any)
	if result["hash"] != syncFixture(t, "hash_after.txt") {
		t.Fatalf("sync_apply: %v", reply)
	}
	if _, reply := callMethod(t, server, "sync_hash", `{}`); reply["result"] != syncFixture(t, "hash_after.txt") {
		t.Errorf("sync_hash after: %v", reply)
	}
	_, reply = callMethod(t, server, "account_list", `{}`)
	items, _ := reply["result"].(map[string]any)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("account_list after: %v", reply)
	}
	if name := items[0].(map[string]any)["name"]; name != "Renamed account" {
		t.Errorf("the account's name after: %v", name)
	}
	_, reply = callMethod(t, server, "preference_get", `{"key":"added"}`)
	if added, _ := reply["result"].(map[string]any)["added"].([]any); len(added) != 3 {
		t.Errorf("the preference the data added: %v", reply)
	}
}

func TestSyncApplyRefuses(t *testing.T) {
	server, path := syncServer(t)
	before, _ := os.ReadFile(path)
	incoming := syncFixture(t, "incoming.txt")
	cases := map[string]struct{ params, message string }{
		"no params":            {`null`, "Missing parameter 'password'."},
		"no password":          {`{"data":"` + incoming + `"}`, "Missing parameter 'password'."},
		"a wrong password":     {`{"password":"wrong","data":"` + incoming + `"}`, "Password is invalid."},
		"an empty password":    {`{"password":"","data":"` + incoming + `"}`, "Password is invalid."},
		"data that is text":    {`{"password":"hunter2","data":"hello"}`, "Password is invalid."},
		"data that is empty":   {`{"password":"hunter2","data":""}`, "Password is invalid."},
		"data of another kind": {`{"password":"hunter2","data":5}`, "Parameter 'data' must be a string."},
		"a missing wallet":     {`{"password":"hunter2","wallet_id":"missing"}`, "Wallet does not exist."},
	}
	for name, c := range cases {
		if _, reply := callMethod(t, server, "sync_apply", c.params); syncErrorOf(reply) != c.message {
			t.Errorf("%s: %v, want %q", name, reply, c.message)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("a refused sync_apply changed the wallet file")
	}
	if _, reply := callMethod(t, server, "sync_hash", `{}`); reply["result"] != syncFixture(t, "hash_before.txt") {
		t.Errorf("a refused sync_apply changed the wallet: %v", reply)
	}
}

func TestSyncOfALockedWallet(t *testing.T) {
	server, _ := syncServer(t)
	if _, reply := callMethod(t, server, "wallet_encrypt", `{"new_password":"secret"}`); reply["result"] != true {
		t.Fatalf("wallet_encrypt: %v", reply)
	}
	_, reply := callMethod(t, server, "sync_hash", `{}`)
	withPassword, _ := reply["result"].(string)
	if withPassword == "" || withPassword == syncFixture(t, "hash_before.txt") {
		t.Errorf("sync_hash of a wallet with a password: %v", reply)
	}
	if _, reply := callMethod(t, server, "wallet_lock", `{}`); reply["result"] != true {
		t.Fatalf("wallet_lock: %v", reply)
	}
	const locked = "Cannot sync a locked wallet: unlock it first."
	if _, reply := callMethod(t, server, "sync_hash", `{}`); syncErrorOf(reply) != locked {
		t.Errorf("sync_hash while locked: %v", reply)
	}
	if _, reply := callMethod(t, server, "sync_apply", `{"password":"hunter2"}`); syncErrorOf(reply) != locked {
		t.Errorf("sync_apply while locked: %v", reply)
	}
	if _, reply := callMethod(t, server, "sync_apply", `{"password":"hunter2","data":"`+syncFixture(t, "incoming.txt")+`"}`); syncErrorOf(reply) != locked {
		t.Errorf("sync_apply with data while locked: %v", reply)
	}
	if _, reply := callMethod(t, server, "wallet_unlock", `{"password":"secret"}`); reply["result"] != true {
		t.Fatalf("wallet_unlock: %v", reply)
	}
	if _, reply := callMethod(t, server, "sync_hash", `{}`); reply["result"] != withPassword {
		t.Errorf("sync_hash after unlocking: %v, want %s", reply, withPassword)
	}

	// The sync password is its own: the wallet keeps the one it has.
	if _, reply := callMethod(t, server, "sync_apply", `{"password":"hunter2","data":"`+syncFixture(t, "incoming.txt")+`"}`); reply["error"] != nil {
		t.Fatalf("sync_apply into a wallet with a password: %v", reply)
	}
	callMethod(t, server, "wallet_lock", `{}`)
	if _, reply := callMethod(t, server, "wallet_unlock", `{"password":"hunter2"}`); reply["result"] == true {
		t.Error("the sync password unlocks the wallet")
	}
	if _, reply := callMethod(t, server, "wallet_unlock", `{"password":"secret"}`); reply["result"] != true {
		t.Errorf("the wallet's password no longer unlocks it: %v", reply)
	}
}

func TestSyncApplyEncryptsAWalletThatIsToBeKeptEncrypted(t *testing.T) {
	server, path := syncServer(t)
	inFile := func() bool {
		content, _ := os.ReadFile(path)
		return strings.Contains(string(content), "abandon abandon")
	}
	// Off, or not a true value: nothing happens.
	for _, value := range []string{`false`, `"yes"`} {
		callMethod(t, server, "preference_set", `{"key":"encrypt-on-disk","value":`+value+`}`)
		if _, reply := callMethod(t, server, "sync_apply", `{"password":"hunter2"}`); reply["error"] != nil {
			t.Fatalf("sync_apply: %v", reply)
		}
		if !inFile() {
			t.Fatalf("the wallet was encrypted with encrypt-on-disk set to %s", value)
		}
	}

	callMethod(t, server, "preference_set", `{"key":"encrypt-on-disk","value":true}`)
	// The empty password cannot encrypt a wallet.
	if _, reply := callMethod(t, server, "sync_apply", `{"password":""}`); reply["error"] != nil || !inFile() {
		t.Fatalf("sync_apply with the empty password: %v, in the clear %v", reply, inFile())
	}
	_, reply := callMethod(t, server, "sync_apply", `{"password":"hunter2"}`)
	result, _ := reply["result"].(map[string]any)
	if result["hash"] == nil {
		t.Fatalf("sync_apply: %v", reply)
	}
	if inFile() {
		t.Error("the phrase is still in the file in the clear")
	}
	_, status := callMethod(t, server, "wallet_status", `{}`)
	if state, _ := status["result"].(map[string]any); state["is_encrypted"] != true || state["is_locked"] != false {
		t.Errorf("wallet_status after: %v", status)
	}
	// The hash given is that of the wallet as it now is, password and all.
	if _, reply := callMethod(t, server, "sync_hash", `{}`); reply["result"] != result["hash"] {
		t.Errorf("sync_hash %v, sync_apply gave %v", reply["result"], result["hash"])
	}
	callMethod(t, server, "wallet_lock", `{}`)
	if _, reply := callMethod(t, server, "wallet_unlock", `{"password":"hunter2"}`); reply["result"] != true {
		t.Errorf("the sync password does not unlock the wallet: %v", reply)
	}
}
