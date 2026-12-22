package rpc

import (
	"fmt"
	"net/http"
	"slices"

	"lbry/daemon/wallet"
)

// searchClaims asks the wallet server for claims. It is a variable so that tests can answer instead.
var searchClaims = hubClaimSearch

// spendingCommand is the common start of the spending commands: the user, the parameters and the context.
func spendingCommand(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any, requireParams bool) (map[string]any, *spendContext, bool) {
	user, authenticated := rpcServer.authManager.ValidateUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return nil, nil, false
	}
	paramsMap, ok := params.(map[string]any)
	if !ok {
		if requireParams {
			sendErrorResponse(w, 400, "Parameters not present.")
			return nil, nil, false
		}
		paramsMap = map[string]any{}
	}
	spend, ok := newSpendContext(rpcServer, w, user, paramsMap)
	if !ok {
		return nil, nil, false
	}
	return paramsMap, spend, true
}

// support_create supports a claim with an amount, which is held in an output of the wallet for as long as the support
// lasts, or, as a tip, gives it to the owner of the claim.
func handleJSONRPCMessageSupportCreate(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, spend, ok := spendingCommand(rpcServer, w, req, params, true)
	if !ok {
		return
	}
	claimID, err := GetStringParameter(paramsMap, "claim_id", true, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	amount, err := amountParameter(paramsMap, "amount")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	tip, err := GetBooleanParameter(paramsMap, "tip", false, false)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if channelID, _ := paramsMap["channel_id"].(string); channelID != "" {
		sendErrorResponse(w, 400, "Signing a support with a channel is not supported yet.")
		return
	}

	// The claim must exist: a support of nothing would lock the money for no one.
	found, _, _, err := searchClaims(claimIDSearchParams([]string{claimID}, ""))
	if err != nil {
		sendErrorResponse(w, 502, err.Error())
		return
	}
	if len(found) != 1 {
		sendErrorResponse(w, 400, "Claim does not exist: "+claimID)
		return
	}
	name, _ := found[0]["name"].(string)

	var address string
	if tip {
		txid, _ := found[0]["txid"].(string)
		nout, _ := found[0]["nout"].(uint64) // the wallet server leaves out a position of 0
		if address, err = wallet.OutputAddress(rpcServer.hub, txid, uint32(nout)); err != nil {
			sendErrorResponse(w, 502, "Could not find who to tip: "+err.Error())
			return
		}
	} else {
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
		if address, err = wallet.ReceivingAddress(spend.ledger, account); err != nil {
			sendErrorResponse(w, 500, err.Error())
			return
		}
	}
	output, err := wallet.SupportOutput(amount, name, claimID, address)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	built, err := wallet.BuildTransaction(spend.ledger, wallet.Spec{Outputs: []wallet.TxOutput{output}}, spend.options)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if item, ok := spend.finish(rpcServer, w, built); ok {
		sendResultResponse(w, item)
	}
}

// outputsToSpend are the wallet's unspent outputs that a command named by claim_id, or by txid and nout, means.
func outputsToSpend(spend *spendContext, paramsMap map[string]any, types ...string) ([]*wallet.Txo, error) {
	claimID, err := GetStringParameter(paramsMap, "claim_id", false, "")
	if err != nil {
		return nil, err
	}
	txid, err := GetStringParameter(paramsMap, "txid", false, "")
	if err != nil {
		return nil, err
	}
	var nout int64 = -1
	if HasParameter(paramsMap, "nout") {
		if nout, err = GetIntegerParameter(paramsMap, "nout", false, 0); err != nil {
			return nil, err
		}
	}
	if claimID == "" && (txid == "" || nout < 0) {
		return nil, fmt.Errorf("Give a claim_id, or a txid and a nout.")
	}
	accounts := map[string]bool{}
	for _, account := range spend.options.Funding {
		accounts[account.ID] = true
	}
	var found []*wallet.Txo
	for _, txo := range spend.ledger.Txos {
		kind := kindOf(txo)
		if txo.Spent || !accounts[txo.AccountID] || !slices.Contains(types, kind.Type+":"+kind.ValueType) && !slices.Contains(types, kind.Type) {
			continue
		}
		if claimID != "" && kind.ClaimID != claimID || claimID == "" && (txo.TxID != txid || int64(txo.Index) != nout) {
			continue
		}
		found = append(found, txo)
	}
	return found, nil
}

// abandon spends the outputs of a claim or a support, which gives their amount back to the wallet.
func abandon(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any, noun string, types ...string) {
	paramsMap, spend, ok := spendingCommand(rpcServer, w, req, params, true)
	if !ok {
		return
	}
	if keep, present := paramsMap["keep"]; present && keep != nil && keep != "" && keep != 0.0 {
		sendErrorResponse(w, 400, "Parameter 'keep' is not supported yet.")
		return
	}
	found, err := outputsToSpend(spend, paramsMap, types...)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if len(found) == 0 {
		sendErrorResponse(w, 400, "No unspent "+noun+" matches.")
		return
	}
	built, err := wallet.BuildTransaction(spend.ledger, wallet.Spec{Required: found}, spend.options)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if item, ok := spend.finish(rpcServer, w, built); ok {
		sendResultResponse(w, item)
	}
}

func handleJSONRPCMessageSupportAbandon(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	abandon(rpcServer, w, req, params, "support", "support")
}

func handleJSONRPCMessageStreamAbandon(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	abandon(rpcServer, w, req, params, "stream", "claim:stream", "claim:repost", "claim:collection")
}

func handleJSONRPCMessageChannelAbandon(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	abandon(rpcServer, w, req, params, "channel", "claim:channel")
}

// txoSpendBatch is the most outputs spent in one transaction (about 74 kB), so that one is never too large to relay.
const txoSpendBatch = 500

// txo_spend spends the outputs that match the filters of txo_list, in as many transactions as it takes, and sends
// the money to the change address: what the app does to consolidate many small payments into one.
func handleJSONRPCMessageTxoSpend(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, spend, ok := spendingCommand(rpcServer, w, req, params, false)
	if !ok {
		return
	}
	filter, err := readTxoFilter(paramsMap)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	notSpent := false
	filter.spent = &notSpent
	accounts := map[string]bool{}
	for _, account := range spend.options.Funding {
		accounts[account.ID] = true
	}
	var found []*wallet.Txo
	for _, txo := range spend.ledger.Txos {
		if accounts[txo.AccountID] && filter.matches(txo) {
			found = append(found, txo)
		}
	}
	if len(found) == 0 {
		sendErrorResponse(w, 400, "No outputs match.")
		return
	}
	// A batch pays its own fee from what it spends, and does not look for other money, so that two batches never
	// spend the same output.
	options := spend.options
	options.Funding = nil
	var built []*wallet.Built
	for start := 0; start < len(found); start += txoSpendBatch {
		transaction, err := wallet.BuildTransaction(spend.ledger, wallet.Spec{Required: found[start:min(start+txoSpendBatch, len(found))]}, options)
		if err != nil {
			sendErrorResponse(w, 400, err.Error())
			return
		}
		built = append(built, transaction)
	}
	items := []any{}
	for _, transaction := range built {
		item, ok := spend.finish(rpcServer, w, transaction)
		if !ok {
			return
		}
		items = append(items, item)
	}
	sendResultResponse(w, items)
}
