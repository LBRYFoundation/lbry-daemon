package wallet

import (
	"bytes"
	"encoding/hex"
	"slices"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

// A claim on the chain signed by a channel: the transaction 74fa7680…fe02 (output 0) and the public key of the
// channel @BarrettMopar that signed it. Public data, nothing of this wallet.
const (
	signedClaimTx  = "01000000013e162c6b3cb6492b96d63b10af2f62fdd916c3679eb9c93a42510b4967379762010000006a47304402205b97c014b24255d016bfb9300aa0e6bdd33169190ba48372cb4bddacbd25d11d0220302f97f60a96be5f8db731ee8c451612ac21d39da75cc43fff8a3b90f7a00e9801210330435731b58857f95743d70089eb3f7e15ca623032aa8e5d211a29842ad7509dffffffff0240420f0000000000fddd01b50d736b6f6f6b736d617878696e674db001019ed18d854090576b051de8e154ed5080afbc8a961eee334fb4a155ad04dc2a4a82ce12555277e3080db687efa5d4829f7b0708ab50e3b7e8fb7ac9d8b9fa86ab535b8c60447b692946d0c2fb2794bc7884879ba60aa9010a95010a30915409d0d0b7c2922b2243ee4bc7c4e7063edf08097a31d694a413a005eba3909fadc77c2b2eb1e13d49dd344814175e121e75706c6f61645f333238333537333130323437383634343836335f62696e18ffa2f29e022209766964656f2f6d703432307bb0919e81e1e602720a8862ab48c81cf307a98cef70a69d792d38274746c447183826dd19e5e285043c36f71a3d1b1c28e3f4bfd8065a0908800f10b80818fb02420d536b6f6f6b736d617878696e674a19746869732061696e277420746865206d616c742073686f702052412a3f68747470733a2f2f7468756d62732e6f647963646e2e636f6d2f65373534323635323666666535343737643661323264356566316138646533322e776562705a0667616d696e675a0566756e6e795a06736b6f6f6b735a0c6c6f6f6b736d617878696e675a056d656d65735a10633a7363686564756c65643a68696465620208016d7576a9144f50853ec83dfc94d0cf79cec2c5f0d7d5ff129b88acd95c8101000000001976a9144f50853ec83dfc94d0cf79cec2c5f0d7d5ff129b88ac00000000"
	signedClaimKey = "3056301006072a8648ce3d020106052b8104000a034200041a9d3d828a4df1e22d08b81e682a9c6064c2944dcbcdd845edce5e569109a962817a15dc5a28f9ceb2fa38308d6c6a77049df8ccf728628da855d3381eb1d625"
)

func realSignedClaim(t *testing.T) (txid string, index uint32, data []byte, public []byte) {
	t.Helper()
	raw, _ := hex.DecodeString(signedClaimTx)
	start := bytes.Index(raw, []byte{0x4d, 0xb0, 0x01}) + 3
	data = raw[start : start+0x1b0]
	hash := slices.Clone(raw[5:37])
	slices.Reverse(hash)
	public, _ = hex.DecodeString(signedClaimKey)
	return hex.EncodeToString(hash), 1, data, public
}

func TestVerifyClaimSignatureOnARealClaim(t *testing.T) {
	txid, index, data, public := realSignedClaim(t)
	if !VerifyClaimSignature(txid, index, public, data) {
		t.Fatal("the signature on the chain does not verify")
	}
	if VerifyClaimSignature(txid, index+1, public, data) {
		t.Error("another input verified")
	}
	changed := slices.Clone(data)
	changed[len(changed)-1] ^= 1
	if VerifyClaimSignature(txid, index, public, changed) {
		t.Error("a changed claim verified")
	}
	other, _ := NewChannelKey()
	if VerifyClaimSignature(txid, index, other.PublicKey(), data) {
		t.Error("another channel verified")
	}
	if VerifyClaimSignature(txid, index, public, data[1:]) || VerifyClaimSignature("zz", index, public, data) {
		t.Error("what is not a signed claim verified")
	}
}

func TestSignedDataIsWhatTheChainHas(t *testing.T) {
	txid, index, data, _ := realSignedClaim(t)
	// Signing the same payload with the key that signed it would give the same signature, but that key is not
	// ours: sign with a key of our own and check it verifies, and has the layout of the one on the chain.
	key, _ := NewChannelKey()
	channelID := "968abcaf8050ed54e1e81d056b579040858dd19e"
	signed, err := signedData(&SigningChannel{channelID, key}, outPoint{txid, index}, data[85:])
	if err != nil {
		t.Fatal(err)
	}
	if len(signed) != len(data) || !bytes.Equal(signed[:21], data[:21]) || !bytes.Equal(signed[85:], data[85:]) {
		t.Errorf("layout: %x", signed[:30])
	}
	if !VerifyClaimSignature(txid, index, key.PublicKey(), signed) {
		t.Error("what was signed does not verify")
	}
	again, _ := signedData(&SigningChannel{channelID, key}, outPoint{txid, index}, data[85:])
	if !bytes.Equal(again, signed) {
		t.Error("a signature is not deterministic")
	}
}

func TestNewClaimOutputSignsOnceTheInputIsKnown(t *testing.T) {
	key, _ := NewChannelKey()
	hash := bytes.Repeat([]byte{7}, 20)
	address := base58CheckEncode(append([]byte{pubkeyAddressPrefix}, hash...))
	value, _ := ChannelClaimValue(key.PublicKey(), ChannelDetails{Title: "t"})
	unsigned, _ := NewClaimOutput(ClaimSpec{Amount: 5, Name: "a", Value: value, Address: address})
	channelID := "968abcaf8050ed54e1e81d056b579040858dd19e"
	signed, err := NewClaimOutput(ClaimSpec{Amount: 5, Name: "a", Value: value, Address: address, Channel: &SigningChannel{channelID, key}})
	if err != nil || signed.finish == nil || unsigned.finish != nil {
		t.Fatalf("%v", err)
	}
	if len(signed.script) != len(unsigned.script)+84 {
		t.Errorf("the placeholder is %d bytes, an unsigned claim %d", len(signed.script), len(unsigned.script))
	}
	first := outPoint{"ab" + string(bytes.Repeat([]byte("00"), 31)), 3}
	script, err := signed.finish(first)
	if err != nil || len(script) != len(signed.script) {
		t.Fatalf("%v %d", err, len(script))
	}
	// The claim data is the second push of the script.
	data := script[1+1+1:]
	data = data[1+1:] // OP_PUSHDATA1 and its length
	if !VerifyClaimSignature(first.txid, first.index, key.PublicKey(), data[:1+20+64+len(value)-1]) {
		t.Error("the finished script does not verify")
	}
	if _, err := NewClaimOutput(ClaimSpec{Amount: 5, Name: "a", Value: append([]byte{1}, value[1:]...), Address: address, Channel: &SigningChannel{channelID, key}}); err == nil {
		t.Error("a value that is already signed was signed again")
	}
}

func TestStreamClaimValueLaysOutAsTheChainDoes(t *testing.T) {
	_, _, data, _ := realSignedClaim(t)
	real, err := readFields(data[85:])
	if err != nil {
		t.Fatal(err)
	}
	byNumber := map[uint64][]field{}
	for _, f := range real {
		byNumber[uint64(f.number)] = append(byNumber[uint64(f.number)], f)
	}
	realStream, _ := readFields(byNumber[1][0].value)
	realSource, _ := readFields(realStream[0].value)
	part := func(n int) []byte { return realSource[n].value }
	var size uint64
	for _, f := range realSource {
		if f.number == 3 {
			size, _ = protowireVarint(f.raw)
		}
	}
	var release int64
	for _, f := range realStream {
		if f.number == 5 {
			r, _ := protowireVarint(f.raw)
			release = int64(r)
		}
	}
	value, err := StreamClaimValue(StreamDetails{
		Title: "Skooksmaxxing", Description: "this ain't the malt shop ",
		Tags:         []string{"gaming", "funny", "skooks", "looksmaxxing", "memes", "c:scheduled:hide"},
		ThumbnailURL: string(byNumber[10][0].value[2:]), English: true, ReleaseTime: release,
		Source: StreamSource{FileHash: part(0), Name: string(part(1)), Size: size, MediaType: string(part(3)), SDHash: part(4)},
	})
	if err != nil {
		t.Fatal(err)
	}
	mine, _ := readFields(value[1:])
	for _, number := range []uint64{8, 9, 10, 11, 12} {
		var want, got []byte
		for _, f := range byNumber[number] {
			want = append(want, f.raw...)
		}
		for _, f := range mine {
			if uint64(f.number) == number {
				got = append(got, f.raw...)
			}
		}
		if !bytes.Equal(got, want) {
			t.Errorf("field %d: %x, the chain has %x", number, got, want)
		}
	}
	myStream, _ := readFields(mine[0].value)
	mySource := myStream[0].raw
	if !bytes.Equal(mySource, realStream[0].raw) {
		t.Errorf("the source is\n%x\nthe chain has\n%x", mySource, realStream[0].raw)
	}
	if got, want := myStream[len(myStream)-1].raw, realStream[1].raw; !bytes.Equal(got, want) {
		t.Errorf("release time %x, the chain has %x", got, want)
	}
}

func TestStreamClaimValueRefusesWhatIsIncomplete(t *testing.T) {
	if _, err := StreamClaimValue(StreamDetails{}); err == nil {
		t.Error("no descriptor")
	}
	if _, err := StreamClaimValue(StreamDetails{Source: StreamSource{SDHash: make([]byte, 48), FileHash: []byte{1}}}); err == nil {
		t.Error("a short file hash")
	}
}

// protowireVarint reads the value of a varint field written with its tag.
func protowireVarint(raw []byte) (uint64, int) {
	_, _, n := protowire.ConsumeTag(raw)
	value, m := protowire.ConsumeVarint(raw[n:])
	return value, n + m
}
