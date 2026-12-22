package wallet

import (
	"errors"
	"fmt"
	"testing"
)

// ledgerHub is a wallet server that knows some transactions, who they touch, and the chain.
type ledgerHub struct {
	history map[string][]map[string]any // script hash -> history entries
	txs     map[string]string
	tip     float64
	times   map[int]float64
	failOn  string
	next    int
}

func newLedgerHub() *ledgerHub {
	return &ledgerHub{history: map[string][]map[string]any{}, txs: map[string]string{}, times: map[int]float64{}, tip: 100}
}

func (hub *ledgerHub) CallMany(requests []HubRequest) ([]HubResponse, error) {
	responses := make([]HubResponse, len(requests))
	for i, request := range requests {
		if request.Method == hub.failOn {
			return nil, errors.New("hub down")
		}
		switch request.Method {
		case "blockchain.scripthash.get_history":
			entries := []any{}
			for _, entry := range hub.history[request.Params.([]any)[0].(string)] {
				entries = append(entries, entry)
			}
			responses[i].Result = entries
		case "blockchain.transaction.get_batch":
			reply := map[string]any{}
			for _, txid := range request.Params.([]any) {
				if raw, has := hub.txs[txid.(string)]; has {
					reply[txid.(string)] = []any{raw, map[string]any{}}
				}
			}
			responses[i].Result = reply
		case "blockchain.headers.subscribe":
			responses[i].Result = map[string]any{"block_height": hub.tip, "timestamp": 1.0}
		case "blockchain.block.get_header":
			height := request.Params.([]any)[0].(int)
			responses[i].Result = map[string]any{"timestamp": hub.times[height]}
		default:
			responses[i].Err = errors.New("unexpected method " + request.Method)
		}
	}
	return responses, nil
}

// add makes a transaction, records it in the history of every address it pays to or spends from, and returns its id.
func (hub *ledgerHub) add(height float64, inputs []outPoint, outputs []txOutput, touches ...*ExtendedPublicKey) string {
	hub.next++
	txid := fmt.Sprintf("%064x", hub.next)
	hub.txs[txid] = rawTransaction(inputs, outputs)
	for _, key := range touches {
		hub.history[key.ScriptHash()] = append(hub.history[key.ScriptHash()], map[string]any{"tx_hash": txid, "height": height})
	}
	if height > 0 {
		hub.times[int(height)] = 1_700_000_000 + height
	}
	return txid
}

func pay(key *ExtendedPublicKey, amount int64) txOutput {
	script := append([]byte{0x76, 0xa9, 0x14}, key.Hash160()...)
	return txOutput{amount: amount, script: append(script, 0x88, 0xac)}
}

func TestLedgerFollowsMoneyThroughTheWallet(t *testing.T) {
	account := ledgerAccount(t, publicKeyG)
	receive0 := keyAt(t, publicKeyG, ReceivingChain, 0)
	receive1 := keyAt(t, publicKeyG, ReceivingChain, 1)
	change0 := keyAt(t, publicKeyG, ChangeChain, 0)
	stranger := keyAt(t, publicKeyTwoReal, ReceivingChain, 0)

	hub := newLedgerHub()
	// Someone sends 10 to the wallet, in block 90.
	incoming := hub.add(90, []outPoint{{"ee" + fmt.Sprintf("%062x", 1), 0}}, []txOutput{pay(receive0, 10_00000000)}, receive0)
	// The wallet pays 3 to a stranger with 6.99 back as change and a 0.01 fee, in block 95, then it is spent again
	// in the mempool: 2 to receive1.
	spend := hub.add(95, []outPoint{{incoming, 0}}, []txOutput{pay(stranger, 3_00000000), pay(change0, 6_99000000)}, receive0, change0)
	mempool := hub.add(0, []outPoint{{spend, 1}}, []txOutput{pay(receive1, 6_98000000)}, change0, receive1)

	ledger, err := LoadLedger(hub, []*Account{account})
	if err != nil {
		t.Fatal(err)
	}
	if ledger.Tip != 100 || len(ledger.Txs) != 3 || len(ledger.Txos) != 3 {
		t.Fatalf("tip %d, %d txs, %d txos", ledger.Tip, len(ledger.Txs), len(ledger.Txos))
	}
	// Newest first: the one in the mempool, then block 95, then block 90.
	if ledger.Txs[0].TxID != mempool || ledger.Txs[1].TxID != spend || ledger.Txs[2].TxID != incoming {
		t.Errorf("order %s %s %s", ledger.Txs[0].TxID, ledger.Txs[1].TxID, ledger.Txs[2].TxID)
	}

	byID := map[string]*Txo{}
	for _, txo := range ledger.Txos {
		byID[fmt.Sprintf("%s:%d", txo.TxID, txo.Index)] = txo
	}
	first := byID[incoming+":0"]
	if !first.Spent || first.SpentBy != spend || first.MyInput || first.Amount != 10_00000000 || first.AccountID != account.ID {
		t.Errorf("incoming txo %+v", first)
	}
	change := byID[spend+":1"]
	if !change.Spent || change.SpentBy != mempool || !change.MyInput {
		t.Errorf("change txo %+v", change)
	}
	last := byID[mempool+":0"]
	if last.Spent || !last.MyInput || last.Height != 0 {
		t.Errorf("last txo %+v", last)
	}
	if _, strangers := byID[spend+":0"]; strangers {
		t.Error("an output paid to a stranger is not the wallet's")
	}

	// The fee is known for the transactions the wallet paid, from its own outputs.
	if !ledger.Txs[1].FeeKnown || ledger.Txs[1].Fee != 1_000000 {
		t.Errorf("fee %+v", ledger.Txs[1])
	}
	if ledger.Txs[2].FeeKnown {
		t.Error("the fee of money that came from elsewhere is not known")
	}

	if ledger.Confirmations(90) != 11 || ledger.Confirmations(0) != 0 || ledger.Confirmations(101) != 0 {
		t.Errorf("confirmations %d %d %d", ledger.Confirmations(90), ledger.Confirmations(0), ledger.Confirmations(101))
	}
	if ledger.Timestamp(95) != 1_700_000_095 || ledger.Timestamp(0) != 0 {
		t.Errorf("timestamps %d %d", ledger.Timestamp(95), ledger.Timestamp(0))
	}
}

func TestLedgerOfAnEmptyWallet(t *testing.T) {
	ledger, err := LoadLedger(newLedgerHub(), []*Account{ledgerAccount(t, publicKeyG)})
	if err != nil || len(ledger.Txs) != 0 || ledger.Tip != 100 {
		t.Errorf("%+v %v", ledger, err)
	}
}

func TestLedgerFailsWhenTheHubDoes(t *testing.T) {
	account := ledgerAccount(t, publicKeyG)
	hub := newLedgerHub()
	hub.add(90, nil, []txOutput{pay(keyAt(t, publicKeyG, ReceivingChain, 0), 1)}, keyAt(t, publicKeyG, ReceivingChain, 0))
	for _, method := range []string{"blockchain.scripthash.get_history", "blockchain.transaction.get_batch", "blockchain.headers.subscribe"} {
		hub.failOn = method
		if _, err := LoadLedger(hub, []*Account{account}); err == nil {
			t.Errorf("%s: expected an error", method)
		}
	}
}

func ledgerAccount(t *testing.T, xpub string) *Account {
	t.Helper()
	account := &Account{Name: "a", PublicKey: xpub}
	if err := account.CalculateID(); err != nil {
		t.Fatal(err)
	}
	return account
}
