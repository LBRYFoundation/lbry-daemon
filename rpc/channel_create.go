package rpc

import (
	"encoding/hex"
	"net/http"

	"lbry/daemon/wallet"
)

// channelDetails reads what a channel claim says about the channel from the parameters of channel_create and
// channel_update. Languages and locations are not supported yet, and saying so beats leaving them out.
func channelDetails(paramsMap map[string]any) (wallet.ChannelDetails, error) {
	var details wallet.ChannelDetails
	for key, field := range map[string]*string{
		"title": &details.Title, "description": &details.Description, "email": &details.Email,
		"website_url": &details.WebsiteURL, "thumbnail_url": &details.ThumbnailURL, "cover_url": &details.CoverURL,
	} {
		value, err := GetStringParameter(paramsMap, key, false, "")
		if err != nil {
			return details, err
		}
		*field = value
	}
	if HasParameter(paramsMap, "tags") {
		tags, ok := stringList(paramsMap["tags"])
		if !ok {
			return details, &parameterError{"Parameter 'tags' must be a list of strings."}
		}
		details.Tags = tags
	}
	for _, unsupported := range []string{"languages", "locations", "featured", "fee_amount"} {
		if HasParameter(paramsMap, unsupported) {
			return details, &parameterError{"Parameter '" + unsupported + "' is not supported yet."}
		}
	}
	return details, nil
}

// channel_create makes a channel: a new signing key, kept in the account, and a claim on the name that holds the
// key's public part and the channel's details. The bid is held in the claim for as long as it exists.
func handleJSONRPCMessageChannelCreate(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, spend, ok := spendingCommand(rpcServer, w, req, params, true)
	if !ok {
		return
	}
	name, err := GetStringParameter(paramsMap, "name", true, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if err := wallet.ValidChannelName(name); err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	bid, err := amountParameter(paramsMap, "bid")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	details, err := channelDetails(paramsMap)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	account := spend.options.Change
	if HasParameter(paramsMap, "account_id") {
		id, err := GetStringParameter(paramsMap, "account_id", true, "")
		if err != nil {
			sendErrorResponse(w, 400, err.Error())
			return
		}
		if account = spend.wallet.GetAccountByID(id); account == nil {
			sendErrorResponse(w, 400, "Account does not exist.")
			return
		}
	}
	address, err := GetStringParameter(paramsMap, "claim_address", false, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if address == "" {
		if address, err = wallet.ReceivingAddress(spend.ledger, account); err != nil {
			sendErrorResponse(w, 500, err.Error())
			return
		}
	}

	key, err := wallet.NewChannelKey()
	if err != nil {
		sendErrorResponse(w, 500, err.Error())
		return
	}
	value, err := wallet.ChannelClaimValue(key.PublicKey(), details)
	if err != nil {
		sendErrorResponse(w, 500, err.Error())
		return
	}
	output, err := wallet.ClaimNameOutput(bid, name, value, address)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	built, err := wallet.BuildTransaction(spend.ledger, wallet.Spec{Outputs: []wallet.TxOutput{output}}, spend.options)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}

	if !spend.preview {
		// The key goes into the wallet file before the transaction goes to the network: the channel is only
		// usable with it, and a key nobody uses costs nothing when the transaction is not accepted.
		if err := account.AddChannelKey(key); err != nil {
			sendErrorResponse(w, 500, err.Error())
			return
		}
		if !rpcServer.walletManager.Update(spend.user, spend.wallet) {
			account.RemoveChannelKey(key)
			sendErrorResponse(w, 500, "The channel's key could not be saved in the wallet, so nothing was sent.")
			return
		}
	}
	item, ok := spend.finish(rpcServer, w, built)
	if !ok {
		if !spend.preview {
			account.RemoveChannelKey(key)
			rpcServer.walletManager.Update(spend.user, spend.wallet)
		}
		return
	}
	if outputs, _ := item["outputs"].([]any); len(outputs) > 0 {
		if first, ok := outputs[0].(map[string]any); ok {
			first["value_type"] = "channel"
			first["value"] = channelValueItem(key, details)
			if id, _ := first["claim_id"].(string); id != "" {
				first["permanent_url"] = "lbry://" + name + "#" + id
			}
		}
	}
	sendResultResponse(w, item)
}

// channelValueItem is the value of a channel claim as the commands that report claims show it.
func channelValueItem(key *wallet.ChannelKey, details wallet.ChannelDetails) map[string]any {
	value := map[string]any{"public_key": hex.EncodeToString(key.PublicKey()), "public_key_id": key.Address()}
	for name, text := range map[string]string{
		"title": details.Title, "description": details.Description, "email": details.Email, "website_url": details.WebsiteURL,
	} {
		if text != "" {
			value[name] = text
		}
	}
	if details.ThumbnailURL != "" {
		value["thumbnail"] = map[string]any{"url": details.ThumbnailURL}
	}
	if details.CoverURL != "" {
		value["cover"] = map[string]any{"url": details.CoverURL}
	}
	if len(details.Tags) > 0 {
		value["tags"] = details.Tags
	}
	return value
}
