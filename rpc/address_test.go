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

// A hub where nothing has history, except what the test marks.
type usedHub struct{ used map[string]bool }

func (hub usedHub) Call(method string, params any) (any, error) {
	if hub.used[params.([]any)[0].(string)] {
		return []any{map[string]any{"tx_hash": "00", "height": 1.0}}, nil
	}
	return []any{}, nil
}

func (hub usedHub) CallMany(requests []wallet.HubRequest) ([]wallet.HubResponse, error) {
	responses := make([]wallet.HubResponse, len(requests))
	for i, request := range requests {
		result, err := hub.Call(request.Method, request.Params)
		responses[i] = wallet.HubResponse{Result: result, Err: err}
	}
	return responses, nil
}

const addressXpub = "xpub661MyMwAqRbcEYSGagKuFUqExQV8d2eizDP5SamP9TcLeqAk9JsrNexcG7MDch4KFDn8q8MASAtJEQfviZUhf6FVHbir7V5wN9h8zrFNiQg"
const addressXpubTwo = "xpub661MyMwAqRbcEYSGagKuFUqExQV8d2eizDP5SamP9TcLeqAk9JsrNexcG7vovorzyLCiPg9afre6trjvEKGpwr9v4S2SwD4SsLW7HWiE5yG"

func addressServer(t *testing.T, hub wallet.Hub) *RPCServer {
	t.Helper()
	dir := t.TempDir()
	content := `{"name":"W","preferences":{},"accounts":[` +
		`{"name":"a","public_key":"` + addressXpub + `","seed":"","private_key":"","encrypted":false},` +
		`{"name":"b","public_key":"` + addressXpubTwo + `","seed":"","private_key":"","encrypted":false}]}`
	if err := os.WriteFile(filepath.Join(dir, wallet.DEFAULT_WALLET), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := wallet.NewDefaultWalletManager(dir)
	if err := manager.(*wallet.DefaultWalletManager).Load(); err != nil {
		t.Fatal(err)
	}
	server := NewRPCServer(settings.InitializeConfiguration(), &auth.DefaultAuthManager{}, blob.NewDefaultAuthManager(), nil, manager)
	server.hub = hub
	return server
}

func rpcCall(t *testing.T, server *RPCServer, method string, params map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	rec := httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("POST", "/", strings.NewReader(string(body))))
	var reply map[string]any
	json.Unmarshal(rec.Body.Bytes(), &reply)
	return reply
}

func TestAddressMethods(t *testing.T) {
	first, _ := wallet.DeriveKeys(addressXpub, wallet.ReceivingChain, 0, 2)
	secondOfB, _ := wallet.DeriveKeys(addressXpubTwo, wallet.ReceivingChain, 0, 1)
	server := addressServer(t, usedHub{used: map[string]bool{first[0].ScriptHash(): true}})

	// The unused address of the default account is the second one, since the first has history.
	reply := rpcCall(t, server, "address_unused", map[string]any{})
	if reply["result"] != first[1].Address() {
		t.Errorf("address_unused: %v", reply)
	}
	listReply := rpcCall(t, server, "address_list", map[string]any{"page_size": 3})
	result, _ := listReply["result"].(map[string]any)
	items, _ := result["items"].([]any)
	if len(items) != 3 || result["page"] != float64(1) || result["page_size"] != float64(3) {
		t.Fatalf("address_list: %v", listReply)
	}
	firstItem := items[0].(map[string]any)
	if firstItem["address"] != first[0].Address() || firstItem["used_times"] != float64(1) || firstItem["chain"] != float64(0) || firstItem["pubkey"] == "" {
		t.Errorf("first item %v", firstItem)
	}
	// Account a: 21 receiving (past its used first address) and 6 change; account b: 20 and 6.
	if total := result["total_items"].(float64); total != 21+6+20+6 {
		t.Errorf("total_items %v", total)
	}

	filtered := rpcCall(t, server, "address_list", map[string]any{"address": secondOfB[0].Address()})
	if got := filtered["result"].(map[string]any)["items"].([]any); len(got) != 1 {
		t.Errorf("filter: %v", filtered)
	}

	if reply := rpcCall(t, server, "address_is_mine", map[string]any{"address": secondOfB[0].Address()}); reply["result"] != true {
		t.Errorf("is mine: %v", reply)
	}
	if reply := rpcCall(t, server, "address_is_mine", map[string]any{"address": "bNotMine"}); reply["result"] != false {
		t.Errorf("not mine: %v", reply)
	}
	for name, call := range map[string][2]any{
		"no address":      {"address_is_mine", map[string]any{}},
		"unknown account": {"address_unused", map[string]any{"account_id": "nope"}},
		"unknown wallet":  {"address_list", map[string]any{"wallet_id": "nope"}},
	} {
		if reply := rpcCall(t, server, call[0].(string), call[1].(map[string]any)); reply["error"] == nil {
			t.Errorf("%s: expected an error, got %v", name, reply)
		}
	}
}
