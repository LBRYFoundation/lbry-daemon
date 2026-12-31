package rpc

import (
	"bytes"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"lbry/daemon/blob"
	"lbry/daemon/wallet"
)

// walletWithStreams is a wallet with 10 LBC, the channel "@me" (and its key when asked for) and as many
// streams named "clip" as asked for, each signed by the channel when signed is set. It gives the ids of the
// streams.
func walletWithStreams(t *testing.T, count int, signed bool, withKey bool) (*historyHub, *RPCServer, []string, *wallet.ChannelKey, *blob.MemoryBlobManager) {
	t.Helper()
	hub := fundedHub(t)
	key, err := wallet.NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	channelValue, _ := wallet.ChannelClaimValue(key.PublicKey(), wallet.ChannelDetails{Title: "Me"})
	owner := keyOf(t, sendXpub, 0, 1)
	hub.add(60, [][2]any{{"cc" + strings.Repeat("00", 31), 0}}, []txOut{{2_00000000, claimScriptFor(owner, "@me", channelValue)}}, owner)

	value, err := wallet.StreamClaimValue(wallet.StreamDetails{
		Title: "Clip", Description: "About", Tags: []string{"a"}, License: "None", ReleaseTime: 1700000000,
		Source: wallet.StreamSource{FileHash: bytes.Repeat([]byte{1}, 48), Name: "old.mp4", Size: 1234, MediaType: "video/mp4", SDHash: bytes.Repeat([]byte{2}, 48)},
	})
	if err != nil {
		t.Fatal(err)
	}
	data := value
	if signed {
		probe := sendServerIn(t, t.TempDir(), hub, false)
		channels := resultOf(t, historyCall(t, probe, "txo_list", map[string]any{"type": "channel"}))["items"].([]any)
		channelID, _ := hex.DecodeString(channels[0].(map[string]any)["claim_id"].(string))
		slices.Reverse(channelID)
		data = append(append(append([]byte{1}, channelID...), make([]byte, 64)...), value[1:]...)
	}
	for i := 0; i < count; i++ {
		holder := keyOf(t, sendXpub, 0, uint32(2+i))
		funding := [][2]any{{hex.EncodeToString([]byte{0xe0 + byte(i)}) + strings.Repeat("00", 31), 0}}
		hub.add(float64(61+i), funding, []txOut{{1_00000000, claimScriptFor(holder, "clip", data)}}, holder)
	}
	server := sendServerIn(t, t.TempDir(), hub, false)
	blobs := &blob.MemoryBlobManager{Blobs: map[string][]byte{}}
	server.blobManager = blobs
	if withKey {
		for _, account := range server.walletManager.Read(nil, wallet.DEFAULT_WALLET).Accounts {
			account.AddChannelKey(key)
		}
	}
	var ids []string
	for _, item := range resultOf(t, historyCall(t, server, "txo_list", map[string]any{"type": "stream"}))["items"].([]any) {
		ids = append(ids, item.(map[string]any)["claim_id"].(string))
	}
	if len(ids) != count {
		t.Fatalf("streams %v", ids)
	}
	return hub, server, ids, key, blobs
}

// claimDataOf is the claim in a transaction's first output.
func claimDataOf(t *testing.T, rawHex string) []byte {
	t.Helper()
	outputs, err := parseTxOutputs(rawHex)
	if err != nil {
		t.Fatal(err)
	}
	script, err := parseClaimScript(outputs[0].Script)
	if err != nil {
		t.Fatal(err)
	}
	return script.ClaimData
}

func TestStreamCreate(t *testing.T) {
	content := strings.Repeat("a video, more or less. ", 1000)
	hub, server, _, _, blobs := walletWithStreams(t, 1, false, false)

	if message := errorOf(historyCall(t, server, "stream_create", map[string]any{"name": "clip", "bid": "0.1", "file_path": publishFile(t, content)})); !strings.Contains(message, "already have a claim") || len(hub.broadcasts) != 0 || len(blobs.Blobs) != 0 {
		t.Fatalf("a second stream on a name: %q", message)
	}
	result := resultOf(t, historyCall(t, server, "stream_create", map[string]any{"name": "other", "bid": "0.1", "file_path": publishFile(t, content), "title": "Other"}))
	output := result["outputs"].([]any)[0].(map[string]any)
	if len(hub.broadcasts) != 1 || output["value_type"] != "stream" || output["name"] != "other" || output["amount"] != "0.1" {
		t.Fatalf("output %v, broadcast %v", output, hub.broadcasts)
	}
	source, err := wallet.StreamSourceOf(claimDataOf(t, result["hex"].(string)))
	if err != nil || source.Name != "clip.mp4" || source.Size != uint64(len(content)) {
		t.Errorf("source %+v, %v", source, err)
	}
	if _, kept := blobs.Blobs[hex.EncodeToString(source.SDHash)]; !kept {
		t.Error("the descriptor was not kept")
	}
}

