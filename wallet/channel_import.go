package wallet

import (
	"encoding/json"
	"errors"
	"time"
)

// ChannelExport is what channel_export gives and channel_import takes: the signing key of a channel and the
// address that holds it, as base58 of JSON.
type ChannelExport struct {
	Name              string `json:"name"`
	ChannelID         string `json:"channel_id"`
	HoldingAddress    string `json:"holding_address"`
	HoldingPublicKey  string `json:"holding_public_key"`
	SigningPrivateKey string `json:"signing_private_key"`
}

// DecodeChannelExport reads the data of channel_export.
func DecodeChannelExport(data string) (*ChannelExport, error) {
	decoded, err := Base58Decode(data)
	if err != nil {
		return nil, errors.New("the channel data is not base58")
	}
	export := &ChannelExport{}
	if err := json.Unmarshal(decoded, export); err != nil {
		return nil, errors.New("the channel data is not a channel export")
	}
	if export.SigningPrivateKey == "" || export.HoldingAddress == "" {
		return nil, errors.New("the channel data has no signing key or holding address")
	}
	return export, nil
}

// maximumScannedAddresses is how many addresses of each chain are looked through for the holder of a channel.
const maximumScannedAddresses = 1000

// AccountForAddress is the account of the wallet that has the address, or nil. Only the public keys are needed.
func (wallet *Wallet) AccountForAddress(address string) *Account {
	for _, account := range wallet.Accounts {
		if account.UsesSingleAddress() {
			if own, err := AddressFromExtendedPublicKey(account.PublicKey); err == nil && own == address {
				return account
			}
			continue
		}
		for _, chain := range []uint32{ReceivingChain, ChangeChain} {
			addresses, err := DeriveAddresses(account.PublicKey, chain, 0, max(account.Gap(chain), maximumScannedAddresses))
			if err != nil {
				break
			}
			for _, candidate := range addresses {
				if candidate == address {
					return account
				}
			}
		}
	}
	return nil
}

// ImportChannel adds the signing key of an exported channel to the account that holds the channel. The
// holder is the account with the holding address of the export, or with currentAddress when the channel has
// moved since (empty when it is not known). When no account has the address, the channel is only managed here
// if it has not moved: a single-address account is made for it. The returned function takes the change back.
func (wallet *Wallet) ImportChannel(export *ChannelExport, currentAddress string) (func(), error) {
	keyAddress, err := export.KeyAddress()
	if err != nil {
		return nil, err
	}

	holding := export.HoldingAddress
	if currentAddress != "" && currentAddress != holding {
		holding = currentAddress
	}
	account := wallet.AccountForAddress(holding)
	created := false
	if account == nil {
		if holding != export.HoldingAddress {
			return nil, errors.New("Channel owning account has changed since the channel was exported and it is not an account to which you have access.")
		}
		own, err := AddressFromExtendedPublicKey(export.HoldingPublicKey)
		if err != nil || own != holding {
			return nil, errors.New("The channel data has no public key for its holding address.")
		}
		account = &Account{
			Name:             "Holding Account For Channel " + export.Name,
			PublicKey:        export.HoldingPublicKey,
			Ledger:           "lbc_mainnet",
			AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS},
			ModifiedOn:       time.Now().Unix(),
		}
		if err := account.CalculateID(); err != nil {
			return nil, err
		}
		wallet.Accounts = append(wallet.Accounts, account)
		created = true
	}

	pem, _ := json.Marshal(export.SigningPrivateKey)
	previous, had := account.Certificates[keyAddress]
	if account.Certificates == nil {
		account.Certificates = map[string]json.RawMessage{}
	}
	account.Certificates[keyAddress] = pem
	undo := func() {
		if created {
			wallet.Accounts = wallet.Accounts[:len(wallet.Accounts)-1]
			return
		}
		if had {
			account.Certificates[keyAddress] = previous
		} else {
			delete(account.Certificates, keyAddress)
		}
	}
	return undo, nil
}

// KeyAddress is the address of the channel's public key, which is where the wallet keeps the signing key and
// what the wallet server finds the channel by (public_key_id).
func (export *ChannelExport) KeyAddress() (string, error) {
	key, err := privateKeyFromPEM(export.SigningPrivateKey)
	if err != nil {
		return "", err
	}
	return AddressFromPublicKey(key.PubKey().SerializeCompressed()), nil
}
