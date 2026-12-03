package wallet

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
)

// readSigned parses a raw transaction into inputs with their signature scripts, and outputs.
func readSigned(t *testing.T, rawHex string) ([]signedInput, []txOutput) {
	t.Helper()
	data, err := hex.DecodeString(rawHex)
	if err != nil {
		t.Fatal(err)
	}
	r := &reader{data: data}
	r.take(4)
	var inputs []signedInput
	for count, i := r.compactSize(), uint64(0); i < count; i++ {
		hash, index := r.take(32), r.take(4)
		script := r.take(r.compactSize())
		r.take(4)
		reversed := make([]byte, 32)
		for j := range hash {
			reversed[31-j] = hash[j]
		}
		inputs = append(inputs, signedInput{outPoint{hex.EncodeToString(reversed), binary.LittleEndian.Uint32(index)}, append([]byte{}, script...)})
	}
	var outputs []txOutput
	for count, i := r.compactSize(), uint64(0); i < count; i++ {
		amount := r.take(8)
		outputs = append(outputs, txOutput{amount: int64(binary.LittleEndian.Uint64(amount)), script: append([]byte{}, r.take(r.compactSize())...)})
	}
	if r.bad {
		t.Fatal("malformed transaction")
	}
	return inputs, outputs
}

func TestSerializationMatchesTheChain(t *testing.T) {
	inputs, outputs := readSigned(t, realSpendHex)
	if got := hex.EncodeToString(serializeTransaction(inputs, outputs)); got != realSpendHex {
		t.Errorf("serialized differently:\n%s\n%s", got, realSpendHex)
	}
}

// The strongest check there is without spending: the signature a real wallet made for a real transaction verifies
// against the signature hash computed here, so the hash is the one the network computes.
func TestSignatureHashMatchesARealSignature(t *testing.T) {
	inputs, outputs := readSigned(t, realSpendHex)
	parentInputs, parentOutputs := readSigned(t, realParentHex)
	_ = parentInputs

	checked := 0
	for index, input := range inputs {
		if input.point.txid != realParentID {
			continue
		}
		spent := parentOutputs[input.point.index]
		// scriptSig is <signature + hash type> <public key>.
		script := input.scriptSig
		signatureLength := int(script[0])
		signature := script[1 : 1+signatureLength]
		publicKey := script[2+signatureLength:]
		if signature[len(signature)-1] != sigHashAll {
			t.Fatalf("hash type %d", signature[len(signature)-1])
		}
		if !bytes.Equal(spent.hash160(), hash160(publicKey)) {
			t.Fatal("the key in the signature script is not the key the output pays to")
		}
		hash := signatureHash(inputs, outputs, index, spent.script)
		if err := VerifySignature(publicKey, hash[:], signature[:len(signature)-1]); err != nil {
			t.Fatalf("input %d: %v", index, err)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("the fixture has no input that spends the parent")
	}
}

func TestPrivateKeysDeriveTheSameAddressesAsPublicOnes(t *testing.T) {
	// A key pair from a seed: the public key of the private chain must equal the public derivation.
	private := testPrivateKey(t)
	public := &ExtendedPublicKey{chainCode: private.chainCode}
	copy(public.key[:], private.PublicKey())
	for _, chain := range []uint32{ReceivingChain, ChangeChain} {
		for _, index := range []uint32{0, 1, 19} {
			child, err := private.Derive(chain, index)
			if err != nil {
				t.Fatal(err)
			}
			chainKey, _ := public.Child(chain)
			want, _ := chainKey.Child(index)
			if !bytes.Equal(child.PublicKey(), want.key[:]) {
				t.Errorf("chain %d index %d: the public keys differ", chain, index)
			}
		}
	}
}

func TestSignAndVerify(t *testing.T) {
	key, _ := testPrivateKey(t).Derive(ReceivingChain, 0)
	hash := doubleSHA256([]byte("message"))
	signature := key.Sign(hash[:])
	if err := VerifySignature(key.PublicKey(), hash[:], signature); err != nil {
		t.Fatal(err)
	}
	other := doubleSHA256([]byte("another"))
	if VerifySignature(key.PublicKey(), other[:], signature) == nil {
		t.Error("a signature of one message must not verify for another")
	}
	if !bytes.Equal(signature, key.Sign(hash[:])) {
		t.Error("signing is deterministic")
	}
}

func TestScriptForAddress(t *testing.T) {
	address := keyAt(t, publicKeyG, ReceivingChain, 0).Address()
	script, err := ScriptForAddress(address)
	if err != nil || !bytes.Equal(script, paymentScript(keyAt(t, publicKeyG, ReceivingChain, 0).Hash160())) {
		t.Errorf("%x %v", script, err)
	}
	hash := make([]byte, 20)
	p2sh := base58CheckEncode(append([]byte{scriptAddressPrefix}, hash...))
	if script, err := ScriptForAddress(p2sh); err != nil || !bytes.Equal(script, scriptHashScript(hash)) {
		t.Errorf("p2sh %x %v", script, err)
	}
	for _, bad := range []string{"", "nonsense", address[:len(address)-1] + "x"} {
		if _, err := ScriptForAddress(bad); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
	// A bitcoin address is not a LBRY address.
	if _, err := ScriptForAddress("1BvBMSEYstWetqTFn5Au4m4GFg7xJaNVN2"); err == nil {
		t.Error("a bitcoin address must be refused")
	}
}

// A private key to derive from: the master key of BIP32 test vector 1, written with the LBRY version bytes.
func testPrivateKey(t *testing.T) *ExtendedPrivateKey {
	t.Helper()
	seed, _ := hex.DecodeString("000102030405060708090a0b0c0d0e0f")
	mac := hmac.New(sha512.New, []byte("Bitcoin seed"))
	mac.Write(seed)
	sum := mac.Sum(nil)
	var scalar secp256k1.ModNScalar
	scalar.SetByteSlice(sum[:32])
	key := &ExtendedPrivateKey{key: *secp256k1.NewPrivateKey(&scalar)}
	copy(key.chainCode[:], sum[32:])
	return key
}

// Spending a claim output: the signature a real wallet made verifies against the hash computed with the whole
// script of the claim output, operation and all, so claims, updates and supports can be spent.
func TestSignatureHashForClaimOutputsMatchesARealSignature(t *testing.T) {
	inputs, outputs := readSigned(t, claimSpendHex)
	spendsClaim := false
	for index, input := range inputs {
		parentHex, has := claimSpendParents[input.point.txid]
		if !has {
			t.Fatalf("the fixture lacks the parent %s", input.point.txid)
		}
		_, parentOutputs := readSigned(t, parentHex)
		spent := parentOutputs[input.point.index]
		if spent.isClaim() || spent.isSupport() {
			spendsClaim = true
		}
		script := input.scriptSig
		signature, publicKey := script[1:1+int(script[0])], script[2+int(script[0]):]
		if !bytes.Equal(spent.hash160(), hash160(publicKey)) {
			t.Fatalf("input %d: the key does not match the output", index)
		}
		hash := signatureHash(inputs, outputs, index, spent.script)
		if err := VerifySignature(publicKey, hash[:], signature[:len(signature)-1]); err != nil {
			t.Fatalf("input %d: %v", index, err)
		}
	}
	if !spendsClaim {
		t.Fatal("the fixture does not spend a claim output")
	}
	if got := hex.EncodeToString(serializeTransaction(inputs, outputs)); got != claimSpendHex {
		t.Error("it did not serialize to the same bytes")
	}
}