func TestStreamUpdate(t *testing.T) {
	content := strings.Repeat("another video. ", 1000)

	t.Run("changes the named details and keeps the file", func(t *testing.T) {
		hub, server, ids, _, blobs := walletWithStreams(t, 1, false, false)
		result := resultOf(t, historyCall(t, server, "stream_update", map[string]any{"claim_id": ids[0], "title": "New", "tags": []any{"b"}, "description": ""}))
		if len(hub.broadcasts) != 1 || hub.broadcasts[0] != result["hex"] || len(blobs.Blobs) != 0 {
			t.Fatalf("broadcast %v, blobs %d", hub.broadcasts, len(blobs.Blobs))
		}
		output := result["outputs"].([]any)[0].(map[string]any)
		if output["claim_id"] != ids[0] || output["name"] != "clip" || output["amount"] != "1.0" || output["value_type"] != "stream" {
			t.Fatalf("output %v", output)
		}
		if url, _ := output["permanent_url"].(string); url != "lbry://clip#"+ids[0] {
			t.Errorf("permanent_url %v", url)
		}
		if inputs := result["inputs"].([]any); inputs[0].(map[string]any)["type"] != "claim" {
			t.Errorf("inputs %v", inputs)
		}
		data := claimDataOf(t, result["hex"].(string))
		for _, want := range []string{"New", "None", "old.mp4"} {
			if !strings.Contains(string(data), want) {
				t.Errorf("%q is not in the claim", want)
			}
		}
		for _, gone := range []string{"Clip", "About"} {
			if strings.Contains(string(data), gone) {
				t.Errorf("%q is still in the claim", gone)
			}
		}
		source, _ := wallet.StreamSourceOf(data)
		if !bytes.Equal(source.SDHash, bytes.Repeat([]byte{2}, 48)) {
			t.Error("the file was changed")
		}
	})

	t.Run("a new file takes the place of the old one, and a new bid changes the amount", func(t *testing.T) {
		_, server, ids, _, blobs := walletWithStreams(t, 1, false, false)
		result := resultOf(t, historyCall(t, server, "stream_update", map[string]any{"claim_id": ids[0], "file_path": publishFile(t, content), "bid": "2"}))
		data := claimDataOf(t, result["hex"].(string))
		source, err := wallet.StreamSourceOf(data)
		if err != nil || source.Name != "clip.mp4" || source.Size != uint64(len(content)) {
			t.Fatalf("source %+v, %v", source, err)
		}
		if _, kept := blobs.Blobs[hex.EncodeToString(source.SDHash)]; !kept {
			t.Error("the new descriptor was not kept")
		}
		output := result["outputs"].([]any)[0].(map[string]any)
		if output["amount"] != "2.0" || output["value"].(map[string]any)["source"].(map[string]any)["sd_hash"] != hex.EncodeToString(source.SDHash) {
			t.Errorf("output %v", output)
		}
		if !strings.Contains(string(data), "Clip") {
			t.Error("the title was lost")
		}
	})

	t.Run("a preview keeps nothing and sends nothing", func(t *testing.T) {
		hub, server, ids, _, blobs := walletWithStreams(t, 1, false, false)
		resultOf(t, historyCall(t, server, "stream_update", map[string]any{"claim_id": ids[0], "file_path": publishFile(t, content), "preview": true}))
		if len(hub.broadcasts) != 0 || len(blobs.Blobs) != 0 {
			t.Errorf("sent %v, kept %d blobs", hub.broadcasts, len(blobs.Blobs))
		}
	})

	t.Run("a signed stream is signed again by its channel", func(t *testing.T) {
		_, server, ids, key, _ := walletWithStreams(t, 1, true, true)
		result := resultOf(t, historyCall(t, server, "stream_update", map[string]any{"claim_id": ids[0], "title": "New"}))
		first := result["inputs"].([]any)[0].(map[string]any)
		if !wallet.VerifyClaimSignature(first["txid"].(string), uint32(first["nout"].(float64)), key.PublicKey(), claimDataOf(t, result["hex"].(string))) {
			t.Error("the update's signature does not verify against the transaction's first input")
		}
	})

	t.Run("without the channel's key a signed stream is not updated, unless the channel is cleared", func(t *testing.T) {
		hub, server, ids, _, blobs := walletWithStreams(t, 1, true, false)
		params := map[string]any{"claim_id": ids[0], "file_path": publishFile(t, content)}
		if message := errorOf(historyCall(t, server, "stream_update", params)); !strings.Contains(message, "does not have the key") || len(hub.broadcasts) != 0 || len(blobs.Blobs) != 0 {
			t.Fatalf("message %q, broadcast %v, blobs %d", message, hub.broadcasts, len(blobs.Blobs))
		}
		params["clear_channel"] = true
		result := resultOf(t, historyCall(t, server, "stream_update", params))
		if data := claimDataOf(t, result["hex"].(string)); data[0] != 0 {
			t.Error("the claim is still signed")
		}
	})

	t.Run("refuses what it should, and keeps nothing", func(t *testing.T) {
		file := publishFile(t, content)
		for name, params := range map[string]map[string]any{
			"no claim id":     {"title": "New"},
			"not a stream":    {"claim_id": "channel", "title": "New"},
			"not there":       {"claim_id": strings.Repeat("11", 20), "title": "New"},
			"a fee":           {"claim_id": "clip", "fee_amount": "1", "file_path": file},
			"replace":         {"claim_id": "clip", "replace": true, "file_path": file},
			"other tongue":    {"claim_id": "clip", "languages": []any{"fr"}, "file_path": file},
			"a bid of none":   {"claim_id": "clip", "bid": "0", "file_path": file},
			"a bad address":   {"claim_id": "clip", "claim_address": "nowhere", "file_path": file},
			"not a channel":   {"claim_id": "clip", "channel_id": strings.Repeat("11", 20), "file_path": file},
			"a missing file":  {"claim_id": "clip", "file_path": "/nonexistent/file"},
			"tags not a list": {"claim_id": "clip", "tags": 7, "file_path": file},
		} {
			hub, server, ids, _, blobs := walletWithStreams(t, 1, false, false)
			switch params["claim_id"] {
			case "clip":
				params["claim_id"] = ids[0]
			case "channel":
				channels := resultOf(t, historyCall(t, server, "txo_list", map[string]any{"type": "channel"}))["items"].([]any)
				params["claim_id"] = channels[0].(map[string]any)["claim_id"]
			}
			if errorOf(historyCall(t, server, "stream_update", params)) == "" || len(hub.broadcasts) != 0 {
				t.Errorf("%s was accepted", name)
			}
			if len(blobs.Blobs) != 0 {
				t.Errorf("%s: %d blobs were kept", name, len(blobs.Blobs))
			}
		}
	})
}

