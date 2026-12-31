package wallet

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

func TestCovAddressesBranches(t *testing.T) {
	key, err := ParseExtendedPublicKey(publicKeyG)
	if err != nil {
		t.Fatal(err)
	}
	singleBad := &Account{ID: "id", PublicKey: "bad", AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS}}
	if _, err := AccountAddresses(&fakeHub{}, singleBad); err == nil {
		t.Error("a single-address account with a bad key listed addresses")
	}
	single := &Account{ID: "id", PublicKey: publicKeyG, AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS}}
	if _, err := AccountAddresses(&fakeHub{errorOn: "blockchain.scripthash.get_history"}, single); err == nil {
		t.Error("a hub error listing a single address was ignored")
	}
	gapZero := &Account{ID: "id", PublicKey: publicKeyG, AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN}}
	if listed, err := AccountAddresses(&fakeHub{}, gapZero); err != nil || len(listed) != 0 {
		t.Errorf("gap zero: %v %v", listed, err)
	}
	badDet := &Account{ID: "id", PublicKey: "bad", AddressGenerator: AddressGenerator{
		Name:      ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN,
		Receiving: AddressGeneratorChain{Gap: 1},
		Change:    AddressGeneratorChain{Gap: 1},
	}}
	if _, err := AccountAddresses(&fakeHub{}, badDet); err == nil {
		t.Error("a deterministic account with a bad key listed addresses")
	}

	short := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) { return []HubResponse{}, nil }}
	if _, err := historyLengths(short, []*ExtendedPublicKey{key}); err == nil {
		t.Error("too few history responses were accepted")
	}
	if _, err := historyLengths(&fakeHub{errorOn: "blockchain.scripthash.get_history"}, []*ExtendedPublicKey{key}); err == nil {
		t.Error("a history error answer was ignored")
	}
	if _, err := historyLengths(&fakeHub{badFormat: true}, []*ExtendedPublicKey{key}); err == nil {
		t.Error("a non-list history was accepted")
	}

	hub := &fakeHub{}
	hub.fund(key, p2pkh(key.Hash160()), 1, 1)
	if address, err := UnusedAddress(hub, single); err != nil || address != idG {
		t.Errorf("single-address UnusedAddress = %q %v", address, err)
	}

	allUsed := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		responses := make([]HubResponse, len(req))
		for i := range responses {
			responses[i].Result = []any{map[string]any{"tx_hash": "00", "height": 1.0}}
		}
		return responses, nil
	}}
	noUnused := &Account{ID: "id", PublicKey: publicKeyG, AddressGenerator: AddressGenerator{
		Name:      ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN,
		Receiving: AddressGeneratorChain{Gap: 2000},
		Change:    AddressGeneratorChain{Gap: 6},
	}}
	if _, err := UnusedAddress(allUsed, noUnused); !errors.Is(err, ErrNoUnusedAddress) {
		t.Errorf("all used: %v", err)
	}
}

