package wallet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// DefaultFeePerByte is what lbry-sdk pays for each byte of a transaction (ledger.fee_per_byte), in dewies.
const DefaultFeePerByte = 50

const (
	// dust is the smallest change worth an output of its own: below it, the change goes to the miners.
	dust = 1000
	// maxFee is the most a transaction built here may pay in fees, so that a mistake in the estimate can never cost
	// more than this (0.1 LBC).
	maxFee = 10_000_000
	// Sizes used to estimate a transaction before it is signed: its fixed part, a signed input and the fixed
	// part of an output (the amount and the length of its script).
	baseSize   = 10
	inputSize  = 148
	outputBase = 9
)

var (
	ErrLocked            = errors.New("the wallet is locked: unlock it to spend")
	ErrInsufficientFunds = errors.New("not enough funds to cover this transaction")
)

// ParseLBC reads an amount of LBC written as a decimal ("1.5") into dewies: positive, at most 8 decimals.
func ParseLBC(text string) (int64, error) {
	text = strings.TrimSpace(text)
	whole, fraction, _ := strings.Cut(text, ".")
	if whole == "" && fraction == "" || len(fraction) > 8 || strings.ContainsAny(text, "+-eE ") {
		return 0, fmt.Errorf("%q is not an amount of LBC", text)
	}
	var dewies int64
	for _, digit := range whole + fraction + strings.Repeat("0", 8-len(fraction)) {
		if digit < '0' || digit > '9' {
			return 0, fmt.Errorf("%q is not an amount of LBC", text)
		}
		if dewies > (1<<62)/10 {
			return 0, errors.New("that amount is too large")
		}
		dewies = dewies*10 + int64(digit-'0')
	}
	if dewies <= 0 {
		return 0, errors.New("the amount must be more than zero")
	}
	return dewies, nil
}

// Destination is where some of the money goes.
type Destination struct {
	Address string
	Amount  int64 // dewies
}

// SendOptions say which accounts pay and receive the change.
type SendOptions struct {
	Funding    []*Account // the accounts whose outputs may be spent
	Change     *Account   // the account that gets the change
	FeePerByte int64      // dewies, DefaultFeePerByte when zero
}

// Built is a transaction that is signed and ready to send.
type Built struct {
	TxID    string
	Hex     string
	Spent   []*Txo     // the wallet's outputs it spends
	Outputs []txOutput // everything it pays, in order
	Fee     int64
	Pays    []Payment // the same outputs, for showing
	// Net is the change of the wallet's balance: the change that comes back, less everything spent. It is
	// negative, by what was paid and the fee.
	Net int64
}

// Payment is an output of a transaction that was built.
type Payment struct {
	Amount  int64
	Address string
	Change  bool   // it goes back to the wallet
	Script  []byte // the whole output script, which says if it is a claim or a support
}

// AddressOfScript is the address a payment script pays to, or "" for any other script.
func AddressOfScript(script []byte) string {
	if hash := (txOutput{script: script}).hash160(); hash != nil {
		return base58CheckEncode(append([]byte{pubkeyAddressPrefix}, hash...))
	}
	if len(script) == 23 && script[0] == 0xa9 && script[1] == 0x14 && script[22] == 0x87 {
		return base58CheckEncode(append([]byte{scriptAddressPrefix}, script[2:22]...))
	}
	return ""
}

// BuildPayment makes a signed transaction that pays the destinations. See BuildTransaction.
func BuildPayment(ledger *Ledger, destinations []Destination, options SendOptions) (*Built, error) {
	if len(destinations) == 0 {
		return nil, errors.New("there is nowhere to send to")
	}
	var outputs []txOutput
	for _, destination := range destinations {
		if destination.Amount <= 0 {
			return nil, errors.New("the amount must be more than zero")
		}
		script, err := ScriptForAddress(destination.Address)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", destination.Address, err)
		}
		outputs = append(outputs, txOutput{amount: destination.Amount, script: script})
	}
	return BuildTransaction(ledger, Spec{Outputs: outputs}, options)
}

// Spec is what a transaction has to do: the outputs it makes, and the outputs of the wallet it has to spend.
type Spec struct {
	Outputs  []txOutput // everything it pays, in this order, before the change
	Required []*Txo     // outputs of the wallet it must spend: a claim being abandoned or updated, supports, payments
}

