package rpc

import (
	"net/http"

	"lbry/daemon/wallet"
)

// stream_repost makes a claim that shows another claim as if it were its own, optionally signed by a channel of
// the wallet. The bid is held in the repost for as long as it exists.
func handleJSONRPCMessageStreamRepost(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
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
	claimID, err := GetStringParameter(paramsMap, "claim_id", true, "")
	if err != nil {
		fail(err)
		return
	}
	bid, err := amountParameter(paramsMap, "bid")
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

	// The claim must exist: a repost of nothing shows nothing.
	found, _, _, err := searchClaims(claimIDSearchParams([]string{claimID}, ""))
	if err != nil {
		sendErrorResponse(w, 502, err.Error())
		return
	}
	if len(found) != 1 {
		sendErrorResponse(w, 400, "Claim does not exist: "+claimID)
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
	value, err := wallet.RepostClaimValue(claimID, details)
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
	if outputs, _ := item["outputs"].([]any); len(outputs) > 0 {
		if first, ok := outputs[0].(map[string]any); ok {
			first["value_type"] = "repost"
			if id, _ := first["claim_id"].(string); id != "" {
				first["permanent_url"] = "lbry://" + name + "#" + id
			}
		}
	}
	sendResultResponse(w, item)
}
