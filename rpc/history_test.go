package rpc

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

const historyXpub = "xpub661MyMwAqRbcEYSGagKuFUqExQV8d2eizDP5SamP9TcLeqAk9JsrNexcG7MDch4KFDn8q8MASAtJEQfviZUhf6FVHbir7V5wN9h8zrFNiQg"
const historyXpubOther = "xpub661MyMwAqRbcEYSGagKuFUqExQV8d2eizDP5SamP9TcLeqAk9JsrNexcG7vovorzyLCiPg9afre6trjvEKGpwr9v4S2SwD4SsLW7HWiE5yG"

type historyHub struct {
	history map[string][]any
	txs     map[string]string
	times   map[int]float64
	next    int

	broadcasts []string // transactions sent, as the raw hex
	reject     string   // when set, the answer to a broadcast is this error
}

func (hub *historyHub) CallMany(requests []wallet.HubRequest) ([]wallet.HubResponse, error) {
	out := make([]wallet.HubResponse, len(requests))
	for i, request := range requests {
		switch request.Method {
		case "blockchain.scripthash.get_history":
			entries := hub.history[request.Params.([]any)[0].(string)]
			if entries == nil {
				entries = []any{}
			}
			out[i].Result = entries
		case "blockchain.transaction.get_batch":
			reply := map[string]any{}
			for _, txid := range request.Params.([]any) {
				if raw, has := hub.txs[txid.(string)]; has {
					reply[txid.(string)] = []any{raw, map[string]any{}}
				}
			}
			out[i].Result = reply
		case "blockchain.headers.subscribe":
			out[i].Result = map[string]any{"block_height": 100.0, "timestamp": 1.0}
		case "blockchain.block.get_header":
			out[i].Result = map[string]any{"timestamp": hub.times[request.Params.([]any)[0].(int)]}
		case "blockchain.transaction.broadcast":
			if hub.reject != "" {
				out[i].Err = errors.New(hub.reject)
				break
			}
			raw := request.Params.([]any)[0].(string)
			hub.broadcasts = append(hub.broadcasts, raw)
			data, _ := hex.DecodeString(raw)
			first := sha256.Sum256(data)
			sum := sha256.Sum256(first[:])
			for a, b := 0, len(sum)-1; a < b; a, b = a+1, b-1 {
				sum[a], sum[b] = sum[b], sum[a]
			}
			out[i].Result = hex.EncodeToString(sum[:])
		default:
			out[i].Err = errors.New("unexpected " + request.Method)
		}
	}
	return out, nil
}

type txOut struct {
	amount uint64
	script []byte
}

func rawTx(inputs [][2]any, outputs []txOut) string {
	var b []byte
	b = append(b, 1, 0, 0, 0, byte(len(inputs)))
	for _, input := range inputs {
		hash, _ := hex.DecodeString(input[0].(string))
		for i := len(hash) - 1; i >= 0; i-- {
			b = append(b, hash[i])
		}
		index := make([]byte, 4)
		binary.LittleEndian.PutUint32(index, uint32(input[1].(int)))
		b = append(b, index...)
		b = append(b, 0, 0xff, 0xff, 0xff, 0xff)
	}
	b = append(b, byte(len(outputs)))
	for _, output := range outputs {
		amount := make([]byte, 8)
		binary.LittleEndian.PutUint64(amount, output.amount)
		b = append(b, amount...)
		// A compact size: a script of 253 bytes or more (a signed stream claim) takes three.
		if len(output.script) >= 0xfd {
			b = append(b, 0xfd, byte(len(output.script)), byte(len(output.script)>>8))
		} else {
			b = append(b, byte(len(output.script)))
		}
		b = append(b, output.script...)
	}
	return hex.EncodeToString(append(b, 0, 0, 0, 0))
}

