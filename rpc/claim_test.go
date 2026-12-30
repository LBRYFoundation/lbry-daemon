package rpc

import (
	"bytes"
	"encoding/hex"
	"google.golang.org/protobuf/encoding/protowire"
	"lbry/daemon/wallet"
	"slices"
	"testing"
)

// claimTransaction is a transaction with one output, a claim script holding the claim data.
func claimTransaction(t *testing.T, name string, data []byte) string {
	t.Helper()
	script := []byte{opClaimName, byte(len(name))}
	script = append(script, name...)
	script = append(script, 0x4c, byte(len(data)))
	script = append(script, data...)
	script = append(script, 0x6d, 0x75, 0x76, 0xa9, 0x14)
	script = append(script, make([]byte, 20)...)
	script = append(script, 0x88, 0xac)
	raw := []byte{1, 0, 0, 0} // version
	raw = append(raw, 1)      // one input: a hash, an index, an empty script and a sequence
	raw = append(raw, make([]byte, 32+4)...)
	raw = append(raw, 0)
	raw = append(raw, 0xff, 0xff, 0xff, 0xff)
	raw = append(raw, 1)                      // one output
	raw = append(raw, 1, 0, 0, 0, 0, 0, 0, 0) // amount
	raw = append(raw, byte(len(script)))
	raw = append(raw, script...)
	raw = append(raw, 0, 0, 0, 0) // lock time
	return hex.EncodeToString(raw)
}

func TestConvertProtobufToClaimReadsUnsignedClaims(t *testing.T) {
	// An unsigned claim: a version byte of 0, then the protobuf.
	txHash := make([]byte, 32)
	for i := range txHash {
		txHash[i] = byte(i + 1)
	}
	// As the handlers pass it: reversed in place, so it is the txid as written.
	txid := append([]byte(nil), txHash...)
	for i, j := 0, len(txid)-1; i < j; i, j = i+1, j-1 {
		txid[i], txid[j] = txid[j], txid[i]
	}
	displayed := hex.EncodeToString(txid)

	claim := convertProtobufToClaim(map[int]any{1: txid}, map[string]any{
		displayed: []any{claimTransaction(t, "@name", []byte{0, 0x12, 0x00}), map[string]any{}},
	})
	if claim["txid"] != displayed {
		t.Errorf("txid %v, want %s", claim["txid"], displayed)
	}
	if claim["nout"] != uint64(0) {
		t.Errorf("nout %v, want 0", claim["nout"])
	}
	id, _ := claim["claim_id"].(string)
	if len(id) != 40 {
		t.Errorf("an unsigned claim has a claim id, got %q", id)
	}
	if want := hex.EncodeToString(ComputeClaimID(txHash, 0)); id != want {
		t.Errorf("claim id %s, want %s", id, want)
	}
}

func TestConvertProtobufToClaimLeavesOldSchemesAlone(t *testing.T) {
	txid := make([]byte, 32)
	displayed := hex.EncodeToString(txid)
	claim := convertProtobufToClaim(map[int]any{1: txid}, map[string]any{
		displayed: []any{claimTransaction(t, "name", []byte{7, 1, 2}), map[string]any{}},
	})
	if _, has := claim["claim_id"]; has {
		t.Error("claim data of an unknown version is not read")
	}
}

