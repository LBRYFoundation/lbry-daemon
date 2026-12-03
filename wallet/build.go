package wallet

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
)

// sigHashAll is the signature hash type of every input the wallet signs.
const sigHashAll = 1

// signedInput is an input being built: the output it spends, and its signature script once there is one.
type signedInput struct {
	point     outPoint
	scriptSig []byte
}

func appendCompactSize(b []byte, n uint64) []byte {
	switch {
	case n < 0xfd:
		return append(b, byte(n))
	case n <= 0xffff:
		return binary.LittleEndian.AppendUint16(append(b, 0xfd), uint16(n))
	case n <= 0xffffffff:
		return binary.LittleEndian.AppendUint32(append(b, 0xfe), uint32(n))
	}
	return binary.LittleEndian.AppendUint64(append(b, 0xff), n)
}

// serializeTransaction is the wire format of a version 1 transaction with no lock time, every input with the
// final sequence.
func serializeTransaction(inputs []signedInput, outputs []txOutput) []byte {
	b := binary.LittleEndian.AppendUint32(nil, 1)
	b = appendCompactSize(b, uint64(len(inputs)))
	for _, input := range inputs {
		hash, _ := hex.DecodeString(input.point.txid)
		for i := len(hash) - 1; i >= 0; i-- { // the wire order is the reverse of the id
			b = append(b, hash[i])
		}
		b = binary.LittleEndian.AppendUint32(b, input.point.index)
		b = appendCompactSize(b, uint64(len(input.scriptSig)))
		b = append(b, input.scriptSig...)
		b = binary.LittleEndian.AppendUint32(b, 0xffffffff)
	}
	b = appendCompactSize(b, uint64(len(outputs)))
	for _, output := range outputs {
		b = binary.LittleEndian.AppendUint64(b, uint64(output.amount))
		b = appendCompactSize(b, uint64(len(output.script)))
		b = append(b, output.script...)
	}
	return binary.LittleEndian.AppendUint32(b, 0)
}

// signatureHash is what input `index` signs (the legacy, pre-segwit algorithm, which LBRY uses): the transaction
// with every signature script empty except that of the input, which holds the script of the output it spends,
// followed by the hash type, hashed twice.
func signatureHash(inputs []signedInput, outputs []txOutput, index int, spentScript []byte) [32]byte {
	copies := make([]signedInput, len(inputs))
	for i, input := range inputs {
		copies[i] = signedInput{point: input.point}
		if i == index {
			copies[i].scriptSig = spentScript
		}
	}
	data := binary.LittleEndian.AppendUint32(serializeTransaction(copies, outputs), sigHashAll)
	first := sha256.Sum256(data)
	return sha256.Sum256(first[:])
}

func pushData(data []byte) []byte {
	if len(data) >= 0x4c {
		panic("a push of a signature or a key is shorter than 76 bytes")
	}
	return append([]byte{byte(len(data))}, data...)
}

// paymentScript is the output script that pays to a public key hash.
func paymentScript(hash []byte) []byte {
	return append(append([]byte{0x76, 0xa9, 0x14}, hash...), 0x88, 0xac)
}

// scriptHashScript is the output script that pays to a script hash.
func scriptHashScript(hash []byte) []byte {
	return append(append([]byte{0xa9, 0x14}, hash...), 0x87)
}

// Script prefixes of LBRY mainnet addresses (lbry-sdk lbry/wallet/ledger.py).
const scriptAddressPrefix = 0x7a

// ScriptForAddress is the output script that pays to an address, for the two kinds LBRY has.
func ScriptForAddress(address string) ([]byte, error) {
	payload, err := base58CheckDecode(address)
	if err != nil || len(payload) != 21 {
		return nil, errors.New("not a LBRY address")
	}
	switch payload[0] {
	case pubkeyAddressPrefix:
		return paymentScript(payload[1:]), nil
	case scriptAddressPrefix:
		return scriptHashScript(payload[1:]), nil
	}
	return nil, errors.New("not a LBRY address")
}

// pushBytes is the script push of data: a claim's name is up to 255 bytes and its value up to many more (a
// stream's is some 300 bytes, a channel's with a long description more), so the push is one byte, OP_PUSHDATA1 or
// OP_PUSHDATA2 as the length needs.
func pushBytes(data []byte) []byte {
	switch {
	case len(data) < 0x4c:
		return append([]byte{byte(len(data))}, data...)
	case len(data) <= 0xff:
		return append([]byte{0x4c, byte(len(data))}, data...)
	}
	return append([]byte{0x4d, byte(len(data)), byte(len(data) >> 8)}, data...)
}