// BuildTransaction makes a signed transaction for the spec. It spends the required outputs first, and if they do not
// cover the outputs and the fee, the funding accounts' payment outputs too, largest first (never claims or supports,
// and not another person's money that is still in the mempool). What is left after the outputs and the fee goes to the
// first unused change address of the change account, unless it is too small to be worth an output. It signs with the
// accounts' private keys, which must be unlocked. Before it returns, it checks what it made: every signature verifies,
// the amounts add up, and the fee is no more than maxFee.
func BuildTransaction(ledger *Ledger, spec Spec, options SendOptions) (*Built, error) {
	if options.Change == nil {
		return nil, errors.New("there is no account for the change")
	}
	if len(spec.Outputs) == 0 && len(spec.Required) == 0 {
		return nil, errors.New("there is nothing to do")
	}
	feePerByte := options.FeePerByte
	if feePerByte <= 0 {
		feePerByte = DefaultFeePerByte
	}
	outputs := append([]txOutput{}, spec.Outputs...)
	var needed int64
	for _, output := range outputs {
		needed += output.amount
	}
	for _, txo := range spec.Required {
		if txo.Spent {
			return nil, fmt.Errorf("the output %s:%d is already spent", txo.TxID, txo.Index)
		}
	}

	changeKey, err := firstUnusedKey(ledger, options.Change, ChangeChain)
	if err != nil {
		return nil, err
	}
	changeScript := paymentScript(changeKey.Hash160())

	outputSize := func(list []txOutput) int {
		size := 0
		for _, output := range list {
			size += outputBase + len(output.script)
		}
		return size
	}
	chosen := append([]*Txo{}, spec.Required...)
	var total int64
	for _, txo := range chosen {
		total += txo.Amount
	}
	feeFor := func(inputs int) int64 {
		return int64(baseSize+inputSize*inputs+outputSize(outputs)+outputBase+len(changeScript)) * feePerByte
	}
	fee := feeFor(len(chosen))
	if total < needed+fee {
		required := map[string]bool{}
		for _, txo := range spec.Required {
			required[fmt.Sprintf("%s:%d", txo.TxID, txo.Index)] = true
		}
		spendable := spendableOutputs(ledger, options.Funding)
		sort.SliceStable(spendable, func(i, j int) bool { return spendable[i].Amount > spendable[j].Amount })
		for _, txo := range spendable {
			if required[fmt.Sprintf("%s:%d", txo.TxID, txo.Index)] {
				continue
			}
			chosen = append(chosen, txo)
			total += txo.Amount
			if fee = feeFor(len(chosen)); total >= needed+fee {
				break
			}
		}
	}
	if total < needed+fee {
		return nil, ErrInsufficientFunds
	}
	change := total - needed - fee
	if change < dust {
		// Not worth an output: it goes to the miners.
		fee = total - needed
		change = 0
	} else {
		outputs = append(outputs, txOutput{amount: change, script: changeScript})
	}
	if fee > maxFee {
		return nil, fmt.Errorf("the fee of %s LBC is more than the most this will pay (%s)", FormatLBC(fee), FormatLBC(maxFee))
	}

	inputs := make([]signedInput, len(chosen))
	for i, txo := range chosen {
		inputs[i].point = outPoint{txo.TxID, txo.Index}
	}
	for i, output := range outputs {
		if output.finish != nil {
			script, err := output.finish(inputs[0].point)
			if err != nil {
				return nil, err
			}
			outputs[i] = txOutput{amount: output.amount, script: script}
		}
	}
	if err := sign(ledger, inputs, outputs, chosen); err != nil {
		return nil, err
	}
	raw := serializeTransaction(inputs, outputs)
	built := &Built{TxID: transactionID(raw), Hex: hex.EncodeToString(raw), Spent: chosen, Outputs: outputs, Fee: fee, Net: change - total}
	for i, output := range outputs {
		built.Pays = append(built.Pays, Payment{output.amount, AddressOfScript(output.script), change > 0 && i == len(outputs)-1, output.script})
	}
	if err := verifyBuilt(built, inputs, chosen); err != nil {
		return nil, fmt.Errorf("the transaction it built is wrong, so it was not sent: %w", err)
	}
	return built, nil
}

// spendableOutputs are the funding accounts' plain payments that are not spent: those in a block, and the
// wallet's own change that is still in the mempool.
func spendableOutputs(ledger *Ledger, funding []*Account) []*Txo {
	allowed := map[string]bool{}
	for _, account := range funding {
		allowed[account.ID] = true
	}
	var spendable []*Txo
	for _, txo := range ledger.Txos {
		output := txOutput{amount: txo.Amount, script: txo.Script}
		if txo.Spent || !allowed[txo.AccountID] || output.isClaim() || output.isSupport() || output.hash160() == nil {
			continue
		}
		if txo.Height <= 0 && !txo.MyInput {
			continue
		}
		spendable = append(spendable, txo)
	}
	return spendable
}