// A claim the hub says was signed by a channel carries that channel, read from the channel's own transaction.
func TestConvertProtobufToClaimAddsTheSigningChannel(t *testing.T) {
	display := func(hash []byte) []byte { return reverseBytes(hash) }
	streamHash := make([]byte, 32)
	channelHash := make([]byte, 32)
	for i := range streamHash {
		streamHash[i] = byte(i + 1)
		channelHash[i] = byte(100 + i)
	}
	streamID, channelID := hex.EncodeToString(display(streamHash)), hex.EncodeToString(display(channelHash))

	signed := append([]byte{1}, make([]byte, 84)...)
	signed = append(signed, 0x0a, 0x03, 0x12, 0x01, 0x61)
	transactions := map[string]any{
		streamID:  []any{claimTransaction(t, "video", signed), map[string]any{}},
		channelID: []any{claimTransaction(t, "@creator", []byte{0, 0x12, 0x00}), map[string]any{}},
	}
	// As the hub sends it, and as hubClaimSearch leaves it once it has reversed the hashes in place.
	protobuf := map[int]any{
		1: append([]byte(nil), streamHash...),
		7: map[int]any{1: map[int]any{1: append([]byte(nil), channelHash...)}, 4: []byte("@creator#a/video#b")},
	}
	if got := channelReferenceTxID(protobuf); got != channelID {
		t.Fatalf("channel txid %q, want %q", got, channelID)
	}
	slices.Reverse(protobuf[1].([]byte))

	claim := convertProtobufToClaim(protobuf, transactions)
	if claim["name"] != "video" || claim["is_channel_signature_valid"] != true {
		t.Errorf("name %v, valid %v", claim["name"], claim["is_channel_signature_valid"])
	}
	channel, _ := claim["signing_channel"].(map[string]any)
	if channel == nil {
		t.Fatal("no signing_channel")
	}
	if channel["name"] != "@creator" || channel["txid"] != channelID || channel["value_type"] != "channel" {
		t.Errorf("unexpected channel: %v", channel)
	}
	if meta, ok := channel["meta"].(map[string]any); !ok || meta == nil {
		t.Errorf("the channel has no meta, the app reads it: %v", channel["meta"])
	}
	if id, _ := channel["claim_id"].(string); len(id) != 40 || channel["permanent_url"] != "lbry://@creator#"+id {
		t.Errorf("channel claim id / url: %v", channel)
	}

	// Unsigned: no channel, and none is claimed.
	delete(protobuf, 7)
	if bare := convertProtobufToClaim(protobuf, transactions); bare["signing_channel"] != nil || bare["is_channel_signature_valid"] != nil {
		t.Errorf("a claim without a channel reference has none: %v", bare)
	}
	// A channel whose transaction was not fetched is left out, not a panic.
	delete(transactions, channelID)
	protobuf[7] = map[int]any{1: map[int]any{1: append([]byte(nil), channelHash...)}}
	if missing := convertProtobufToClaim(protobuf, transactions); missing["signing_channel"] != nil {
		t.Errorf("channel without a transaction: %v", missing["signing_channel"])
	}
}

// A text field whose bytes happen to parse as a protobuf message must still read as text, not panic.
func TestConvertProtobufToClaimReadsTextThatLooksLikeAMessage(t *testing.T) {
	txid := make([]byte, 32)
	txid[0] = 9
	displayed := hex.EncodeToString(txid)
	looksLikeAMessage := "\x08\x01" // field 1, varint 1
	data := []byte{0}
	data = append(data, 0x0a, 0x03, 0x12, 0x01, 'a')        // a stream by "a"
	data = append(data, 0x42, byte(len(looksLikeAMessage))) // field 8, the title
	data = append(data, looksLikeAMessage...)
	data = append(data, 0x5a, 0x01, 'x', 0x5a, 0x02, 0x08, 0x01) // field 11, two tags; the second parses as a message

	claim := convertProtobufToClaim(map[int]any{1: txid}, map[string]any{
		displayed: []any{claimTransaction(t, "video", data), map[string]any{}},
	})
	value, _ := claim["value"].(map[string]any)
	if value["title"] != looksLikeAMessage {
		t.Errorf("title %q, want %q", value["title"], looksLikeAMessage)
	}
	if tags, _ := value["tags"].([]string); len(tags) != 2 || tags[0] != "x" || tags[1] != "\x08\x01" {
		t.Errorf("tags %q", value["tags"])
	}
	if value["author"] != "a" {
		t.Errorf("author %v", value["author"])
	}
}

// A channel claim shows the public key it signs with, which is how the wallet finds the private key.
func TestConvertProtobufToClaimShowsTheChannelPublicKey(t *testing.T) {
	publicKey, _ := hex.DecodeString("02c9f0f75acebc5419d784b3f66f87e37464c8fbe63bbdda98f86d18a534711e67")
	channel := append([]byte{0x0a, byte(len(publicKey))}, publicKey...)
	data := append([]byte{0, 0x12, byte(len(channel))}, channel...)

	// As the handlers pass it: reversed in place, so it is the txid as written.
	txid := make([]byte, 32)
	txid[0] = 7
	displayed := hex.EncodeToString(txid)
	transactions := map[string]any{displayed: []any{claimTransaction(t, "@creator", data), map[string]any{}}}

	claim := convertProtobufToClaim(map[int]any{1: txid}, transactions)
	value, _ := claim["value"].(map[string]any)
	if claim["value_type"] != "channel" || value["public_key"] != hex.EncodeToString(publicKey) {
		t.Fatalf("value_type %v, value %v", claim["value_type"], value)
	}
}

