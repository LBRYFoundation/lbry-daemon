package wallet

import (
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/encoding/protowire"
)

// CollectionClaimValue is the value of a claim that lists other claims (a playlist): a ClaimList, field 3 of
// claim.proto, holding a ClaimReference for every id in the order given, each id as a script writes it, and the
// title, description, thumbnail and tags.
func CollectionClaimValue(claimIDs []string, details ChannelDetails) ([]byte, error) {
	if len(claimIDs) == 0 {
		return nil, errors.New("a collection needs at least one claim")
	}
	var list []byte
	for _, claimID := range claimIDs {
		id, err := hex.DecodeString(claimID)
		if err != nil || len(id) != 20 {
			return nil, fmt.Errorf("%q is not a claim id", claimID)
		}
		slices.Reverse(id)
		reference := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), id)
		list = protowire.AppendBytes(protowire.AppendTag(list, 2, protowire.BytesType), reference)
	}
	value := protowire.AppendBytes(protowire.AppendTag(nil, 3, protowire.BytesType), list)
	if details.Title != "" {
		value = protowire.AppendString(protowire.AppendTag(value, 8, protowire.BytesType), details.Title)
	}
	if details.Description != "" {
		value = protowire.AppendString(protowire.AppendTag(value, 9, protowire.BytesType), details.Description)
	}
	if details.ThumbnailURL != "" {
		value = protowire.AppendBytes(protowire.AppendTag(value, 10, protowire.BytesType), sourceURL(details.ThumbnailURL))
	}
	for _, tag := range details.Tags {
		value = protowire.AppendString(protowire.AppendTag(value, 11, protowire.BytesType), tag)
	}
	return append([]byte{0}, value...), nil
}

// CollectionClaimIDs is the ids of the claims a collection lists, in its order and as they are shown. It reads
// the ClaimList itself (field 3 of a claim), not the whole claim.
func CollectionClaimIDs(list []byte) ([]string, error) {
	fields, err := readFields(list)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, item := range fields {
		if item.number != 2 {
			continue
		}
		reference, err := readFields(item.value)
		if err != nil {
			return nil, err
		}
		for _, f := range reference {
			if f.number == 1 && len(f.value) == 20 {
				id := slices.Clone(f.value)
				slices.Reverse(id)
				ids = append(ids, hex.EncodeToString(id))
			}
		}
	}
	return ids, nil
}

// CollectionEdit is what collection_update changes in a collection claim. A nil text is left as it is, and an
// empty one takes the field away.
type CollectionEdit struct {
	Title        *string
	Description  *string
	ThumbnailURL *string
	AddTags      []string
	ClearTags    bool
	AddClaims    []string // ids to add at the end, in this order; one the collection has is not added again
	ClearClaims  bool     // forget the claims it has first
}

// UpdateCollectionValue is the value of a collection claim after the edit, not signed. Everything the edit does
// not name stays as it was written, including what this daemon does not know about (languages, locations).
func UpdateCollectionValue(old []byte, edit CollectionEdit) ([]byte, error) {
	message, err := claimProtobuf(old)
	if err != nil {
		return nil, err
	}
	top, err := readFields(message)
	if err != nil {
		return nil, err
	}
	var list []field
	found := false
	for _, item := range top {
		if item.number == 3 {
			if list, err = readFields(item.value); err != nil {
				return nil, err
			}
			found = true
		}
	}
	if !found {
		return nil, errors.New("the claim is not a collection")
	}
	top = without(top, 3)

	if edit.ClearClaims || len(edit.AddClaims) > 0 {
		ids := []string{}
		if !edit.ClearClaims {
			if ids, err = CollectionClaimIDs(writeFields(slices.Clone(list))); err != nil {
				return nil, err
			}
		}
		for _, id := range edit.AddClaims {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			return nil, errors.New("a collection needs at least one claim")
		}
		// The references are written again in order; the list's other fields (its type) stay.
		list = without(list, 2)
		var references []byte
		for _, claimID := range ids {
			id, err := hex.DecodeString(claimID)
			if err != nil || len(id) != 20 {
				return nil, fmt.Errorf("%q is not a claim id", claimID)
			}
			slices.Reverse(id)
			reference := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), id)
			references = protowire.AppendBytes(protowire.AppendTag(references, 2, protowire.BytesType), reference)
		}
		list = append(list, field{number: 2, raw: references})
	}

	set := func(number protowire.Number, text *string, build func(string) field) {
		if text == nil {
			return
		}
		top = without(top, number)
		if *text != "" {
			top = append(top, build(*text))
		}
	}
	set(8, edit.Title, func(text string) field { return textField(8, text) })
	set(9, edit.Description, func(text string) field { return textField(9, text) })
	set(10, edit.ThumbnailURL, func(url string) field { return messageField(10, sourceURL(url)) })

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
	top = append(top, messageField(3, writeFields(list)))
	return append([]byte{0}, writeFields(top)...), nil
}

// ClaimChannelID is the id of the channel that signed a claim's value (as the script holds it), as it is shown,
// or "" for a claim that is not signed.
func ClaimChannelID(data []byte) string {
	if len(data) < 1+20+64 || data[0] != 1 {
		return ""
	}
	id := slices.Clone(data[1:21])
	slices.Reverse(id)
	return hex.EncodeToString(id)
}
