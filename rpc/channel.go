package rpc

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"lbry/daemon/wallet"
	"log"
	"math/rand"
	"net/http"
	"slices"
	"sort"
)

// hubClaimSearchLimit is the most claims the wallet server answers for one search.
const hubClaimSearchLimit = 50

const TMP_HUB_HOSTNAME = "hub.lbry.grin.io"

// hubClaimSearch asks the wallet server for claims and turns them into lbry-sdk's claim objects. The total is
// only known when the hub said it.
func hubClaimSearch(params any) ([]map[string]any, uint64, bool, error) {
	searchResp, err := SendJSON(TMP_HUB_HOSTNAME, 50001, map[string]any{
		"jsonrpc": "2.0",
		"id":      rand.Int() + 1,
		"method":  "blockchain.claimtrie.search",
		"params":  params,
	})
	if err != nil {
		return nil, 0, false, errors.New("The hub did not answer: " + err.Error())
	}
	encoded, encodedOk := searchResp["result"].(string)
	if !encodedOk {
		return nil, 0, false, errors.New("The hub sent an unexpected reply to the search.")
	}

	decodedBase64, _ := base64.StdEncoding.DecodeString(encoded)
	decodedProtobuf, _ := DecodeRawProto(decodedBase64)

	claims, ok := decodedProtobuf[1].([]any)
	if !ok {
		// The decoder gives a repeated field as a list only from the second value on: one result is a bare message.
		if single, isMessage := decodedProtobuf[1].(map[int]any); isMessage {
			claims, ok = []any{single}, true
		}
	}

	txIDs := []string{}
	if ok {
		wanted := map[string]bool{}
		want := func(txid string) {
			if txid != "" && !wanted[txid] {
				wanted[txid] = true
				txIDs = append(txIDs, txid)
			}
		}
		for _, claim := range claims {
			claimMap := claim.(map[int]any)
			txidValue, txidOk := claimMap[1]
			if txidOk {
				txidBytes := txidValue.([]byte)
				slices.Reverse(txidBytes)
				want(hex.EncodeToString(txidBytes))
			}
			// The channel that signed the claim is read from its transaction too.
			want(channelReferenceTxID(claimMap))
		}
	}

	transactionData := map[string]any{}
	if len(txIDs) > 0 {
		transactionResp, err := SendJSON(TMP_HUB_HOSTNAME, 50001, map[string]any{
			"jsonrpc": "2.0",
			"id":      rand.Int() + 1,
			"method":  "blockchain.transaction.get_batch",
			"params":  txIDs,
		})
		if err != nil {
			return nil, 0, false, errors.New("The hub did not answer: " + err.Error())
		}
		var transactionOk bool
		if transactionData, transactionOk = transactionResp["result"].(map[string]any); !transactionOk {
			return nil, 0, false, errors.New("The hub sent an unexpected reply to the transaction request.")
		}
	}

	items := []map[string]any{}
	if ok {
		for _, claim := range claims {
			if item := convertClaimSafely(claim.(map[int]any), transactionData); item != nil {
				items = append(items, item)
			}
		}
	}
	totalItems, okTotal := (decodedProtobuf[3]).(uint64)
	return items, totalItems, okTotal, nil
}

// convertClaimSafely converts one claim of a search, or returns nil and logs when its data is not what the
// converter expects, so one odd claim cannot take the whole answer down.
func convertClaimSafely(claim map[int]any, transactions map[string]any) (item map[string]any) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("Skipping a claim that could not be read: %v", recovered)
			item = nil
		}
	}()
	return convertProtobufToClaim(claim, transactions)
}

// stringList reads a parameter that is a string or a list of strings, like lbry-sdk's `--name=<name>...`.
func stringList(value any) ([]string, bool) {
	switch typed := value.(type) {
	case nil:
		return nil, true
	case string:
		return []string{typed}, true
	case []any:
		list := make([]string, 0, len(typed))
		for _, item := range typed {
			text, isString := item.(string)
			if !isString {
				return nil, false
			}
			list = append(list, text)
		}
		return list, true
	}
	return nil, false
}

