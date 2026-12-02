package wallet

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

// A key made by `openssl ecparam -name secp256k1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt`, which is what
// lbry-sdk's cryptography library writes, made for this test and used for nothing else.
const openSSLKey = `-----BEGIN PRIVATE KEY-----
MIGEAgEAMBAGByqGSM49AgEGBSuBBAAKBG0wawIBAQQgN7V6oMwNMQJZx/Mjy/r4
F8Gb93ed5UpI99UE+tY+oVKhRANCAAQyg7rl9ExPx/TQDeggoRuunlXlbTnOpRap
DCQ27JXFGhBTmUh4isxz7VcLc5gdcrUdDXyqRZ2qazXQIup2uJgn
-----END PRIVATE KEY-----
`

const openSSLPublic = "3056301006072a8648ce3d020106052b8104000a034200043283bae5f44c4fc7f4d00de820a11bae9e55e56d39cea516a90c2436ec95c51a10539948788acc73ed570b73981d72b51d0d7caa459daa6b35d022ea76b89827"

func TestChannelKeyReadsAndWritesWhatOpenSSLDoes(t *testing.T) {
	key, err := ParseChannelKey(openSSLKey)
	if err != nil {
		t.Fatal(err)
	}
	if key.PEM() != openSSLKey {
		t.Errorf("written back as\n%s", key.PEM())
	}
	if hex.EncodeToString(key.PublicKey()) != openSSLPublic {
		t.Errorf("public key %x", key.PublicKey())
	}
	address, err := PublicKeyAddress(key.PublicKey())
	if err != nil || address != key.Address() || !strings.HasPrefix(address, "b") {
		t.Errorf("address %q (%v), the key says %q", address, err, key.Address())
	}
}

func TestNewChannelKeyIsReadBack(t *testing.T) {
	key, err := NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseChannelKey(key.PEM())
	if err != nil || !bytes.Equal(again.PublicKey(), key.PublicKey()) {
		t.Fatalf("the key was not read back: %v", err)
	}
	other, _ := NewChannelKey()
	if bytes.Equal(other.PublicKey(), key.PublicKey()) {
		t.Error("two keys are the same")
	}
}

func TestParseChannelKeyRefusesWhatIsNotOne(t *testing.T) {
	for _, bad := range []string{"", "not a pem", "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"} {
		if _, err := ParseChannelKey(bad); err == nil {
			t.Errorf("%q was taken for a key", bad)
		}
	}
}

func TestAccountKeepsAndForgetsAChannelKey(t *testing.T) {
	key, _ := ParseChannelKey(openSSLKey)
	account := &Account{}
	// The key is found the way channel_sign and channel_list look for it: by the channel's public key.
	if err := account.AddChannelKey(key); err != nil {
		t.Fatalf("not kept: %v", err)
	}
	if found, err := account.ChannelPrivateKey(key.PublicKey()); err != nil || found == nil {
		t.Fatalf("not found by its public key: %v", err)
	}
	account.RemoveChannelKey(key)
	if found, _ := account.ChannelPrivateKey(key.PublicKey()); found != nil {
		t.Error("still there")
	}
}

func TestChannelClaimValue(t *testing.T) {
	public, _ := hex.DecodeString(openSSLPublic)
	value, err := ChannelClaimValue(public, ChannelDetails{
		Title: "T", Description: "D", Tags: []string{"a", "b"}, Email: "e@x", WebsiteURL: "https://w", ThumbnailURL: "https://t", CoverURL: "https://c",
	})
	if err != nil || value[0] != 0 {
		t.Fatalf("%v %x", err, value[:1])
	}
	seen := map[protowire.Number][]string{}
	data := value[1:]
	for len(data) > 0 {
		number, _, n := protowire.ConsumeTag(data)
		data = data[n:]
		field, n := protowire.ConsumeBytes(data)
		data = data[n:]
		seen[number] = append(seen[number], string(field))
	}
	if len(seen[2]) != 1 || seen[8][0] != "T" || seen[9][0] != "D" || len(seen[11]) != 2 || seen[11][1] != "b" {
		t.Fatalf("fields %v", seen)
	}
	if !strings.Contains(seen[10][0], "https://t") {
		t.Errorf("thumbnail %q", seen[10][0])
	}
	channel := []byte(seen[2][0])
	inner := map[protowire.Number]string{}
	for len(channel) > 0 {
		number, _, n := protowire.ConsumeTag(channel)
		channel = channel[n:]
		field, n := protowire.ConsumeBytes(channel)
		channel = channel[n:]
		inner[number] = string(field)
	}
	if inner[1] != string(public) || inner[2] != "e@x" || inner[3] != "https://w" || !strings.Contains(inner[4], "https://c") {
		t.Errorf("channel %q", inner)
	}
	if _, err := ChannelClaimValue([]byte("short"), ChannelDetails{}); err == nil {
		t.Error("a public key that is not one was taken")
	}
}

func TestValidChannelName(t *testing.T) {
	for _, name := range []string{"@a", "@my-channel_1", "@名前"} {
		if err := ValidChannelName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"", "@", "a", "@a b", "@a/b", "@a#b", "@a@b", "@a?"} {
		if ValidChannelName(name) == nil {
			t.Errorf("%q was accepted", name)
		}
	}
}

func TestClaimNameOutputScript(t *testing.T) {
	hash := bytes.Repeat([]byte{7}, 20)
	address := base58CheckEncode(append([]byte{pubkeyAddressPrefix}, hash...))
	output, err := ClaimNameOutput(5, "@a", []byte{0, 1, 2}, address)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]byte{opClaimName, 2, '@', 'a', 3, 0, 1, 2, 0x6d, 0x75}, p2pkh(hash)...)
	if !bytes.Equal(output.script, want) || output.amount != 5 {
		t.Errorf("script %x", output.script)
	}
	if _, err := ClaimNameOutput(0, "@a", nil, address); err == nil {
		t.Error("no amount")
	}
}