func TestCovBalanceBranches(t *testing.T) {
	single := &Account{PublicKey: publicKeyG, AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS}}
	if _, err := WalletBalance(&fakeHub{}, []*Account{{PublicKey: "bad", AddressGenerator: single.AddressGenerator}}, 0); err == nil {
		t.Error("a single-address account with a bad key balanced")
	}
	if _, err := WalletBalance(&fakeHub{failOn: "blockchain.scripthash.get_history"}, []*Account{single}, 0); err == nil {
		t.Error("a hub failure balancing a single address was ignored")
	}
	gapZero := &Account{PublicKey: publicKeyG, AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN}}
	if got, err := WalletBalance(&fakeHub{}, []*Account{gapZero}, 0); err != nil || got != (Balance{}) {
		t.Errorf("gap zero: %+v %v", got, err)
	}

	short := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) { return []HubResponse{}, nil }}
	if _, err := WalletBalance(short, []*Account{single}, 0); err == nil {
		t.Error("too few query responses were accepted")
	}
	if _, err := WalletBalance(&fakeHub{errorOn: "blockchain.scripthash.get_history"}, []*Account{single}, 0); err == nil {
		t.Error("a history error answer balancing was ignored")
	}

	root, _ := ParseExtendedPublicKey(publicKeyG)
	listed := p2pkh(root.Hash160())
	funded := &fakeHub{}
	funded.fund(root, listed, 1, 1)
	badList := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		responses, err := funded.CallMany(req)
		if err != nil {
			return nil, err
		}
		for i, r := range req {
			if r.Method == "blockchain.scripthash.listunspent" {
				responses[i].Result = "nonsense"
			}
		}
		return responses, nil
	}}
	if _, err := WalletBalance(badList, []*Account{single}, 0); err == nil {
		t.Error("a non-list unspent result was accepted")
	}

	malformed := &fakeHub{}
	malformed.fund(root, listed, 1, 1)
	malformed.unspent[root.ScriptHash()][0]["value"] = "bad"
	if _, err := WalletBalance(malformed, []*Account{single}, 0); err == nil {
		t.Error("a malformed unspent entry was accepted")
	}

	notMap := &fakeHub{}
	notMap.fund(root, listed, 1, 1)
	nonMapBatch := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		responses, err := notMap.CallMany(req)
		if err != nil {
			return nil, err
		}
		for i, r := range req {
			if r.Method == "blockchain.transaction.get_batch" {
				responses[i].Result = "nonsense"
			}
		}
		return responses, nil
	}}
	if _, err := WalletBalance(nonMapBatch, []*Account{single}, 0); err == nil {
		t.Error("a non-map transaction batch was accepted")
	}

	badEntry := &fakeHub{}
	out := badEntry.fund(root, listed, 1, 1)
	badEntryBatch := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		responses, err := badEntry.CallMany(req)
		if err != nil {
			return nil, err
		}
		for i, r := range req {
			if r.Method == "blockchain.transaction.get_batch" {
				responses[i].Result = map[string]any{out.txid: []any{float64(123)}}
			}
		}
		return responses, nil
	}}
	if _, err := WalletBalance(badEntryBatch, []*Account{single}, 0); err == nil {
		t.Error("a non-string transaction entry was accepted")
	}

	previousFailed := &fakeHub{}
	unknown := outPoint{strings.Repeat("ab", 32), 0}
	previousFailed.fund(root, supportScript(root.Hash160()), 100, 5, unknown)
	if _, err := WalletBalance(previousFailed, []*Account{single}, 0); err == nil {
		t.Error("a missing previous transaction was not an error")
	}
}

func TestCovBuildHelpers(t *testing.T) {
	if got := appendCompactSize(nil, 0x10000); !bytes.Equal(got, []byte{0xfe, 0x00, 0x00, 0x01, 0x00}) {
		t.Errorf("uint32 compact size: %x", got)
	}
	if got := appendCompactSize(nil, 1<<40); len(got) != 9 || got[0] != 0xff {
		t.Errorf("uint64 compact size: %x", got)
	}
	covExpectPanic(t, func() { pushData(make([]byte, 0x4c)) })
}

func TestCovClaimOutputsBranches(t *testing.T) {
	hub := &fakeHub{}
	hub.use(t, publicKeyG, ReceivingChain, 0, 100, 5)
	hub.errorOn = "blockchain.transaction.get_batch"
	if _, err := ClaimOutputs(hub, []*Account{{PublicKey: publicKeyG}}, 0); err == nil {
		t.Error("a failed transaction fetch was ignored")
	}

	short := &fakeHub{}
	short.use(t, publicKeyG, ReceivingChain, 0, 100, 5)
	key := keyAt(t, publicKeyG, ReceivingChain, 0)
	short.unspent[key.ScriptHash()][0]["tx_pos"] = 3.0
	claims, err := ClaimOutputs(short, []*Account{{PublicKey: publicKeyG}}, 0)
	if err != nil || len(claims) != 0 {
		t.Errorf("an out-of-range output: %v %v", claims, err)
	}
}

