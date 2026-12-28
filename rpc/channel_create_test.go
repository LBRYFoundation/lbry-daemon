package rpc

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lbry/daemon/wallet"
)

func TestChannelCreate(t *testing.T) {
	params := map[string]any{"name": "@mine", "bid": "1.5", "title": "My channel", "description": "About it", "tags": []any{"a", "b"}, "email": "me@example.com"}

	t.Run("makes the claim, keeps the key in the wallet file and sends", func(t *testing.T) {
		dir := t.TempDir()
		hub := fundedHub(t)
		result := resultOf(t, historyCall(t, sendServerIn(t, dir, hub, false), "channel_create", params))
		if len(hub.broadcasts) != 1 || hub.broadcasts[0] != result["hex"] {
			t.Fatalf("broadcast %v", hub.broadcasts)
		}
		output := result["outputs"].([]any)[0].(map[string]any)
		if output["type"] != "claim" || output["value_type"] != "channel" || output["name"] != "@mine" || output["amount"] != "1.5" {
			t.Fatalf("output %v", output)
		}
		id, _ := output["claim_id"].(string)
		if len(id) != 40 || output["permanent_url"] != "lbry://@mine#"+id {
			t.Errorf("claim id %q, url %v", id, output["permanent_url"])
		}
		value := output["value"].(map[string]any)
		if value["title"] != "My channel" || value["email"] != "me@example.com" || len(value["tags"].([]any)) != 2 {
			t.Errorf("value %v", value)
		}
		if infos := result["claim_info"].([]any); len(infos) != 1 {
			t.Errorf("claim_info %v", infos)
		}

		// The key is in the file, under its address, and is the one whose public part is in the claim.
		file, err := os.ReadFile(filepath.Join(dir, wallet.DEFAULT_WALLET))
		if err != nil {
			t.Fatal(err)
		}
		address := value["public_key_id"].(string)
		if !strings.Contains(string(file), `"certificates"`) || !strings.Contains(string(file), address) || !strings.Contains(string(file), "BEGIN PRIVATE KEY") {
			t.Fatalf("the wallet file does not have the key:\n%s", file)
		}
		raw, _ := hex.DecodeString(result["hex"].(string))
		public, _ := hex.DecodeString(value["public_key"].(string))
		if !strings.Contains(hex.EncodeToString(raw), hex.EncodeToString(public)) {
			t.Error("the public key is not in the transaction")
		}
	})

	t.Run("a preview shows it and neither sends nor keeps a key", func(t *testing.T) {
		dir := t.TempDir()
		hub := fundedHub(t)
		withPreview := map[string]any{"preview": true}
		for k, v := range params {
			withPreview[k] = v
		}
		result := resultOf(t, historyCall(t, sendServerIn(t, dir, hub, false), "channel_create", withPreview))
		if len(hub.broadcasts) != 0 || result["hex"] == "" {
			t.Fatalf("broadcast %v", hub.broadcasts)
		}
		file, _ := os.ReadFile(filepath.Join(dir, wallet.DEFAULT_WALLET))
		if strings.Contains(string(file), "certificates") {
			t.Errorf("a key was kept:\n%s", file)
		}
	})

	t.Run("a transaction the wallet server refuses leaves no key", func(t *testing.T) {
		dir := t.TempDir()
		hub := fundedHub(t)
		hub.reject = "the mempool is full"
		reply := historyCall(t, sendServerIn(t, dir, hub, false), "channel_create", params)
		if !strings.Contains(errorOf(reply), "mempool is full") {
			t.Fatalf("%v", reply)
		}
		file, _ := os.ReadFile(filepath.Join(dir, wallet.DEFAULT_WALLET))
		if strings.Contains(string(file), "BEGIN PRIVATE KEY") {
			t.Errorf("a key was left:\n%s", file)
		}
	})

	t.Run("refuses what cannot be a channel", func(t *testing.T) {
		for name, change := range map[string]map[string]any{
			"no @":       {"name": "mine"},
			"no bid":     {"bid": nil},
			"zero bid":   {"bid": "0"},
			"languages":  {"languages": []any{"en"}},
			"bad tags":   {"tags": 5},
			"bad name":   {"name": "@a/b"},
			"no name":    {"name": nil},
			"empty name": {"name": "@"},
		} {
			hub := fundedHub(t)
			bad := map[string]any{}
			for k, v := range params {
				bad[k] = v
			}
			for k, v := range change {
				if v == nil {
					delete(bad, k)
				} else {
					bad[k] = v
				}
			}
			reply := historyCall(t, sendServer(t, hub, false), "channel_create", bad)
			if errorOf(reply) == "" || len(hub.broadcasts) != 0 {
				t.Errorf("%s: %v", name, reply)
			}
		}
	})

	t.Run("a bid the wallet cannot pay is an error", func(t *testing.T) {
		hub := fundedHub(t)
		big := map[string]any{"name": "@mine", "bid": "50"}
		if reply := historyCall(t, sendServer(t, hub, false), "channel_create", big); errorOf(reply) == "" || len(hub.broadcasts) != 0 {
			t.Errorf("%v", reply)
		}
	})
}

// A wallet with 10 LBC and a channel of 2 whose value is a real channel claim.
func walletWithChannel(t *testing.T, dir string) (*historyHub, *RPCServer, string) {
	t.Helper()
	hub, server, id, _ := walletWithChannelKey(t, dir)
	return hub, server, id
}

