package rpc

import (
	"encoding/hex"
	"lbry/daemon/wallet"
	"strings"
	"testing"
)

func answerWith(t *testing.T, items ...map[string]any) {
	t.Helper()
	previous := searchClaims
	searchClaims = func(any) ([]map[string]any, uint64, bool, error) { return items, uint64(len(items)), true, nil }
	t.Cleanup(func() { searchClaims = previous })
}

func resultOf(t *testing.T, reply map[string]any) map[string]any {
	t.Helper()
	result, ok := reply["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", reply)
	}
	return result
}

func errorOf(reply map[string]any) string {
	if e, ok := reply["error"].(map[string]any); ok {
		return e["message"].(string)
	}
	return ""
}

func TestSupportCreate(t *testing.T) {
	claimID := strings.Repeat("ab", 20)
	t.Run("holds the amount in a support at a wallet address", func(t *testing.T) {
		hub := fundedHub(t)
		answerWith(t, map[string]any{"name": "somefile", "claim_id": claimID, "txid": strings.Repeat("00", 32), "nout": uint64(0)})
		result := resultOf(t, historyCall(t, sendServer(t, hub, false), "support_create", map[string]any{"claim_id": claimID, "amount": "1.25"}))
		if len(hub.broadcasts) != 1 || hub.broadcasts[0] != result["hex"] {
			t.Fatalf("broadcast %v", hub.broadcasts)
		}
		output := result["outputs"].([]any)[0].(map[string]any)
		if output["type"] != "support" || output["claim_id"] != claimID || output["name"] != "somefile" || output["amount"] != "1.25" || output["is_tip"] != false {
			t.Errorf("output %v", output)
		}
		// It is held at the next receiving address, which is the second: the first has the funding.
		if output["address"] != keyOf(t, sendXpub, 0, 1).Address() {
			t.Errorf("address %v", output["address"])
		}
		if infos := result["support_info"].([]any); len(infos) != 1 || infos[0].(map[string]any)["claim_name"] != "somefile" {
			t.Errorf("support_info %v", infos)
		}
		// The script is the one a support has: the claim id is written reversed.
		raw, _ := hex.DecodeString(result["hex"].(string))
		reversed := make([]byte, 20)
		for i := range reversed {
			reversed[19-i] = 0xab
		}
		if !strings.Contains(hex.EncodeToString(raw), "b6"+"08"+hex.EncodeToString([]byte("somefile"))+"14"+hex.EncodeToString(reversed)+"6d75") {
			t.Error("the support script is not as expected")
		}
	})

	t.Run("a tip goes to the address that holds the claim", func(t *testing.T) {
		hub := fundedHub(t)
		owner := keyOf(t, historyXpubOther, 0, 5)
		claimTx := hub.add(60, [][2]any{{"cc" + strings.Repeat("00", 31), 0}}, []txOut{{1_00000000, payScript(owner)}})
		answerWith(t, map[string]any{"name": "somefile", "claim_id": claimID, "txid": claimTx, "nout": uint64(0)})
		result := resultOf(t, historyCall(t, sendServer(t, hub, false), "support_create", map[string]any{"claim_id": claimID, "amount": 0.5, "tip": true}))
		output := result["outputs"].([]any)[0].(map[string]any)
		if output["address"] != owner.Address() || output["is_tip"] != true {
			t.Errorf("output %v", output)
		}
	})

	t.Run("preview does not send it", func(t *testing.T) {
		hub := fundedHub(t)
		answerWith(t, map[string]any{"name": "x", "claim_id": claimID, "txid": strings.Repeat("00", 32), "nout": uint64(0)})
		resultOf(t, historyCall(t, sendServer(t, hub, false), "support_create", map[string]any{"claim_id": claimID, "amount": "1", "preview": true}))
		if len(hub.broadcasts) != 0 {
			t.Error("a preview was sent")
		}
	})

	t.Run("what cannot be done is an error and nothing is sent", func(t *testing.T) {
		hub := fundedHub(t)
		server := sendServer(t, hub, false)
		answerWith(t) // no claim
		if message := errorOf(historyCall(t, server, "support_create", map[string]any{"claim_id": claimID, "amount": "1"})); !strings.Contains(message, "does not exist") {
			t.Errorf("a claim that is not there: %q", message)
		}
		answerWith(t, map[string]any{"name": "x", "claim_id": claimID, "txid": strings.Repeat("00", 32), "nout": uint64(0)})
		for name, params := range map[string]map[string]any{
			"no claim id":     {"amount": "1"},
			"no amount":       {"claim_id": claimID},
			"too much":        {"claim_id": claimID, "amount": "99"},
			"a channel":       {"claim_id": claimID, "amount": "1", "channel_id": claimID},
			"unknown account": {"claim_id": claimID, "amount": "1", "account_id": "nope"},
			"a bad claim id":  {"claim_id": "zz", "amount": "1"},
		} {
			if reply := historyCall(t, server, "support_create", params); reply["error"] == nil {
				t.Errorf("%s: expected an error, got %v", name, reply)
			}
		}
		if len(hub.broadcasts) != 0 {
			t.Errorf("something was sent: %v", hub.broadcasts)
		}
	})
}

