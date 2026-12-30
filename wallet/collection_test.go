package wallet

import (
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

var (
	firstID  = "0102030405060708090a0b0c0d0e0f1011121314"
	secondID = strings.Repeat("ab", 20)
	thirdID  = strings.Repeat("cd", 20)
)

// The ids a collection claim's value lists.
func idsOf(t *testing.T, value []byte) []string {
	t.Helper()
	message, err := claimProtobuf(value)
	if err != nil {
		t.Fatal(err)
	}
	top, err := readFields(message)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range top {
		if item.number == 3 {
			ids, err := CollectionClaimIDs(item.value)
			if err != nil {
				t.Fatal(err)
			}
			return ids
		}
	}
	t.Fatal("the claim is not a collection")
	return nil
}

func TestCollectionClaimValue(t *testing.T) {
	value, err := CollectionClaimValue([]string{firstID, secondID}, ChannelDetails{Title: "Mix", Tags: []string{"music"}})
	if err != nil {
		t.Fatal(err)
	}
	// A zero byte, then field 3 holding a ClaimReference (field 2) for each id, the id reversed (field 1).
	reversed, _ := hex.DecodeString(firstID)
	slices.Reverse(reversed)
	want := "00" + "1a" + "30" + "1216" + "0a14" + hex.EncodeToString(reversed) + "1216" + "0a14" + secondID
	if got := hex.EncodeToString(value); !strings.HasPrefix(got, want) {
		t.Errorf("value %s, want it to start with %s", got, want)
	}
	if ids := idsOf(t, value); !slices.Equal(ids, []string{firstID, secondID}) {
		t.Errorf("ids %v", ids)
	}
	if !strings.Contains(string(value), "Mix") || !strings.Contains(string(value), "music") {
		t.Error("the title or the tag is not in the value")
	}

	if _, err := CollectionClaimValue(nil, ChannelDetails{}); err == nil {
		t.Error("a collection of nothing was made")
	}
	if _, err := CollectionClaimValue([]string{"abcd"}, ChannelDetails{}); err == nil {
		t.Error("a collection of something that is not a claim id was made")
	}
}

func TestUpdateCollectionValue(t *testing.T) {
	text := func(value string) *string { return &value }
	old, _ := CollectionClaimValue([]string{firstID, secondID}, ChannelDetails{Title: "Mix", Description: "Old", Tags: []string{"music"}})
	// A field this daemon does not know (languages, field 12) must stay.
	old = append(old, 0x62, 0x02, 0x08, 0x01)

	value, err := UpdateCollectionValue(old, CollectionEdit{Title: text("New"), Description: text(""), AddClaims: []string{secondID, thirdID}, AddTags: []string{"music", "live"}})
	if err != nil {
		t.Fatal(err)
	}
	if ids := idsOf(t, value); !slices.Equal(ids, []string{firstID, secondID, thirdID}) {
		t.Errorf("ids after adding: %v", ids)
	}
	if !strings.Contains(string(value), "New") || strings.Contains(string(value), "Mix") || strings.Contains(string(value), "Old") {
		t.Error("the title or description was not changed")
	}
	if strings.Count(string(value), "music") != 1 || !strings.Contains(string(value), "live") {
		t.Error("the tags are not music and live, once each")
	}
	if !strings.HasSuffix(hex.EncodeToString(value), "62020801") {
		t.Errorf("the unknown field was lost: %x", value)
	}

	value, err = UpdateCollectionValue(old, CollectionEdit{ClearClaims: true, AddClaims: []string{thirdID, firstID}, ClearTags: true})
	if err != nil {
		t.Fatal(err)
	}
	if ids := idsOf(t, value); !slices.Equal(ids, []string{thirdID, firstID}) {
		t.Errorf("ids after replacing: %v", ids)
	}
	if strings.Contains(string(value), "music") || !strings.Contains(string(value), "Mix") {
		t.Error("the tags were not cleared, or the title was lost")
	}

	// Nothing named: nothing changes but the order fields are written in.
	value, err = UpdateCollectionValue(old, CollectionEdit{})
	if err != nil || !slices.Equal(idsOf(t, value), []string{firstID, secondID}) || len(value) != len(old) {
		t.Errorf("an empty edit changed the value: %x, %v", value, err)
	}

	if _, err := UpdateCollectionValue(old, CollectionEdit{ClearClaims: true}); err == nil {
		t.Error("a collection was left with no claims")
	}
	if _, err := UpdateCollectionValue(old, CollectionEdit{AddClaims: []string{"xyz"}}); err == nil {
		t.Error("something that is not a claim id was added")
	}
	repost, _ := RepostClaimValue(firstID, ChannelDetails{})
	if _, err := UpdateCollectionValue(repost, CollectionEdit{}); err == nil {
		t.Error("a repost was updated as a collection")
	}
}

func TestClaimChannelID(t *testing.T) {
	if ClaimChannelID([]byte{0, 0x1a, 0x00}) != "" {
		t.Error("a claim that is not signed has a channel")
	}
	raw, _ := hex.DecodeString(firstID)
	slices.Reverse(raw)
	signed := append(append([]byte{1}, raw...), make([]byte, 64)...)
	if got := ClaimChannelID(signed); got != firstID {
		t.Errorf("channel %s", got)
	}
}
