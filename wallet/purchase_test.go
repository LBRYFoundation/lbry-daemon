package wallet

import (
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

// purchaseData is the second output of a purchase of the claim, as lbry-sdk writes it.
func purchaseData(claimID string) []byte {
	id, _ := hex.DecodeString(claimID)
	slices.Reverse(id)
	data := append([]byte{'P', 0x0a, 0x14}, id...)
	return append([]byte{0x6a, byte(len(data))}, data...)
}

func TestPurchasedClaimID(t *testing.T) {
	claimID := "0102030405060708090a0b0c0d0e0f1011121314"
	if got := purchasedClaimID(purchaseData(claimID)); got != claimID {
		t.Errorf("claim id %q", got)
	}
	pay, _ := ScriptForAddress(AddressFromHash160(make([]byte, 20)))
	for name, script := range map[string][]byte{
		"a payment":           pay,
		"nothing":             nil,
		"other data":          append([]byte{0x6a, 0x04}, []byte("memo")...),
		"not the start byte":  append([]byte{0x6a, 0x17, 'Q', 0x0a, 0x14}, make([]byte, 20)...),
		"a short claim hash":  append([]byte{0x6a, 0x07, 'P', 0x0a, 0x04}, make([]byte, 4)...),
		"a push that is cut":  {0x6a, 0x17, 'P', 0x0a},
		"not a protobuf":      {0x6a, 0x03, 'P', 0xff, 0xff},
		"more after the push": append(purchaseData(claimID), 0x00),
	} {
		if got := purchasedClaimID(script); got != "" {
			t.Errorf("%s was read as a purchase of %s", name, got)
		}
	}
}

func TestLedgerPurchases(t *testing.T) {
	claimID := strings.Repeat("ab", 20)
	seller := AddressFromHash160(make([]byte, 20))
	pay, _ := ScriptForAddress(seller)
	mine := &Txo{TxID: "aa", Amount: 5}
	ledger := &Ledger{Txs: []*Tx{
		// A purchase the wallet paid for.
		{TxID: "bought", Height: 70, SpentTxos: []*Txo{mine}, Outputs: []txOutput{{amount: 3_00000000, script: pay}, {script: purchaseData(claimID)}, {amount: 1, script: pay}}},
		// Somebody else's purchase that pays the wallet: a sale, not a purchase.
		{TxID: "sold", Height: 69, Outputs: []txOutput{{amount: 1, script: pay}, {script: purchaseData(claimID)}}},
		// A payment of the wallet's with a memo.
		{TxID: "memo", Height: 68, SpentTxos: []*Txo{mine}, Outputs: []txOutput{{amount: 1, script: pay}, {script: append([]byte{0x6a, 0x04}, []byte("memo")...)}}},
		// The data is not the second output.
		{TxID: "elsewhere", Height: 67, SpentTxos: []*Txo{mine}, Outputs: []txOutput{{script: purchaseData(claimID)}, {amount: 1, script: pay}}},
	}}
	purchases := ledger.Purchases()
	if len(purchases) != 1 {
		t.Fatalf("purchases %+v", purchases)
	}
	if got := purchases[0]; got.TxID != "bought" || got.Height != 70 || got.Amount != 3_00000000 || got.Address != seller || got.ClaimID != claimID {
		t.Errorf("purchase %+v", got)
	}
}
