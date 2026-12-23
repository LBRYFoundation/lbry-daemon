package wallet

import (
	"errors"
	"fmt"
)

// AddressInfo is one address of an account, as lbry-sdk's address_list reports it.
type AddressInfo struct {
	Address   string
	AccountID string
	Chain     uint32 // ReceivingChain or ChangeChain
	PublicKey string // the address's extended public key
	UsedTimes int    // transactions that touch it
}

// AccountAddresses lists the addresses of the account that the wallet knows: every address up to `gap` past the
// last one with history, on the receiving and then the change chain (lbry-sdk generates the same ones). It asks
// the hub which are used, and a hub failure is an error. An account with the single-address generator has its one
// address, on the receiving chain.
func AccountAddresses(hub Hub, account *Account) ([]AddressInfo, error) {
	var all []AddressInfo
	for _, chain := range []uint32{ReceivingChain, ChangeChain} {
		listed, err := chainAddresses(hub, account, chain)
		if err != nil {
			return nil, err
		}
		all = append(all, listed...)
	}
	return all, nil
}

func chainAddresses(hub Hub, account *Account, chain uint32) ([]AddressInfo, error) {
	if account.UsesSingleAddress() {
		if chain == ChangeChain {
			return nil, nil
		}
		key, err := ParseExtendedPublicKey(account.PublicKey)
		if err != nil {
			return nil, err
		}
		used, err := historyLengths(hub, []*ExtendedPublicKey{key})
		if err != nil {
			return nil, err
		}
		return []AddressInfo{{key.Address(), account.ID, chain, key.String(), used[0]}}, nil
	}

	gap := account.Gap(chain)
	if gap < 1 {
		return nil, nil
	}
	var listed []AddressInfo
	lastUsed := -1
	for start := 0; start < maxAddressesPerChain; start += gap {
		keys, err := DeriveKeys(account.PublicKey, chain, uint32(start), gap)
		if err != nil {
			return nil, err
		}
		used, err := historyLengths(hub, keys)
		if err != nil {
			return nil, err
		}
		for i, key := range keys {
			listed = append(listed, AddressInfo{key.Address(), account.ID, chain, key.String(), used[i]})
			if used[i] > 0 {
				lastUsed = start + i
			}
		}
		if start+gap-1-lastUsed >= gap {
			break
		}
	}
	// Keep only up to `gap` past the last used address, like the SDK, not the whole last batch.
	if keep := lastUsed + 1 + gap; keep < len(listed) {
		listed = listed[:keep]
	}
	return listed, nil
}

func historyLengths(hub Hub, keys []*ExtendedPublicKey) ([]int, error) {
	requests := make([]HubRequest, len(keys))
	for i, key := range keys {
		requests[i] = HubRequest{"blockchain.scripthash.get_history", []any{key.ScriptHash()}}
	}
	responses, err := hub.CallMany(requests)
	if err != nil {
		return nil, err
	}
	if len(responses) != len(keys) {
		return nil, errors.New("the wallet server answered the wrong number of requests")
	}
	lengths := make([]int, len(keys))
	for i, response := range responses {
		if response.Err != nil {
			return nil, response.Err
		}
		items, isList := response.Result.([]any)
		if !isList {
			return nil, fmt.Errorf("the wallet server sent an unexpected history for %s", keys[i].Address())
		}
		lengths[i] = len(items)
	}
	return lengths, nil
}

// ErrNoUnusedAddress is for an account that has no receiving address to give.
var ErrNoUnusedAddress = errors.New("the account has no unused address")

// UnusedAddress is the first receiving address of the account that has no history, which is where lbry-sdk's
// address_unused sends people to receive.
func UnusedAddress(hub Hub, account *Account) (string, error) {
	listed, err := chainAddresses(hub, account, ReceivingChain)
	if err != nil {
		return "", err
	}
	for _, address := range listed {
		if address.UsedTimes == 0 {
			return address.Address, nil
		}
	}
	if account.UsesSingleAddress() && len(listed) == 1 {
		return listed[0].Address, nil // the one address is always the one to use
	}
	return "", ErrNoUnusedAddress
}

// IsMine tells whether the address is one of the account's.
func IsMine(hub Hub, account *Account, address string) (bool, error) {
	listed, err := AccountAddresses(hub, account)
	if err != nil {
		return false, err
	}
	for _, known := range listed {
		if known.Address == address {
			return true, nil
		}
	}
	return false, nil
}
