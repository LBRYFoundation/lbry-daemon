package rpc

import (
	"encoding/hex"
	"net/http"
	"slices"
	"strings"

	"lbry/daemon/auth"
	"lbry/daemon/wallet"
)

// outputKind says what a wallet output is, as lbry-sdk's txo_list types do: "support", "claim" (the value type of
// the claim: stream, channel, collection or repost) or "other" for a plain payment.
type outputKind struct {
	Type      string // "payment", "claim" or "support"
	ValueType string // of a claim: "stream", "channel", "collection" or "repost"; "" when it cannot be read
	ClaimID   string
	Name      string
	Op        string // "create" or "update" for a claim
}

func kindOf(txo *wallet.Txo) outputKind {
	return kindOfScript(txo.TxID, txo.Index, txo.Script)
}

// kindOfScript is kindOf for an output that is not in the ledger yet: a transaction being made.
func kindOfScript(txid string, index uint32, pkScript []byte) outputKind {
	if len(pkScript) == 0 {
		return outputKind{Type: "payment"}
	}
	switch pkScript[0] {
	case opClaimName, opUpdateClaim, opSupportClaim:
	default:
		return outputKind{Type: "payment"}
	}
	script, err := parseClaimScript(pkScript)
	if err != nil {
		return outputKind{Type: "payment"}
	}
	if script.IsSupport {
		return outputKind{Type: "support", ClaimID: claimIDFromBytes(script.ClaimID), Name: script.Name}
	}
	kind := outputKind{Type: "claim", Name: script.Name, Op: "create", ValueType: claimValueType(script.ClaimData)}
	if script.IsUpdate {
		kind.Op = "update"
		kind.ClaimID = claimIDFromBytes(script.ClaimID)
	} else if txHash, err := hex.DecodeString(txid); err == nil {
		kind.ClaimID = hex.EncodeToString(ComputeClaimID(reverseBytes(txHash), index))
	}
	return kind
}

// claimValueType reads the type of a claim from its data: the protobuf field of the oneof, after the byte that says
// whether it is signed (and, if so, the channel's id and the signature).
func claimValueType(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	switch data[0] {
	case 0:
		data = data[1:]
	case 1:
		if len(data) < 1+20+64 {
			return ""
		}
		data = data[1+20+64:]
	default:
		return "" // the old JSON claims
	}
	decoded, err := DecodeRawProto(data)
	if err != nil {
		return ""
	}
	// lbry-sdk's claim.proto: stream 1, channel 2, collection 3, repost 4.
	for field, name := range map[int]string{1: "stream", 2: "channel", 3: "collection", 4: "repost"} {
		if _, has := decoded[field]; has {
			return name
		}
	}
	return ""
}

// txoItem is an output as txo_list reports it.
func txoItem(ledger *wallet.Ledger, txo *wallet.Txo) map[string]any {
	kind := kindOf(txo)
	item := map[string]any{
		"txid":          txo.TxID,
		"nout":          txo.Index,
		"height":        max(txo.Height, 0),
		"amount":        wallet.FormatLBC(txo.Amount),
		"address":       txo.Address,
		"confirmations": ledger.Confirmations(txo.Height),
		"timestamp":     ledger.Timestamp(txo.Height),
		"is_spent":      txo.Spent,
		"is_my_output":  true,
		"is_my_input":   txo.MyInput,
		"type":          kind.Type,
	}
	if kind.Type == "claim" || kind.Type == "support" {
		item["claim_id"] = kind.ClaimID
		item["name"] = kind.Name
		item["normalized_name"] = strings.ToLower(kind.Name)
	}
	if kind.Type == "claim" {
		item["claim_op"] = kind.Op
		if kind.ValueType != "" {
			item["value_type"] = kind.ValueType
		}
		item["permanent_url"] = "lbry://" + kind.Name + "#" + kind.ClaimID
	}
	if kind.Type == "support" {
		item["is_tip"] = !txo.MyInput
	}
	return item
}

