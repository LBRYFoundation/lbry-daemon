package wallet

import (
	"encoding/hex"
	"errors"
	"fmt"
)

// TxOutput is an output of a transaction being built: what it pays and the script that says to whom.
type TxOutput = txOutput

// SupportOutput is an output that supports the claim with the id (in display order, 40 hex characters) with the
// amount, held at the address: OP_SUPPORT_CLAIM <name> <claim id> OP_2DROP OP_DROP followed by the payment script.
// A claim id is written in a script in the reverse of its display order.
func SupportOutput(amount int64, name string, claimID string, address string) (TxOutput, error) {
	if amount <= 0 {
		return TxOutput{}, errors.New("the amount must be more than zero")
	}
	id, err := hex.DecodeString(claimID)
	if err != nil || len(id) != 20 {
		return TxOutput{}, fmt.Errorf("%q is not a claim id", claimID)
	}
	if name == "" || len(name) > 255 {
		return TxOutput{}, errors.New("the claim name is not valid")
	}
	pay, err := ScriptForAddress(address)
	if err != nil {
		return TxOutput{}, err
	}
	for i, j := 0, len(id)-1; i < j; i, j = i+1, j-1 {
		id[i], id[j] = id[j], id[i]
	}
	script := append([]byte{opSupportClaim}, pushBytes([]byte(name))...)
	script = append(script, pushBytes(id)...)
	script = append(script, 0x6d, 0x75) // OP_2DROP OP_DROP
	return TxOutput{amount: amount, script: append(script, pay...)}, nil
}

// ReceivingAddress is the first receiving address of the account that has no history: where money for it is paid.
func ReceivingAddress(ledger *Ledger, account *Account) (string, error) {
	key, err := firstUnusedKey(ledger, account, ReceivingChain)
	if err != nil {
		return "", err
	}
	return key.Address(), nil
}

// OutputAddress is the address an output of a transaction on the chain pays to: where a tip to a claim goes.
func OutputAddress(hub Hub, txid string, index uint32) (string, error) {
	transactions, err := fetchTransactions(hub, []string{txid})
	if err != nil {
		return "", err
	}
	tx := transactions[txid]
	if int(index) >= len(tx.outputs) {
		return "", fmt.Errorf("the transaction %s has no output %d", txid, index)
	}
	address := AddressOfScript(tx.outputs[index].script)
	if address == "" {
		return "", errors.New("the output does not pay to an address")
	}
	return address, nil
}
