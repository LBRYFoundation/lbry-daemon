package wallet

import (
	"encoding/hex"
	"slices"
)

// Purchase is a payment the wallet made for a claim: lbry-sdk's purchase transaction, whose first output pays
// the seller and whose second holds the id of the claim that was bought.
type Purchase struct {
	TxID    string
	Height  int
	Amount  int64  // dewies paid to the seller
	Address string // the seller's
	ClaimID string // of the claim that was bought, as it is shown
}

// purchasedClaimID reads the claim id from the data output of a purchase: OP_RETURN, one push, and in it the
// byte 'P' and a protobuf whose field 1 is the claim's hash as scripts write it. It is "" for any other script.
func purchasedClaimID(script []byte) string {
	if len(script) < 2 || script[0] != 0x6a {
		return ""
	}
	var data []byte
	switch op := script[1]; {
	case op >= 1 && op <= 75:
		data = script[2:]
		if len(data) != int(op) {
			return ""
		}
	case op == 0x4c && len(script) >= 3:
		data = script[3:]
		if len(data) != int(script[2]) {
			return ""
		}
	default:
		return ""
	}
	if len(data) == 0 || data[0] != 'P' {
		return ""
	}
	fields, err := readFields(data[1:])
	if err != nil {
		return ""
	}
	for _, item := range fields {
		if item.number == 1 && len(item.value) == 20 {
			id := slices.Clone(item.value)
			slices.Reverse(id)
			return hex.EncodeToString(id)
		}
	}
	return ""
}

// Purchases are the purchases the wallet paid for, newest first: the transactions that spend one of the wallet's
// outputs and are laid out as a purchase.
func (ledger *Ledger) Purchases() []Purchase {
	purchases := []Purchase{}
	for _, tx := range ledger.Txs {
		if len(tx.SpentTxos) == 0 || len(tx.Outputs) < 2 {
			continue
		}
		claimID := purchasedClaimID(tx.Outputs[1].script)
		if claimID == "" {
			continue
		}
		payment := tx.Outputs[0]
		purchases = append(purchases, Purchase{
			TxID: tx.TxID, Height: tx.Height, Amount: payment.amount, Address: AddressOfScript(payment.script), ClaimID: claimID,
		})
	}
	return purchases
}