func TestPublishMakesOrReplaces(t *testing.T) {
	content := strings.Repeat("a third video. ", 1000)

	t.Run("with one stream of the name, it is replaced", func(t *testing.T) {
		hub, server, ids, _, _ := walletWithStreams(t, 1, false, false)
		result := resultOf(t, historyCall(t, server, "publish", map[string]any{"name": "clip", "file_path": publishFile(t, content), "title": "Again"}))
		output := result["outputs"].([]any)[0].(map[string]any)
		if len(hub.broadcasts) != 1 || output["claim_id"] != ids[0] || output["claim_op"] != "update" || output["amount"] != "1.0" {
			t.Fatalf("output %v", output)
		}
		source, _ := wallet.StreamSourceOf(claimDataOf(t, result["hex"].(string)))
		if source.Size != uint64(len(content)) {
			t.Errorf("source %+v", source)
		}
	})

	t.Run("without a file, only the details change", func(t *testing.T) {
		_, server, ids, _, blobs := walletWithStreams(t, 1, false, false)
		result := resultOf(t, historyCall(t, server, "publish", map[string]any{"name": "clip", "title": "Again"}))
		if output := result["outputs"].([]any)[0].(map[string]any); output["claim_id"] != ids[0] || len(blobs.Blobs) != 0 {
			t.Fatalf("output %v, blobs %d", output, len(blobs.Blobs))
		}
	})

	t.Run("with no stream of the name, one is made", func(t *testing.T) {
		_, server, _, _, _ := walletWithStreams(t, 1, false, false)
		result := resultOf(t, historyCall(t, server, "publish", map[string]any{"name": "new", "bid": "0.1", "file_path": publishFile(t, content)}))
		if output := result["outputs"].([]any)[0].(map[string]any); output["claim_op"] != "create" || output["name"] != "new" {
			t.Fatalf("output %v", output)
		}
	})

	t.Run("with several, it says to use stream update", func(t *testing.T) {
		hub, server, _, _, blobs := walletWithStreams(t, 2, false, false)
		message := errorOf(historyCall(t, server, "publish", map[string]any{"name": "clip", "bid": "0.1", "file_path": publishFile(t, content)}))
		if !strings.Contains(message, "There are 2 claims for 'clip'") || len(hub.broadcasts) != 0 || len(blobs.Blobs) != 0 {
			t.Fatalf("message %q", message)
		}
		// allow_duplicate_name makes another all the same.
		result := resultOf(t, historyCall(t, server, "publish", map[string]any{"name": "clip", "bid": "0.1", "file_path": publishFile(t, content), "allow_duplicate_name": true}))
		if output := result["outputs"].([]any)[0].(map[string]any); output["claim_op"] != "create" {
			t.Fatalf("output %v", output)
		}
	})
}