// claimIDOf is the claim id (display order) of a claim output: the id in an update's script, or the one the
// claim got when it was created, from its transaction and position.
func claimIDOf(output wallet.ClaimOutput) (string, string, bool) {
	script, err := parseClaimScript(output.Script)
	if err != nil {
		return "", "", false
	}
	if script.IsUpdate {
		return claimIDFromBytes(script.ClaimID), script.Name, true
	}
	txHash, err := hex.DecodeString(output.TxID)
	if err != nil {
		return "", "", false
	}
	return hex.EncodeToString(ComputeClaimID(reverseBytes(txHash), output.Index)), script.Name, true
}

func handleJSONRPCMessageChannelList(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	listOwnedClaims(rpcServer, w, req, params, []string{"channel"})
}

// claimTypes are the value types of claims the SDK lists.
var claimTypes = []string{"stream", "channel", "repost", "collection"}

// listOwnedClaims answers channel_list, stream_list and claim_list: the unspent claims of the wallet's accounts,
// with the details the wallet server has for them. fixed is the type the command is for; claim_list passes nil and
// takes claim_type from the request.
func listOwnedClaims(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any, fixed []string) {
	user, authenticated := rpcServer.authManager.ValidateUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	paramsMap, paramsMapOk := params.(map[string]any)
	if !paramsMapOk {
		paramsMap = map[string]any{}
	}
	types := fixed
	if types == nil {
		requested, ok := stringList(paramsMap["claim_type"])
		if !ok {
			sendErrorResponse(w, 400, "Parameter 'claim_type' must be a string or a list of strings.")
			return
		}
		for _, claimType := range requested {
			if !slices.Contains(claimTypes, claimType) {
				sendErrorResponse(w, 400, "Parameter 'claim_type' must be one of stream, channel, repost or collection.")
				return
			}
		}
		types = requested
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
	isSpent, err := GetBooleanParameter(paramsMap, "is_spent", false, false)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if isSpent {
		sendErrorResponse(w, 501, "Parameter 'is_spent' is not supported yet: the daemon only knows the unspent claims.")
		return
	}
	noTotals, err := GetBooleanParameter(paramsMap, "no_totals", false, false)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	page, err := GetIntegerParameter(paramsMap, "page", false, 1)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	pageSize, err := GetIntegerParameter(paramsMap, "page_size", false, 0)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	names, namesOk := stringList(paramsMap["name"])
	claimIDs, claimIDsOk := stringList(paramsMap["claim_id"])
	if !namesOk || !claimIDsOk {
		sendErrorResponse(w, 400, "Parameters 'name' and 'claim_id' must be strings or lists of strings.")
		return
	}

	accounts := walletObj.Accounts
	if HasParameter(paramsMap, "account_id") {
		accountID, err := GetStringParameter(paramsMap, "account_id", true, "")
		if err != nil {
			sendErrorResponse(w, 400, err.Error())
			return
		}
		account := walletObj.GetAccountByID(accountID)
		if account == nil {
			sendErrorResponse(w, 400, "Account does not exist.")
			return
		}
		accounts = []*wallet.Account{account}
	}

	claims, err := ownedClaims(rpcServer.hub, accounts, names, claimIDs, types)
	if err != nil {
		sendErrorResponse(w, 502, err.Error())
		return
	}
	items := make([]map[string]any, 0, len(claims))
	for _, claim := range claims {
		items = append(items, claim.item)
	}
	// Newest first, as lbry-sdk lists outputs.
	sort.SliceStable(items, func(i, j int) bool {
		a, _ := items[i]["height"].(uint64)
		b, _ := items[j]["height"].(uint64)
		return a > b
	})

	result := Paginate(items, uint(max(page, 0)), uint(max(pageSize, 0))).ToMap()
	if noTotals {
		delete(result, "total_items")
		delete(result, "total_pages")
	}
	sendResultResponse(w, result)
}

// ownedClaim is a claim the wallet holds, as lbry-sdk's claim object, and the account that holds it.
type ownedClaim struct {
	item    map[string]any
	account *wallet.Account
}

// ownedChannel is an ownedClaim that is a channel.
type ownedChannel = ownedClaim

// ownedChannels finds the unspent channels of the accounts, optionally only those with the names or claim ids.
func ownedChannels(hub wallet.Hub, accounts []*wallet.Account, names []string, claimIDs []string) ([]ownedChannel, error) {
	return ownedClaims(hub, accounts, names, claimIDs, []string{"channel"})
}

// ownedClaims finds the unspent claims of the accounts, optionally only those with the names or claim ids, and
// only those of the types when any are given. The wallet server knows the type of a claim, and has the details
// of the confirmed ones.
func ownedClaims(hub wallet.Hub, accounts []*wallet.Account, names []string, claimIDs []string, types []string) ([]ownedClaim, error) {
	// The wallet server can narrow the search to one type; for several (or none) the type is checked below.
	hubType := ""
	if len(types) == 1 {
		hubType = types[0]
	}
	outputs, err := wallet.ClaimOutputs(hub, accounts, 0)
	if err != nil {
		return nil, errors.New("Could not list the claims with the wallet server: " + err.Error())
	}
	type mine struct {
		output  wallet.ClaimOutput
		claimID string
		name    string
	}
	byID := map[string]mine{}
	var ids []string
	for _, output := range outputs {
		claimID, name, valid := claimIDOf(output)
		if !valid || (len(names) > 0 && !slices.Contains(names, name)) || (len(claimIDs) > 0 && !slices.Contains(claimIDs, claimID)) {
			continue
		}
		if _, dup := byID[claimID]; !dup {
			ids = append(ids, claimID)
		}
		byID[claimID] = mine{output, claimID, name}
	}

	var claims []ownedClaim
	for start := 0; start < len(ids); start += hubClaimSearchLimit {
		chunk := ids[start:min(start+hubClaimSearchLimit, len(ids))]
		found, _, _, err := hubClaimSearch(claimIDSearchParams(chunk, hubType))
		if err != nil {
			return nil, err
		}
		for _, item := range found {
			claimID, _ := item["claim_id"].(string)
			owned, has := byID[claimID]
			if !has {
				continue
			}
			valueType, _ := item["value_type"].(string)
			if len(types) > 0 && !slices.Contains(types, valueType) {
				continue
			}
			var holder *wallet.Account
			for _, account := range accounts {
				if account.ID == owned.output.AccountID {
					holder = account
				}
			}
			if holder == nil {
				continue
			}
			item["name"] = owned.name
			item["permanent_url"] = "lbry://" + owned.name + "#" + claimID
			item["amount"] = wallet.FormatLBC(owned.output.Amount)
			item["address"] = owned.output.Address
			item["is_spent"] = false
			item["is_my_output"] = true
			// Only a channel has a signing key. It is found by the channel's public key, not by the address that
			// holds the claim.
			if valueType == "channel" {
				key, _ := holder.ChannelPrivateKey(channelPublicKeyOf(item))
				item["has_signing_key"] = key != nil
			}
			claims = append(claims, ownedClaim{item, holder})
		}
	}
	return claims, nil
}

// channelPublicKeyOf is the public key a channel claim holds, from its `value`.
func channelPublicKeyOf(item map[string]any) []byte {
	value, _ := item["value"].(map[string]any)
	text, _ := value["public_key"].(string)
	key, _ := hex.DecodeString(text)
	return key
}

// channelSearchParams asks the hub for the channels with these claim ids. The hub reads a list of ids from
// "claim_ids"; under "claim_id", which is for one id, a list makes it answer "internal server error".
func channelSearchParams(claimIDs []string) map[string]any {
	return claimIDSearchParams(claimIDs, "channel")
}

// claimIDSearchParams asks the hub for the claims with these ids, of one type or, when claimType is empty, of any.
func claimIDSearchParams(claimIDs []string, claimType string) map[string]any {
	params := map[string]any{"claim_ids": claimIDs, "page_size": len(claimIDs)}
	if claimType != "" {
		params["claim_type"] = claimType
	}
	return params
}
