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

const transferXpub = "xpub661MyMwAqRbcEYSGagKuFUqExQV8d2eizDP5SamP9TcLeqAk9JsrNexcG7MDch4KFDn8q8MASAtJEQfviZUhf6FVHbir7V5wN9h8zrFNiQg"
const transferXpubTwo = "xpub661MyMwAqRbcEYSGagKuFUqExQV8d2eizDP5SamP9TcLeqAk9JsrNexcG7vovorzyLCiPg9afre6trjvEKGpwr9v4S2SwD4SsLW7HWiE5yG"

func transferServer(t *testing.T, content string) (*RPCServer, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, wallet.DEFAULT_WALLET)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := wallet.NewDefaultWalletManager(dir)
	if err := manager.(*wallet.DefaultWalletManager).Load(); err != nil {
		t.Fatal(err)
	}
	return NewRPCServer(settings.InitializeConfiguration(), &auth.DefaultAuthManager{}, blob.NewDefaultAuthManager(), nil, manager), path
}

func call(t *testing.T, server *RPCServer, method string, params map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	rec := httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("POST", "/", strings.NewReader(string(body))))
	var reply map[string]any
	json.Unmarshal(rec.Body.Bytes(), &reply)
	return reply
}

func TestWalletExportAndImportMoveAWallet(t *testing.T) {
	old, _ := transferServer(t, `{"name":"W","preferences":{"shared":{"ts":7,"value":{"following":["x"]}}},"accounts":[{"name":"a","public_key":"`+transferXpub+`","seed":"S","private_key":"P","encrypted":false,"address_generator":{"name":"deterministic-chain"}},{"name":"b","public_key":"`+transferXpubTwo+`","seed":"S2","private_key":"P2","encrypted":false,"address_generator":{"name":"deterministic-chain"}}]}`)
	exported := call(t, old, "wallet_export", map[string]any{})
	data, ok := exported["result"].(string)
	if !ok || !strings.Contains(data, "following") {
		t.Fatalf("export: %v", exported)
	}

	fresh, path := transferServer(t, `{"name":"W","preferences":{},"accounts":[{"name":"a","public_key":"`+transferXpub+`","seed":"S","private_key":"P","encrypted":false,"address_generator":{"name":"deterministic-chain"}}]}`)
	reply := call(t, fresh, "wallet_import", map[string]any{"data": data})
	result, _ := reply["result"].(map[string]any)
	if result["accounts_added"] != float64(1) || result["accounts_skipped"] != float64(1) || result["preferences_updated"] != float64(1) {
		t.Fatalf("import: %v", reply)
	}
	saved, _ := os.ReadFile(path)
	if !strings.Contains(string(saved), "following") || !strings.Contains(string(saved), xpubMarker) {
		t.Errorf("the file was not updated: %s", saved)
	}

	// Bad data is an error and the wallet stays as it was.
	if bad := call(t, fresh, "wallet_import", map[string]any{"data": "nope"}); bad["error"] == nil {
		t.Errorf("expected an error: %v", bad)
	}
	if missing := call(t, fresh, "wallet_import", map[string]any{}); missing["error"] == nil {
		t.Errorf("expected an error: %v", missing)
	}
	if other := call(t, fresh, "wallet_export", map[string]any{"wallet_id": "nope"}); other["error"] == nil {
		t.Errorf("expected an error: %v", other)
	}
}

const xpubMarker = transferXpubTwo
