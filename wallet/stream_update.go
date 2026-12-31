package wallet

import (
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/encoding/protowire"
)

// StreamEdit is what stream_update changes in a stream claim. A nil field is left as it is, and an empty text
// takes the field away.
type StreamEdit struct {
	Title        *string
	Description  *string
	ThumbnailURL *string
	Author       *string
	License      *string
	LicenseURL   *string
	ReleaseTime  *int64
	AddTags      []string
	ClearTags    bool
	English      *bool         // true makes English the claim's only language, false takes the languages away
	Source       *StreamSource // a new file in place of the old one
}

// UpdateStreamValue is the value of a stream claim after the edit, not signed. Everything the edit does not
// name stays as it was written, including what this daemon does not know about (the fee, locations).
//
// With a new file, what the claim said about the old file's picture or sound (its duration, width and height)
// goes too: it described the old file, and nothing here measures the new one.
func UpdateStreamValue(old []byte, edit StreamEdit) ([]byte, error) {
	message, err := claimProtobuf(old)
	if err != nil {
		return nil, err
	}
	top, err := readFields(message)
	if err != nil {
		return nil, err
	}
	var stream []field
	found := false
	for _, item := range top {
		if item.number == 1 {
			if stream, err = readFields(item.value); err != nil {
				return nil, err
			}
			found = true
		}
	}
	if !found {
		return nil, errors.New("the claim is not a stream")
	}
	top = without(top, 1)

	if edit.Source != nil {
		source := edit.Source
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
		// 10 image, 11 video, 12 audio, 13 software: of the old file.
		stream = append(without(stream, 1, 10, 11, 12, 13), messageField(1, src))
	}

	set := func(fields []field, number protowire.Number, text *string, build func(string) field) []field {
		if text == nil {
			return fields
		}
		fields = without(fields, number)
		if *text != "" {
			fields = append(fields, build(*text))
		}
		return fields
	}
	asText := func(number protowire.Number) func(string) field {
		return func(text string) field { return textField(number, text) }
	}
	stream = set(stream, 2, edit.Author, asText(2))
	stream = set(stream, 3, edit.License, asText(3))
	stream = set(stream, 4, edit.LicenseURL, asText(4))
	if edit.ReleaseTime != nil {
		stream = without(stream, 5)
		if *edit.ReleaseTime > 0 {
			stream = append(stream, field{number: 5, raw: protowire.AppendVarint(protowire.AppendTag(nil, 5, protowire.VarintType), uint64(*edit.ReleaseTime))})
		}
	}
	top = set(top, 8, edit.Title, asText(8))
	top = set(top, 9, edit.Description, asText(9))
	top = set(top, 10, edit.ThumbnailURL, func(url string) field { return messageField(10, sourceURL(url)) })

	if edit.ClearTags || len(edit.AddTags) > 0 {
		var tags []string
		if !edit.ClearTags {
			for _, item := range top {
				if item.number == 11 {
					tags = append(tags, string(item.value))
				}
			}
		}
		for _, tag := range edit.AddTags {
			if !slices.Contains(tags, tag) {
				tags = append(tags, tag)
			}
		}
		top = without(top, 11)
		for _, tag := range tags {
			top = append(top, textField(11, tag))
		}
	}
	if edit.English != nil {
		top = without(top, 12)
		if *edit.English {
			top = append(top, messageField(12, []byte{0x08, 0x01}))
		}
	}
	top = append(top, messageField(1, writeFields(stream)))
	return append([]byte{0}, writeFields(top)...), nil
}

// StreamSourceOf is what a stream claim's value (as the script holds it) says about its file.
func StreamSourceOf(data []byte) (StreamSource, error) {
	var source StreamSource
	message, err := claimProtobuf(data)
	if err != nil {
		return source, err
	}
	top, err := readFields(message)
	if err != nil {
		return source, err
	}
	for _, item := range top {
		if item.number != 1 {
			continue
		}
		stream, err := readFields(item.value)
		if err != nil {
			return source, err
		}
		for _, part := range stream {
			if part.number != 1 {
				continue
			}
			fields, err := readFields(part.value)
			if err != nil {
				return source, err
			}
			for _, f := range fields {
				switch f.number {
				case 1:
					source.FileHash = f.value
				case 2:
					source.Name = string(f.value)
				case 3:
					size, _ := protowire.ConsumeVarint(f.raw[protowire.SizeTag(3):])
					source.Size = size
				case 4:
					source.MediaType = string(f.value)
				case 6:
					source.SDHash = f.value
				}
			}
		}
		return source, nil
	}
	return source, errors.New("the claim is not a stream")
}