// A wallet with 10 LBC, a channel of 2, and a support of 1.
func walletWithClaims(t *testing.T) (*historyHub, *RPCServer, string, string) {
	t.Helper()
	hub := fundedHub(t)
	key := func(i uint32) *wallet.ExtendedPublicKey { return keyOf(t, sendXpub, 0, i) }
	funding := "00000000000000000000000000000000000000000000000000000000000000" + "01"
	channelTx := hub.add(60, [][2]any{{funding, 0}}, []txOut{{2_00000000, claimScriptFor(key(1), "@me", []byte{0, 0x12, 0x00})}}, key(1))
	supportedID := make([]byte, 20)
	supportedID[0] = 9
	supportTx := hub.add(61, [][2]any{{"dd" + strings.Repeat("00", 31), 0}}, []txOut{{1_00000000, supportScriptFor(key(2), "them", supportedID)}}, key(2))
	_ = supportTx
	server := sendServer(t, hub, false)
	channels := resultOf(t, historyCall(t, server, "txo_list", map[string]any{"type": "channel"}))["items"].([]any)
	if len(channels) != 1 {
		t.Fatalf("channels %v", channels)
	}
	return hub, server, channels[0].(map[string]any)["claim_id"].(string), channelTx
}

func TestAbandons(t *testing.T) {
	t.Run("a channel gives its amount back, less the fee", func(t *testing.T) {
		hub, server, channelID, _ := walletWithClaims(t)
		result := resultOf(t, historyCall(t, server, "channel_abandon", map[string]any{"claim_id": channelID}))
		if len(hub.broadcasts) != 1 || len(result["inputs"].([]any)) != 1 || result["total_input"] != "2.0" {
			t.Fatalf("%v, broadcast %v", result, hub.broadcasts)
		}
		outputs := result["outputs"].([]any)
		if len(outputs) != 1 || outputs[0].(map[string]any)["is_my_output"] != true || outputs[0].(map[string]any)["type"] != "payment" {
			t.Errorf("outputs %v", outputs)
		}
		if abandons := result["abandon_info"].([]any); len(abandons) != 1 || abandons[0].(map[string]any)["claim_name"] != "@me" {
			t.Errorf("abandon_info %v", abandons)
		}
		// What is left is the amount less the fee: more than 1.99, less than 2.
		if value := result["value"].(string); !strings.HasPrefix(value, "-0.000") {
			t.Errorf("value %v", value)
		}
	})

	t.Run("each command is for its own kind of claim", func(t *testing.T) {
		hub, server, channelID, _ := walletWithClaims(t)
		if message := errorOf(historyCall(t, server, "stream_abandon", map[string]any{"claim_id": channelID})); !strings.Contains(message, "No unspent stream") {
			t.Errorf("a channel is not a stream: %q", message)
		}
		if message := errorOf(historyCall(t, server, "channel_abandon", map[string]any{"claim_id": strings.Repeat("11", 20)})); !strings.Contains(message, "No unspent channel") {
			t.Errorf("a claim that is not there: %q", message)
		}
		if len(hub.broadcasts) != 0 {
			t.Errorf("something was sent: %v", hub.broadcasts)
		}
	})

	t.Run("a support can be abandoned by its claim or by its position", func(t *testing.T) {
		hub, server, _, _ := walletWithClaims(t)
		supports := resultOf(t, historyCall(t, server, "support_list", map[string]any{}))["items"].([]any)
		support := supports[0].(map[string]any)
		result := resultOf(t, historyCall(t, server, "support_abandon", map[string]any{"txid": support["txid"], "nout": support["nout"]}))
		if len(hub.broadcasts) != 1 || result["total_input"] != "1.0" {
			t.Fatalf("%v", result)
		}
		byClaim := resultOf(t, historyCall(t, server, "support_abandon", map[string]any{"claim_id": support["claim_id"], "preview": true}))
		if byClaim["total_input"] != "1.0" {
			t.Errorf("%v", byClaim)
		}
	})

	t.Run("the parameters are checked", func(t *testing.T) {
		hub, server, channelID, _ := walletWithClaims(t)
		for name, params := range map[string]map[string]any{
			"nothing named": {},
			"a txid alone":  {"txid": strings.Repeat("00", 32)},
			"keep":          {"claim_id": channelID, "keep": "1.0"},
		} {
			if reply := historyCall(t, server, "channel_abandon", params); reply["error"] == nil {
				t.Errorf("%s: expected an error, got %v", name, reply)
			}
		}
		if len(hub.broadcasts) != 0 {
			t.Errorf("something was sent: %v", hub.broadcasts)
		}
	})
}

