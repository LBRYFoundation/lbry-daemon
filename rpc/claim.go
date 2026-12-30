package rpc

import (
	"encoding/hex"
	"lbry/daemon/wallet"
	"slices"
	"strconv"
	"strings"
)

func convertProtobufToClaim(protobuf map[int]any, transactions map[string]any) map[string]any {
	claim := map[string]any{}

	claim["type"] = "claim"
	// Every claim has meta, even when the hub names no more than the claim, as a channel reference in the
	// metadata of another claim does. The app reads claim.meta of a channel without checking it is there.
	claim["meta"] = map[string]any{}

	// The hub's protobuf has the transaction hash in internal byte order. The caller has already reversed it
	// in place for the transaction lookup, so it is the txid as written now.
	var transactionID string
	var txHash []byte // internal byte order

	txidValue, txidOk := protobuf[1]
	if txidOk {
		txid := txidValue.([]byte)
		transactionID = hex.EncodeToString(txid)
		claim["txid"] = transactionID
		txHash = slices.Clone(txid)
		slices.Reverse(txHash)
	}

	// The hub leaves out a position of 0, as protobuf does for any zero value.
	noutValue, noutOk := protobuf[2]
	position, _ := noutValue.(uint64)
	nout := uint32(position)
	claim["nout"] = position

	transactionData := transactions[transactionID].([]any)
	transactionBytes := transactionData[0].(string)
	//transactionInfo := transactionData[1].(map[string]any)

	output, _ := parseTxOutputs(transactionBytes)
	var claimScript *ClaimScript
	var claimAmount uint64 // the LBC in the claim's own output

	// The claim is the output at its position; without one, the last claim script of the transaction.
	var claimOutputScript []byte
	for i, o := range output {
		script, _ := parseClaimScript(o.Script)
		if script != nil && (claimScript == nil || !noutOk || i == int(nout)) {
			claimScript = script
			claimOutputScript = o.Script
			claimAmount = o.Amount
		}
	}
	if claimScript == nil {
		return claim
	}
	if address := scriptAddress(claimOutputScript); address != "" {
		claim["address"] = address
	}

	// The claim data starts with a version byte: 0 is an unsigned claim and the protobuf follows, 1 is a claim
	// signed by a channel, with the channel's claim id (20 bytes) and the signature (64) before the protobuf.
	var claimProtobuf []byte
	switch {
	case len(claimScript.ClaimData) > 0 && claimScript.ClaimData[0] == 0:
		claimProtobuf = claimScript.ClaimData[1:]
	case len(claimScript.ClaimData) >= 85 && claimScript.ClaimData[0] == 1:
		claimProtobuf = claimScript.ClaimData[85:]
	default:
		// TODO: Older schemes
		return claim
	}

	decodedProtobufClaimData, _ := DecodeRawProto(claimProtobuf)

	claimID := claimScript.ClaimID
	if claimID == nil {
		claimID = ComputeClaimID(txHash, nout)
	} else {
		claimID = reverseBytes(claimID)
	}
	claim["claim_id"] = hex.EncodeToString(claimID)
	claim["name"] = claimScript.Name
	claim["normalized_name"] = strings.ToLower(claimScript.Name)
	claim["amount"] = wallet.FormatLBC(int64(claimAmount))
	if claimScript.ClaimID != nil {
		claim["claim_op"] = "update"
	} else {
		claim["claim_op"] = "create"
	}
	claim["permanent_url"] = "lbry://" + claimScript.Name + "#" + hex.EncodeToString(claimID)

	heightValue, heightOk := protobuf[3]
	if heightOk {
		height := heightValue.(uint64)
		claim["height"] = height
	}
	metaValue, metaOk := protobuf[7]
	if metaOk {
		meta := metaValue.(map[int]any)

		claimMeta := map[string]any{}

		if shortURL, ok := protoBytes(meta, 3); ok {
			claim["short_url"] = "lbry://" + string(shortURL)
		}
		if canonicalURL, ok := protoBytes(meta, 4); ok {
			claim["canonical_url"] = "lbry://" + string(canonicalURL)
		}

		isControllingValue, isControllingOk := meta[5]
		if isControllingOk {
			isControlling := isControllingValue.(uint64) != 0
			claimMeta["is_controlling"] = isControlling
		}

		takeOverHeightValue, takeOverHeightOk := meta[6]
		if takeOverHeightOk {
			takeOverHeight := takeOverHeightValue.(uint64)
			claimMeta["take_over_height"] = takeOverHeight
		}

		creationHeightValue, creationHeightOk := meta[7]
		if creationHeightOk {
			creationHeight := creationHeightValue.(uint64)
			claimMeta["creation_height"] = creationHeight
		}

		// The hub's ClaimMeta (result.proto): activation 8, expiration 9, claims_in_channel 10, reposted 11 (a
		// count), and the amounts 20 and 21 in dewies, which the SDK gives as LBC strings.
		if activationHeight, ok := protoUint(meta, 8); ok {
			claimMeta["activation_height"] = activationHeight
		}
		if expirationHeight, ok := protoUint(meta, 9); ok {
			claimMeta["expiration_height"] = expirationHeight
		}
		if claimsInChannel, ok := protoUint(meta, 10); ok {
			claimMeta["claims_in_channel"] = claimsInChannel
		}
		reposted, _ := protoUint(meta, 11)
		claimMeta["reposted"] = reposted
		effective, _ := protoUint(meta, 20)
		claimMeta["effective_amount"] = wallet.FormatLBC(int64(effective))
		support, _ := protoUint(meta, 21)
		claimMeta["support_amount"] = wallet.FormatLBC(int64(support))

		claim["meta"] = claimMeta

		// The channel that signed the claim, as the hub sends it: a reference to the channel's claim
		// output. Its claim is read from the same transaction batch, so the caller has to have asked for it.
		if channelRef, ok := meta[1].(map[int]any); ok {
			if channel := convertChannelReference(channelRef, transactions); channel != nil {
				// The channel's own metadata is not sent, but its names are the front of the claim's: the
				// short url is "@channel#a/claim#b" and the channel is the part before the slash.
				for _, field := range []string{"short_url", "canonical_url"} {
					if url, ok := claim[field].(string); ok {
						if channelURL, _, found := strings.Cut(strings.TrimPrefix(url, "lbry://"), "/"); found {
							channel[field] = "lbry://" + channelURL
						}
					}
				}
				claim["signing_channel"] = channel
				// The hub only names a channel for a claim whose signature it has checked.
				claim["is_channel_signature_valid"] = true
			}
		}
	}

	// Inflating below

	claimValue := map[string]any{}

	streamValue, streamOk := decodedProtobufClaimData[1]
	if streamOk {
		stream, _ := streamValue.(map[int]any)

		if source, ok := stream[1].(map[int]any); ok {
			sourceValue := map[string]any{}
			if hash, ok := protoBytes(source, 1); ok {
				sourceValue["hash"] = hex.EncodeToString(hash)
			}
			if name, ok := protoBytes(source, 2); ok {
				sourceValue["name"] = string(name)
			}
			if mediaType, ok := protoBytes(source, 4); ok {
				sourceValue["media_type"] = string(mediaType)
			}
			if url, ok := protoBytes(source, 5); ok {
				sourceValue["url"] = string(url)
			}
			if sdHash, ok := protoBytes(source, 6); ok {
				sourceValue["sd_hash"] = hex.EncodeToString(sdHash)
			}
			// The SDK gives the size as a string.
			if size, ok := protoUint(source, 3); ok {
				sourceValue["size"] = strconv.FormatUint(size, 10)
			}
			claimValue["source"] = sourceValue
		}

		if author, ok := protoBytes(stream, 2); ok {
			claimValue["author"] = string(author)
		}
		if license, ok := protoBytes(stream, 3); ok {
			claimValue["license"] = string(license)
		}
		if licenseURL, ok := protoBytes(stream, 4); ok {
			claimValue["license_url"] = string(licenseURL)
		}
		if releaseTime, ok := protoUint(stream, 5); ok {
			claimValue["release_time"] = strconv.FormatUint(releaseTime, 10)
		}

		feeValue, feeOk := stream[6]
		if feeOk {
			fee := map[string]any{}

			currencyValue, currencyOk := (feeValue.(map[int]any))[1]
			if currencyOk {
				currency := currencyValue.(uint64)
				if currency == 0 {
					fee["currency"] = "UNKNOWN_CURRENCY"
				}
				if currency == 1 {
					fee["currency"] = "LBC"
				}
				if currency == 2 {
					fee["currency"] = "BTC"
				}
				if currency == 3 {
					fee["currency"] = "USD"
				}
			}

			amountValue, amountOk := (feeValue.(map[int]any))[3]
			if amountOk {
				amount := amountValue.(uint64)
				fee["amount"] = amount
			}

			claimValue["fee"] = fee
		}

		// A stream is one of image (10), video (11), audio (12) or software (13), each with what is known of
		// the media; anything else is a document.
		claimValue["stream_type"] = "document"
		for _, candidate := range []struct {
			field int
			kind  string
		}{{10, "image"}, {11, "video"}, {12, "audio"}, {13, "software"}} {
			field, kind := candidate.field, candidate.kind
			if _, ok := stream[field]; !ok {
				continue
			}
			claimValue["stream_type"] = kind
			media := map[string]any{}
			details, _ := stream[field].(map[int]any)
			switch kind {
			case "image":
				copyUint(media, "width", details, 1)
				copyUint(media, "height", details, 2)
			case "video":
				copyUint(media, "width", details, 1)
				copyUint(media, "height", details, 2)
				copyUint(media, "duration", details, 3)
			case "audio":
				copyUint(media, "duration", details, 1)
			}
			if len(media) > 0 {
				claimValue[kind] = media
			}
		}
	}

	if title, ok := protoBytes(decodedProtobufClaimData, 8); ok {
		claimValue["title"] = string(title)
	}
	if description, ok := protoBytes(decodedProtobufClaimData, 9); ok {
		claimValue["description"] = string(description)
	}

	thumbnailValue, thumbnailOk := decodedProtobufClaimData[10]
	if thumbnailOk {
		thumbnail := map[string]any{}

		if thumbnailMessage, ok := thumbnailValue.(map[int]any); ok {
			if url, ok := protoBytes(thumbnailMessage, 5); ok {
				thumbnail["url"] = string(url)
			}
		}

		claimValue["thumbnail"] = thumbnail
	}

	if languages := protoBytesList(decodedProtobufClaimData, 12); len(languages) > 0 {
		claimValue["languages"] = languages
	}

	// A channel (field 2 of the claim): the cover, website and email it shows.
	if channelValue, ok := decodedProtobufClaimData[2].(map[int]any); ok {
		if email, ok := protoBytes(channelValue, 2); ok {
			claimValue["email"] = string(email)
		}
		if website, ok := protoBytes(channelValue, 3); ok {
			claimValue["website_url"] = string(website)
		}
		if cover, ok := channelValue[4].(map[int]any); ok {
			if url, ok := protoBytes(cover, 5); ok {
				claimValue["cover"] = map[string]any{"url": string(url)}
			}
		}
	}

	if tags := protoBytesList(decodedProtobufClaimData, 11); len(tags) > 0 {
		claimValue["tags"] = tags
	}

	claim["value"] = claimValue

	_, hasClaimTypeStream := decodedProtobufClaimData[1]
	if hasClaimTypeStream {
		claim["value_type"] = "stream"
	}
	_, hasClaimTypeChannel := decodedProtobufClaimData[2]
	if hasClaimTypeChannel {
		claim["value_type"] = "channel"
		// The key the channel signs with, which is also how the wallet finds the private key.
		if channel, ok := decodedProtobufClaimData[2].(map[int]any); ok {
			if publicKey, ok := protoBytes(channel, 1); ok {
				claimValue["public_key"] = hex.EncodeToString(publicKey)
			}
		}
	}
	_, hasClaimTypeCollection := decodedProtobufClaimData[3]
	if hasClaimTypeCollection {
		claim["value_type"] = "collection"
		// The claims it lists, in its order.
		if list, ok := protoBytes(decodedProtobufClaimData, 3); ok {
			if ids, err := wallet.CollectionClaimIDs(list); err == nil {
				claimValue["claims"] = ids
			}
		}
	}
	_, hasClaimTypeRepost := decodedProtobufClaimData[4]
	if hasClaimTypeRepost {
		claim["value_type"] = "repost"
	}

	// 	claim["_1"] = protobuf
	// 	claim["_2"] = decodedProtobufClaimData

	return claim
}