func (hub *historyHub) add(height float64, inputs [][2]any, outputs []txOut, touches ...*wallet.ExtendedPublicKey) string {
	hub.next++
	txid := fmt.Sprintf("%064x", hub.next)
	hub.txs[txid] = rawTx(inputs, outputs)
	for _, key := range touches {
		hub.history[key.ScriptHash()] = append(hub.history[key.ScriptHash()], map[string]any{"tx_hash": txid, "height": height})
	}
	if height > 0 {
		hub.times[int(height)] = 1_700_000_000 + height
	}
	return txid
}

func payScript(key *wallet.ExtendedPublicKey) []byte {
	return append(append([]byte{0x76, 0xa9, 0x14}, key.Hash160()...), 0x88, 0xac)
}

func push(data []byte) []byte {
	if len(data) > 255 {
		// OP_PUSHDATA2: a signed stream claim is longer than one byte can count.
		return append([]byte{0x4d, byte(len(data)), byte(len(data) >> 8)}, data...)
	}
	if len(data) > 75 {
		return append([]byte{0x4c, byte(len(data))}, data...)
	}
	return append([]byte{byte(len(data))}, data...)
}

func claimScriptFor(key *wallet.ExtendedPublicKey, name string, data []byte) []byte {
	script := append([]byte{opClaimName}, push([]byte(name))...)
	script = append(script, push(data)...)
	return append(append(script, 0x6d, 0x75), payScript(key)...)
}

func updateScriptFor(key *wallet.ExtendedPublicKey, name string, claimID []byte, data []byte) []byte {
	script := append([]byte{opUpdateClaim}, push([]byte(name))...)
	script = append(script, push(claimID)...)
	script = append(script, push(data)...)
	return append(append(script, 0x6d, 0x6d), payScript(key)...)
}

func supportScriptFor(key *wallet.ExtendedPublicKey, name string, claimID []byte) []byte {
	script := append([]byte{opSupportClaim}, push([]byte(name))...)
	script = append(script, push(claimID)...)
	return append(append(script, 0x6d, 0x75), payScript(key)...)
}

func historyServer(t *testing.T, hub wallet.Hub) *RPCServer {
	t.Helper()
	dir := t.TempDir()
	content := `{"name":"W","preferences":{},"accounts":[{"name":"a","public_key":"` + historyXpub + `","seed":"","private_key":"","encrypted":false}]}`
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

func historyCall(t *testing.T, server *RPCServer, method string, params map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	rec := httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("POST", "/", strings.NewReader(string(body))))
	var reply map[string]any
	json.Unmarshal(rec.Body.Bytes(), &reply)
	return reply
}

func keyOf(t *testing.T, xpub string, chain uint32, index uint32) *wallet.ExtendedPublicKey {
	t.Helper()
	keys, err := wallet.DeriveKeys(xpub, chain, index, 1)
	if err != nil {
		t.Fatal(err)
	}
	return keys[0]
}

