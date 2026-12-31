package rpc

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lbry/daemon/blob"
	"lbry/daemon/reflector"
	"lbry/daemon/stream"
	"lbry/daemon/wallet"
)

// storedFile makes a file of the size into a stream in the server's blob manager.
func storedFile(t *testing.T, server *RPCServer, name string, size int) *stream.Created {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	content := make([]byte, size)
	rand.Read(content)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := stream.CreateFromFile(path, func(hash string, data []byte, _ bool) error { return server.blobManager.Set(hash, data) }, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

// filesServer has a wallet, and two files: a video of three blobs the wallet has a claim on, named "clip", and
// a song of one blob nobody claims.
func filesServer(t *testing.T) (*RPCServer, *stream.Created, *stream.Created) {
	t.Helper()
	hub := fundedHub(t)
	unspent := &unspentHub{historyHub: hub, unspent: map[string][]any{}}
	server := sendServerIn(t, t.TempDir(), unspent, false)
	video := storedFile(t, server, "My Video.mp4", 2*(stream.MaxBlobSize-1)+1234)
	text := storedFile(t, server, "song.mp3", 100)

	sdHash, _ := hex.DecodeString(video.SDHash)
	value, err := wallet.StreamClaimValue(wallet.StreamDetails{
		Title:  "Clip",
		Source: wallet.StreamSource{FileHash: video.FileHash, Name: video.FileName, Size: uint64(video.Size), MediaType: video.MediaType, SDHash: sdHash},
	})
	if err != nil {
		t.Fatal(err)
	}
	holder := keyOf(t, sendXpub, 0, 2)
	txid := hub.add(61, [][2]any{{"e0" + strings.Repeat("00", 31), 0}}, []txOut{{1_00000000, claimScriptFor(holder, "clip", value)}}, holder)
	unspent.unspent[holder.ScriptHash()] = []any{map[string]any{"tx_hash": txid, "tx_pos": 0.0, "height": 61.0, "value": 1_00000000.0}}
	claims := resultOf(t, historyCall(t, server, "txo_list", map[string]any{"type": "stream"}))["items"].([]any)
	if len(claims) != 1 {
		t.Fatalf("stream claims %v", claims)
	}
	// What the wallet server knows of the claim.
	answerWith(t, map[string]any{
		"name": "clip", "claim_id": claims[0].(map[string]any)["claim_id"], "txid": txid, "nout": uint64(0), "height": uint64(61),
		"confirmations": uint64(10), "timestamp": uint64(1_700_000_061), "value_type": "stream",
		"value": map[string]any{"title": "Clip", "source": map[string]any{"sd_hash": video.SDHash}},
	})
	return server, video, text
}

func fileItems(t *testing.T, server *RPCServer, params map[string]any) []map[string]any {
	t.Helper()
	result := resultOf(t, historyCall(t, server, "file_list", params))
	items := []map[string]any{}
	for _, item := range result["items"].([]any) {
		items = append(items, item.(map[string]any))
	}
	return items
}

func sdHashes(items []map[string]any) []string {
	hashes := []string{}
	for _, item := range items {
		hashes = append(hashes, item["sd_hash"].(string))
	}
	return hashes
}

func TestFileList(t *testing.T) {
	server, video, text := filesServer(t)

	t.Run("lists the streams of the blob manager, with the claim of the wallet's own", func(t *testing.T) {
		items := fileItems(t, server, map[string]any{})
		if len(items) != 2 {
			t.Fatalf("files %v", items)
		}
		byHash := map[string]map[string]any{}
		for _, item := range items {
			byHash[item["sd_hash"].(string)] = item
		}
		got := byHash[video.SDHash]
		for field, want := range map[string]any{
			"completed": true, "status": "finished", "stopped": true, "blobs_in_stream": float64(3), "blobs_completed": float64(3),
			"blobs_remaining": float64(0), "stream_name": "My Video.mp4", "suggested_file_name": "My Video.mp4", "mime_type": "video/mp4",
			"claim_name": "clip", "nout": float64(0), "height": float64(61), "download_path": nil, "file_name": nil, "channel_name": nil,
			"streaming_url": "http://localhost:5280/stream/" + video.SDHash,
		} {
			if got[field] != want {
				t.Errorf("%s is %v, wanted %v", field, got[field], want)
			}
		}
		if claimID, _ := got["claim_id"].(string); len(claimID) != 40 {
			t.Errorf("claim_id %v", got["claim_id"])
		}
		if outpoint, _ := got["outpoint"].(string); outpoint != got["txid"].(string)+":0" {
			t.Errorf("outpoint %v of txid %v", got["outpoint"], got["txid"])
		}
		if metadata, _ := got["metadata"].(map[string]any); metadata["title"] != "Clip" {
			t.Errorf("metadata %v", got["metadata"])
		}
		if lower, upper := got["total_bytes_lower_bound"].(float64), got["total_bytes"].(float64); lower > float64(video.Size) || upper < float64(video.Size) {
			t.Errorf("the size is between %v and %v, the file is %d", lower, upper, video.Size)
		}
		if key, _ := got["key"].(string); len(key) != 32 {
			t.Errorf("key %v", got["key"])
		}
		// The file nobody claims is listed without a claim.
		if other := byHash[text.SDHash]; other["claim_id"] != nil || other["claim_name"] != nil || other["metadata"] != nil || other["mime_type"] != "audio/mpeg" {
			t.Errorf("the unclaimed file: %v", other)
		}
	})

	t.Run("filters by the fields of a file", func(t *testing.T) {
		for name, tc := range map[string]struct {
			params map[string]any
			want   []string
		}{
			"sd_hash":             {map[string]any{"sd_hash": text.SDHash}, []string{text.SDHash}},
			"claim_name":          {map[string]any{"claim_name": "clip"}, []string{video.SDHash}},
			"a number":            {map[string]any{"blobs_in_stream": 1}, []string{text.SDHash}},
			"a boolean":           {map[string]any{"completed": false}, []string{}},
			"greater than":        {map[string]any{"blobs_in_stream": 1, "comparison": "g"}, []string{video.SDHash}},
			"not equal":           {map[string]any{"stream_name": "song.mp3", "comparison": "ne"}, []string{video.SDHash}},
			"any of a list":       {map[string]any{"sd_hash": []string{text.SDHash, strings.Repeat("0", 96)}}, []string{text.SDHash}},
			"two filters":         {map[string]any{"status": "finished", "mime_type": "audio/mpeg"}, []string{text.SDHash}},
			"no file has a claim": {map[string]any{"claim_name": "nothing"}, []string{}},
		} {
			if got := sdHashes(fileItems(t, server, tc.params)); !slices.Equal(got, tc.want) {
				t.Errorf("%s: %v, wanted %v", name, got, tc.want)
			}
		}
	})

	t.Run("sorts, reverses and pages", func(t *testing.T) {
		sorted := sdHashes(fileItems(t, server, map[string]any{"sort": "blobs_in_stream"}))
		if !slices.Equal(sorted, []string{text.SDHash, video.SDHash}) {
			t.Errorf("by blobs_in_stream: %v", sorted)
		}
		reversed := sdHashes(fileItems(t, server, map[string]any{"sort": "blobs_in_stream", "reverse": true}))
		if !slices.Equal(reversed, []string{video.SDHash, text.SDHash}) {
			t.Errorf("reversed: %v", reversed)
		}
		page := resultOf(t, historyCall(t, server, "file_list", map[string]any{"sort": "blobs_in_stream", "page": 2, "page_size": 1}))
		if items := page["items"].([]any); len(items) != 1 || items[0].(map[string]any)["sd_hash"] != video.SDHash || page["total_items"] != float64(2) {
			t.Errorf("the second page: %v", page)
		}
	})

	t.Run("refuses what is not a field", func(t *testing.T) {
		for _, params := range []map[string]any{{"colour": "red"}, {"sort": "colour"}, {"comparison": "about"}} {
			if message := errorOf(historyCall(t, server, "file_list", params)); message == "" {
				t.Errorf("%v was not refused", params)
			}
		}
	})

	t.Run("a file with a blob missing is not complete", func(t *testing.T) {
		server, video, _ := filesServer(t)
		blobs := resultOf(t, historyCall(t, server, "blob_list", map[string]any{"sd_hash": video.SDHash}))["items"].([]any)
		server.blobManager.Delete(blobs[2].(string))
		items := fileItems(t, server, map[string]any{"sd_hash": video.SDHash})
		if len(items) != 1 || items[0]["completed"] != false || items[0]["status"] != "stopped" || items[0]["blobs_remaining"] != float64(1) || items[0]["blobs_completed"] != float64(2) {
			t.Errorf("the file: %v", items)
		}
	})

	t.Run("without the wallet server the files are listed without claims", func(t *testing.T) {
		server, video, _ := filesServer(t)
		server.hub = failingHub{}
		items := fileItems(t, server, map[string]any{"sd_hash": video.SDHash})
		if len(items) != 1 || items[0]["claim_id"] != nil {
			t.Errorf("the file: %v", items)
		}
	})
}

// unspentHub is the history hub that also answers what is unspent, which is how the wallet's claims are found.
type unspentHub struct {
	*historyHub
	unspent map[string][]any // script hash -> listunspent entries
}

func (hub *unspentHub) CallMany(requests []wallet.HubRequest) ([]wallet.HubResponse, error) {
	out := make([]wallet.HubResponse, len(requests))
	for i, request := range requests {
		if request.Method == "blockchain.scripthash.listunspent" {
			entries := hub.unspent[request.Params.([]any)[0].(string)]
			if entries == nil {
				entries = []any{}
			}
			out[i].Result = entries
			continue
		}
		one, err := hub.historyHub.CallMany([]wallet.HubRequest{request})
		if err != nil {
			return nil, err
		}
		out[i] = one[0]
	}
	return out, nil
}

// failingHub is a wallet server that does not answer.
type failingHub struct{}

func (failingHub) CallMany(requests []wallet.HubRequest) ([]wallet.HubResponse, error) {
	return nil, net.ErrClosed
}

func TestFileDelete(t *testing.T) {
	t.Run("removes the blobs of the one file the filters keep", func(t *testing.T) {
		server, video, text := filesServer(t)
		if result := historyCall(t, server, "file_delete", map[string]any{"claim_name": "clip", "delete_from_download_dir": true})["result"]; result != true {
			t.Fatalf("file_delete: %v", result)
		}
		if left := sdHashes(fileItems(t, server, map[string]any{})); !slices.Equal(left, []string{text.SDHash}) {
			t.Errorf("left %v", left)
		}
		// The text's two blobs are all that is left.
		if hashes := server.blobManager.List(); len(hashes) != 2 || server.blobManager.Has(video.SDHash) {
			t.Errorf("blobs left: %v", hashes)
		}
	})
	t.Run("several files need delete_all", func(t *testing.T) {
		server, _, _ := filesServer(t)
		if result := historyCall(t, server, "file_delete", map[string]any{})["result"]; result != false {
			t.Fatalf("file_delete of two files: %v", result)
		}
		if len(server.blobManager.List()) != 6 {
			t.Fatalf("blobs were removed: %v", server.blobManager.List())
		}
		if result := historyCall(t, server, "file_delete", map[string]any{"delete_all": true})["result"]; result != true {
			t.Fatalf("file_delete with delete_all: %v", result)
		}
		if len(server.blobManager.List()) != 0 {
			t.Errorf("blobs left: %v", server.blobManager.List())
		}
	})
	t.Run("no file is false", func(t *testing.T) {
		server, _, _ := filesServer(t)
		if result := historyCall(t, server, "file_delete", map[string]any{"sd_hash": strings.Repeat("0", 96)})["result"]; result != false {
			t.Errorf("file_delete: %v", result)
		}
	})
}

func TestFileSetStatus(t *testing.T) {
	server, video, _ := filesServer(t)
	for name, tc := range map[string]struct {
		params map[string]any
		result string
		refuse string
	}{
		"stop":               {map[string]any{"status": "stop", "sd_hash": video.SDHash}, "File was already stopped", ""},
		"start a whole file": {map[string]any{"status": "start", "sd_hash": video.SDHash}, "File is already complete", ""},
		"another status":     {map[string]any{"status": "pause", "sd_hash": video.SDHash}, "", `Status must be "start" or "stop".`},
		"no status":          {map[string]any{"sd_hash": video.SDHash}, "", "status"},
		"no such file":       {map[string]any{"status": "stop", "sd_hash": strings.Repeat("0", 96)}, "", "Unable to find a file"},
	} {
		reply := historyCall(t, server, "file_set_status", tc.params)
		if tc.refuse != "" {
			if message := errorOf(reply); !strings.Contains(message, tc.refuse) {
				t.Errorf("%s: %v", name, reply)
			}
		} else if reply["result"] != tc.result {
			t.Errorf("%s: %v", name, reply)
		}
	}
	// A file with a blob missing cannot be started: nothing downloads it.
	blobs := resultOf(t, historyCall(t, server, "blob_list", map[string]any{"sd_hash": video.SDHash}))["items"].([]any)
	server.blobManager.Delete(blobs[1].(string))
	if message := errorOf(historyCall(t, server, "file_set_status", map[string]any{"status": "start", "sd_hash": video.SDHash})); !strings.Contains(message, "does not download") {
		t.Errorf("start of a file with a blob missing: %q", message)
	}
}

func TestFileReflect(t *testing.T) {
	server, video, _ := filesServer(t)
	// A reflector of our own to send to.
	received := blob.NewMemoryBlobManager()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// The listener is left open: the reflector server keeps accepting on a closed one.
	go reflector.NewReflectorServer(received).Start(listener)

	reflected, isList := historyCall(t, server, "file_reflect", map[string]any{"sd_hash": video.SDHash, "reflector": listener.Addr().String()})["result"].([]any)
	if !isList || len(reflected) != 4 {
		t.Fatalf("reflected %v", reflected)
	}
	if hashes := received.List(); len(hashes) != 4 || !received.Has(video.SDHash) {
		t.Errorf("the reflector has %v", hashes)
	}
	// No file, nothing sent.
	none, isList := historyCall(t, server, "file_reflect", map[string]any{"sd_hash": strings.Repeat("0", 96), "reflector": listener.Addr().String()})["result"].([]any)
	if !isList || len(none) != 0 {
		t.Errorf("reflected for no file: %v", none)
	}
}

func TestBlobList(t *testing.T) {
	server, video, text := filesServer(t)
	list := func(params map[string]any) []string {
		t.Helper()
		hashes := []string{}
		for _, hash := range resultOf(t, historyCall(t, server, "blob_list", params))["items"].([]any) {
			hashes = append(hashes, hash.(string))
		}
		return hashes
	}
	all := list(map[string]any{"page_size": 50})
	if len(all) != 6 || !slices.IsSorted(all) {
		t.Fatalf("all blobs: %v", all)
	}
	ofVideo := list(map[string]any{"sd_hash": video.SDHash})
	if len(ofVideo) != 4 || ofVideo[0] != video.SDHash {
		t.Fatalf("blobs of the video: %v", ofVideo)
	}
	streamHash := fileItems(t, server, map[string]any{"sd_hash": text.SDHash})[0]["stream_hash"]
	if ofText := list(map[string]any{"stream_hash": streamHash}); len(ofText) != 2 || ofText[0] != text.SDHash {
		t.Errorf("blobs of the text by stream hash: %v", ofText)
	}
	if unknown := list(map[string]any{"sd_hash": strings.Repeat("0", 96)}); len(unknown) != 0 {
		t.Errorf("blobs of a stream that is not there: %v", unknown)
	}

	server.blobManager.Delete(ofVideo[2])
	if needed := list(map[string]any{"sd_hash": video.SDHash, "needed": true}); !slices.Equal(needed, []string{ofVideo[2]}) {
		t.Errorf("needed: %v", needed)
	}
	if finished := list(map[string]any{"sd_hash": video.SDHash, "finished": true}); !slices.Equal(finished, []string{ofVideo[0], ofVideo[1], ofVideo[3]}) {
		t.Errorf("finished: %v", finished)
	}
	page := resultOf(t, historyCall(t, server, "blob_list", map[string]any{"page": 2, "page_size": 2}))
	if items := page["items"].([]any); len(items) != 2 || page["total_items"] != float64(5) {
		t.Errorf("the second page: %v", page)
	}
	if message := errorOf(historyCall(t, server, "blob_list", map[string]any{"uri": "lbry://clip"})); !strings.Contains(message, "uri") {
		t.Errorf("uri: %q", message)
	}
}

func TestBlobDelete(t *testing.T) {
	server, video, text := filesServer(t)
	ofVideo := resultOf(t, historyCall(t, server, "blob_list", map[string]any{"sd_hash": video.SDHash}))["items"].([]any)

	// A content blob goes alone.
	content := ofVideo[1].(string)
	if result := historyCall(t, server, "blob_delete", map[string]any{"blob_hash": content})["result"]; result != "Deleted "+content {
		t.Fatalf("blob_delete: %v", result)
	}
	if server.blobManager.Has(content) || len(server.blobManager.List()) != 5 {
		t.Errorf("blobs left: %v", server.blobManager.List())
	}
	// A descriptor takes its stream with it.
	if result := historyCall(t, server, "blob_delete", map[string]any{"blob_hash": video.SDHash})["result"]; result != "Deleted "+video.SDHash {
		t.Fatalf("blob_delete of a descriptor: %v", result)
	}
	if left := sdHashes(fileItems(t, server, map[string]any{})); !slices.Equal(left, []string{text.SDHash}) || len(server.blobManager.List()) != 2 {
		t.Errorf("files left %v, blobs %v", left, server.blobManager.List())
	}
	// A blob that is not there is deleted too, as in lbry-sdk, and what is not a hash is said to be none.
	missing := strings.Repeat("0", 96)
	if result := historyCall(t, server, "blob_delete", map[string]any{"blob_hash": missing})["result"]; result != "Deleted "+missing {
		t.Errorf("blob_delete of a blob that is not there: %v", result)
	}
	if result := historyCall(t, server, "blob_delete", map[string]any{"blob_hash": "../wallet"})["result"]; result != "Invalid blob hash to delete '../wallet'" {
		t.Errorf("blob_delete of what is not a hash: %v", result)
	}
	if message := errorOf(historyCall(t, server, "blob_delete", map[string]any{})); !strings.Contains(message, "blob_hash") {
		t.Errorf("blob_delete of nothing: %q", message)
	}
}
