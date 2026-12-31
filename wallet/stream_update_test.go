package wallet

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

func testStream(t *testing.T) []byte {
	t.Helper()
	value, err := StreamClaimValue(StreamDetails{
		Title: "Clip", Description: "About", Tags: []string{"a"}, Author: "Me", License: "None", ReleaseTime: 1700000000, English: true,
		Source: StreamSource{FileHash: bytes.Repeat([]byte{1}, 48), Name: "clip.mp4", Size: 1234, MediaType: "video/mp4", SDHash: bytes.Repeat([]byte{2}, 48)},
	})
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// withVideo adds what a claim says about a video (field 11 of the stream: width, height, duration) and a fee
// (field 6), neither of which this daemon writes.
func withVideo(t *testing.T, value []byte) []byte {
	t.Helper()
	top, _ := readFields(value[1:])
	var stream []field
	for _, item := range top {
		if item.number == 1 {
			stream, _ = readFields(item.value)
		}
	}
	stream = append(stream, messageField(11, []byte{0x08, 0x10, 0x10, 0x09, 0x18, 0x3c}), messageField(6, []byte{0x08, 0x01}))
	top = append(without(top, 1), messageField(1, writeFields(stream)))
	return append([]byte{0}, writeFields(top)...)
}

func TestUpdateStreamValueChangesOnlyWhatIsNamed(t *testing.T) {
	text := func(value string) *string { return &value }
	old := withVideo(t, testStream(t))
	no := false
	var release int64 = 1800000000
	value, err := UpdateStreamValue(old, StreamEdit{Title: text("New"), Author: text(""), AddTags: []string{"a", "b"}, English: &no, ReleaseTime: &release})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"New", "About", "None", "clip.mp4", "video/mp4"} {
		if !strings.Contains(string(value), want) {
			t.Errorf("%q is not in the value", want)
		}
	}
	for _, gone := range []string{"Clip", "Me"} {
		if strings.Contains(string(value), gone) {
			t.Errorf("%q is still in the value", gone)
		}
	}
	encoded := hex.EncodeToString(value)
	// The video, the fee and the source are as they were; the language is gone.
	for _, kept := range []string{"5a06081010091" + "83c", "32020801", strings.Repeat("02", 48)} {
		if !strings.Contains(encoded, kept) {
			t.Errorf("%s was lost from %s", kept, encoded)
		}
	}
	if strings.Contains(encoded, "62020801") {
		t.Error("the language is still there")
	}
	source, err := StreamSourceOf(value)
	if err != nil || source.Name != "clip.mp4" || source.Size != 1234 || source.MediaType != "video/mp4" || !bytes.Equal(source.SDHash, bytes.Repeat([]byte{2}, 48)) {
		t.Errorf("source %+v, %v", source, err)
	}

	// Nothing named, nothing changed.
	same, err := UpdateStreamValue(old, StreamEdit{})
	if err != nil || len(same) != len(old) {
		t.Errorf("an empty edit changed the value: %v", err)
	}
}

func TestUpdateStreamValueWithANewFile(t *testing.T) {
	old := withVideo(t, testStream(t))
	replacement := &StreamSource{FileHash: bytes.Repeat([]byte{3}, 48), Name: "talk.mp3", Size: 99, MediaType: "audio/mpeg", SDHash: bytes.Repeat([]byte{4}, 48)}
	value, err := UpdateStreamValue(old, StreamEdit{Source: replacement})
	if err != nil {
		t.Fatal(err)
	}
	source, err := StreamSourceOf(value)
	if err != nil || source.Name != "talk.mp3" || source.Size != 99 || source.MediaType != "audio/mpeg" || !bytes.Equal(source.SDHash, replacement.SDHash) || !bytes.Equal(source.FileHash, replacement.FileHash) {
		t.Errorf("source %+v, %v", source, err)
	}
	encoded := hex.EncodeToString(value)
	if strings.Contains(encoded, "5a0608101009183c") {
		t.Error("what the claim said about the old video is still there")
	}
	// The fee and the details stay.
	if !strings.Contains(encoded, "32020801") || !strings.Contains(string(value), "Clip") {
		t.Error("the fee or the title was lost")
	}

	if _, err := UpdateStreamValue(old, StreamEdit{Source: &StreamSource{SDHash: []byte{1}}}); err == nil {
		t.Error("a source without a descriptor hash was accepted")
	}
}

func TestUpdateStreamValueRefusesOtherClaims(t *testing.T) {
	repost, _ := RepostClaimValue(strings.Repeat("ab", 20), ChannelDetails{})
	if _, err := UpdateStreamValue(repost, StreamEdit{}); err == nil {
		t.Error("a repost was updated as a stream")
	}
	if _, err := StreamSourceOf(repost); err == nil {
		t.Error("a repost has a stream source")
	}
}