// channelReferenceTxID is the id of the transaction holding a channel the hub names in a claim's metadata,
// reversed in place into the order it is written, as the claim's own is. It is empty without one.
func channelReferenceTxID(protobuf map[int]any) string {
	meta, ok := protobuf[7].(map[int]any)
	if !ok {
		return ""
	}
	channelRef, ok := meta[1].(map[int]any)
	if !ok {
		return ""
	}
	txHash, ok := channelRef[1].([]byte)
	if !ok {
		return ""
	}
	slices.Reverse(txHash)
	return hex.EncodeToString(txHash)
}

// appendTxID adds the id of a transaction to ask the hub for, once. An empty id is left out.
func appendTxID(txIDs []string, txID string) []string {
	if txID == "" || slices.Contains(txIDs, txID) {
		return txIDs
	}
	return append(txIDs, txID)
}

// convertChannelReference reads the claim of a channel the hub names in another claim's metadata. It is nil
// when the channel's transaction was not fetched.
func convertChannelReference(reference map[int]any, transactions map[string]any) map[string]any {
	txid, ok := reference[1].([]byte)
	if !ok {
		return nil
	}
	if _, ok := transactions[hex.EncodeToString(txid)].([]any); !ok {
		return nil
	}
	return convertProtobufToClaim(reference, transactions)
}