func TestTxoSpendConsolidates(t *testing.T) {
	hub := &historyHub{history: map[string][]any{}, txs: map[string]string{}, times: map[int]float64{}}
	var keys []*wallet.ExtendedPublicKey
	for i := uint32(0); i < 4; i++ {
		key := keyOf(t, sendXpub, 0, i)
		keys = append(keys, key)
		hub.add(50+float64(i), [][2]any{{"ee" + strings.Repeat("00", 31), int(i)}}, []txOut{{1_00000000, payScript(key)}}, key)
	}
	server := sendServer(t, hub, false)

	results := historyCall(t, server, "txo_spend", map[string]any{"type": "other", "preview": true})["result"].([]any)
	if len(results) != 1 || len(hub.broadcasts) != 0 {
		t.Fatalf("%v, broadcast %v", results, hub.broadcasts)
	}
	preview := results[0].(map[string]any)
	if len(preview["inputs"].([]any)) != 4 || len(preview["outputs"].([]any)) != 1 || preview["total_input"] != "4.0" {
		t.Errorf("preview %v", preview)
	}

	sent := historyCall(t, server, "txo_spend", map[string]any{"type": "other"})["result"].([]any)
	if len(sent) != 1 || len(hub.broadcasts) != 1 || hub.broadcasts[0] != sent[0].(map[string]any)["hex"] {
		t.Fatalf("%v, broadcast %v", sent, hub.broadcasts)
	}
	if message := errorOf(historyCall(t, server, "txo_spend", map[string]any{"type": "support"})); !strings.Contains(message, "No outputs match") {
		t.Errorf("nothing to spend: %q", message)
	}
	if reply := historyCall(t, server, "txo_spend", map[string]any{"type": "banana"}); reply["error"] == nil {
		t.Error("an unknown type must be refused")
	}
}