// walletWithChannelKey is the same, and also returns the key of the channel, which the wallet does not have.
func walletWithChannelKey(t *testing.T, dir string) (*historyHub, *RPCServer, string, *wallet.ChannelKey) {
	t.Helper()
	hub := fundedHub(t)
	key, err := wallet.NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	value, err := wallet.ChannelClaimValue(key.PublicKey(), wallet.ChannelDetails{Title: "Old", Description: "About", Tags: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	owner := keyOf(t, sendXpub, 0, 1)
	funding := "cc" + strings.Repeat("00", 31) // not the transaction that pays the wallet
	hub.add(60, [][2]any{{funding, 0}}, []txOut{{2_00000000, claimScriptFor(owner, "@me", value)}}, owner)
	server := sendServerIn(t, dir, hub, false)
	channels := resultOf(t, historyCall(t, server, "txo_list", map[string]any{"type": "channel"}))["items"].([]any)
	if len(channels) != 1 {
		t.Fatalf("channels %v", channels)
	}
	return hub, server, channels[0].(map[string]any)["claim_id"].(string), key
}

func TestChannelUpdate(t *testing.T) {
	t.Run("changes the named details, keeps the amount and spends the claim", func(t *testing.T) {
		hub, server, id := walletWithChannel(t, t.TempDir())
		result := resultOf(t, historyCall(t, server, "channel_update", map[string]any{"claim_id": id, "title": "New", "tags": []any{"b"}}))
		if len(hub.broadcasts) != 1 || hub.broadcasts[0] != result["hex"] {
			t.Fatalf("broadcast %v", hub.broadcasts)
		}
		output := result["outputs"].([]any)[0].(map[string]any)
		if output["type"] != "claim" || output["claim_id"] != id || output["name"] != "@me" || output["amount"] != "2.0" || output["value_type"] != "channel" {
			t.Fatalf("output %v", output)
		}
		if inputs := result["inputs"].([]any); len(inputs) != 2 || inputs[0].(map[string]any)["type"] != "claim" {
			t.Errorf("inputs %v", inputs)
		}
		if updates := result["claim_info"].([]any); len(updates) != 1 || updates[0].(map[string]any)["claim_name"] != "@me" {
			t.Errorf("claim_info %v", updates)
		}
		raw, _ := hex.DecodeString(result["hex"].(string))
		for _, want := range []string{"New", "About"} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("%q is not in the transaction", want)
			}
		}
		if strings.Contains(string(raw), "Old") {
			t.Error("the old title is still there")
		}
	})

	t.Run("a new bid changes the amount", func(t *testing.T) {
		hub, server, id := walletWithChannel(t, t.TempDir())
		result := resultOf(t, historyCall(t, server, "channel_update", map[string]any{"claim_id": id, "bid": "3"}))
		if output := result["outputs"].([]any)[0].(map[string]any); output["amount"] != "3.0" || len(hub.broadcasts) != 1 {
			t.Errorf("output %v", output)
		}
	})

	t.Run("a new signing key is kept in the wallet, and left out when the transaction is refused", func(t *testing.T) {
		dir := t.TempDir()
		hub, server, id := walletWithChannel(t, dir)
		hub.reject = "no"
		if errorOf(historyCall(t, server, "channel_update", map[string]any{"claim_id": id, "new_signing_key": true})) == "" {
			t.Fatal("expected an error")
		}
		if file, _ := os.ReadFile(filepath.Join(dir, wallet.DEFAULT_WALLET)); strings.Contains(string(file), "BEGIN PRIVATE KEY") {
			t.Errorf("a key was left:\n%s", file)
		}
		hub.reject = ""
		resultOf(t, historyCall(t, server, "channel_update", map[string]any{"claim_id": id, "new_signing_key": true}))
		if file, _ := os.ReadFile(filepath.Join(dir, wallet.DEFAULT_WALLET)); !strings.Contains(string(file), "BEGIN PRIVATE KEY") {
			t.Errorf("no key was kept:\n%s", file)
		}
	})

	t.Run("a preview sends nothing", func(t *testing.T) {
		hub, server, id := walletWithChannel(t, t.TempDir())
		resultOf(t, historyCall(t, server, "channel_update", map[string]any{"claim_id": id, "title": "x", "preview": true}))
		if len(hub.broadcasts) != 0 {
			t.Errorf("sent %v", hub.broadcasts)
		}
	})

	t.Run("refuses a claim that is not this wallet's channel, and what it cannot do", func(t *testing.T) {
		hub, server, id := walletWithChannel(t, t.TempDir())
		for name, params := range map[string]map[string]any{
			"no claim id":   {"title": "x"},
			"another claim": {"claim_id": strings.Repeat("11", 20), "title": "x"},
			"languages":     {"claim_id": id, "languages": []any{"en"}},
			"bad bid":       {"claim_id": id, "bid": "0"},
			"bad tags":      {"claim_id": id, "tags": 3},
		} {
			if errorOf(historyCall(t, server, "channel_update", params)) == "" {
				t.Errorf("%s was accepted", name)
			}
		}
		if len(hub.broadcasts) != 0 {
			t.Errorf("sent %v", hub.broadcasts)
		}
	})
}
