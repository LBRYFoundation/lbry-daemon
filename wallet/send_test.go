package wallet

import (
	"bytes"
	"errors"
	"testing"
)

// spendingAccount is an account whose private and public keys belong together.
func spendingAccount(t *testing.T) *Account {
	t.Helper()
	private := testPrivateKey(t)
	public := &ExtendedPublicKey{chainCode: private.chainCode}
	copy(public.key[:], private.PublicKey())
	account := &Account{Name: "spender", PublicKey: public.String(), PrivateKey: private.String()}
	if err := account.CalculateID(); err != nil {
		t.Fatal(err)
	}
	return account
}

func fundedLedger(t *testing.T, account *Account, amounts ...int64) (*Ledger, *ledgerHub) {
	t.Helper()
	hub := newLedgerHub()
	for i, amount := range amounts {
		key := keyAt(t, account.PublicKey, ReceivingChain, uint32(i))
		hub.add(50+float64(i), []outPoint{{"ee" + fmtID(i), 0}}, []txOutput{pay(key, amount)}, key)
	}
	ledger, err := LoadLedger(hub, []*Account{account})
	if err != nil {
		t.Fatal(err)
	}
	return ledger, hub
}

func fmtID(i int) string {
	return "000000000000000000000000000000000000000000000000000000000000" + string(rune('0'+i)) + "0"
}

func stranger(t *testing.T) string { return keyAt(t, publicKeyTwoReal, ReceivingChain, 0).Address() }

func TestBuildPaymentPaysChangeAndSignsForReal(t *testing.T) {
	account := spendingAccount(t)
	ledger, _ := fundedLedger(t, account, 10_00000000)
	built, err := BuildPayment(ledger, []Destination{{stranger(t), 3_00000000}}, SendOptions{Funding: []*Account{account}, Change: account})
	if err != nil {
		t.Fatal(err)
	}
	inputs, outputs := readSigned(t, built.Hex)
	if len(inputs) != 1 || len(outputs) != 2 {
		t.Fatalf("%d inputs, %d outputs", len(inputs), len(outputs))
	}
	if outputs[0].amount != 3_00000000 || !bytes.Equal(outputs[0].script, paymentScript(keyAt(t, publicKeyTwoReal, ReceivingChain, 0).Hash160())) {
		t.Errorf("the payment %+v", outputs[0])
	}
	// The change goes to the first unused change address.
	changeKey := keyAt(t, account.PublicKey, ChangeChain, 0)
	if !bytes.Equal(outputs[1].script, paymentScript(changeKey.Hash160())) || outputs[1].amount != 10_00000000-3_00000000-built.Fee {
		t.Errorf("the change %+v, fee %d", outputs[1], built.Fee)
	}
	// The fee is the size times the rate, as the estimate was.
	size := int64(len(built.Hex) / 2)
	if built.Fee < (size-4)*DefaultFeePerByte || built.Fee > (size+4)*DefaultFeePerByte {
		t.Errorf("fee %d for %d bytes", built.Fee, size)
	}
	// Check the signature independently of the builder's own check.
	spent := parentOutput(t, ledger, inputs[0].point)
	script := inputs[0].scriptSig
	signature, publicKey := script[1:1+int(script[0])], script[2+int(script[0]):]
	hash := signatureHash(inputs, outputs, 0, spent.Script)
	if err := VerifySignature(publicKey, hash[:], signature[:len(signature)-1]); err != nil {
		t.Fatal(err)
	}
	if built.TxID != transactionID(mustDecode(t, built.Hex)) || len(built.TxID) != 64 {
		t.Errorf("txid %s", built.TxID)
	}
}

func parentOutput(t *testing.T, ledger *Ledger, point outPoint) *Txo {
	t.Helper()
	for _, txo := range ledger.Txos {
		if txo.TxID == point.txid && txo.Index == point.index {
			return txo
		}
	}
	t.Fatal("the input spends something the wallet does not have")
	return nil
}