// The wallet is paid 10 LBC, makes a channel with 2 of it, supports a claim with 1, then updates the channel and
// abandons nothing; plus a tip arrives from someone else.
func TestWalletHistoryMethods(t *testing.T) {
	hub := &historyHub{history: map[string][]any{}, txs: map[string]string{}, times: map[int]float64{}}
	receive0, receive1, receive2 := keyOf(t, historyXpub, 0, 0), keyOf(t, historyXpub, 0, 1), keyOf(t, historyXpub, 0, 2)
	change0 := keyOf(t, historyXpub, 1, 0)
	other := keyOf(t, historyXpubOther, 0, 0)
	channelData := []byte{0, 0x12, 0x00} // unsigned, a channel (protobuf field 2)
	streamData := []byte{0, 0x0a, 0x00}  // unsigned, a stream (protobuf field 1)
	_ = streamData

	funding := hub.add(80, [][2]any{{"ee" + strings.Repeat("00", 31), 0}}, []txOut{{10_00000000, payScript(receive0)}}, receive0)
	// Makes the channel @me with 2 LBC, and 7.99 back as change, fee 0.01.
	makeChannel := hub.add(90, [][2]any{{funding, 0}}, []txOut{{2_00000000, claimScriptFor(receive1, "@me", channelData)}, {7_99000000, payScript(change0)}}, receive0, receive1, change0)
	// Supports a claim of someone else with 1 LBC from the change (not a tip: the wallet paid it).
	claimID := make([]byte, 20)
	claimID[19] = 7
	support := hub.add(95, [][2]any{{makeChannel, 1}}, []txOut{{1_00000000, supportScriptFor(receive2, "them", claimID)}, {6_98000000, payScript(keyOf(t, historyXpub, 1, 1))}}, change0, receive2, keyOf(t, historyXpub, 1, 1))
	// Someone tips the wallet's channel 0.5 LBC: a support at a wallet address, from an input that is not the wallet's.
	tip := hub.add(0, [][2]any{{"ab" + strings.Repeat("00", 31), 0}}, []txOut{{50_000000, supportScriptFor(keyOf(t, historyXpub, 0, 3), "@me", claimID)}, {1_00000000, payScript(other)}}, keyOf(t, historyXpub, 0, 3))
	server := historyServer(t, hub)

	items := func(reply map[string]any) []map[string]any {
		t.Helper()
		result, ok := reply["result"].(map[string]any)
		if !ok {
			t.Fatalf("no result: %v", reply)
		}
		var out []map[string]any
		for _, item := range result["items"].([]any) {
			out = append(out, item.(map[string]any))
		}
		return out
	}

	// txo_list: payments that are not spent. The change of the support transaction is the only one.
	payments := items(historyCall(t, server, "txo_list", map[string]any{"type": "other", "is_not_spent": true}))
	if len(payments) != 1 || payments[0]["amount"] != "6.98" || payments[0]["type"] != "payment" || payments[0]["is_my_input"] != true {
		t.Errorf("payments %v", payments)
	}
	if payments[0]["confirmations"] != float64(6) || payments[0]["timestamp"] != float64(1_700_000_095) {
		t.Errorf("confirmations or timestamp %v", payments[0])
	}

	channels := items(historyCall(t, server, "txo_list", map[string]any{"type": "channel"}))
	if len(channels) != 1 || channels[0]["name"] != "@me" || channels[0]["claim_op"] != "create" || channels[0]["value_type"] != "channel" || channels[0]["claim_id"] == "" {
		t.Errorf("channels %v", channels)
	}
	if streams := items(historyCall(t, server, "txo_list", map[string]any{"type": "stream"})); len(streams) != 0 {
		t.Errorf("streams %v", streams)
	}

	// support_list: unspent supports, newest first. The tip is in the mempool, so first.
	supports := items(historyCall(t, server, "support_list", map[string]any{}))
	if len(supports) != 2 || supports[0]["txid"] != tip || supports[0]["is_tip"] != true || supports[0]["confirmations"] != float64(0) ||
		supports[1]["txid"] != support || supports[1]["is_tip"] != false || supports[1]["amount"] != "1.0" {
		t.Errorf("supports %v", supports)
	}
	if got := items(historyCall(t, server, "txo_list", map[string]any{"txid": support})); len(got) != 2 {
		t.Errorf("by txid %v", got)
	}

	// transaction_list: four transactions, newest first, with the fee and the net value.
	transactions := items(historyCall(t, server, "transaction_list", map[string]any{}))
	if len(transactions) != 4 || transactions[0]["txid"] != tip || transactions[3]["txid"] != funding {
		t.Fatalf("transactions %v", transactions)
	}
	channelTx := transactions[2]
	if channelTx["value"] != "-0.01" || channelTx["fee"] != "0.01" || len(channelTx["claim_info"].([]any)) != 1 {
		t.Errorf("channel transaction %v", channelTx)
	}
	claimInfo := channelTx["claim_info"].([]any)[0].(map[string]any)
	if claimInfo["claim_name"] != "@me" || claimInfo["amount"] != "2.0" || claimInfo["balance_delta"] != "-2.0" || claimInfo["nout"] != float64(0) {
		t.Errorf("claim_info %v", claimInfo)
	}
	if tipTx := transactions[0]; tipTx["value"] != "0.5" || tipTx["fee"] != "0.0" || len(tipTx["support_info"].([]any)) != 1 || tipTx["support_info"].([]any)[0].(map[string]any)["is_tip"] != true {
		t.Errorf("tip transaction %v", tipTx)
	}
	if fundingTx := transactions[3]; fundingTx["value"] != "10.0" || len(fundingTx["claim_info"].([]any)) != 0 {
		t.Errorf("funding transaction %v", fundingTx)
	}

	// Paging and the answers that are not lists.
	page := historyCall(t, server, "transaction_list", map[string]any{"page": 2, "page_size": 3})["result"].(map[string]any)
	if len(page["items"].([]any)) != 1 || page["total_items"] != float64(4) || page["total_pages"] != float64(2) {
		t.Errorf("page %v", page)
	}
	if purchases := historyCall(t, server, "purchase_list", map[string]any{})["result"].(map[string]any); len(purchases["items"].([]any)) != 0 {
		t.Errorf("purchases %v", purchases)
	}
	for name, params := range map[string]map[string]any{
		"unknown type":       {"type": "banana"},
		"contradicting bool": {"is_spent": true, "is_not_spent": true},
		"unknown account":    {"account_id": "nope"},
	} {
		if reply := historyCall(t, server, "txo_list", params); reply["error"] == nil {
			t.Errorf("%s: expected an error, got %v", name, reply)
		}
	}
}

