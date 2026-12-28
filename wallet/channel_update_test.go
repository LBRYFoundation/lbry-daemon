package wallet

import (
	"bytes"
	"encoding/hex"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func text(s string) *string { return &s }

func fieldsOf(t *testing.T, data []byte) map[protowire.Number][]string {
	t.Helper()
	fields, err := readFields(data)
	if err != nil {
		t.Fatal(err)
	}
	out := map[protowire.Number][]string{}
	for _, item := range fields {
		out[item.number] = append(out[item.number], string(item.value))
	}
	return out
}

func TestUpdateChannelValue(t *testing.T) {
	public, _ := hex.DecodeString(openSSLPublic)
	original, err := ChannelClaimValue(public, ChannelDetails{Title: "Old", Description: "D", Tags: []string{"a", "b"}, Email: "e@x", WebsiteURL: "https://w", CoverURL: "https://c"})
	if err != nil {
		t.Fatal(err)
	}
	// A field this daemon does not know (12, languages) must survive an update.
	original = append(original, protowire.AppendString(protowire.AppendTag(nil, 12, protowire.BytesType), "\x08\x01")...)

	t.Run("changes what is named and keeps the rest", func(t *testing.T) {
		value, err := UpdateChannelValue(original, ChannelEdit{Title: text("New"), WebsiteURL: text("")})
		if err != nil || value[0] != 0 {
			t.Fatal(err)
		}
		top := fieldsOf(t, value[1:])
		if top[8][0] != "New" || top[9][0] != "D" || len(top[11]) != 2 || len(top[12]) != 1 {
			t.Errorf("fields %q", top)
		}
		channel := fieldsOf(t, []byte(top[2][0]))
		if channel[1][0] != string(public) || channel[2][0] != "e@x" || len(channel[3]) != 0 || len(channel[4]) != 1 {
			t.Errorf("channel %q", channel)
		}
		if key, err := ChannelClaimPublicKey(value); err != nil || !bytes.Equal(key, public) {
			t.Errorf("public key %x %v", key, err)
		}
	})

	t.Run("nothing named changes nothing", func(t *testing.T) {
		value, err := UpdateChannelValue(original, ChannelEdit{})
		if err != nil || !bytes.Equal(value, original) {
			t.Errorf("%x\n%x\n%v", value, original, err)
		}
	})

	t.Run("tags are added without repeating, or cleared first", func(t *testing.T) {
		value, _ := UpdateChannelValue(original, ChannelEdit{AddTags: []string{"b", "c"}})
		if tags := fieldsOf(t, value[1:])[11]; len(tags) != 3 || tags[2] != "c" {
			t.Errorf("tags %q", tags)
		}
		value, _ = UpdateChannelValue(original, ChannelEdit{ClearTags: true, AddTags: []string{"z"}})
		if tags := fieldsOf(t, value[1:])[11]; len(tags) != 1 || tags[0] != "z" {
			t.Errorf("tags %q", tags)
		}
		value, _ = UpdateChannelValue(original, ChannelEdit{ClearTags: true})
		if tags := fieldsOf(t, value[1:])[11]; len(tags) != 0 {
			t.Errorf("tags %q", tags)
		}
	})

	t.Run("a new key replaces the old", func(t *testing.T) {
		other, _ := NewChannelKey()
		value, err := UpdateChannelValue(original, ChannelEdit{PublicKey: other.PublicKey()})
		if err != nil {
			t.Fatal(err)
		}
		if key, _ := ChannelClaimPublicKey(value); !bytes.Equal(key, other.PublicKey()) {
			t.Error("the key is not the new one")
		}
		if _, err := UpdateChannelValue(original, ChannelEdit{PublicKey: []byte("no")}); err == nil {
			t.Error("a key that is not one was taken")
		}
	})

	t.Run("a signed claim loses its signature, and what is not a channel is refused", func(t *testing.T) {
		signed := append(append([]byte{1}, make([]byte, 84)...), original[1:]...)
		if value, err := UpdateChannelValue(signed, ChannelEdit{}); err != nil || !bytes.Equal(value, original) {
			t.Errorf("%v", err)
		}
		stream := append([]byte{0}, protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), []byte{})...)
		for _, bad := range [][]byte{nil, {2, 1}, stream, {0, 0xff}} {
			if _, err := UpdateChannelValue(bad, ChannelEdit{}); err == nil {
				t.Errorf("%x was taken for a channel", bad)
			}
		}
	})
}

func TestClaimUpdateOutputScript(t *testing.T) {
	hash := bytes.Repeat([]byte{7}, 20)
	address := base58CheckEncode(append([]byte{pubkeyAddressPrefix}, hash...))
	id := "0102030405060708090a0b0c0d0e0f1011121314"
	output, err := ClaimUpdateOutput(5, "@a", id, []byte{0, 1}, address)
	if err != nil {
		t.Fatal(err)
	}
	reversed, _ := hex.DecodeString("14131211100f0e0d0c0b0a090807060504030201")
	want := append([]byte{opUpdateClaim, 2, '@', 'a', 20}, reversed...)
	want = append(append(want, 2, 0, 1, 0x6d, 0x6d), p2pkh(hash)...)
	if !bytes.Equal(output.script, want) {
		t.Errorf("script %x", output.script)
	}
	if _, err := ClaimUpdateOutput(5, "@a", "short", nil, address); err == nil {
		t.Error("a claim id that is not one")
	}
}
