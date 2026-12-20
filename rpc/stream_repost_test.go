package rpc

import (
	"encoding/hex"
	"strings"
	"testing"

	"lbry/daemon/wallet"
)

func TestStreamRepost(t *testing.T) {
	target := "0102030405060708090a0b0c0d0e0f1011121314"
	exists := func(t *testing.T) {
		answerWith(t, map[string]any{"name": "original", "claim_id": target, "txid": strings.Repeat("00", 32), "nout": uint64(0)})
	}

	t.Run("reposts a claim", func(t *testing.T) {
		hub, server, _ := walletWithChannel(t, t.TempDir())
		exists(t)
		result := resultOf(t, historyCall(t, server, "stream_repost", map[string]any{"name": "mirror", "bid": "0.5", "claim_id": target, "title": "T"}))
		if len(hub.broadcasts) != 1 || hub.broadcasts[0] != result["hex"] {
			t.Fatalf("broadcast %v", hub.broadcasts)
		}
		output := result["outputs"].([]any)[0].(map[string]any)
		if output["type"] != "claim" || output["value_type"] != "repost" || output["name"] != "mirror" || output["amount"] != "0.5" {
			t.Fatalf("output %v", output)
		}
		outputs, _ := parseTxOutputs(result["hex"].(string))
		script, _ := parseClaimScript(outputs[0].Script)
		if script.ClaimData[0] != 0 || claimValueType(script.ClaimData) != "repost" {
			t.Errorf("claim data %x", script.ClaimData)
		}
		// The reposted id is written reversed.
		reversed := claimIDReversed(target)
		if !strings.Contains(hex.EncodeToString(script.ClaimData), "0a14"+reversed) {
			t.Errorf("claim data %x", script.ClaimData)
		}
	})

	t.Run("signed by a channel of the wallet", func(t *testing.T) {
		hub, server, channelID, key := walletWithChannelKey(t, t.TempDir())
		exists(t)
		// Without the key, it cannot.
		params := map[string]any{"name": "mirror", "bid": "0.5", "claim_id": target, "channel_id": channelID}
		if message := errorOf(historyCall(t, server, "stream_repost", params)); !strings.Contains(message, "does not have the key") {
			t.Fatalf("message %q", message)
		}
		for _, account := range server.walletManager.Read(nil, wallet.DEFAULT_WALLET).Accounts {
			account.AddChannelKey(key)
		}
		result := resultOf(t, historyCall(t, server, "stream_repost", params))
		if len(hub.broadcasts) != 1 {
			t.Fatalf("broadcast %v", hub.broadcasts)
		}
		outputs, _ := parseTxOutputs(result["hex"].(string))
		script, _ := parseClaimScript(outputs[0].Script)
		first := result["inputs"].([]any)[0].(map[string]any)
		if !wallet.VerifyClaimSignature(first["txid"].(string), uint32(first["nout"].(float64)), key.PublicKey(), script.ClaimData) {
			t.Error("the claim's signature does not verify against the transaction's first input")
		}
		// The channel's claim id is in it, as scripts write it.
		if got := hex.EncodeToString(script.ClaimData[1:21]); got != claimIDReversed(channelID) {
			t.Errorf("channel in the claim: %s", got)
		}
	})

	t.Run("refuses what it should", func(t *testing.T) {
		for name, params := range map[string]map[string]any{
			"no name":       {"bid": "1", "claim_id": target},
			"no claim":      {"name": "m", "bid": "1"},
			"no bid":        {"name": "m", "claim_id": target},
			"not a channel": {"name": "m", "bid": "1", "claim_id": target, "channel_id": strings.Repeat("11", 20)},
			"duplicate":     {"name": "@me", "bid": "1", "claim_id": target},
			"languages":     {"name": "m", "bid": "1", "claim_id": target, "languages": []any{"en"}},
		} {
			hub, server, _ := walletWithChannel(t, t.TempDir())
			exists(t)
			if errorOf(historyCall(t, server, "stream_repost", params)) == "" || len(hub.broadcasts) != 0 {
				t.Errorf("%s was accepted", name)
			}
		}
	})

	t.Run("a claim that does not exist is not reposted", func(t *testing.T) {
		hub, server, _ := walletWithChannel(t, t.TempDir())
		answerWith(t)
		if message := errorOf(historyCall(t, server, "stream_repost", map[string]any{"name": "m", "bid": "1", "claim_id": target})); !strings.Contains(message, "does not exist") || len(hub.broadcasts) != 0 {
			t.Errorf("%q", message)
		}
	})

	t.Run("allow_duplicate_name makes another with the same name", func(t *testing.T) {
		hub, server, _ := walletWithChannel(t, t.TempDir())
		exists(t)
		resultOf(t, historyCall(t, server, "stream_repost", map[string]any{"name": "@me", "bid": "1", "claim_id": target, "allow_duplicate_name": true}))
		if len(hub.broadcasts) != 1 {
			t.Errorf("broadcast %v", hub.broadcasts)
		}
	})
}

func claimIDReversed(id string) string {
	raw, _ := hex.DecodeString(id)
	return hex.EncodeToString(reverseBytes(raw))
}
