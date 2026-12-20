package rpc

import (
	"net/http"

	"lbry/daemon/wallet"
)

// handleJSONRPCMessageChannelImport is lbry-sdk's channel_import: add the signing key of an exported channel
// to the wallet, so the channel can sign again.
func handleJSONRPCMessageChannelImport(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	user, authenticated := rpcServer.authManager.ValidateUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	paramsMap, paramsMapOk := params.(map[string]any)
	if !paramsMapOk {
		paramsMap = map[string]any{}
	}
	walletID, err := GetStringParameter(paramsMap, "wallet_id", false, wallet.DEFAULT_WALLET)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	channelData, err := GetStringParameter(paramsMap, "channel_data", true, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	walletObj := rpcServer.walletManager.Read(user, walletID)
	if walletObj == nil {
		sendErrorResponse(w, 400, "Wallet does not exist.")
		return
	}
	export, err := wallet.DecodeChannelExport(channelData)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	keyAddress, err := export.KeyAddress()
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}

	// The channel may have been moved since it was exported: the wallet server knows where it is now.
	currentAddress := ""
	found, _, _, err := hubClaimSearch(map[string]any{"public_key_id": keyAddress, "claim_type": "channel", "page_size": 1})
	if err != nil {
		sendErrorResponse(w, 502, err.Error())
		return
	}
	if len(found) > 0 {
		currentAddress, _ = found[0]["address"].(string)
	}

	undo, err := walletObj.ImportChannel(export, currentAddress)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if !rpcServer.walletManager.Update(user, walletObj) {
		undo()
		sendErrorResponse(w, 400, "Failed updating wallet.")
		return
	}
	sendResultResponse(w, "Added channel signing key for "+export.Name+".")
}