func mustDecode(t *testing.T, text string) []byte {
	t.Helper()
	data := make([]byte, len(text)/2)
	for i := range data {
		var b byte
		for _, c := range text[2*i : 2*i+2] {
			b <<= 4
			switch {
			case c >= '0' && c <= '9':
				b |= byte(c - '0')
			default:
				b |= byte(c-'a') + 10
			}
		}
		data[i] = b
	}
	return data
}

func TestBuildPaymentChoosesLargestFirstAndSeveralIfNeeded(t *testing.T) {
	account := spendingAccount(t)
	ledger, _ := fundedLedger(t, account, 1_00000000, 5_00000000, 2_00000000)
	one, err := BuildPayment(ledger, []Destination{{stranger(t), 4_00000000}}, SendOptions{Funding: []*Account{account}, Change: account})
	if err != nil || len(one.Spent) != 1 || one.Spent[0].Amount != 5_00000000 {
		t.Fatalf("%+v %v", one, err)
	}
	several, err := BuildPayment(ledger, []Destination{{stranger(t), 7_50000000}}, SendOptions{Funding: []*Account{account}, Change: account})
	if err != nil || len(several.Spent) != 3 {
		t.Fatalf("%+v %v", several, err)
	}
	// Two destinations in one transaction.
	two, err := BuildPayment(ledger, []Destination{{stranger(t), 1_00000000}, {stranger(t), 1_00000000}}, SendOptions{Funding: []*Account{account}, Change: account})
	if err != nil || len(two.Outputs) != 3 {
		t.Fatalf("%+v %v", two, err)
	}
}

func TestBuildPaymentLeavesClaimsSupportsAndOthersMempoolAlone(t *testing.T) {
	account := spendingAccount(t)
	hub := newLedgerHub()
	k := func(i uint32) *ExtendedPublicKey { return keyAt(t, account.PublicKey, ReceivingChain, i) }
	claim := append([]byte{opClaimName, 1, 'n', 1, 'd', 0x6d, 0x75}, paymentScript(k(0).Hash160())...)
	support := append(append([]byte{opSupportClaim, 1, 'n', 20}, make([]byte, 20)...), append([]byte{0x6d, 0x75}, paymentScript(k(1).Hash160())...)...)
	hub.add(50, []outPoint{{"ee" + fmtID(1), 0}}, []txOutput{{amount: 50_00000000, script: claim}}, k(0))
	hub.add(51, []outPoint{{"ee" + fmtID(2), 0}}, []txOutput{{amount: 50_00000000, script: support}}, k(1))
	hub.add(0, []outPoint{{"ee" + fmtID(3), 0}}, []txOutput{pay(k(2), 50_00000000)}, k(2)) // someone's money, in the mempool
	hub.add(52, []outPoint{{"ee" + fmtID(4), 0}}, []txOutput{pay(k(3), 1_00000000)}, k(3))
	ledger, err := LoadLedger(hub, []*Account{account})
	if err != nil {
		t.Fatal(err)
	}
	options := SendOptions{Funding: []*Account{account}, Change: account}
	if _, err := BuildPayment(ledger, []Destination{{stranger(t), 2_00000000}}, options); !errors.Is(err, ErrInsufficientFunds) {
		t.Errorf("only 1 LBC is spendable, got %v", err)
	}
	built, err := BuildPayment(ledger, []Destination{{stranger(t), 50_000000}}, options)
	if err != nil || len(built.Spent) != 1 || built.Spent[0].Amount != 1_00000000 {
		t.Fatalf("%+v %v", built, err)
	}
}

