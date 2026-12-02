package wallet

import (
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Txo is an output paid to one of the wallet's addresses, which is what lbry-sdk's txo_list lists.
type Txo struct {
	AccountID string
	TxID      string // hex, as the wallet server writes it
	Index     uint32
	Amount    int64  // dewies
	Address   string // the address holding it
	Script    []byte
	Height    int    // 0 or less while the transaction is not in a block
	Spent     bool   // an input of a transaction the wallet server knows spends it
	SpentBy   string // that transaction
	// MyInput is true when the transaction that created it spends one of the wallet's own outputs, so the wallet
	// paid for it (lbry-sdk's is_my_input).
	MyInput bool
}

// Tx is a transaction that touches the wallet.
type Tx struct {
	TxID      string
	Height    int
	Inputs    []outPoint
	Outputs   []txOutput
	Owned     []*Txo // its outputs paid to the wallet, in output order
	SpentTxos []*Txo // the wallet's outputs its inputs spend
	// Fee is what the transaction paid to the miners. It is only known when every input is one of the wallet's, so
	// that the amounts are known; FeeKnown says whether it is.
	Fee      int64
	FeeKnown bool
}

// Ledger is everything the wallet server knows about the wallet's transactions.
type Ledger struct {
	Tip        int           // height of the last block
	Txos       []*Txo        // newest first
	Txs        []*Tx         // newest first
	Timestamps map[int]int64 // block height -> unix time

	// Paths says which key of which account an address is, by its public key hash, and FirstUnused the index of the
	// first address of each chain of each account that has no history, which is where change and receipts go.
	Paths       map[string]KeyPath
	FirstUnused map[unusedKey]uint32
}

// KeyPath is where an address is in an account: the chain (receiving or change) and the index on it.
type KeyPath struct {
	Account *Account
	Chain   uint32
	Index   uint32
}

type unusedKey struct {
	accountID string
	chain     uint32
}

// Confirmations of something at a height: 0 while it is not in a block.
func (ledger *Ledger) Confirmations(height int) int {
	if height <= 0 || ledger.Tip < height {
		return 0
	}
	return ledger.Tip - height + 1
}

// historyEntry is a transaction in an address's history.
type historyEntry struct {
	txid   string
	height int
}

// LoadLedger reads the wallet's history from the hub: the history of each address up to the gap past the last used
// one, every transaction in it, and the height of the chain and the time of the blocks involved. It only needs
// public keys, so it works on a locked wallet, and a hub failure is an error, never a shorter history.
func LoadLedger(hub Hub, accounts []*Account) (*Ledger, error) {
	type scan struct {
		hashes      [][]byte
		entries     []historyEntry
		firstUnused int
		err         error
	}
	scans := make([]scan, len(accounts)*2)
	var wg sync.WaitGroup
	for i := range accounts {
		for chain := uint32(0); chain < 2; chain++ {
			wg.Add(1)
			go func(slot int, account *Account, chain uint32) {
				defer wg.Done()
				scans[slot].hashes, scans[slot].entries, scans[slot].firstUnused, scans[slot].err = scanHistory(hub, account, chain)
			}(i*2+int(chain), accounts[i], chain)
		}
	}
	wg.Wait()

	owner := map[string]string{} // public key hash -> account id
	heights := map[string]int{}
	var txids []string
	for slot, result := range scans {
		if result.err != nil {
			return nil, result.err
		}
		for _, hash := range result.hashes {
			owner[string(hash)] = accounts[slot/2].ID
		}
		for _, entry := range result.entries {
			if previous, seen := heights[entry.txid]; !seen {
				txids = append(txids, entry.txid)
				heights[entry.txid] = entry.height
			} else if previous <= 0 && entry.height > 0 {
				heights[entry.txid] = entry.height
			}
		}
	}

	ledger := &Ledger{Timestamps: map[int]int64{}, Paths: map[string]KeyPath{}, FirstUnused: map[unusedKey]uint32{}}
	for slot, result := range scans {
		account, chain := accounts[slot/2], uint32(slot%2)
		for index, hash := range result.hashes {
			ledger.Paths[string(hash)] = KeyPath{account, chain, uint32(index)}
		}
		ledger.FirstUnused[unusedKey{account.ID, chain}] = uint32(result.firstUnused)
	}
	if err := ledger.loadChain(hub, heights); err != nil {
		return nil, err
	}
	if len(txids) == 0 {
		return ledger, nil
	}
	transactions, err := fetchTransactions(hub, txids)
	if err != nil {
		return nil, err
	}

	byPoint := map[outPoint]*Txo{}
	for _, txid := range txids {
		parsed := transactions[txid]
		tx := &Tx{TxID: txid, Height: heights[txid], Inputs: parsed.inputs, Outputs: parsed.outputs}
		for index, output := range parsed.outputs {
			accountID, mine := owner[string(output.hash160())]
			if !mine {
				continue
			}
			address := base58CheckEncode(append([]byte{pubkeyAddressPrefix}, output.hash160()...))
			txo := &Txo{AccountID: accountID, TxID: txid, Index: uint32(index), Amount: output.amount, Address: address, Script: output.script, Height: tx.Height}
			byPoint[outPoint{txid, uint32(index)}] = txo
			tx.Owned = append(tx.Owned, txo)
			ledger.Txos = append(ledger.Txos, txo)
		}
		ledger.Txs = append(ledger.Txs, tx)
	}
	for _, tx := range ledger.Txs {
		var inputTotal, outputTotal int64
		for _, input := range tx.Inputs {
			if txo, mine := byPoint[input]; mine {
				txo.Spent, txo.SpentBy = true, tx.TxID
				tx.SpentTxos = append(tx.SpentTxos, txo)
				inputTotal += txo.Amount
			}
		}
		for _, output := range tx.Outputs {
			outputTotal += output.amount
		}
		if len(tx.Inputs) > 0 && len(tx.SpentTxos) == len(tx.Inputs) {
			tx.Fee, tx.FeeKnown = inputTotal-outputTotal, true
		}
		for _, txo := range tx.Owned {
			txo.MyInput = len(tx.SpentTxos) > 0
		}
	}

	// Newest first: not yet in a block, then by height, then by id so the order is the same every time.
	newer := func(a, b int) bool {
		if (a <= 0) != (b <= 0) {
			return a <= 0
		}
		return a > b
	}
	sort.SliceStable(ledger.Txs, func(i, j int) bool {
		if ledger.Txs[i].Height != ledger.Txs[j].Height {
			return newer(ledger.Txs[i].Height, ledger.Txs[j].Height)
		}
		return ledger.Txs[i].TxID < ledger.Txs[j].TxID
	})
	sort.SliceStable(ledger.Txos, func(i, j int) bool {
		if ledger.Txos[i].Height != ledger.Txos[j].Height {
			return newer(ledger.Txos[i].Height, ledger.Txos[j].Height)
		}
		if ledger.Txos[i].TxID != ledger.Txos[j].TxID {
			return ledger.Txos[i].TxID < ledger.Txos[j].TxID
		}
		return ledger.Txos[i].Index < ledger.Txos[j].Index
	})
	return ledger, nil
}

// loadChain reads the height of the chain and the time of every block the wallet has a transaction in.
func (ledger *Ledger) loadChain(hub Hub, heights map[string]int) error {
	wanted := map[int]bool{}
	for _, height := range heights {
		if height > 0 {
			wanted[height] = true
		}
	}
	requests := []HubRequest{{"blockchain.headers.subscribe", []any{}}}
	var order []int
	for height := range wanted {
		order = append(order, height)
	}
	sort.Ints(order)
	for _, height := range order {
		requests = append(requests, HubRequest{"blockchain.block.get_header", []any{height}})
	}
	responses, err := hub.CallMany(requests)
	if err != nil {
		return err
	}
	if len(responses) != len(requests) {
		return errors.New("the wallet server answered the wrong number of requests")
	}
	if responses[0].Err != nil {
		return responses[0].Err
	}
	tip, ok := responses[0].Result.(map[string]any)
	tipHeight, heightOK := tip["block_height"].(float64)
	if !ok || !heightOK {
		return errors.New("the wallet server sent an unexpected chain tip")
	}
	ledger.Tip = int(tipHeight)
	for i, height := range order {
		response := responses[i+1]
		if response.Err != nil {
			return response.Err
		}
		header, isMap := response.Result.(map[string]any)
		timestamp, timeOK := header["timestamp"].(float64)
		if !isMap || !timeOK {
			return fmt.Errorf("the wallet server sent an unexpected header for block %d", height)
		}
		ledger.Timestamps[height] = int64(timestamp)
	}
	return nil
}

// Timestamp is the time of the block a height is in, or 0 while it is not in a block.
func (ledger *Ledger) Timestamp(height int) int64 {
	if height <= 0 {
		return 0
	}
	return ledger.Timestamps[height]
}

// scanHistory lists the hashes of a chain's addresses and the transactions of their history, reading windows
// of addresses until `gap` addresses in a row have no history, like scanChain does for unspent outputs.
func scanHistory(hub Hub, account *Account, chain uint32) ([][]byte, []historyEntry, int, error) {
	if account.UsesSingleAddress() {
		if chain == ChangeChain {
			return nil, nil, 0, nil
		}
		key, err := ParseExtendedPublicKey(account.PublicKey)
		if err != nil {
			return nil, nil, 0, err
		}
		histories, err := queryHistories(hub, []*ExtendedPublicKey{key})
		if err != nil {
			return nil, nil, 0, err
		}
		return [][]byte{key.Hash160()}, histories[0], 0, nil
	}
	gap := account.Gap(chain)
	if gap < 1 {
		return nil, nil, 0, nil
	}
	var hashes [][]byte
	var entries []historyEntry
	lastUsed := -1
	firstUnused := -1
	for start, window := 0, gap; start < maxAddressesPerChain; start, window = start+window, gap*laterWindowGaps {
		keys, err := DeriveKeys(account.PublicKey, chain, uint32(start), window)
		if err != nil {
			return nil, nil, 0, err
		}
		histories, err := queryHistories(hub, keys)
		if err != nil {
			return nil, nil, 0, err
		}
		for i, history := range histories {
			index := start + i
			if index-lastUsed > gap {
				return hashes, entries, firstUnusedOf(firstUnused, len(hashes)), nil
			}
			hashes = append(hashes, keys[i].Hash160())
			entries = append(entries, history...)
			if len(history) > 0 {
				lastUsed = index
				firstUnused = -1
			} else if firstUnused < 0 {
				firstUnused = index
			}
		}
		if start+len(histories)-1-lastUsed >= gap {
			break
		}
	}
	return hashes, entries, firstUnusedOf(firstUnused, len(hashes)), nil
}

// firstUnusedOf is the index after the last used address: the first one without history, or the next one to
// make when the scan ended before finding one.
func firstUnusedOf(firstUnused int, scanned int) int {
	if firstUnused < 0 {
		return scanned
	}
	return firstUnused
}

func queryHistories(hub Hub, keys []*ExtendedPublicKey) ([][]historyEntry, error) {
	requests := make([]HubRequest, len(keys))
	for i, key := range keys {
		requests[i] = HubRequest{"blockchain.scripthash.get_history", []any{key.ScriptHash()}}
	}
	responses, err := hub.CallMany(requests)
	if err != nil {
		return nil, err
	}
	if len(responses) != len(requests) {
		return nil, errors.New("the wallet server answered the wrong number of requests")
	}
	histories := make([][]historyEntry, len(keys))
	for i, key := range keys {
		if responses[i].Err != nil {
			return nil, responses[i].Err
		}
		items, isList := responses[i].Result.([]any)
		if !isList {
			return nil, fmt.Errorf("the wallet server sent an unexpected history for %s", key.Address())
		}
		for _, item := range items {
			fields, isMap := item.(map[string]any)
			txid, txidOK := fields["tx_hash"].(string)
			height, heightOK := fields["height"].(float64)
			if !isMap || !txidOK || !heightOK {
				return nil, fmt.Errorf("the wallet server sent an unexpected history entry for %s", key.Address())
			}
			histories[i] = append(histories[i], historyEntry{txid, int(height)})
		}
	}
	return histories, nil
}

// TotalOutput is everything the transaction pays, in dewies.
func (tx *Tx) TotalOutput() int64 {
	var total int64
	for _, output := range tx.Outputs {
		total += output.amount
	}
	return total
}

// OwnsAddress tells whether the address is one the ledger knows of the wallet.
func (ledger *Ledger) OwnsAddress(address string) bool {
	script, err := ScriptForAddress(address)
	if err != nil {
		return false
	}
	hash := txOutput{script: script}.hash160()
	if hash == nil {
		return false
	}
	_, mine := ledger.Paths[string(hash)]
	return mine
}