func TestCovClaimsBuild(t *testing.T) {
	address := AddressFromHash160(bytes.Repeat([]byte{1}, 20))
	claimID := strings.Repeat("ab", 20)
	if _, err := SupportOutput(0, "name", claimID, address); err == nil {
		t.Error("a support with no amount was accepted")
	}
	if _, err := SupportOutput(5, "name", "short", address); err == nil {
		t.Error("a support with a bad claim id was accepted")
	}
	if _, err := SupportOutput(5, "", claimID, address); err == nil {
		t.Error("a support with an empty name was accepted")
	}
	if _, err := SupportOutput(5, "name", claimID, "bad"); err == nil {
		t.Error("a support to a bad address was accepted")
	}
	out, err := SupportOutput(5, "name", claimID, address)
	if err != nil || out.amount != 5 || out.script[0] != opSupportClaim {
		t.Errorf("support output: %+v %v", out, err)
	}

	single := &Account{ID: "id", PublicKey: publicKeyG, AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS}}
	if got, err := ReceivingAddress(&Ledger{}, single); err != nil || got != idG {
		t.Errorf("ReceivingAddress = %q %v", got, err)
	}
	badSingle := &Account{PublicKey: "bad", AddressGenerator: single.AddressGenerator}
	if _, err := ReceivingAddress(&Ledger{}, badSingle); err == nil {
		t.Error("ReceivingAddress for a bad key succeeded")
	}

	if _, err := OutputAddress(&fakeHub{}, strings.Repeat("00", 32), 0); err == nil {
		t.Error("OutputAddress without a transaction succeeded")
	}
	payer := AddressFromHash160(bytes.Repeat([]byte{2}, 20))
	payScript, _ := ScriptForAddress(payer)
	txid := strings.Repeat("12", 32)
	hub := &fakeHub{txs: map[string]string{txid: rawTransaction(nil, []txOutput{{amount: 7, script: payScript}})}}
	if _, err := OutputAddress(hub, txid, 1); err == nil {
		t.Error("an index past the outputs was accepted")
	}
	nonPayment := &fakeHub{txs: map[string]string{txid: rawTransaction(nil, []txOutput{{amount: 7, script: []byte{0x6a}}})}}
	if _, err := OutputAddress(nonPayment, txid, 0); err == nil {
		t.Error("an output that does not pay to an address was accepted")
	}
	if got, err := OutputAddress(hub, txid, 0); err != nil || got != payer {
		t.Errorf("OutputAddress = %q %v", got, err)
	}
}