func TestBuildPaymentRefusals(t *testing.T) {
	account := spendingAccount(t)
	ledger, _ := fundedLedger(t, account, 1_00000000)
	options := SendOptions{Funding: []*Account{account}, Change: account}
	good := Destination{stranger(t), 10_000}
	for name, tc := range map[string]struct {
		destinations []Destination
		options      SendOptions
	}{
		"nowhere to send":    {nil, options},
		"a bad address":      {[]Destination{{"nonsense", 10_000}}, options},
		"an amount of zero":  {[]Destination{{stranger(t), 0}}, options},
		"no change account":  {[]Destination{good}, SendOptions{Funding: []*Account{account}}},
		"too much":           {[]Destination{{stranger(t), 2_00000000}}, options},
		"a fee that is huge": {[]Destination{good}, SendOptions{Funding: []*Account{account}, Change: account, FeePerByte: 1_000_000}},
		"no funding account": {[]Destination{good}, SendOptions{Change: account}},
	} {
		if built, err := BuildPayment(ledger, tc.destinations, tc.options); err == nil {
			t.Errorf("%s: expected an error, got %+v", name, built)
		}
	}
}

func TestBuildPaymentNeedsUnlockedKeysThatMatch(t *testing.T) {
	account := spendingAccount(t)
	ledger, _ := fundedLedger(t, account, 1_00000000)
	options := SendOptions{Funding: []*Account{account}, Change: account}
	destinations := []Destination{{stranger(t), 10_000}}

	account.Locked = true
	if _, err := BuildPayment(ledger, destinations, options); !errors.Is(err, ErrLocked) {
		t.Errorf("locked: %v", err)
	}
	account.Locked = false
	good := account.PrivateKey
	account.PrivateKey = ""
	if _, err := BuildPayment(ledger, destinations, options); !errors.Is(err, ErrLocked) {
		t.Errorf("no key: %v", err)
	}
	// The key of another account must never sign: it would make a transaction the network rejects.
	other := spendingAccount(t)
	otherKey, _ := testPrivateKey(t).Child(7)
	other.PrivateKey = otherKey.String()
	account.PrivateKey = other.PrivateKey
	if _, err := BuildPayment(ledger, destinations, options); err == nil {
		t.Error("a key that does not match the address must be refused")
	}
	account.PrivateKey = "not a key"
	if _, err := BuildPayment(ledger, destinations, options); err == nil {
		t.Error("an unreadable key must be refused")
	}
	account.PrivateKey = good
	if _, err := BuildPayment(ledger, destinations, options); err != nil {
		t.Errorf("restored: %v", err)
	}
}

func TestSmallChangeGoesToTheMiners(t *testing.T) {
	account := spendingAccount(t)
	// Work out the fee of a one-input, two-output payment, then fund exactly that plus a little under the dust.
	probe, _ := fundedLedger(t, account, 100_00000000)
	reference, err := BuildPayment(probe, []Destination{{stranger(t), 1_00000000}}, SendOptions{Funding: []*Account{account}, Change: account})
	if err != nil {
		t.Fatal(err)
	}
	ledger, _ := fundedLedger(t, account, 1_00000000+reference.Fee+500)
	built, err := BuildPayment(ledger, []Destination{{stranger(t), 1_00000000}}, SendOptions{Funding: []*Account{account}, Change: account})
	if err != nil || len(built.Outputs) != 1 || built.Fee != reference.Fee+500 {
		t.Fatalf("%+v %v", built, err)
	}
}

func TestParseLBC(t *testing.T) {
	for text, want := range map[string]int64{"1": 1_00000000, "1.5": 1_50000000, "0.00000001": 1, "12.12345678": 12_12345678, ".5": 50_000000, "5.": 5_00000000, " 2 ": 2_00000000} {
		if got, err := ParseLBC(text); err != nil || got != want {
			t.Errorf("%q: %d %v, want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"", ".", "0", "0.0", "-1", "+1", "1e3", "1.123456789", "abc", "1,5", "99999999999999999999"} {
		if got, err := ParseLBC(text); err == nil {
			t.Errorf("%q: expected an error, got %d", text, got)
		}
	}
}
