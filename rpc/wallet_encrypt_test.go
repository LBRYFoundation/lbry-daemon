package rpc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWalletEncryptAndDecrypt(t *testing.T) {
	server, dir := walletCreateServer(t)
	if _, reply := callMethod(t, server, "wallet_create", `{"wallet_id":"default_wallet","create_account":true}`); reply["result"] == nil {
		t.Fatalf("wallet_create: %v", reply)
	}
	_, reply := callMethod(t, server, "account_list", `{"show_seed":true}`)
	seed := reply["result"].(map[string]any)["items"].([]any)[0].(map[string]any)["seed"].(string)
	inFile := func() bool {
		content, _ := os.ReadFile(filepath.Join(dir, "default_wallet"))
		return strings.Contains(string(content), seed)
	}
	status := func() (encrypted, locked any) {
		_, reply := callMethod(t, server, "wallet_status", `{}`)
		result, _ := reply["result"].(map[string]any)
		return result["is_encrypted"], result["is_locked"]
	}
	if !inFile() {
		t.Fatal("the new wallet's phrase is not in its file")
	}

	if _, reply := callMethod(t, server, "wallet_encrypt", `{}`); reply["error"] == nil {
		t.Errorf("wallet_encrypt without a password: %v", reply)
	}
	if _, reply := callMethod(t, server, "wallet_encrypt", `{"new_password":""}`); reply["error"] == nil {
		t.Errorf("wallet_encrypt with an empty password: %v", reply)
	}
	if _, reply := callMethod(t, server, "wallet_encrypt", `{"new_password":"hunter2","wallet_id":"missing"}`); reply["error"] == nil {
		t.Errorf("wallet_encrypt of a wallet that is not there: %v", reply)
	}
	if !inFile() {
		t.Fatal("a refused wallet_encrypt changed the file")
	}

	if _, reply := callMethod(t, server, "wallet_encrypt", `{"new_password":"hunter2"}`); reply["result"] != true {
		t.Fatalf("wallet_encrypt: %v", reply)
	}
	if inFile() {
		t.Error("the phrase is still in the file in the clear")
	}
	if encrypted, locked := status(); encrypted != true || locked != false {
		t.Errorf("after wallet_encrypt: encrypted %v, locked %v", encrypted, locked)
	}

	if _, reply := callMethod(t, server, "wallet_lock", `{}`); reply["result"] != true {
		t.Fatalf("wallet_lock: %v", reply)
	}
	if _, reply := callMethod(t, server, "wallet_decrypt", `{}`); reply["error"] == nil {
		t.Errorf("wallet_decrypt of a locked wallet: %v", reply)
	}
	if _, reply := callMethod(t, server, "wallet_unlock", `{"password":"hunter2"}`); reply["result"] != true {
		t.Fatalf("wallet_unlock: %v", reply)
	}

	if _, reply := callMethod(t, server, "wallet_decrypt", `{}`); reply["result"] != true {
		t.Fatalf("wallet_decrypt: %v", reply)
	}
	if !inFile() {
		t.Error("the phrase is not back in the file")
	}
	if encrypted, locked := status(); encrypted != false || locked != false {
		t.Errorf("after wallet_decrypt: encrypted %v, locked %v", encrypted, locked)
	}
}

func TestWalletRemoveAndAdd(t *testing.T) {
	server, dir := walletCreateServer(t)
	if _, reply := callMethod(t, server, "wallet_create", `{"wallet_id":"second","create_account":true}`); reply["result"] == nil {
		t.Fatalf("wallet_create: %v", reply)
	}
	count := func() float64 {
		_, reply := callMethod(t, server, "wallet_list", `{}`)
		result, _ := reply["result"].(map[string]any)
		total, _ := result["total_items"].(float64)
		return total
	}
	if count() != 1 {
		t.Fatalf("wallets after create: %v", count())
	}
	if _, reply := callMethod(t, server, "wallet_add", `{"wallet_id":"second"}`); reply["error"] == nil {
		t.Errorf("wallet_add of a loaded wallet: %v", reply)
	}

	_, reply := callMethod(t, server, "wallet_remove", `{"wallet_id":"second"}`)
	removed, _ := reply["result"].(map[string]any)
	if removed["id"] != "second" || count() != 0 {
		t.Fatalf("wallet_remove: %v, wallets %v", reply, count())
	}
	if _, err := os.Stat(filepath.Join(dir, "second")); err != nil {
		t.Fatal("wallet_remove deleted the file")
	}

	_, reply = callMethod(t, server, "wallet_add", `{"wallet_id":"second"}`)
	added, _ := reply["result"].(map[string]any)
	if added["id"] != "second" || added["name"] != "Wallet" || count() != 1 {
		t.Fatalf("wallet_add: %v, wallets %v", reply, count())
	}

	for _, params := range []string{`{}`, `{"wallet_id":"missing"}`, `{"wallet_id":"../second"}`} {
		if _, reply := callMethod(t, server, "wallet_add", params); reply["error"] == nil {
			t.Errorf("wallet_add %s: %v", params, reply)
		}
	}
}
