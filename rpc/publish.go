package rpc

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"lbry/daemon/stream"
	"lbry/daemon/wallet"
)

// publish makes or replaces the wallet's stream claim on a name, like lbry-sdk's: with no stream of that name it
// is stream_create, with one it is stream_update of that one, and with several it says to use stream_update,
// which names the claim. allow_duplicate_name makes another instead.
func handleJSONRPCMessagePublish(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, spend, ok := spendingCommand(rpcServer, w, req, params, true)
	if !ok {
		return
	}
	name, err := GetStringParameter(paramsMap, "name", true, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	allowDuplicate, err := GetBooleanParameter(paramsMap, "allow_duplicate_name", false, false)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	var mine []string
	for _, txo := range spend.ledger.Txos {
		if kind := kindOf(txo); !txo.Spent && kind.Type == "claim" && kind.ValueType == "stream" && kind.Name == name {
			mine = append(mine, kind.ClaimID)
		}
	}
	switch {
	case allowDuplicate || len(mine) == 0:
		createStream(rpcServer, w, paramsMap, spend)
	case len(mine) == 1:
		updateStream(rpcServer, w, paramsMap, spend, mine[0])
	default:
		sendErrorResponse(w, 400, fmt.Sprintf("There are %d claims for '%s', please use 'stream update' command to update a specific stream claim.", len(mine), name))
	}
}

// stream_create makes a stream of a file and a claim that publishes it, optionally signed by a channel of the
// wallet.
func handleJSONRPCMessageStreamCreate(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, spend, ok := spendingCommand(rpcServer, w, req, params, true)
	if !ok {
		return
	}
	createStream(rpcServer, w, paramsMap, spend)
}

// stream_update changes a stream claim of the wallet, named by claim_id: its file, its details, its bid, the
// address that holds it or the channel that signs it. What it does not name stays as it was.
func handleJSONRPCMessageStreamUpdate(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, spend, ok := spendingCommand(rpcServer, w, req, params, true)
	if !ok {
		return
	}
	claimID, err := GetStringParameter(paramsMap, "claim_id", true, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	updateStream(rpcServer, w, paramsMap, spend, claimID)
}

// streamFile makes the stream of a file: its blobs go to the blob store, unless this is a preview, which only
// learns the hashes. It answers the request itself when it fails.
func streamFile(rpcServer *RPCServer, w http.ResponseWriter, spend *spendContext, path string) (*stream.Created, wallet.StreamSource, bool) {
	if !spend.preview && rpcServer.blobManager == nil {
		sendErrorResponse(w, 500, "There is no blob store to keep the file in.")
		return nil, wallet.StreamSource{}, false
	}
	var store stream.Store
	if !spend.preview {
		store = func(hash string, data []byte, isDescriptor bool) error {
			return rpcServer.blobManager.Set(hash, data)
		}
	}
	created, err := stream.CreateFromFile(path, store, nil)
	if err != nil {
		sendErrorResponse(w, 400, "Could not make a stream of the file: "+err.Error())
		return nil, wallet.StreamSource{}, false
	}
	sdHash, err := hex.DecodeString(created.SDHash)
	if err != nil {
		sendErrorResponse(w, 500, err.Error())
		return nil, wallet.StreamSource{}, false
	}
	return created, wallet.StreamSource{FileHash: created.FileHash, Name: created.FileName, Size: uint64(created.Size), MediaType: created.MediaType, SDHash: sdHash}, true
}

// markStream writes what the first output of a stream command is.
func markStream(item map[string]any, name string, claimID string, source wallet.StreamSource, title *string) {
	outputs, _ := item["outputs"].([]any)
	if len(outputs) == 0 {
		return
	}
	first, ok := outputs[0].(map[string]any)
	if !ok {
		return
	}
	first["value_type"] = "stream"
	value := map[string]any{
		"source": map[string]any{
			"sd_hash": hex.EncodeToString(source.SDHash), "name": source.Name, "size": int64(source.Size), "media_type": source.MediaType,
		},
	}
	if title != nil {
		value["title"] = *title
	}
	first["value"] = value
	if claimID == "" {
		claimID, _ = first["claim_id"].(string)
	}
	if claimID != "" {
		first["permanent_url"] = "lbry://" + name + "#" + claimID
	}
}

// createStream is stream_create. The bid is held in the claim for as long as it exists. The file's blobs go to
// the blob store before the transaction is sent, so that the claim never points at what is not there.
//
// What lbry-sdk takes and this does not yet is refused, not dropped: fees, locations, languages other than
// English, and a file that is not on this computer.
func createStream(rpcServer *RPCServer, w http.ResponseWriter, paramsMap map[string]any, spend *spendContext) {
	fail := func(err error) { sendErrorResponse(w, 400, err.Error()) }
	for _, unsupported := range []string{"claim_id", "replace", "fee_amount", "fee_currency", "fee_address", "locations", "remote_url", "file_name", "channel_name", "channel_account_id"} {
		if HasParameter(paramsMap, unsupported) {
			fail(errors.New("Parameter '" + unsupported + "' is not supported yet."))
			return
		}
	}
	name, err := GetStringParameter(paramsMap, "name", true, "")
	if err != nil {
		fail(err)
		return
	}
	if name == "" || strings.HasPrefix(name, "@") || len(name) > 255 {
		fail(errors.New("A stream's name cannot be empty or start with @, which is for channels."))
		return
	}
	bid, err := amountParameter(paramsMap, "bid")
	if err != nil {
		fail(err)
		return
	}
	path, err := GetStringParameter(paramsMap, "file_path", true, "")
	if err != nil {
		fail(err)
		return
	}
	var details wallet.StreamDetails
	for key, field := range map[string]*string{
		"title": &details.Title, "description": &details.Description, "thumbnail_url": &details.ThumbnailURL,
		"author": &details.Author, "license": &details.License, "license_url": &details.LicenseURL,
	} {
		if *field, err = GetStringParameter(paramsMap, key, false, ""); err != nil {
			fail(err)
			return
		}
	}
	if HasParameter(paramsMap, "tags") {
		tags, ok := stringList(paramsMap["tags"])
		if !ok {
			fail(errors.New("Parameter 'tags' must be a list of strings."))
			return
		}
		details.Tags = tags
	}
	if HasParameter(paramsMap, "languages") {
		languages, ok := stringList(paramsMap["languages"])
		if !ok || len(languages) > 1 || len(languages) == 1 && languages[0] != "en" {
			fail(errors.New("Only the language en is supported so far."))
			return
		}
		details.English = len(languages) == 1
	}
	details.ReleaseTime = time.Now().Unix()
	if HasParameter(paramsMap, "release_time") {
		if details.ReleaseTime, err = GetIntegerParameter(paramsMap, "release_time", true, 0); err != nil {
			fail(err)
			return
		}
	}
	allowDuplicate, err := GetBooleanParameter(paramsMap, "allow_duplicate_name", false, false)
	if err != nil {
		fail(err)
		return
	}
	channel, err := signingChannel(spend, paramsMap)
	if err != nil {
		fail(err)
		return
	}
	if !allowDuplicate && ownsName(spend, name) {
		sendErrorResponse(w, 400, "You already have a claim with the name "+name+". Use stream_update to change it, or allow_duplicate_name to make another.")
		return
	}

	account := spend.options.Change
	if HasParameter(paramsMap, "account_id") {
		id, err := GetStringParameter(paramsMap, "account_id", true, "")
		if err != nil {
			fail(err)
			return
		}
		if account = spend.wallet.GetAccountByID(id); account == nil {
			sendErrorResponse(w, 400, "Account does not exist.")
			return
		}
	}
	address, err := GetStringParameter(paramsMap, "claim_address", false, "")
	if err != nil {
		fail(err)
		return
	}
	if address == "" {
		if address, err = wallet.ReceivingAddress(spend.ledger, account); err != nil {
			sendErrorResponse(w, 500, err.Error())
			return
		}
	}

	// The blobs are made before the transaction, since the claim holds the hash of the descriptor.
	_, source, ok := streamFile(rpcServer, w, spend, path)
	if !ok {
		return
	}
	details.Source = source
	value, err := wallet.StreamClaimValue(details)
	if err != nil {
		sendErrorResponse(w, 500, err.Error())
		return
	}
	output, err := wallet.NewClaimOutput(wallet.ClaimSpec{Amount: bid, Name: name, Value: value, Address: address, Channel: channel})
	if err != nil {
		fail(err)
		return
	}
	built, err := wallet.BuildTransaction(spend.ledger, wallet.Spec{Outputs: []wallet.TxOutput{output}}, spend.options)
	if err != nil {
		fail(err)
		return
	}
	item, ok := spend.finish(rpcServer, w, built)
	if !ok {
		return
	}
	markStream(item, name, "", source, &details.Title)
	sendResultResponse(w, item)
}

// updateStream is stream_update of the claim with the id.
//
// With file_path the claim gets a new file, and what it said about the old one's picture or sound goes. A
// stream that was signed is signed again by the same channel, unless another is named or clear_channel takes it
// out of its channel.
func updateStream(rpcServer *RPCServer, w http.ResponseWriter, paramsMap map[string]any, spend *spendContext, claimID string) {
	fail := func(err error) { sendErrorResponse(w, 400, err.Error()) }
	for _, unsupported := range []string{"replace", "fee_amount", "fee_currency", "fee_address", "clear_fee", "locations", "clear_locations", "remote_url", "file_name", "channel_name", "channel_account_id"} {
		if HasParameter(paramsMap, unsupported) {
			fail(errors.New("Parameter '" + unsupported + "' is not supported yet."))
			return
		}
	}
	var err error
	var edit wallet.StreamEdit
	for key, field := range map[string]**string{
		"title": &edit.Title, "description": &edit.Description, "thumbnail_url": &edit.ThumbnailURL,
		"author": &edit.Author, "license": &edit.License, "license_url": &edit.LicenseURL,
	} {
		if *field, err = optionalText(paramsMap, key); err != nil {
			fail(err)
			return
		}
	}
	if HasParameter(paramsMap, "tags") {
		tags, ok := stringList(paramsMap["tags"])
		if !ok {
			fail(errors.New("Parameter 'tags' must be a list of strings."))
			return
		}
		edit.AddTags = tags
	}
	if edit.ClearTags, err = GetBooleanParameter(paramsMap, "clear_tags", false, false); err != nil {
		fail(err)
		return
	}
	clearLanguages, err := GetBooleanParameter(paramsMap, "clear_languages", false, false)
	if err != nil {
		fail(err)
		return
	}
	if HasParameter(paramsMap, "languages") {
		languages, ok := stringList(paramsMap["languages"])
		if !ok || len(languages) > 1 || len(languages) == 1 && languages[0] != "en" {
			fail(errors.New("Only the language en is supported so far."))
			return
		}
		if len(languages) == 1 {
			english := true
			edit.English = &english
		}
	}
	if clearLanguages && edit.English == nil {
		english := false
		edit.English = &english
	}
	if HasParameter(paramsMap, "release_time") {
		release, err := GetIntegerParameter(paramsMap, "release_time", true, 0)
		if err != nil {
			fail(err)
			return
		}
		edit.ReleaseTime = &release
	}
	clearChannel, err := GetBooleanParameter(paramsMap, "clear_channel", false, false)
	if err != nil {
		fail(err)
		return
	}
	path, err := GetStringParameter(paramsMap, "file_path", false, "")
	if err != nil {
		fail(err)
		return
	}

	found, err := outputsToSpend(spend, map[string]any{"claim_id": claimID}, "claim:stream")
	if err != nil {
		fail(err)
		return
	}
	if len(found) != 1 {
		sendErrorResponse(w, 400, "No unspent stream of this wallet has the claim id "+claimID+".")
		return
	}
	current := found[0]
	script, err := parseClaimScript(current.Script)
	if err != nil {
		sendErrorResponse(w, 500, err.Error())
		return
	}

	// Everything that can be refused is, before the file's blobs are made.
	var channel *wallet.SigningChannel
	if !clearChannel {
		by := paramsMap
		if !HasParameter(paramsMap, "channel_id") {
			if previous := wallet.ClaimChannelID(script.ClaimData); previous != "" {
				by = map[string]any{"channel_id": previous}
			}
		}
		if channel, err = signingChannel(spend, by); err != nil {
			fail(err)
			return
		}
	}
	bid := current.Amount
	if HasParameter(paramsMap, "bid") {
		if bid, err = amountParameter(paramsMap, "bid"); err != nil {
			fail(err)
			return
		}
	}
	address, err := GetStringParameter(paramsMap, "claim_address", false, current.Address)
	if err != nil {
		fail(err)
		return
	}
	if _, err := wallet.UpdateStreamValue(script.ClaimData, edit); err != nil {
		fail(err)
		return
	}
	if _, err := wallet.ClaimUpdateOutput(bid, script.Name, claimID, []byte{0}, address); err != nil {
		fail(err)
		return
	}

	if path != "" {
		_, source, ok := streamFile(rpcServer, w, spend, path)
		if !ok {
			return
		}
		edit.Source = &source
	}
	value, err := wallet.UpdateStreamValue(script.ClaimData, edit)
	if err != nil {
		fail(err)
		return
	}
	output, err := wallet.NewClaimOutput(wallet.ClaimSpec{Amount: bid, Name: script.Name, ClaimID: claimID, Value: value, Address: address, Channel: channel})
	if err != nil {
		fail(err)
		return
	}
	built, err := wallet.BuildTransaction(spend.ledger, wallet.Spec{Outputs: []wallet.TxOutput{output}, Required: found}, spend.options)
	if err != nil {
		fail(err)
		return
	}
	item, ok := spend.finish(rpcServer, w, built)
	if !ok {
		return
	}
	source, _ := wallet.StreamSourceOf(value)
	markStream(item, script.Name, claimID, source, edit.Title)
	sendResultResponse(w, item)
}