func TestCovCollectionBranches(t *testing.T) {
	if _, err := CollectionClaimValue([]string{firstID, secondID}, ChannelDetails{Title: "T", Description: "D", ThumbnailURL: "https://t", Tags: []string{"x"}}); err != nil {
		t.Errorf("a full collection value: %v", err)
	}
	if _, err := CollectionClaimIDs([]byte{0x12, 0x10}); err == nil {
		t.Error("a truncated collection list was read")
	}
	if ids, err := CollectionClaimIDs([]byte{0x08, 0x01}); err != nil || len(ids) != 0 {
		t.Errorf("a non-reference field: %v %v", ids, err)
	}
	if _, err := CollectionClaimIDs(messageField(2, []byte{0xff}).raw); err == nil {
		t.Error("a truncated reference was read")
	}
	if _, err := UpdateCollectionValue(nil, CollectionEdit{}); err == nil {
		t.Error("an empty value was updated as a collection")
	}
	if _, err := UpdateCollectionValue(append([]byte{0}, 0x0a, 0x10, 0x01), CollectionEdit{}); err == nil {
		t.Error("a truncated top-level value was updated")
	}
	if _, err := UpdateCollectionValue(append([]byte{0}, messageField(3, []byte{0xff}).raw...), CollectionEdit{}); err == nil {
		t.Error("a truncated collection list was updated")
	}
	badInner := append([]byte{0}, messageField(3, messageField(2, []byte{0xff}).raw).raw...)
	if _, err := UpdateCollectionValue(badInner, CollectionEdit{AddClaims: []string{firstID}}); err == nil {
		t.Error("a collection with a bad existing reference was updated")
	}
	old, err := CollectionClaimValue([]string{firstID, secondID}, ChannelDetails{Title: "Mix"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateCollectionValue(old, CollectionEdit{Description: text("New desc"), ThumbnailURL: text("https://thumb")}); err != nil {
		t.Errorf("editing description and thumbnail: %v", err)
	}
}

func TestCovStreamUpdateBranches(t *testing.T) {
	old := testStream(t)
	if _, err := UpdateStreamValue(nil, StreamEdit{}); err == nil {
		t.Error("an empty stream value was updated")
	}
	if _, err := UpdateStreamValue([]byte{0, 0x0a, 0x10, 0x01}, StreamEdit{}); err == nil {
		t.Error("a stream with truncated fields was updated")
	}
	badInner := append([]byte{0}, messageField(1, []byte{0xff}).raw...)
	if _, err := UpdateStreamValue(badInner, StreamEdit{}); err == nil {
		t.Error("a stream with a bad inner value was updated")
	}
	if _, err := UpdateStreamValue(old, StreamEdit{Source: &StreamSource{SDHash: make([]byte, 48), FileHash: []byte{1}}}); err == nil {
		t.Error("a stream update with a short file hash was accepted")
	}
	if _, err := UpdateStreamValue(old, StreamEdit{ThumbnailURL: text("https://new")}); err != nil {
		t.Errorf("editing the thumbnail: %v", err)
	}
	yes := true
	if _, err := UpdateStreamValue(old, StreamEdit{English: &yes}); err != nil {
		t.Errorf("setting English: %v", err)
	}

	if _, err := StreamSourceOf(nil); err == nil {
		t.Error("an empty value has a stream source")
	}
	if _, err := StreamSourceOf([]byte{0, 0x0a, 0x10, 0x01}); err == nil {
		t.Error("a truncated stream value has a source")
	}
	if _, err := StreamSourceOf(badInner); err == nil {
		t.Error("a stream with a bad inner value has a source")
	}
	inner := messageField(1, []byte{0xff}).raw
	badPart := append([]byte{0}, messageField(1, inner).raw...)
	if _, err := StreamSourceOf(badPart); err == nil {
		t.Error("a stream with a bad part has a source")
	}
}

func TestCovPurchaseBranches(t *testing.T) {
	claimID := strings.Repeat("ab", 20)
	data := purchaseData(claimID)[2:]
	script := append([]byte{0x6a, 0x4c, byte(len(data))}, data...)
	if got := purchasedClaimID(script); got != claimID {
		t.Errorf("OP_PUSHDATA1 purchase = %q", got)
	}
	if got := purchasedClaimID([]byte{0x6a, 0x4c, 5, 'P', 0x0a}); got != "" {
		t.Errorf("a mismatched OP_PUSHDATA1 length = %q", got)
	}
	if got := purchasedClaimID([]byte{0x6a, 0x00}); got != "" {
		t.Errorf("an unknown push opcode = %q", got)
	}
}

func TestCovTransactionBranches(t *testing.T) {
	if got := (txOutput{script: make([]byte, 25)}).hash160(); got != nil {
		t.Errorf("a script that is not p2pkh gave %x", got)
	}
	if got := (&reader{data: []byte{0xfe, 1, 0, 0, 0}}).compactSize(); got != 1 {
		t.Errorf("uint32 compact size = %d", got)
	}
	if got := (&reader{data: []byte{0xff, 1, 0, 0, 0, 0, 0, 0, 0}}).compactSize(); got != 1 {
		t.Errorf("uint64 compact size = %d", got)
	}
	if got := (&reader{data: []byte{0xfe, 1}}).compactSize(); got != 0 {
		t.Errorf("a truncated compact size = %d", got)
	}
	raw := []byte{1, 0, 0, 0, 0, 1, 1, 0, 0, 0, 0, 0, 0, 0, 5, 0xaa}
	if _, err := parseTransaction(hex.EncodeToString(raw)); err == nil {
		t.Error("a transaction with a truncated output script was parsed")
	}
}

func TestCovAddressOfScriptBranches(t *testing.T) {
	hash := bytes.Repeat([]byte{1}, 20)
	p2sh := append(append([]byte{0xa9, 0x14}, hash...), 0x87)
	want := base58CheckEncode(append([]byte{scriptAddressPrefix}, hash...))
	if got := AddressOfScript(p2sh); got != want {
		t.Errorf("script address = %q, want %q", got, want)
	}
	if got := AddressOfScript([]byte{0x6a}); got != "" {
		t.Errorf("OP_RETURN gave an address %q", got)
	}
}

func TestCovBuildTransactionBranches(t *testing.T) {
	account := spendingAccount(t)
	if _, err := BuildTransaction(&Ledger{}, Spec{}, SendOptions{Change: account}); err == nil {
		t.Error("an empty spec built a transaction")
	}
	ledger, _ := fundedLedger(t, account, 1_00000000)
	spent := *ledger.Txos[0]
	spent.Spent = true
	if _, err := BuildTransaction(ledger, Spec{Required: []*Txo{&spent}}, SendOptions{Funding: []*Account{account}, Change: account}); err == nil {
		t.Error("a spent required output was spent again")
	}
	badChange := &Account{PublicKey: "bad", AddressGenerator: AddressGenerator{
		Name:      ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN,
		Receiving: AddressGeneratorChain{Gap: 20},
		Change:    AddressGeneratorChain{Gap: 6},
	}}
	if _, err := BuildTransaction(&Ledger{}, Spec{Outputs: []txOutput{{amount: 1, script: paymentScript(make([]byte, 20))}}}, SendOptions{Change: badChange}); err == nil {
		t.Error("a bad change account built a transaction")
	}

	ledgerReq, _ := fundedLedger(t, account, 1_00000000, 5_00000000)
	var big *Txo
	for _, item := range ledgerReq.Txos {
		if item.Amount == 5_00000000 {
			big = item
		}
	}
	if big == nil {
		t.Fatal("the funded output was not found")
	}
	destScript, _ := ScriptForAddress(stranger(t))
	if _, err := BuildTransaction(ledgerReq, Spec{
		Required: []*Txo{big},
		Outputs:  []txOutput{{amount: 7_00000000, script: destScript}},
	}, SendOptions{Funding: []*Account{account}, Change: account}); !errors.Is(err, ErrInsufficientFunds) {
		t.Errorf("a required output too small: %v", err)
	}

	ledgerHuge, _ := fundedLedger(t, account, 1000_00000000)
	if _, err := BuildPayment(ledgerHuge, []Destination{{stranger(t), 1_00000000}}, SendOptions{Funding: []*Account{account}, Change: account, FeePerByte: 1_000_000}); err == nil {
		t.Error("a fee above the maximum was accepted")
	}

	ledgerFin, _ := fundedLedger(t, account, 1_00000000)
	if _, err := BuildTransaction(ledgerFin, Spec{Outputs: []txOutput{{
		amount: 10_000, script: paymentScript(make([]byte, 20)),
		finish: func(outPoint) ([]byte, error) { return nil, errors.New("finish failed") },
	}}}, SendOptions{Funding: []*Account{account}, Change: account}); err == nil {
		t.Error("a failed finish built a transaction")
	}
	returnedScript := paymentScript(bytes.Repeat([]byte{9}, 20))
	built, err := BuildTransaction(ledgerFin, Spec{Outputs: []txOutput{{
		amount: 10_000, script: paymentScript(make([]byte, 20)),
		finish: func(outPoint) ([]byte, error) { return returnedScript, nil },
	}}}, SendOptions{Funding: []*Account{account}, Change: account})
	if err != nil || len(built.Outputs) == 0 || !bytes.Equal(built.Outputs[0].script, returnedScript) {
		t.Errorf("a finished output: %+v %v", built, err)
	}

	ledgerMut, _ := fundedLedger(t, account, 1_00000000)
	mutated := ledgerMut.Txos[0]
	if _, err := BuildTransaction(ledgerMut, Spec{
		Required: []*Txo{mutated},
		Outputs: []txOutput{{
			amount: 10_000, script: paymentScript(make([]byte, 20)),
			finish: func(outPoint) ([]byte, error) {
				mutated.Amount++
				return paymentScript(bytes.Repeat([]byte{8}, 20)), nil
			},
		}},
	}, SendOptions{Funding: []*Account{account}, Change: account}); err == nil {
		t.Error("a transaction that fails verification was returned")
	}

	private := testPrivateKey(t)
	rootPublic := private.Public()
	single := &Account{
		Name: "single", PublicKey: rootPublic.String(), PrivateKey: private.String(),
		AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS},
	}
	if err := single.CalculateID(); err != nil {
		t.Fatal(err)
	}
	rootKey, _ := ParseExtendedPublicKey(single.PublicKey)
	hub := newLedgerHub()
	hub.add(50, []outPoint{{strings.Repeat("ee", 32), 0}}, []txOutput{pay(rootKey, 10_00000000)}, rootKey)
	singleLedger, err := LoadLedger(hub, []*Account{single})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BuildPayment(singleLedger, []Destination{{stranger(t), 1_00000000}}, SendOptions{Funding: []*Account{single}, Change: single}); err != nil {
		t.Errorf("a single-address account could not pay: %v", err)
	}

	if err := sign(&Ledger{Paths: map[string]KeyPath{}}, []signedInput{{}}, nil, []*Txo{{Address: "x", Script: p2pkh(bytes.Repeat([]byte{1}, 20))}}); err == nil {
		t.Error("signing an unknown output succeeded")
	}
	deriveAccount := spendingAccount(t)
	unknownTxo := &Txo{Address: "x", Script: p2pkh(bytes.Repeat([]byte{2}, 20))}
	badPath := &Ledger{Paths: map[string]KeyPath{
		string(txoHash(unknownTxo)): {Account: deriveAccount, Chain: ReceivingChain, Index: 1 << 31},
	}}
	if err := sign(badPath, []signedInput{{}}, nil, []*Txo{unknownTxo}); err == nil {
		t.Error("signing with a hardened index succeeded")
	}
}

func TestCovVerifyBuiltBranches(t *testing.T) {
	if err := verifyBuilt(&Built{Hex: "zz"}, nil, nil); err == nil {
		t.Error("invalid hex verified")
	}
	if err := verifyBuilt(&Built{Hex: "00"}, nil, nil); err == nil {
		t.Error("a malformed transaction verified")
	}
	empty := rawTransaction(nil, nil)
	if err := verifyBuilt(&Built{Hex: empty}, nil, []*Txo{{TxID: strings.Repeat("aa", 32), Amount: 1}}); err == nil {
		t.Error("a wrong input count verified")
	}

	point := outPoint{strings.Repeat("02", 32), 0}
	outScript := p2pkh(bytes.Repeat([]byte{7}, 20))
	rawInputs := rawTransaction([]outPoint{point}, nil)
	if err := verifyBuilt(&Built{Hex: rawInputs}, nil, []*Txo{{TxID: strings.Repeat("03", 32), Amount: 1}}); err == nil {
		t.Error("a different input point verified")
	}

	raw := rawTransaction([]outPoint{point}, []txOutput{{amount: 5, script: outScript}})
	spent := []*Txo{{TxID: point.txid, Index: point.index, Amount: 10}}
	if err := verifyBuilt(&Built{Hex: raw, Outputs: []txOutput{{amount: 6, script: outScript}}}, nil, spent); err == nil {
		t.Error("a different output verified")
	}
	if err := verifyBuilt(&Built{Hex: raw, Outputs: []txOutput{{amount: 5, script: outScript}}, Fee: 999}, nil, spent); err == nil {
		t.Error("a wrong fee verified")
	}
	if err := verifyBuilt(&Built{Hex: raw, Outputs: []txOutput{{amount: 5, script: outScript}}, Fee: 5, TxID: "wrong"}, nil, spent); err == nil {
		t.Error("a wrong transaction id verified")
	}

	key, err := testPrivateKey(t).Derive(ReceivingChain, 0)
	if err != nil {
		t.Fatal(err)
	}
	public := key.PublicKey()
	outputs := []txOutput{{amount: 9_000, script: p2pkh(bytes.Repeat([]byte{8}, 20))}}
	txo := &Txo{TxID: point.txid, Index: point.index, Amount: 10_000, Script: p2pkh(hash160(public)), Address: AddressFromPublicKey(public)}
	inputs := []signedInput{{point: outPoint{txo.TxID, txo.Index}, scriptSig: append(pushData([]byte{0x30, 0x01}), pushData(public)...)}}
	rawSigned := serializeTransaction(inputs, outputs)
	built := &Built{Hex: hex.EncodeToString(rawSigned), Outputs: outputs, Fee: 1_000, TxID: transactionID(rawSigned)}
	if err := verifyBuilt(built, inputs, []*Txo{txo}); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Errorf("a bad signature: %v", err)
	}

	otherTxo := &Txo{TxID: point.txid, Index: point.index, Amount: 10_000, Script: p2pkh(bytes.Repeat([]byte{9}, 20))}
	goodInputs := []signedInput{{point: outPoint{otherTxo.TxID, otherTxo.Index}}}
	digest := signatureHash(goodInputs, outputs, 0, otherTxo.Script)
	signature := append(key.Sign(digest[:]), sigHashAll)
	goodInputs[0].scriptSig = append(pushData(signature), pushData(public)...)
	rawOther := serializeTransaction(goodInputs, outputs)
	builtOther := &Built{Hex: hex.EncodeToString(rawOther), Outputs: outputs, Fee: 1_000, TxID: transactionID(rawOther)}
	if err := verifyBuilt(builtOther, goodInputs, []*Txo{otherTxo}); err == nil || !strings.Contains(err.Error(), "does not pay to") {
		t.Errorf("a key that does not match: %v", err)
	}
}
