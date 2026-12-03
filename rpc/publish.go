package rpc

import (
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"lbry/daemon/stream"
	"lbry/daemon/wallet"
)

// publish makes a stream of a file and a claim that publishes it, optionally signed by a channel of the wallet. The
// bid is held in the claim for as long as it exists. The file's blobs go to the blob store before the transaction
// is sent, so that the claim never points at what is not there.
//
// What lbry-sdk takes and this does not yet is refused, not dropped: updating a claim that exists, fees, locations,
// languages other than English, and a file that is not on this computer.
func handleJSONRPCMessagePublish(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, spend, ok := spendingCommand(rpcServer, w, req, params, true)
	if !ok {
		return
	}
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
		sendErrorResponse(w, 400, "You already have a claim with the name "+name+". Updating it is not supported yet; use allow_duplicate_name to make another.")
		return
	}
	if !spend.preview && (rpcServer.blobManager == nil || rpcServer.blobManager.Blobs == nil) {
		sendErrorResponse(w, 500, "There is no blob store to keep the file in.")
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

	// The blobs are made before the transaction, since the claim holds the hash of the descriptor. A preview only
	// learns the hash.
	var store stream.Store
	if !spend.preview {
		store = func(hash string, data []byte, isDescriptor bool) error {
			return rpcServer.blobManager.Set(hash, data, isDescriptor)
		}
	}
	created, err := stream.CreateFromFile(path, store, nil)
	if err != nil {
		fail(errors.New("Could not make a stream of the file: " + err.Error()))
		return
	}
	sdHash, err := hex.DecodeString(created.SDHash)
	if err != nil {
		sendErrorResponse(w, 500, err.Error())
		return
	}
	details.Source = wallet.StreamSource{FileHash: created.FileHash, Name: created.FileName, Size: uint64(created.Size), MediaType: created.MediaType, SDHash: sdHash}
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
	if outputs, _ := item["outputs"].([]any); len(outputs) > 0 {
		if first, ok := outputs[0].(map[string]any); ok {
			first["value_type"] = "stream"
			first["value"] = map[string]any{
				"source": map[string]any{
					"sd_hash": created.SDHash, "name": created.FileName, "size": created.Size, "media_type": created.MediaType,
				},
				"title": details.Title,
			}
			if id, _ := first["claim_id"].(string); id != "" {
				first["permanent_url"] = "lbry://" + name + "#" + id
			}
		}
	}
	sendResultResponse(w, item)
}