func TestAnUpdateIsNotAnAbandon(t *testing.T) {
	hub := &historyHub{history: map[string][]any{}, txs: map[string]string{}, times: map[int]float64{}}
	receive0, receive1, receive2 := keyOf(t, historyXpub, 0, 0), keyOf(t, historyXpub, 0, 1), keyOf(t, historyXpub, 0, 2)
	data := []byte{0, 0x12, 0x00}
	make1 := hub.add(10, [][2]any{{"ee" + strings.Repeat("00", 31), 0}}, []txOut{{3_00000000, claimScriptFor(receive0, "@me", data)}}, receive0)
	txHash, _ := hex.DecodeString(make1)
	claimID := ComputeClaimID(reverseBytes(txHash), 0) // in display order; a script holds it reversed
	// The update spends the claim and makes a new output of the same claim: an update. Then a second transaction
	// spends that and makes nothing of it: an abandon.
	update := hub.add(20, [][2]any{{make1, 0}}, []txOut{{3_00000000, updateScriptFor(receive1, "@me", reverseBytes(claimID), data)}}, receive0, receive1)
	abandon := hub.add(30, [][2]any{{update, 0}}, []txOut{{2_99000000, payScript(receive2)}}, receive1, receive2)
	server := historyServer(t, hub)

	result := historyCall(t, server, "transaction_list", map[string]any{})["result"].(map[string]any)["items"].([]any)
	byID := map[string]map[string]any{}
	for _, item := range result {
		byID[item.(map[string]any)["txid"].(string)] = item.(map[string]any)
	}
	if u := byID[update]; len(u["update_info"].([]any)) != 1 || len(u["abandon_info"].([]any)) != 0 || len(u["claim_info"].([]any)) != 0 {
		t.Errorf("update %v", u)
	}
	a := byID[abandon]
	if len(a["abandon_info"].([]any)) != 1 || a["abandon_info"].([]any)[0].(map[string]any)["claim_name"] != "@me" || a["fee"] != "0.01" || a["value"] != "-0.01" {
		t.Errorf("abandon %v", a)
	}
}
