package rpc

import (
	"net/http"

	"lbry/daemon/wallet"
)

// collectionClaims reads the claim ids a collection command names in `claims`.
func collectionClaims(paramsMap map[string]any) ([]string, error) {
	claims, ok := stringList(paramsMap["claims"])
	if !ok {
		return nil, &parameterError{"Parameter 'claims' must be a list of claim ids."}
	}
	return claims, nil
}

// markCollection writes what the first output of a collection command is.
func markCollection(item map[string]any, name string, claimID string) {
	outputs, _ := item["outputs"].([]any)
	if len(outputs) == 0 {
		return
	}
	first, ok := outputs[0].(map[string]any)
	if !ok {
		return
	}
	first["value_type"] = "collection"
	if claimID == "" {
		claimID, _ = first["claim_id"].(string)
	}
	if claimID != "" {
		first["permanent_url"] = "lbry://" + name + "#" + claimID
	}
}

// collection_create makes a claim that lists other claims in an order (a playlist), optionally signed by a
// channel of the wallet. The bid is held in the claim for as long as it exists.
func handleJSONRPCMessageCollectionCreate(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, spend, ok := spendingCommand(rpcServer, w, req, params, true)
	if !ok {
		return
	}
	fail := func(err error) { sendErrorResponse(w, 400, err.Error()) }
	name, err := GetStringParameter(paramsMap, "name", true, "")
	if err != nil {
		fail(err)
		return
	}
	bid, err := amountParameter(paramsMap, "bid")
	if err != nil {
		fail(err)
		return
	}
	claims, err := collectionClaims(paramsMap)
	if err != nil {
		fail(err)
		return
	}
	allowDuplicate, err := GetBooleanParameter(paramsMap, "allow_duplicate_name", false, false)
	if err != nil {
		fail(err)
		return
	}
	details, err := channelDetails(paramsMap)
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
		sendErrorResponse(w, 400, "You already have a claim with the name "+name+". Use allow_duplicate_name to make another.")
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
	value, err := wallet.CollectionClaimValue(claims, details)
	if err != nil {
		fail(err)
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
	markCollection(item, name, "")
	sendResultResponse(w, item)
}

// collection_update changes a collection claim: the claims it lists, its details, its bid, the address that
// holds it or the channel that signs it. What it does not name stays as it was. `claims` are added at the end,
// or take the place of the ones it has with clear_claims.
func handleJSONRPCMessageCollectionUpdate(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, spend, ok := spendingCommand(rpcServer, w, req, params, true)
	if !ok {
		return
	}
	fail := func(err error) { sendErrorResponse(w, 400, err.Error()) }
	claimID, err := GetStringParameter(paramsMap, "claim_id", true, "")
	if err != nil {
		fail(err)
		return
	}
	for _, unsupported := range []string{"languages", "locations", "replace", "clear_languages", "clear_locations"} {
		if HasParameter(paramsMap, unsupported) {
			sendErrorResponse(w, 400, "Parameter '"+unsupported+"' is not supported yet.")
			return
		}
	}
	var edit wallet.CollectionEdit
	for key, field := range map[string]**string{
		"title": &edit.Title, "description": &edit.Description, "thumbnail_url": &edit.ThumbnailURL,
	} {
		if *field, err = optionalText(paramsMap, key); err != nil {
			fail(err)
			return
		}
	}
	if HasParameter(paramsMap, "tags") {
		tags, ok := stringList(paramsMap["tags"])
		if !ok {
			sendErrorResponse(w, 400, "Parameter 'tags' must be a list of strings.")
			return
		}
		edit.AddTags = tags
	}
	if edit.ClearTags, err = GetBooleanParameter(paramsMap, "clear_tags", false, false); err != nil {
		fail(err)
		return
	}
	if edit.AddClaims, err = collectionClaims(paramsMap); err != nil {
		fail(err)
		return
	}
	if edit.ClearClaims, err = GetBooleanParameter(paramsMap, "clear_claims", false, false); err != nil {
		fail(err)
		return
	}
	clearChannel, err := GetBooleanParameter(paramsMap, "clear_channel", false, false)
	if err != nil {
		fail(err)
		return
	}

	found, err := outputsToSpend(spend, map[string]any{"claim_id": claimID}, "claim:collection")
	if err != nil {
		fail(err)
		return
	}
	if len(found) != 1 {
		sendErrorResponse(w, 400, "No unspent collection of this wallet has the claim id "+claimID+".")
		return
	}
	current := found[0]
	script, err := parseClaimScript(current.Script)
	if err != nil {
		sendErrorResponse(w, 500, err.Error())
		return
	}
	value, err := wallet.UpdateCollectionValue(script.ClaimData, edit)
	if err != nil {
		fail(err)
		return
	}

	// The update is signed again: by the channel named, or by the one that signed it before. Leaving a claim
	// that was signed without a signature would take it out of its channel, which clear_channel asks for.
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
	markCollection(item, script.Name, claimID)
	sendResultResponse(w, item)
}

// collection_abandon spends a collection claim, which gives its bid back to the wallet.
func handleJSONRPCMessageCollectionAbandon(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	abandon(rpcServer, w, req, params, "collection", "claim:collection")
}

// collection_list is the wallet's collections, each with the ids of the claims it lists in `value.claims`.
// resolve_claims is not supported yet: collection_resolve gives the claims of one collection.
//
// Without a wallet there are no collections, which is an empty page and not an error: the desktop app asks for
// its lists on a new computer before a wallet is made.
func handleJSONRPCMessageCollectionList(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	user, authenticated := rpcServer.authManager.ValidateUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	walletID := wallet.DEFAULT_WALLET
	if paramsMap, ok := params.(map[string]any); ok {
		if id, err := GetStringParameter(paramsMap, "wallet_id", false, wallet.DEFAULT_WALLET); err == nil {
			walletID = id
		}
	}
	if rpcServer.walletManager.Read(user, walletID) == nil {
		sendEmptyPage(w, params)
		return
	}
	listOwnedClaims(rpcServer, w, req, params, []string{"collection"})
}

// collection_resolve is the claims a collection lists, in its order, a page at a time. A claim the wallet
// server no longer has (it was abandoned) is left out. The collection is named by claim_id; `url` is not
// supported yet.
func handleJSONRPCMessageCollectionResolve(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, paramsMapOk := params.(map[string]any)
	if !paramsMapOk {
		sendErrorResponse(w, 400, "Parameters not present.")
		return
	}
	if HasParameter(paramsMap, "url") && !HasParameter(paramsMap, "claim_id") {
		sendErrorResponse(w, 400, "Parameter 'url' is not supported yet: name the collection by claim_id.")
		return
	}
	claimID, err := GetStringParameter(paramsMap, "claim_id", true, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	page, err := GetIntegerParameter(paramsMap, "page", false, 1)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	// lbry-sdk's default for this command.
	pageSize, err := GetIntegerParameter(paramsMap, "page_size", false, 50)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}

	found, _, _, err := searchClaims(claimIDSearchParams([]string{claimID}, "collection"))
	if err != nil {
		sendErrorResponse(w, 502, err.Error())
		return
	}
	if len(found) != 1 {
		sendErrorResponse(w, 400, "Collection does not exist: "+claimID)
		return
	}
	value, _ := found[0]["value"].(map[string]any)
	ids, _ := value["claims"].([]string)

	wanted := Paginate(ids, uint(max(page, 0)), uint(max(pageSize, 0)))
	items := []map[string]any{}
	if len(wanted.Items) > 0 {
		claims, _, _, err := searchClaims(claimIDSearchParams(wanted.Items, ""))
		if err != nil {
			sendErrorResponse(w, 502, err.Error())
			return
		}
		byID := map[string]map[string]any{}
		for _, claim := range claims {
			if id, _ := claim["claim_id"].(string); id != "" {
				byID[id] = claim
			}
		}
		for _, id := range wanted.Items {
			if claim, has := byID[id]; has {
				items = append(items, claim)
			}
		}
	}
	sendResultResponse(w, NewPaginator(items, wanted.Page, wanted.PageSize, wanted.TotalItems, wanted.TotalPages).ToMap())
}