// ledgerFor reads wallet_id and account_id and loads the history of the accounts. It answers the error itself.
func ledgerFor(rpcServer *RPCServer, w http.ResponseWriter, user *auth.User, paramsMap map[string]any) (*wallet.Ledger, bool) {
	walletID, err := GetStringParameter(paramsMap, "wallet_id", false, wallet.DEFAULT_WALLET)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return nil, false
	}
	walletObj := rpcServer.walletManager.Read(user, walletID)
	if walletObj == nil {
		sendErrorResponse(w, 400, "Wallet does not exist.")
		return nil, false
	}
	accounts := walletObj.Accounts
	if HasParameter(paramsMap, "account_id") {
		accountID, err := GetStringParameter(paramsMap, "account_id", true, "")
		if err != nil {
			sendErrorResponse(w, 400, err.Error())
			return nil, false
		}
		account := walletObj.GetAccountByID(accountID)
		if account == nil {
			sendErrorResponse(w, 400, "Account does not exist.")
			return nil, false
		}
		accounts = []*wallet.Account{account}
	}
	ledger, err := wallet.LoadLedger(rpcServer.hub, accounts)
	if err != nil {
		sendErrorResponse(w, 502, "Could not read the wallet's history from the wallet server: "+err.Error())
		return nil, false
	}
	return ledger, true
}

func pageParameters(w http.ResponseWriter, paramsMap map[string]any) (page int, pageSize int, noTotals bool, ok bool) {
	pageNumber, err := GetIntegerParameter(paramsMap, "page", false, 1)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	size, err := GetIntegerParameter(paramsMap, "page_size", false, DefaultPageSize)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	page, pageSize = int(pageNumber), int(size)
	if noTotals, err = GetBooleanParameter(paramsMap, "no_totals", false, false); err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	return page, pageSize, noTotals, true
}

func sendPage(w http.ResponseWriter, items []any, page int, pageSize int, noTotals bool) {
	result := Paginate(items, uint(max(page, 0)), uint(max(pageSize, 0))).ToMap()
	if noTotals {
		delete(result, "total_items")
		delete(result, "total_pages")
	}
	sendResultResponse(w, result)
}

// txoFilter is what txo_list was asked for.
type txoFilter struct {
	types, txids, claimIDs, names []string
	spent                         *bool
	myInput                       *bool
	excludeInternal               bool
}

// optionalBool reads a pair of parameters such as is_spent and is_not_spent into one answer: true, false, or nil
// when neither is given. Giving both with different meanings is an error.
func optionalBool(paramsMap map[string]any, yes string, no string) (*bool, error) {
	var answer *bool
	for _, name := range []string{yes, no} {
		if !HasParameter(paramsMap, name) {
			continue
		}
		value, err := GetBooleanParameter(paramsMap, name, false, false)
		if err != nil {
			return nil, err
		}
		if name == no {
			value = !value
		}
		if answer != nil && *answer != value {
			return nil, &parameterError{yes + " and " + no + " contradict each other."}
		}
		answer = &value
	}
	return answer, nil
}

type parameterError struct{ message string }

func (e *parameterError) Error() string { return e.message }

// txoTypes are the values of txo_list's type parameter.
var txoTypes = []string{"other", "stream", "channel", "support", "purchase", "collection", "repost"}

func readTxoFilter(paramsMap map[string]any) (filter txoFilter, err error) {
	var ok bool
	for name, target := range map[string]*[]string{"type": &filter.types, "txid": &filter.txids, "claim_id": &filter.claimIDs, "name": &filter.names} {
		if *target, ok = stringList(paramsMap[name]); !ok {
			return filter, &parameterError{"Parameter '" + name + "' must be a string or a list of strings."}
		}
	}
	for _, kind := range filter.types {
		if !slices.Contains(txoTypes, kind) {
			return filter, &parameterError{"Parameter 'type' must be one of " + strings.Join(txoTypes, ", ") + "."}
		}
	}
	if filter.spent, err = optionalBool(paramsMap, "is_spent", "is_not_spent"); err != nil {
		return filter, err
	}
	if filter.myInput, err = optionalBool(paramsMap, "is_my_input", "is_not_my_input"); err != nil {
		return filter, err
	}
	// Every output the wallet knows is its own, so asking for those that are not gives nothing.
	notMine, err := optionalBool(paramsMap, "is_my_output", "is_not_my_output")
	if err != nil {
		return filter, err
	}
	if notMine != nil && !*notMine {
		filter.types = []string{"purchase"} // nothing is a purchase here either: an empty answer
		filter.txids = nil
	}
	filter.excludeInternal, err = GetBooleanParameter(paramsMap, "exclude_internal_transfers", false, false)
	return filter, err
}

