package rpc

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"lbry/daemon/auth"
	"lbry/daemon/blob"
	"lbry/daemon/settings"
	"lbry/daemon/wallet"
)

// purchaseOutput is the second output of a purchase of the claim, as lbry-sdk writes it: OP_RETURN and a push
// of 'P' and the claim's hash in a protobuf.
func purchaseOutput(claimID string) []byte {
	id, _ := hex.DecodeString(claimID)
	slices.Reverse(id)
	data := append([]byte{'P', 0x0a, 0x14}, id...)
	return append([]byte{0x6a, byte(len(data))}, data...)
}

func TestPurchaseList(t *testing.T) {
	first, second := strings.Repeat("ab", 20), strings.Repeat("cd", 20)
	seller := keyOf(t, historyXpubOther, 0, 0)
	hub := fundedHub(t)
	funding := fmt.Sprintf("%064x", 1) // the transaction that paid the wallet 10 LBC
	mine, change := keyOf(t, sendXpub, 0, 0), keyOf(t, sendXpub, 1, 0)
	// The wallet buys the first claim for 3 LBC, and later the second for 1.
	bought := hub.add(70, [][2]any{{funding, 0}}, []txOut{{3_00000000, payScript(seller)}, {0, purchaseOutput(first)}, {6_90000000, payScript(change)}}, mine, change)
	again := hub.add(71, [][2]any{{bought, 2}}, []txOut{{1_00000000, payScript(seller)}, {0, purchaseOutput(second)}, {5_80000000, payScript(change)}}, change)
	server := sendServer(t, hub, false)

	result := resultOf(t, historyCall(t, server, "purchase_list", map[string]any{}))
	items := result["items"].([]any)
	if len(items) != 2 || result["total_items"] != float64(2) {
		t.Fatalf("purchases %v", result)
	}
	newest, oldest := items[0].(map[string]any), items[1].(map[string]any)
	if newest["txid"] != again || newest["claim_id"] != second || newest["amount"] != "1.0" {
		t.Errorf("newest %v", newest)
	}
	if oldest["txid"] != bought || oldest["claim_id"] != first || oldest["amount"] != "3.0" || oldest["type"] != "purchase" ||
		oldest["address"] != seller.Address() || oldest["nout"] != float64(0) || oldest["height"] != float64(70) {
		t.Errorf("oldest %v", oldest)
	}

	only := resultOf(t, historyCall(t, server, "purchase_list", map[string]any{"claim_id": first}))["items"].([]any)
	if len(only) != 1 || only[0].(map[string]any)["txid"] != bought {
		t.Errorf("purchases of one claim %v", only)
	}
	paged := resultOf(t, historyCall(t, server, "purchase_list", map[string]any{"page": 2, "page_size": 1}))
	if got := paged["items"].([]any); len(got) != 1 || got[0].(map[string]any)["txid"] != bought || paged["total_pages"] != float64(2) {
		t.Errorf("second page %v", paged)
	}
}

func TestPurchaseListIsEmptyWithoutPurchasesAndWithoutAWallet(t *testing.T) {
	// A wallet that only received and sent.
	if items := resultOf(t, historyCall(t, sendServer(t, fundedHub(t), false), "purchase_list", map[string]any{}))["items"].([]any); len(items) != 0 {
		t.Errorf("purchases %v", items)
	}
	// No wallet at all: a new computer.
	server := NewRPCServer(settings.InitializeConfiguration(), &auth.DefaultAuthManager{}, blob.NewMemoryBlobManager(), nil, wallet.NewDefaultWalletManager(t.TempDir()))
	result := resultOf(t, historyCall(t, server, "purchase_list", map[string]any{"page_size": 5}))
	if items := result["items"].([]any); len(items) != 0 || result["page_size"] != float64(5) {
		t.Errorf("without a wallet: %v", result)
	}
}

func TestUtxoRelease(t *testing.T) {
	reply := historyCall(t, sendServer(t, fundedHub(t), false), "utxo_release", map[string]any{})
	if result, has := reply["result"]; !has || result != nil || reply["error"] != nil {
		t.Errorf("utxo_release: %v", reply)
	}
	if message := errorOf(historyCall(t, sendServer(t, fundedHub(t), false), "utxo_release", map[string]any{"wallet_id": "missing"})); !strings.Contains(message, "Wallet does not exist") {
		t.Errorf("a wallet that is not there: %q", message)
	}
}
