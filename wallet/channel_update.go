package wallet

import (
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"

	"google.golang.org/protobuf/encoding/protowire"
)

// ChannelEdit is what channel_update changes in a channel claim. A nil field is left as it is, and an empty
// string takes the field away.
type ChannelEdit struct {
	Title        *string
	Description  *string
	Email        *string
	WebsiteURL   *string
	ThumbnailURL *string
	CoverURL     *string
	AddTags      []string
	ClearTags    bool
	PublicKey    []byte // a new signing key, or nil to keep the channel's
}

// field is one field of a protobuf message, as it was written.
type field struct {
	number protowire.Number
	raw    []byte // the tag and the value
	value  []byte // the value of a field that holds bytes
}

func readFields(data []byte) ([]field, error) {
	var fields []field
	for len(data) > 0 {
		number, kind, tagLength := protowire.ConsumeTag(data)
		if tagLength < 0 {
			return nil, protowire.ParseError(tagLength)
		}
		length := protowire.ConsumeFieldValue(number, kind, data[tagLength:])
		if length < 0 {
			return nil, protowire.ParseError(length)
		}
		item := field{number: number, raw: data[:tagLength+length]}
		if kind == protowire.BytesType {
			item.value, _ = protowire.ConsumeBytes(data[tagLength:])
		}
		fields = append(fields, item)
		data = data[tagLength+length:]
	}
	return fields, nil
}

func writeFields(fields []field) []byte {
	sort.SliceStable(fields, func(i, j int) bool { return fields[i].number < fields[j].number })
	var out []byte
	for _, item := range fields {
		out = append(out, item.raw...)
	}
	return out
}

func without(fields []field, numbers ...protowire.Number) []field {
	kept := fields[:0:0]
	for _, item := range fields {
		if !slices.Contains(numbers, item.number) {
			kept = append(kept, item)
		}
	}
	return kept
}

func textField(number protowire.Number, text string) field {
	return field{number: number, raw: protowire.AppendString(protowire.AppendTag(nil, number, protowire.BytesType), text)}
}

func messageField(number protowire.Number, message []byte) field {
	return field{number: number, raw: protowire.AppendBytes(protowire.AppendTag(nil, number, protowire.BytesType), message)}
}

// claimProtobuf is the protobuf of a claim value as the script holds it, without the byte (and, for a signed claim,
// the channel's id and the signature) in front.
func claimProtobuf(data []byte) ([]byte, error) {
	switch {
	case len(data) == 0:
		return nil, errors.New("the claim has no value")
	case data[0] == 0:
		return data[1:], nil
	case data[0] == 1 && len(data) >= 1+20+64:
		return data[1+20+64:], nil
	}
	return nil, errors.New("the claim's value is not a protobuf")
}

// ChannelClaimPublicKey is the public key in the value of a channel claim, as the claim holds it.
func ChannelClaimPublicKey(data []byte) ([]byte, error) {
	message, err := claimProtobuf(data)
	if err != nil {
		return nil, err
	}
	top, err := readFields(message)
	if err != nil {
		return nil, err
	}
	for _, item := range top {
		if item.number != 2 {
			continue
		}
		inner, err := readFields(item.value)
		if err != nil {
			return nil, err
		}
		for _, f := range inner {
			if f.number == 1 {
				return f.value, nil
			}
		}
	}
	return nil, errors.New("the claim is not a channel")
}

// UpdateChannelValue is the value of a channel claim after the edit. Everything the edit does not name stays as it
// was written, including what this daemon does not know about (languages, locations, featured claims).
func UpdateChannelValue(old []byte, edit ChannelEdit) ([]byte, error) {
	message, err := claimProtobuf(old)
	if err != nil {
		return nil, err
	}
	top, err := readFields(message)
	if err != nil {
		return nil, err
	}
	var channel []field
	found := false
	for _, item := range top {
		if item.number == 2 {
			if channel, err = readFields(item.value); err != nil {
				return nil, err
			}
			found = true
		}
	}
	if !found {
		return nil, errors.New("the claim is not a channel")
	}
	top = without(top, 2)

	if edit.PublicKey != nil {
		if _, err := PublicKeyAddress(edit.PublicKey); err != nil {
			return nil, err
		}
		channel = append(without(channel, 1), field{number: 1, raw: protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), edit.PublicKey)})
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
	asSource := func(number protowire.Number) func(string) field {
		return func(url string) field { return messageField(number, sourceURL(url)) }
	}
	asText := func(number protowire.Number) func(string) field {
		return func(text string) field { return textField(number, text) }
	}
	channel = set(channel, 2, edit.Email, asText(2))
	channel = set(channel, 3, edit.WebsiteURL, asText(3))
	channel = set(channel, 4, edit.CoverURL, asSource(4))
	top = set(top, 8, edit.Title, asText(8))
	top = set(top, 9, edit.Description, asText(9))
	top = set(top, 10, edit.ThumbnailURL, asSource(10))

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
	top = append(top, messageField(2, writeFields(channel)))
	return append([]byte{0}, writeFields(top)...), nil
}

// ClaimUpdateOutput is a claim that is being updated: the amount held under the name and the claim's id (in
// display order), with the new value, paid to the address:
// OP_UPDATE_CLAIM <name> <claim id> <value> OP_2DROP OP_2DROP followed by the payment script.
func ClaimUpdateOutput(amount int64, name string, claimID string, value []byte, address string) (TxOutput, error) {
	if amount <= 0 {
		return TxOutput{}, errors.New("the amount must be more than zero")
	}
	id, err := hex.DecodeString(claimID)
	if err != nil || len(id) != 20 {
		return TxOutput{}, fmt.Errorf("%q is not a claim id", claimID)
	}
	if name == "" || len(name) > 255 {
		return TxOutput{}, errors.New("the claim name is not valid")
	}
	pay, err := ScriptForAddress(address)
	if err != nil {
		return TxOutput{}, err
	}
	slices.Reverse(id)
	script := append([]byte{opUpdateClaim}, pushBytes([]byte(name))...)
	script = append(script, pushBytes(id)...)
	script = append(script, pushBytes(value)...)
	script = append(script, 0x6d, 0x6d) // OP_2DROP OP_2DROP
	return TxOutput{amount: amount, script: append(script, pay...)}, nil
}
