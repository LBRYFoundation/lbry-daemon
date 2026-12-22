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
