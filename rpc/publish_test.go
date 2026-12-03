package rpc

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lbry/daemon/blob"
	"lbry/daemon/wallet"
)

func publishFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPublish(t *testing.T) {
	content := strings.Repeat("a video, more or less. ", 1000)

	t.Run("makes the stream, keeps its blobs and signs the claim", func(t *testing.T) {
		hub, server, channelID, key := walletWithChannelKey(t, t.TempDir())
		for _, account := range server.walletManager.Read(nil, wallet.DEFAULT_WALLET).Accounts {
			account.AddChannelKey(key)
		}
		blobs := &blob.MemoryBlobManager{Blobs: map[string][]byte{}}
		server.blobManager = blobs
		result := resultOf(t, historyCall(t, server, "publish", map[string]any{
			"name": "my-clip", "bid": "0.1", "file_path": publishFile(t, content), "title": "Clip", "description": "About",
			"tags": []any{"a"}, "languages": []any{"en"}, "channel_id": channelID, "license": "Public Domain",
		}))
		if len(hub.broadcasts) != 1 || hub.broadcasts[0] != result["hex"] {
			t.Fatalf("broadcast %v", hub.broadcasts)
		}
		output := result["outputs"].([]any)[0].(map[string]any)
		value := output["value"].(map[string]any)["source"].(map[string]any)
		if output["type"] != "claim" || output["value_type"] != "stream" || output["name"] != "my-clip" || value["media_type"] != "video/mp4" || value["name"] != "clip.mp4" {
			t.Fatalf("output %v", output)
		}

		// The claim holds the hash of a descriptor that is in the store, with the one blob of the file.
		outputs, _ := parseTxOutputs(result["hex"].(string))
		script, _ := parseClaimScript(outputs[0].Script)
		if claimValueType(script.ClaimData) != "stream" {
			t.Fatalf("claim data %x", script.ClaimData)
		}
		sdHash := value["sd_hash"].(string)
		if !strings.Contains(hex.EncodeToString(script.ClaimData), sdHash) {
			t.Error("the claim does not hold the descriptor's hash")
		}
		descriptor, has := blobs.Blobs[sdHash]
		if !has {
			t.Fatal("the descriptor was not kept")
		}
		parsed, err := blob.ParseDescriptor(descriptor)
		if err != nil || len(parsed.ContentBlobs()) != 1 {
			t.Fatalf("%v %v", err, parsed)
		}
		encrypted, has := blobs.Blobs[parsed.Blobs[0].BlobHash]
		if !has {
			t.Fatal("the blob was not kept")
		}
		plain, err := blob.DecryptBlob(encrypted, parsed.Key, parsed.Blobs[0].IV)
		if err != nil || !bytes.Equal(plain, []byte(content)) {
			t.Errorf("the file is not in the blob: %v", err)
		}

		// It is signed by the channel, over the first input of the transaction.
		first := result["inputs"].([]any)[0].(map[string]any)
		if !wallet.VerifyClaimSignature(first["txid"].(string), uint32(first["nout"].(float64)), key.PublicKey(), script.ClaimData) {
			t.Error("the signature does not verify")
		}
	})

	t.Run("a preview keeps nothing and sends nothing", func(t *testing.T) {
		hub, server, _ := walletWithChannel(t, t.TempDir())
		blobs := &blob.MemoryBlobManager{Blobs: map[string][]byte{}}
		server.blobManager = blobs
		resultOf(t, historyCall(t, server, "publish", map[string]any{"name": "clip", "bid": "0.1", "file_path": publishFile(t, content), "preview": true}))
		if len(hub.broadcasts) != 0 || len(blobs.Blobs) != 0 {
			t.Errorf("sent %v, kept %d blobs", hub.broadcasts, len(blobs.Blobs))
		}
	})

	t.Run("a refused transaction is an error", func(t *testing.T) {
		hub, server, _ := walletWithChannel(t, t.TempDir())
		blobs := &blob.MemoryBlobManager{Blobs: map[string][]byte{}}
		server.blobManager = blobs
		hub.reject = "no"
		if errorOf(historyCall(t, server, "publish", map[string]any{"name": "clip", "bid": "0.1", "file_path": publishFile(t, content)})) == "" {
			t.Error("expected an error")
		}
	})

	t.Run("refuses what it should, and keeps nothing", func(t *testing.T) {
		file := publishFile(t, content)
		for name, params := range map[string]map[string]any{
			"no name":       {"bid": "1", "file_path": file},
			"channel name":  {"name": "@x", "bid": "1", "file_path": file},
			"no file":       {"name": "clip", "bid": "1"},
			"missing file":  {"name": "clip", "bid": "1", "file_path": "/nonexistent/file"},
			"no bid":        {"name": "clip", "file_path": file},
			"a fee":         {"name": "clip", "bid": "1", "file_path": file, "fee_amount": "1"},
			"an update":     {"name": "clip", "bid": "1", "file_path": file, "claim_id": strings.Repeat("11", 20)},
			"other tongue":  {"name": "clip", "bid": "1", "file_path": file, "languages": []any{"fr"}},
			"not a channel": {"name": "clip", "bid": "1", "file_path": file, "channel_id": strings.Repeat("11", 20)},
			"name taken":    {"name": "@me", "bid": "1", "file_path": file},
		} {
			hub, server, _ := walletWithChannel(t, t.TempDir())
			blobs := &blob.MemoryBlobManager{Blobs: map[string][]byte{}}
			server.blobManager = blobs
			if params["name"] == "@x" {
				params["name"] = "@x"
			}
			if errorOf(historyCall(t, server, "publish", params)) == "" || len(hub.broadcasts) != 0 {
				t.Errorf("%s was accepted", name)
			}
			if len(blobs.Blobs) != 0 && name != "missing file" {
				t.Errorf("%s: %d blobs were kept", name, len(blobs.Blobs))
			}
		}
	})
}