// A claim shows the address that holds it, which is what channel_import compares with its export.
func TestConvertProtobufToClaimShowsTheHoldingAddress(t *testing.T) {
	txid := make([]byte, 32)
	txid[0] = 3
	displayed := hex.EncodeToString(txid)
	claim := convertProtobufToClaim(map[int]any{1: txid}, map[string]any{
		displayed: []any{claimTransaction(t, "@name", []byte{0, 0x12, 0x00}), map[string]any{}},
	})
	// claimTransaction pays to the hash of twenty zero bytes.
	if want := wallet.AddressFromHash160(make([]byte, 20)); claim["address"] != want {
		t.Errorf("address %v, want %s", claim["address"], want)
	}
	if scriptAddress([]byte{1, 2, 3}) != "" || scriptAddress(make([]byte, 40)) != "" {
		t.Error("a script that does not end in a payment has an address")
	}
}

func protoField(number protowire.Number, value []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, number, protowire.BytesType), value)
}

func protoVarint(number protowire.Number, value uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(nil, number, protowire.VarintType), value)
}

func join(parts ...[]byte) []byte {
	var all []byte
	for _, part := range parts {
		all = append(all, part...)
	}
	return all
}

// claimOf builds an unsigned claim of the given stream message and returns it as convertProtobufToClaim gives it.
func claimOf(t *testing.T, stream []byte, meta map[int]any) map[string]any {
	t.Helper()
	txid := make([]byte, 32)
	txid[0] = 7
	displayed := hex.EncodeToString(txid)
	data := join([]byte{0}, protoField(1, stream), protoField(8, []byte("A title")), protoField(12, []byte("en")))
	protobuf := map[int]any{1: txid}
	if meta != nil {
		protobuf[7] = meta
	}
	return convertProtobufToClaim(protobuf, map[string]any{
		displayed: []any{claimTransaction(t, "a-video", data), map[string]any{}},
	})
}

func TestConvertProtobufToClaimReadsWhatTheAppShowsOnACard(t *testing.T) {
	sdHash := bytes.Repeat([]byte{0xab}, 48)
	stream := join(
		protoField(1, join(protoVarint(3, 123456789), protoField(4, []byte("video/mp4")), protoField(6, sdHash))),
		protoVarint(5, 1700000000),
		protoField(11, join(protoVarint(1, 1920), protoVarint(2, 1080), protoVarint(3, 754))),
	)
	meta := map[int]any{
		3:  []byte("a-video#b"),
		8:  uint64(1200),
		9:  uint64(1999999),
		11: uint64(3),
		20: uint64(150000000),
		21: uint64(100000),
	}
	claim := claimOf(t, stream, meta)

	value, _ := claim["value"].(map[string]any)
	if value["stream_type"] != "video" {
		t.Errorf("stream_type %v, want video: a video is not an audio", value["stream_type"])
	}
	source, _ := value["source"].(map[string]any)
	if source["size"] != "123456789" || source["sd_hash"] != hex.EncodeToString(sdHash) {
		t.Errorf("source %v", source)
	}
	if value["release_time"] != "1700000000" {
		t.Errorf("release_time %v", value["release_time"])
	}
	if video, _ := value["video"].(map[string]any); video["width"] != uint64(1920) || video["height"] != uint64(1080) || video["duration"] != uint64(754) {
		t.Errorf("video %v", value["video"])
	}
	if languages, _ := value["languages"].([]string); len(languages) != 1 || languages[0] != "en" {
		t.Errorf("languages %v", value["languages"])
	}

	// The amount of the claim's own output (the test transaction has 1 dewey).
	if claim["amount"] != "0.00000001" || claim["claim_op"] != "create" || claim["normalized_name"] != "a-video" {
		t.Errorf("amount %v, claim_op %v, normalized_name %v", claim["amount"], claim["claim_op"], claim["normalized_name"])
	}

	got, _ := claim["meta"].(map[string]any)
	want := map[string]any{
		"activation_height": uint64(1200),
		"expiration_height": uint64(1999999),
		"reposted":          uint64(3),
		"effective_amount":  "1.5",
		"support_amount":    "0.001",
	}
	for key, expected := range want {
		if got[key] != expected {
			t.Errorf("meta[%s] = %v, want %v", key, got[key], expected)
		}
	}
	if _, ok := got["creation_height"]; ok {
		t.Errorf("creation_height was not sent, so it is not made up")
	}
}

