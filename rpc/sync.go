package rpc

import (
	"encoding/hex"
	"errors"
	"lbry/daemon/auth"
	"lbry/daemon/crypto"
	"lbry/daemon/wallet"
	"net/http"
)

// syncWallet reads the wallet a sync command is about, and answers the request itself when there is none.
func syncWallet(rpcServer *RPCServer, w http.ResponseWriter, user *auth.User, params any) (*wallet.Wallet, map[string]any) {
	paramsMap, paramsMapOk := params.(map[string]any)
	if !paramsMapOk {
		paramsMap = map[string]any{}
	}
	walletID, err := GetStringParameter(paramsMap, "wallet_id", false, wallet.DEFAULT_WALLET)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return nil, nil
	}
	walletObj := rpcServer.walletManager.Read(user, walletID)
	if walletObj == nil {
		sendErrorResponse(w, 400, "Wallet does not exist.")
		return nil, nil
	}
	return walletObj, paramsMap
}

// syncErrorMessage is what a sync command answers for an error, in lbry-sdk's words where it has them.
func syncErrorMessage(err error) string {
	switch {
	case errors.Is(err, crypto.ErrInvalidPassword):
		return "Password is invalid."
	case errors.Is(err, wallet.ErrWalletLocked):
		return "Cannot sync a locked wallet: unlock it first."
	}
	return err.Error()
}

// sync_hash gives the hash of the wallet, which changes when its preferences, accounts or channel keys change.
func handleJSONRPCMessageSyncHash(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	user, authenticated := rpcServer.authManager.ValidateUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	walletObj, _ := syncWallet(rpcServer, w, user, params)
	if walletObj == nil {
		return
	}
	hash, err := walletObj.Hash()
	if err != nil {
		sendErrorResponse(w, 400, syncErrorMessage(err))
		return
	}
	sendResultResponse(w, hex.EncodeToString(hash))
}

// sync_apply merges sync data into the wallet when there is any, and gives the wallet back as sync data with
// its hash, like lbry-sdk. The password decrypts the data that comes in and encrypts the data that goes out.
//
// "blocking" is read and has nothing to wait for: this daemon asks the hub about an account's addresses when
// they are needed, so a new account has no subscription to finish first.
func handleJSONRPCMessageSyncApply(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	user, authenticated := rpcServer.authManager.ValidateAdminUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	walletObj, paramsMap := syncWallet(rpcServer, w, user, params)
	if walletObj == nil {
		return
	}
	password, err := GetStringParameter(paramsMap, "password", true, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if _, err := GetBooleanParameter(paramsMap, "blocking", false, false); err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	// lbry-sdk takes an absent or null "data" as nothing to apply.
	var data *string
	if value, has := paramsMap["data"]; has && value != nil {
		text, isString := value.(string)
		if !isString {
			sendErrorResponse(w, 400, "Parameter 'data' must be a string.")
			return
		}
		data = &text
	}
	if walletObj.IsLocked() {
		sendErrorResponse(w, 400, syncErrorMessage(wallet.ErrWalletLocked))
		return
	}

	if data != nil {
		applier, ok := rpcServer.walletManager.(interface {
			ApplySync(*wallet.Wallet, string, string) (wallet.Synced, error)
		})
		if !ok {
			sendErrorResponse(w, 501, "This wallet manager cannot apply sync data.")
			return
		}
		if _, err := applier.ApplySync(walletObj, password, *data); err != nil {
			sendErrorResponse(w, 400, syncErrorMessage(err))
			return
		}
	}

	// A wallet that is to be kept encrypted takes the sync password as its own, like lbry-sdk: the two are one
	// password to the user. The empty password cannot encrypt a wallet, so it changes nothing.
	if walletObj.PreferenceIsOn(wallet.ENCRYPT_ON_DISK) && password != "" && !walletObj.HasPassword(password) {
		encrypter, ok := rpcServer.walletManager.(interface {
			Encrypt(*wallet.Wallet, string) error
		})
		if !ok {
			sendErrorResponse(w, 501, "This wallet manager cannot encrypt wallets.")
			return
		}
		if err := encrypter.Encrypt(walletObj, password); err != nil {
			sendErrorResponse(w, 400, err.Error())
			return
		}
	}

	packed, err := walletObj.Pack(password)
	if err != nil {
		sendErrorResponse(w, 400, syncErrorMessage(err))
		return
	}
	hash, err := walletObj.Hash()
	if err != nil {
		sendErrorResponse(w, 400, syncErrorMessage(err))
		return
	}
	sendResultResponse(w, map[string]any{
		"hash": hex.EncodeToString(hash),
		"data": packed,
	})
}
