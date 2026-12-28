package wallet

import (
	"errors"
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

// StreamSource is what a stream claim says about its file.
type StreamSource struct {
	FileHash  []byte // sha384 of the file
	Name      string
	Size      uint64
	MediaType string
	SDHash    []byte // of the stream descriptor, 48 bytes
}

// StreamDetails is what a stream claim says about the stream.
type StreamDetails struct {
	Title        string
	Description  string
	Tags         []string
	ThumbnailURL string
	Author       string
	License      string
	LicenseURL   string
	ReleaseTime  int64
	English      bool // the claim's language is English: the only one that is supported so far
	Source       StreamSource
}

func appendText(b []byte, number protowire.Number, text string) []byte {
	if text == "" {
		return b
	}
	return protowire.AppendString(protowire.AppendTag(b, number, protowire.BytesType), text)
}

// StreamClaimValue is the value of a stream claim, as it goes in the script: a zero byte (not signed) and the
// protobuf of lbry-sdk's claim.proto. In the stream (field 1) the source is 1, author 2, license 3, license_url 4,
// release_time 5; in the source the file hash is 1, name 2, size 3, media type 4 and sd hash 6. Then, in the claim,
// title 8, description 9, thumbnail 10, tags 11 and languages 12. The layout was read off a stream claim on the chain.
func StreamClaimValue(details StreamDetails) ([]byte, error) {
	source := details.Source
	if len(source.SDHash) != 48 {
		return nil, errors.New("a stream claim needs the hash of its stream descriptor")
	}
	if len(source.FileHash) != 48 {
		return nil, fmt.Errorf("the hash of the file is %d bytes, not 48", len(source.FileHash))
	}
	var src []byte
	src = protowire.AppendBytes(protowire.AppendTag(src, 1, protowire.BytesType), source.FileHash)
	src = appendText(src, 2, source.Name)
	if source.Size > 0 {
		src = protowire.AppendVarint(protowire.AppendTag(src, 3, protowire.VarintType), source.Size)
	}
	src = appendText(src, 4, source.MediaType)
	src = protowire.AppendBytes(protowire.AppendTag(src, 6, protowire.BytesType), source.SDHash)

	var stream []byte
	stream = protowire.AppendBytes(protowire.AppendTag(stream, 1, protowire.BytesType), src)
	stream = appendText(stream, 2, details.Author)
	stream = appendText(stream, 3, details.License)
	stream = appendText(stream, 4, details.LicenseURL)
	if details.ReleaseTime > 0 {
		stream = protowire.AppendVarint(protowire.AppendTag(stream, 5, protowire.VarintType), uint64(details.ReleaseTime))
	}

	value := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), stream)
	value = appendText(value, 8, details.Title)
	value = appendText(value, 9, details.Description)
	if details.ThumbnailURL != "" {
		value = protowire.AppendBytes(protowire.AppendTag(value, 10, protowire.BytesType), sourceURL(details.ThumbnailURL))
	}
	for _, tag := range details.Tags {
		value = appendText(value, 11, tag)
	}
	if details.English {
		value = protowire.AppendBytes(protowire.AppendTag(value, 12, protowire.BytesType), []byte{0x08, 0x01})
	}
	return append([]byte{0}, value...), nil
}