func TestConvertProtobufToClaimKnowsEachStreamType(t *testing.T) {
	for _, test := range []struct {
		field protowire.Number
		kind  string
	}{{10, "image"}, {11, "video"}, {12, "audio"}, {13, "software"}} {
		claim := claimOf(t, join(protoField(test.field, protoVarint(1, 5))), nil)
		if value, _ := claim["value"].(map[string]any); value["stream_type"] != test.kind {
			t.Errorf("field %d: stream_type %v, want %s", test.field, value["stream_type"], test.kind)
		}
	}
	if value, _ := claimOf(t, protoVarint(5, 1), nil)["value"].(map[string]any); value["stream_type"] != "document" {
		t.Errorf("a stream with no media is a document, got %v", value["stream_type"])
	}
	// Audio has a duration.
	audio, _ := claimOf(t, protoField(12, protoVarint(1, 245)), nil)["value"].(map[string]any)
	if media, _ := audio["audio"].(map[string]any); media["duration"] != uint64(245) {
		t.Errorf("audio %v", audio["audio"])
	}
}

// The app shows a creator only when the signing channel has an amount, so the channel must carry it.
func TestConvertProtobufToClaimGivesTheSigningChannelAnAmountAndUrls(t *testing.T) {
	streamHash, channelHash := make([]byte, 32), make([]byte, 32)
	for i := range streamHash {
		streamHash[i] = byte(i + 1)
		channelHash[i] = byte(100 + i)
	}
	streamID, channelID := hex.EncodeToString(reverseBytes(streamHash)), hex.EncodeToString(reverseBytes(channelHash))

	signed := append([]byte{1}, make([]byte, 84)...)
	signed = append(signed, 0x0a, 0x03, 0x12, 0x01, 0x61)
	channelData := join([]byte{0}, protoField(2, join(protoField(3, []byte("https://example.com")), protoField(4, protoField(5, []byte("https://example.com/cover.png"))))))
	transactions := map[string]any{
		streamID:  []any{claimTransaction(t, "video", signed), map[string]any{}},
		channelID: []any{claimTransaction(t, "@creator", channelData), map[string]any{}},
	}
	protobuf := map[int]any{
		1: append([]byte(nil), streamHash...),
		7: map[int]any{
			1: map[int]any{1: append([]byte(nil), channelHash...)},
			3: []byte("@creator#a/video#b"),
			4: []byte("@creator#abc/video#bcd"),
		},
	}
	// As the handlers do before the lookup: the channel's hash is reversed in place, then the claim's.
	if channelReferenceTxID(protobuf) != channelID {
		t.Fatal("channel txid")
	}
	slices.Reverse(protobuf[1].([]byte))

	channel, _ := convertProtobufToClaim(protobuf, transactions)["signing_channel"].(map[string]any)
	if channel == nil {
		t.Fatal("no signing_channel")
	}
	if channel["amount"] != "0.00000001" {
		t.Errorf("amount %v: the app shows no creator without one", channel["amount"])
	}
	if channel["short_url"] != "lbry://@creator#a" || channel["canonical_url"] != "lbry://@creator#abc" || channel["normalized_name"] != "@creator" {
		t.Errorf("urls: %v %v %v", channel["short_url"], channel["canonical_url"], channel["normalized_name"])
	}
	value, _ := channel["value"].(map[string]any)
	if value["website_url"] != "https://example.com" {
		t.Errorf("channel value %v", value)
	}
	if cover, _ := value["cover"].(map[string]any); cover["url"] != "https://example.com/cover.png" {
		t.Errorf("cover %v", value["cover"])
	}
}

// The hub is asked for each transaction once, and never for an empty id (a claim without a channel).
func TestAppendTxID(t *testing.T) {
	txIDs := appendTxID(nil, "aa")
	txIDs = appendTxID(txIDs, "")
	txIDs = appendTxID(txIDs, "bb")
	txIDs = appendTxID(txIDs, "aa")
	if len(txIDs) != 2 || txIDs[0] != "aa" || txIDs[1] != "bb" {
		t.Errorf("appendTxID gave %v, want [aa bb]", txIDs)
	}
}
