package rpc

import (
	"encoding/json"
	"lbry/daemon/auth"
	"lbry/daemon/blob"
	"lbry/daemon/settings"
	"lbry/daemon/wallet"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func walletCreateServer(t *testing.T) (*RPCServer, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "wallets")
	manager := wallet.NewDefaultWalletManager(dir)
	if err := manager.(*wallet.DefaultWalletManager).Load(); err != nil {
		t.Fatal(err)
	}
	return NewRPCServer(settings.InitializeConfiguration(), &auth.DefaultAuthManager{}, blob.NewMemoryBlobManager(), nil, manager), dir
}

func callMethod(t *testing.T, server *RPCServer, method string, params string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+params+`}`))
	rec := httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, req)
	var reply map[string]any
	json.Unmarshal(rec.Body.Bytes(), &reply)
	return rec.Code, reply
}

func TestWalletCreate(t *testing.T) {
	server, dir := walletCreateServer(t)

	// A new computer: no wallet yet.
	if _, reply := callMethod(t, server, "wallet_status", `{}`); reply["error"] == nil {
		t.Fatalf("wallet_status before: %v", reply)
	}

	code, reply := callMethod(t, server, "wallet_create", `{"wallet_id":"default_wallet","create_account":true}`)
	result, _ := reply["result"].(map[string]any)
	if code != 200 || result["id"] != "default_wallet" || result["name"] != "Wallet" {
		t.Fatalf("wallet_create: %d %v", code, reply)
	}
	if _, err := os.Stat(filepath.Join(dir, "default_wallet")); err != nil {
		t.Fatal(err)
	}

	_, reply = callMethod(t, server, "wallet_status", `{}`)
	status, _ := reply["result"].(map[string]any)
	if status["is_encrypted"] != false || status["is_locked"] != false {
		t.Errorf("wallet_status after: %v", reply)
	}
	_, reply = callMethod(t, server, "account_list", `{"show_seed":true}`)
	page, _ := reply["result"].(map[string]any)
	accounts, _ := page["items"].([]any)
	if len(accounts) != 1 {
		t.Fatalf("account_list: %v", reply)
	}
	account, _ := accounts[0].(map[string]any)
	if words, _ := account["seed"].(string); len(strings.Fields(words)) != 12 {
		t.Errorf("the account has no twelve word phrase: %v", account["seed"])
	}

	// Never a second time over the first.
	before, _ := os.ReadFile(filepath.Join(dir, "default_wallet"))
	code, reply = callMethod(t, server, "wallet_create", `{"wallet_id":"default_wallet","create_account":true}`)
	if reply["error"] == nil {
		t.Errorf("a second wallet_create: %d %v", code, reply)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "default_wallet"))
	if string(before) != string(after) {
		t.Error("the wallet file was written over")
	}
}

func TestWalletCreateWithoutAccountAndWithSingleKey(t *testing.T) {
	server, _ := walletCreateServer(t)
	if _, reply := callMethod(t, server, "wallet_create", `{"wallet_id":"empty"}`); reply["result"] == nil {
		t.Fatalf("wallet_create: %v", reply)
	}
	_, reply := callMethod(t, server, "account_list", `{"wallet_id":"empty"}`)
	page, _ := reply["result"].(map[string]any)
	if accounts, _ := page["items"].([]any); len(accounts) != 0 {
		t.Errorf("accounts of a wallet made without one: %v", reply)
	}

	if _, reply := callMethod(t, server, "wallet_create", `{"wallet_id":"single","create_account":true,"single_key":true}`); reply["result"] == nil {
		t.Fatalf("wallet_create: %v", reply)
	}
	_, reply = callMethod(t, server, "account_list", `{"wallet_id":"single"}`)
	page, _ = reply["result"].(map[string]any)
	accounts, _ := page["items"].([]any)
	if len(accounts) != 1 {
		t.Fatalf("account_list: %v", reply)
	}
	generator, _ := accounts[0].(map[string]any)["address_generator"].(map[string]any)
	if generator["name"] != "single-address" {
		t.Errorf("address generator: %v", generator)
	}
}

func TestWalletCreateRefusesBadParameters(t *testing.T) {
	server, dir := walletCreateServer(t)
	for _, params := range []string{
		`{}`,
		`{"wallet_id":"../outside"}`,
		`{"wallet_id":".hidden"}`,
		`{"wallet_id":"a/b"}`,
		`{"wallet_id":"w","create_account":"yes"}`,
		`{"wallet_id":"w","single_key":1}`,
	} {
		if _, reply := callMethod(t, server, "wallet_create", params); reply["error"] == nil {
			t.Errorf("%s: %v", params, reply)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(dir)); len(entries) != 0 {
		t.Errorf("something was written: %v", entries)
	}
}
