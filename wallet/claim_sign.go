package wallet

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
)

// A claim signed by a channel holds, in front of its protobuf: a 1, the channel's claim id as it is written in a
// script (20 bytes, the reverse of the id as it is shown), and a 64 byte signature (r and s) of
//
//	sha256( hash of the transaction's first input (32 bytes, internal order) + its position (4, little endian)
//	      + the channel's claim id as written + the protobuf )
//
// which was checked against a signed claim on the chain (see claim_sign_test.go).

func signatureDigest(first outPoint, channelHash []byte, payload []byte) ([]byte, error) {
	hash, err := hex.DecodeString(first.txid)
	if err != nil || len(hash) != 32 {
		return nil, fmt.Errorf("%q is not a transaction id", first.txid)
	}
	slices.Reverse(hash)
	position := binary.LittleEndian.AppendUint32(nil, first.index)
	sum := sha256.Sum256(bytes.Join([][]byte{hash, position, channelHash, payload}, nil))
	return sum[:], nil
}

// SigningChannel is a channel that signs a claim: its claim id (as it is shown) and its key.
type SigningChannel struct {
	ClaimID string
	Key     *ChannelKey
}

// signedData is the value of a claim as the script holds it when a channel signed it.
func signedData(channel *SigningChannel, first outPoint, payload []byte) ([]byte, error) {
	hash, err := hex.DecodeString(channel.ClaimID)
	if err != nil || len(hash) != 20 {
		return nil, fmt.Errorf("%q is not a claim id", channel.ClaimID)
	}
	slices.Reverse(hash)
	digest, err := signatureDigest(first, hash, payload)
	if err != nil {
		return nil, err
	}
	signature := ecdsa.Sign(channel.Key.key, digest)
	r, s := signature.R(), signature.S()
	rBytes, sBytes := r.Bytes(), s.Bytes()
	data := append([]byte{1}, hash...)
	data = append(data, rBytes[:]...)
	data = append(data, sBytes[:]...)
	return append(data, payload...), nil
}

// ClaimSpec is a claim to put in a transaction.
type ClaimSpec struct {
	Amount  int64
	Name    string
	ClaimID string // of the claim being updated, or empty for a new claim
	Value   []byte // from ChannelClaimValue and the like: a zero byte and the protobuf
	Address string
	Channel *SigningChannel // signs it, when there is one
}

// NewClaimOutput is the output of a claim: a new one or an update, signed by a channel or not.
func NewClaimOutput(spec ClaimSpec) (TxOutput, error) {
	if spec.Channel == nil {
		if spec.ClaimID == "" {
			return ClaimNameOutput(spec.Amount, spec.Name, spec.Value, spec.Address)
		}
		return ClaimUpdateOutput(spec.Amount, spec.Name, spec.ClaimID, spec.Value, spec.Address)
	}
	if len(spec.Value) == 0 || spec.Value[0] != 0 {
		return TxOutput{}, errors.New("the claim's value is already signed or is not a protobuf")
	}
	payload := spec.Value[1:]
	build := func(data []byte) (TxOutput, error) {
		if spec.ClaimID == "" {
			return ClaimNameOutput(spec.Amount, spec.Name, data, spec.Address)
		}
		return ClaimUpdateOutput(spec.Amount, spec.Name, spec.ClaimID, data, spec.Address)
	}
	// The script of the right size, until the first input is known and there is something to sign.
	placeholder := append(make([]byte, 1+20+64), payload...)
	output, err := build(placeholder)
	if err != nil {
		return TxOutput{}, err
	}
	output.finish = func(first outPoint) ([]byte, error) {
		data, err := signedData(spec.Channel, first, payload)
		if err != nil {
			return nil, err
		}
		signed, err := build(data)
		return signed.script, err
	}
	return output, nil
}

// VerifyClaimSignature tells whether the data of a claim (as the script holds it) was signed by the channel with
// the public key (as a channel claim holds it), in a transaction whose first input is the output of the txid.
func VerifyClaimSignature(firstTxID string, firstIndex uint32, public []byte, data []byte) bool {
	if len(data) < 1+20+64 || data[0] != 1 || len(public) < 65 {
		return false
	}
	point, err := secp256k1.ParsePubKey(public[len(public)-65:])
	if err != nil {
		return false
	}
	digest, err := signatureDigest(outPoint{firstTxID, firstIndex}, data[1:21], data[85:])
	if err != nil {
		return false
	}
	var r, s secp256k1.ModNScalar
	if r.SetByteSlice(data[21:53]) || s.SetByteSlice(data[53:85]) {
		return false
	}
	return ecdsa.NewSignature(&r, &s).Verify(digest, point)
}