// protoBytes is the bytes of a length-delimited field. DecodeRawProto reads such a field as a nested message
// when it happens to parse as one (a short title can), so it keeps the original bytes beside it.
func protoBytes(message map[int]any, field int) ([]byte, bool) {
	switch value := message[field].(type) {
	case []byte:
		return value, true
	case []any:
		// A repeated field: the last value counts, as in protobuf.
		if raw, ok := message[-field].([]any); ok && len(raw) > 0 {
			last, ok := raw[len(raw)-1].([]byte)
			return last, ok
		}
		return nil, false
	case nil:
		return nil, false
	}
	raw, ok := message[-field].([]byte)
	return raw, ok
}

// protoBytesList is the strings of a repeated length-delimited field.
func protoBytesList(message map[int]any, field int) []string {
	var list []string
	switch raw := message[-field].(type) {
	case []byte:
		list = append(list, string(raw))
	case []any:
		for _, element := range raw {
			if bytes, ok := element.([]byte); ok {
				list = append(list, string(bytes))
			}
		}
	}
	return list
}

// scriptAddress is the address a claim script pays to: the pay-to-public-key-hash that ends it.
func scriptAddress(script []byte) string {
	const length = 25 // OP_DUP OP_HASH160 <20 bytes> OP_EQUALVERIFY OP_CHECKSIG
	if len(script) < length {
		return ""
	}
	tail := script[len(script)-length:]
	if tail[0] != 0x76 || tail[1] != 0xa9 || tail[2] != 0x14 || tail[23] != 0x88 || tail[24] != 0xac {
		return ""
	}
	return wallet.AddressFromHash160(tail[3:23])
}

// protoUint is the value of a varint field.
func protoUint(message map[int]any, field int) (uint64, bool) {
	value, ok := message[field].(uint64)
	return value, ok
}

// copyUint sets the key of target from a varint field, when the field is there.
func copyUint(target map[string]any, key string, message map[int]any, field int) {
	if value, ok := protoUint(message, field); ok {
		target[key] = value
	}
}
