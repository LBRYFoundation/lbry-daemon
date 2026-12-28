package rpc

import (
	"errors"

	"lbry/daemon/wallet"
)

// signingChannel is the channel a command signs its claim with, named by channel_id, with its key. It is nil when
// no channel is named. Only a channel of the wallet that has its key here can sign.
func signingChannel(spend *spendContext, paramsMap map[string]any) (*wallet.SigningChannel, error) {
	if !HasParameter(paramsMap, "channel_id") {
		return nil, nil
	}
	channelID, err := GetStringParameter(paramsMap, "channel_id", true, "")
	if err != nil {
		return nil, err
	}
	found, err := outputsToSpend(spend, map[string]any{"claim_id": channelID}, "claim:channel")
	if err != nil {
		return nil, err
	}
	if len(found) != 1 {
		return nil, errors.New("No channel of this wallet has the claim id " + channelID + ".")
	}
	script, err := parseClaimScript(found[0].Script)
	if err != nil {
		return nil, err
	}
	public, err := wallet.ChannelClaimPublicKey(script.ClaimData)
	if err != nil {
		return nil, err
	}
	for _, account := range spend.wallet.Accounts {
		if key, err := account.ChannelKeyOf(public); err == nil {
			return &wallet.SigningChannel{ClaimID: channelID, Key: key}, nil
		}
	}
	return nil, errors.New("This wallet does not have the key of the channel " + channelID + ", so it cannot sign with it.")
}

// ownsName tells whether the wallet has an unspent claim with the name.
func ownsName(spend *spendContext, name string) bool {
	for _, txo := range spend.ledger.Txos {
		if kind := kindOf(txo); !txo.Spent && kind.Type == "claim" && kind.Name == name {
			return true
		}
	}
	return false
}
