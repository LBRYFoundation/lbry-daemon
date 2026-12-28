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

// The master key of BIP32 test vector 1, with the version bytes LBRY uses (the same as Bitcoin's).
const (
	sendXpub = "xpub661MyMwAqRbcFtXgS5sYJABqqG9YLmC4Q1Rdap9gSE8NqtwybGhePY2gZ29ESFjqJoCu1Rupje8YtGqsefD265TMg7usUDFdp6W1EGMcet8"
	sendXprv = "xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi"
)

func sendServer(t *testing.T, hub wallet.Hub, encrypted bool) *RPCServer {
	t.Helper()
	return sendServerIn(t, t.TempDir(), hub, encrypted)
}

// sendServerIn is sendServer with its wallet in the directory, so that a test can read the file.
func sendServerIn(t *testing.T, dir string, hub wallet.Hub, encrypted bool) *RPCServer {
	t.Helper()
	content := `{"name":"W","preferences":{},"accounts":[{"name":"a","public_key":"` + sendXpub + `","private_key":"` + sendXprv +
		`","seed":"","encrypted":` + map[bool]string{true: "true", false: "false"}[encrypted] + `}]}`
	if err := os.WriteFile(filepath.Join(dir, wallet.DEFAULT_WALLET), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := wallet.NewDefaultWalletManager(dir)
	if err := manager.(*wallet.DefaultWalletManager).Load(); err != nil {
		t.Fatal(err)
	}
	server := NewRPCServer(settings.InitializeConfiguration(), &auth.DefaultAuthManager{}, blob.NewMemoryBlobManager(), nil, manager)
	server.hub = hub
	return server
}

func fundedHub(t *testing.T) *historyHub {
	t.Helper()
	hub := &historyHub{history: map[string][]any{}, txs: map[string]string{}, times: map[int]float64{}}
	key := keyOf(t, sendXpub, 0, 0)
	hub.add(50, [][2]any{{"ee" + strings.Repeat("00", 31), 0}}, []txOut{{10_00000000, payScript(key)}}, key)
	return hub
}

func TestWalletSend(t *testing.T) {
	to := keyOf(t, historyXpubOther, 0, 0).Address()

	t.Run("preview makes the transaction and does not send it", func(t *testing.T) {
		hub := fundedHub(t)
		reply := historyCall(t, sendServer(t, hub, false), "wallet_send", map[string]any{"amount": "1.5", "addresses": []string{to}, "preview": true})
		result, ok := reply["result"].(map[string]any)
		if !ok || len(hub.broadcasts) != 0 {
			t.Fatalf("%v, broadcast %v", reply, hub.broadcasts)
		}
		if result["hex"] == "" || len(result["txid"].(string)) != 64 || result["height"] != float64(-2) || result["confirmations"] != float64(0) {
			t.Errorf("result %v", result)
		}
		outputs := result["outputs"].([]any)
		if len(outputs) != 2 || outputs[0].(map[string]any)["address"] != to || outputs[0].(map[string]any)["amount"] != "1.5" ||
			outputs[0].(map[string]any)["is_my_output"] != false || outputs[1].(map[string]any)["is_my_output"] != true {
			t.Errorf("outputs %v", outputs)
		}
		if len(result["inputs"].([]any)) != 1 || result["total_input"] != "10.0" {
			t.Errorf("inputs %v", result)
		}
		// value is the change in the balance: the payment and the fee.
		if value := result["value"].(string); !strings.HasPrefix(value, "-1.5") || result["fee"] == "0.0" {
			t.Errorf("value %v fee %v", value, result["fee"])
		}
	})

	t.Run("sends it, and the amount can be a number", func(t *testing.T) {
		hub := fundedHub(t)
		reply := historyCall(t, sendServer(t, hub, false), "wallet_send", map[string]any{"amount": 2.25, "addresses": to})
		result, ok := reply["result"].(map[string]any)
		if !ok || len(hub.broadcasts) != 1 || hub.broadcasts[0] != result["hex"] {
			t.Fatalf("%v, broadcast %v", reply, hub.broadcasts)
		}
		if result["outputs"].([]any)[0].(map[string]any)["amount"] != "2.25" {
			t.Errorf("outputs %v", result["outputs"])
		}
	})

	t.Run("a wallet server that rejects it is an error", func(t *testing.T) {
		hub := fundedHub(t)
		hub.reject = "the transaction was rejected by network rules"
		reply := historyCall(t, sendServer(t, hub, false), "wallet_send", map[string]any{"amount": "1", "addresses": []string{to}})
		if reply["result"] != nil || reply["error"] == nil || !strings.Contains(reply["error"].(map[string]any)["message"].(string), "rejected") {
			t.Errorf("%v", reply)
		}
	})

	t.Run("a locked wallet is not spent from", func(t *testing.T) {
		hub := fundedHub(t)
		reply := historyCall(t, sendServer(t, hub, true), "wallet_send", map[string]any{"amount": "1", "addresses": []string{to}})
		if reply["error"] == nil || !strings.Contains(reply["error"].(map[string]any)["message"].(string), "locked") || len(hub.broadcasts) != 0 {
			t.Errorf("%v", reply)
		}
	})

	t.Run("what cannot be done is an error and nothing is sent", func(t *testing.T) {
		hub := fundedHub(t)
		server := sendServer(t, hub, false)
		for name, params := range map[string]map[string]any{
			"no amount":            {"addresses": []string{to}},
			"a bad amount":         {"amount": "lots", "addresses": []string{to}},
			"a negative amount":    {"amount": "-1", "addresses": []string{to}},
			"no addresses":         {"amount": "1"},
			"a bad address":        {"amount": "1", "addresses": []string{"nonsense"}},
			"more than there is":   {"amount": "11", "addresses": []string{to}},
			"an unknown account":   {"amount": "1", "addresses": []string{to}, "funding_account_ids": []string{"nope"}},
			"an unknown change":    {"amount": "1", "addresses": []string{to}, "change_account_id": "nope"},
			"an unknown wallet":    {"amount": "1", "addresses": []string{to}, "wallet_id": "nope"},
			"a number that is odd": {"amount": []string{"1"}, "addresses": []string{to}},
		} {
			if reply := historyCall(t, server, "wallet_send", params); reply["error"] == nil {
				t.Errorf("%s: expected an error, got %v", name, reply)
			}
		}
		if len(hub.broadcasts) != 0 {
			t.Errorf("something was sent: %v", hub.broadcasts)
		}
	})
}