func (filter txoFilter) matches(txo *wallet.Txo) bool {
	kind := kindOf(txo)
	if len(filter.types) > 0 {
		matched := false
		for _, wanted := range filter.types {
			switch wanted {
			case "other":
				matched = matched || kind.Type == "payment"
			case "support":
				matched = matched || kind.Type == "support"
			case "stream", "channel", "collection", "repost":
				matched = matched || (kind.Type == "claim" && kind.ValueType == wanted)
			}
		}
		if !matched {
			return false
		}
	}
	if len(filter.txids) > 0 && !slices.Contains(filter.txids, txo.TxID) {
		return false
	}
	if len(filter.claimIDs) > 0 && !slices.Contains(filter.claimIDs, kind.ClaimID) {
		return false
	}
	if len(filter.names) > 0 && !slices.Contains(filter.names, kind.Name) {
		return false
	}
	if filter.spent != nil && *filter.spent != txo.Spent {
		return false
	}
	if filter.myInput != nil && *filter.myInput != txo.MyInput {
		return false
	}
	if filter.excludeInternal && kind.Type == "payment" && txo.MyInput {
		return false // change coming back to the wallet
	}
	return true
}

func listTxos(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any, configure func(paramsMap map[string]any)) {
	user, authenticated := rpcServer.authManager.ValidateUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	paramsMap, ok := params.(map[string]any)
	if !ok {
		paramsMap = map[string]any{}
	}
	if configure != nil {
		configure(paramsMap)
	}
	filter, err := readTxoFilter(paramsMap)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	page, pageSize, noTotals, ok := pageParameters(w, paramsMap)
	if !ok {
		return
	}
	ledger, ok := ledgerFor(rpcServer, w, user, paramsMap)
	if !ok {
		return
	}
	items := []any{}
	for _, txo := range ledger.Txos {
		if filter.matches(txo) {
			items = append(items, txoItem(ledger, txo))
		}
	}
	sendPage(w, items, page, pageSize, noTotals)
}

func handleJSONRPCMessageTxoList(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	listTxos(rpcServer, w, req, params, nil)
}

// support_list is txo_list of supports, of the ones that are not spent unless asked otherwise, like lbry-sdk's.
func handleJSONRPCMessageSupportList(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	listTxos(rpcServer, w, req, params, func(paramsMap map[string]any) {
		paramsMap["type"] = "support"
		if !HasParameter(paramsMap, "is_spent") && !HasParameter(paramsMap, "is_not_spent") {
			paramsMap["is_not_spent"] = true
		}
	})
}