// firstUnusedKey is the key of the first address of a chain that has no history.
func firstUnusedKey(ledger *Ledger, account *Account, chain uint32) (*ExtendedPublicKey, error) {
	if account.UsesSingleAddress() {
		return ParseExtendedPublicKey(account.PublicKey)
	}
	keys, err := DeriveKeys(account.PublicKey, chain, ledger.FirstUnused[unusedKey{account.ID, chain}], 1)
	if err != nil {
		return nil, err
	}
	return keys[0], nil
}

// sign puts a signature script on every input, made with the private key of the address the output it spends is at.
func sign(ledger *Ledger, inputs []signedInput, outputs []txOutput, spent []*Txo) error {
	roots := map[string]*ExtendedPrivateKey{}
	for index, txo := range spent {
		path, known := ledger.Paths[string(txoHash(txo))]
		if !known {
			return fmt.Errorf("the wallet does not know the key of %s", txo.Address)
		}
		account := path.Account
		if account.Locked || account.PrivateKey == "" {
			return ErrLocked
		}
		root, have := roots[account.ID]
		if !have {
			var err error
			if root, err = ParseExtendedPrivateKey(account.PrivateKey); err != nil {
				return fmt.Errorf("the private key of the account %q is not readable: %w", account.Name, err)
			}
			roots[account.ID] = root
		}
		var key *ExtendedPrivateKey
		var err error
		if account.UsesSingleAddress() {
			key = root
		} else if key, err = root.Derive(path.Chain, path.Index); err != nil {
			return err
		}
		if !bytes.Equal(hash160(key.PublicKey()), txoHash(txo)) {
			return fmt.Errorf("the private key of the account %q does not match the address %s", account.Name, txo.Address)
		}
		hash := signatureHash(inputs, outputs, index, txo.Script)
		signature := append(key.Sign(hash[:]), sigHashAll)
		inputs[index].scriptSig = append(pushData(signature), pushData(key.PublicKey())...)
	}
	return nil
}

func txoHash(txo *Txo) []byte {
	return txOutput{script: txo.Script}.hash160()
}

func transactionID(raw []byte) string {
	first := sha256.Sum256(raw)
	sum := sha256.Sum256(first[:])
	for i, j := 0, len(sum)-1; i < j; i, j = i+1, j-1 {
		sum[i], sum[j] = sum[j], sum[i]
	}
	return hex.EncodeToString(sum[:])
}

// verifyBuilt reads the transaction back from its bytes and checks it: the inputs and outputs are what was meant, every
// signature verifies against the key its output pays to, and the fee is what was worked out.
func verifyBuilt(built *Built, inputs []signedInput, spent []*Txo) error {
	raw, err := hex.DecodeString(built.Hex)
	if err != nil {
		return err
	}
	parsed, err := parseTransaction(built.Hex)
	if err != nil {
		return err
	}
	if len(parsed.inputs) != len(spent) || len(parsed.outputs) != len(built.Outputs) {
		return errors.New("it does not have the inputs and outputs it should")
	}
	var in, out int64
	for i, txo := range spent {
		if parsed.inputs[i] != (outPoint{txo.TxID, txo.Index}) {
			return errors.New("an input is not the output it should spend")
		}
		in += txo.Amount
	}
	for i, output := range parsed.outputs {
		if output.amount != built.Outputs[i].amount || !bytes.Equal(output.script, built.Outputs[i].script) {
			return errors.New("an output is not what it should be")
		}
		out += output.amount
	}
	if in-out != built.Fee {
		return fmt.Errorf("the fee is %d, not %d", in-out, built.Fee)
	}
	if transactionID(raw) != built.TxID {
		return errors.New("its id is wrong")
	}
	for index, txo := range spent {
		script := inputs[index].scriptSig
		signatureLength := int(script[0])
		signature, publicKey := script[1:1+signatureLength], script[2+signatureLength:]
		hash := signatureHash(inputs, built.Outputs, index, txo.Script)
		if err := VerifySignature(publicKey, hash[:], signature[:len(signature)-1]); err != nil {
			return fmt.Errorf("the signature of input %d: %w", index, err)
		}
		if !bytes.Equal(hash160(publicKey), txoHash(txo)) {
			return fmt.Errorf("input %d is signed with a key its output does not pay to", index)
		}
	}
	return nil
}
