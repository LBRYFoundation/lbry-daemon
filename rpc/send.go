package rpc

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"lbry/daemon/wallet"
)

// amountParameter reads an amount of LBC given as a string or a number, as lbry-sdk takes it.
func amountParameter(paramsMap map[string]any, key string) (int64, error) {
	value, err := GetParameter(paramsMap, key)
	if err != nil {
		return 0, err
	}
	switch typed := value.(type) {
	case string:
		return wallet.ParseLBC(typed)
	case float64:
		return wallet.ParseLBC(strconv.FormatFloat(typed, 'f', -1, 64))
	case json.Number:
		return wallet.ParseLBC(typed.String())
	}
	return 0, fmt.Errorf("Parameter '%s' must be an amount of LBC.", key)
}

// accountsParameter reads a list of account ids into accounts of the wallet, or all of them when it is not given.
func accountsParameter(walletObj *wallet.Wallet, paramsMap map[string]any, key string) ([]*wallet.Account, error) {
	ids, ok := stringList(paramsMap[key])
	if !ok {
		return nil, fmt.Errorf("Parameter '%s' must be a string or a list of strings.", key)
	}
	if len(ids) == 0 {
		return walletObj.Accounts, nil
	}
	accounts := []*wallet.Account{}
	for _, id := range ids {
		account := walletObj.GetAccountByID(id)
		if account == nil {
			return nil, fmt.Errorf("Account %s does not exist.", id)
		}
		accounts = append(accounts, account)
	}
	return accounts, nil
}

// broadcast sends a signed transaction to the network through the wallet server and checks it answered with the
// transaction's own id.
func broadcast(rpcServer *RPCServer, built *wallet.Built) error {
	responses, err := rpcServer.hub.CallMany([]wallet.HubRequest{{Method: "blockchain.transaction.broadcast", Params: []any{built.Hex}}})
	if err != nil {
		return err
	}
	if responses[0].Err != nil {
		return responses[0].Err
	}
	if txid, _ := responses[0].Result.(string); txid != built.TxID {
		return fmt.Errorf("the wallet server answered %v for the transaction %s", responses[0].Result, built.TxID)
	}
	return nil
}

// builtItem is a transaction that was just made, as wallet_send reports it. It is not in a block yet.
func builtItem(ledger *wallet.Ledger, built *wallet.Built) map[string]any {
	var spent, total int64
	inputs := []any{}
	for _, txo := range built.Spent {
		spent += txo.Amount
		inputs = append(inputs, txoItem(ledger, txo))
	}
	outputs := []any{}
	for index, output := range built.Pays {
		total += output.Amount
		outputs = append(outputs, map[string]any{
			"txid":          built.TxID,
			"nout":          index,
			"amount":        wallet.FormatLBC(output.Amount),
			"address":       output.Address,
			"type":          "payment",
			"height":        -2,
			"confirmations": 0,
			"is_spent":      false,
			"is_my_output":  output.Change,
		})
	}
	return map[string]any{
		"txid":          built.TxID,
		"hex":           built.Hex,
		"height":        -2,
		"timestamp":     nil,
		"confirmations": 0,
		"value":         wallet.FormatLBC(built.Net),
		"fee":           wallet.FormatLBC(built.Fee),
		"total_input":   wallet.FormatLBC(spent),
		"total_output":  wallet.FormatLBC(total),
		"inputs":        inputs,
		"outputs":       outputs,
		"claim_info":    []any{},
		"update_info":   []any{},
		"support_info":  []any{},
		"abandon_info":  []any{},
		"purchase_info": []any{},
	}
}

// wallet_send pays an amount to each of the addresses. With preview the transaction is made and shown but not sent.
func handleJSONRPCMessageWalletSend(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	user, authenticated := rpcServer.authManager.ValidateUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	paramsMap, ok := params.(map[string]any)
	if !ok {
		sendErrorResponse(w, 400, "Parameters not present.")
		return
	}
	amount, err := amountParameter(paramsMap, "amount")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	addresses, ok := stringList(paramsMap["addresses"])
	if !ok || len(addresses) == 0 {
		sendErrorResponse(w, 400, "Parameter 'addresses' must be an address or a list of addresses.")
		return
	}
	preview, err := GetBooleanParameter(paramsMap, "preview", false, false)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	walletID, err := GetStringParameter(paramsMap, "wallet_id", false, wallet.DEFAULT_WALLET)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	walletObj := rpcServer.walletManager.Read(user, walletID)
	if walletObj == nil {
		sendErrorResponse(w, 400, "Wallet does not exist.")
		return
	}
	funding, err := accountsParameter(walletObj, paramsMap, "funding_account_ids")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	change := walletObj.GetDefaultAccount()
	if HasParameter(paramsMap, "change_account_id") {
		id, err := GetStringParameter(paramsMap, "change_account_id", true, "")
		if err != nil {
			sendErrorResponse(w, 400, err.Error())
			return
		}
		if change = walletObj.GetAccountByID(id); change == nil {
			sendErrorResponse(w, 400, "Account does not exist.")
			return
		}
	}
	if change == nil || len(funding) == 0 {
		sendErrorResponse(w, 400, "The wallet has no account to send from.")
		return
	}

	destinations := make([]wallet.Destination, len(addresses))
	for i, address := range addresses {
		destinations[i] = wallet.Destination{Address: address, Amount: amount}
	}
	// The history of every account, since the change and the keys of the inputs are looked up in it.
	ledger, err := wallet.LoadLedger(rpcServer.hub, walletObj.Accounts)
	if err != nil {
		sendErrorResponse(w, 502, "Could not read the wallet's history from the wallet server: "+err.Error())
		return
	}
	built, err := wallet.BuildPayment(ledger, destinations, wallet.SendOptions{Funding: funding, Change: change})
	if err != nil {
		// Locked, not enough money, an address that is not one: all the person's to fix.
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if !preview {
		if err := broadcast(rpcServer, built); err != nil {
			sendErrorResponse(w, 502, "The transaction was not accepted: "+err.Error())
			return
		}
	}
	sendResultResponse(w, builtItem(ledger, built))
}