// purchase_list lists what the wallet paid to watch or download: the payment to the seller of each purchase,
// with the id of the claim that was bought, newest first. claim_id keeps the purchases of that claim. The claim
// itself is not looked up (resolve), so an item has no `claim`.
//
// Without a wallet there are no purchases, which is an empty page and not an error: the desktop app asks for
// them on a new computer before a wallet is made.
func handleJSONRPCMessagePurchaseList(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	user, authenticated := rpcServer.authManager.ValidateUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	paramsMap, ok := params.(map[string]any)
	if !ok {
		paramsMap = map[string]any{}
	}
	page, pageSize, noTotals, ok := pageParameters(w, paramsMap)
	if !ok {
		return
	}
	claimID, err := GetStringParameter(paramsMap, "claim_id", false, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	walletID, err := GetStringParameter(paramsMap, "wallet_id", false, wallet.DEFAULT_WALLET)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if rpcServer.walletManager.Read(user, walletID) == nil {
		sendPage(w, []any{}, page, pageSize, noTotals)
		return
	}
	ledger, ok := ledgerFor(rpcServer, w, user, paramsMap)
	if !ok {
		return
	}
	items := []any{}
	for _, purchase := range ledger.Purchases() {
		if claimID != "" && purchase.ClaimID != claimID {
			continue
		}
		items = append(items, map[string]any{
			"txid":          purchase.TxID,
			"nout":          0,
			"height":        max(purchase.Height, 0),
			"amount":        wallet.FormatLBC(purchase.Amount),
			"address":       purchase.Address,
			"confirmations": ledger.Confirmations(purchase.Height),
			"timestamp":     ledger.Timestamp(purchase.Height),
			"type":          "purchase",
			"claim_id":      purchase.ClaimID,
			"is_my_input":   true,
		})
	}
	sendPage(w, items, page, pageSize, noTotals)
}

// utxo_release lets go of the outputs lbry-sdk keeps aside while a transaction that spends them is on its way.
// This daemon keeps none aside: it reads what is unspent from the wallet server each time. So there is nothing
// to release, and the answer is lbry-sdk's, nothing.
func handleJSONRPCMessageUtxoRelease(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	user, authenticated := rpcServer.authManager.ValidateUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	paramsMap, ok := params.(map[string]any)
	if !ok {
		paramsMap = map[string]any{}
	}
	walletID, err := GetStringParameter(paramsMap, "wallet_id", false, wallet.DEFAULT_WALLET)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if rpcServer.walletManager.Read(user, walletID) == nil {
		sendErrorResponse(w, 400, "Wallet does not exist.")
		return
	}
	sendResultResponse(w, nil)
}

// transactionItem is a transaction as transaction_list reports it. Its value is the net change of the wallet's
// balance, signed, and the claims, updates, supports and abandons in it are listed apart, as the app reads them.
func transactionItem(ledger *wallet.Ledger, tx *wallet.Tx) map[string]any {
	var received, sent int64
	claims, updates, supports, abandons := []any{}, []any{}, []any{}, []any{}
	updatedClaims := map[string]bool{}
	outputs := []any{}
	for _, txo := range tx.Owned {
		received += txo.Amount
		kind := kindOf(txo)
		outputs = append(outputs, txoItem(ledger, txo))
		info := map[string]any{
			"address":       txo.Address,
			"balance_delta": wallet.FormatLBC(-txo.Amount),
			"amount":        wallet.FormatLBC(txo.Amount),
			"claim_id":      kind.ClaimID,
			"claim_name":    kind.Name,
			"nout":          txo.Index,
			"is_spent":      txo.Spent,
		}
		switch {
		case kind.Type == "claim" && kind.Op == "update":
			updatedClaims[kind.ClaimID] = true
			updates = append(updates, info)
		case kind.Type == "claim":
			claims = append(claims, info)
		case kind.Type == "support":
			info["is_tip"] = !txo.MyInput
			supports = append(supports, info)
		}
	}
	inputs := []any{}
	for _, txo := range tx.SpentTxos {
		sent += txo.Amount
		inputs = append(inputs, txoItem(ledger, txo))
		kind := kindOf(txo)
		if kind.Type == "payment" || updatedClaims[kind.ClaimID] {
			continue // a claim that was updated here is not abandoned
		}
		abandons = append(abandons, map[string]any{
			"address":       txo.Address,
			"balance_delta": wallet.FormatLBC(txo.Amount),
			"amount":        wallet.FormatLBC(txo.Amount),
			"claim_id":      kind.ClaimID,
			"claim_name":    kind.Name,
			"nout":          txo.Index,
		})
	}
	fee := int64(0)
	if tx.FeeKnown {
		fee = tx.Fee
	}
	return map[string]any{
		"txid":          tx.TxID,
		"height":        max(tx.Height, 0),
		"timestamp":     ledger.Timestamp(tx.Height),
		"confirmations": ledger.Confirmations(tx.Height),
		"value":         wallet.FormatLBC(received - sent),
		"fee":           wallet.FormatLBC(fee),
		"total_input":   wallet.FormatLBC(sent),
		"total_output":  wallet.FormatLBC(tx.TotalOutput()),
		"inputs":        inputs,
		"outputs":       outputs,
		"claim_info":    claims,
		"update_info":   updates,
		"support_info":  supports,
		"abandon_info":  abandons,
		// The daemon does not tell a purchase from any other payment yet.
		"purchase_info": []any{},
	}
}

func handleJSONRPCMessageTransactionList(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	user, authenticated := rpcServer.authManager.ValidateUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	paramsMap, ok := params.(map[string]any)
	if !ok {
		paramsMap = map[string]any{}
	}
	page, pageSize, noTotals, ok := pageParameters(w, paramsMap)
	if !ok {
		return
	}
	ledger, ok := ledgerFor(rpcServer, w, user, paramsMap)
	if !ok {
		return
	}
	items := make([]any, 0, len(ledger.Txs))
	for _, tx := range ledger.Txs {
		items = append(items, transactionItem(ledger, tx))
	}
	sendPage(w, items, page, pageSize, noTotals)
}
