package wallet

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Imported says what an import did.
type Imported struct {
	AccountsAdded      int `json:"accounts_added"`
	AccountsSkipped    int `json:"accounts_skipped"` // already in the wallet
	PreferencesUpdated int `json:"preferences_updated"`
}

// Export is the content of the wallet's file, which is the backup: the accounts with their keys, and the
// preferences (following, tags, blocked and muted channels, and the rest). Secrets are as they are on disk, so a
// wallet that is encrypted exports encrypted, and one that is not exports in the clear.
func (walletManager *DefaultWalletManager) Export(wallet *Wallet) ([]byte, error) {
	walletManager.mutex.Lock()
	defer walletManager.mutex.Unlock()
	path, err := walletManager.pathOf(wallet)
	if err != nil {
		return nil, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !json.Valid(content) {
		return nil, errors.New("the wallet file is not JSON")
	}
	return content, nil
}

// pathOf is the file of a loaded wallet.
func (walletManager *DefaultWalletManager) pathOf(wallet *Wallet) (string, error) {
	known := false
	for _, loaded := range walletManager.wallets {
		if loaded == wallet {
			known = true
		}
	}
	if !known || wallet.ID == "" || filepath.Base(wallet.ID) != wallet.ID {
		return "", errors.New("the wallet is not one of the loaded wallets")
	}
	return filepath.Join(walletManager.directory, wallet.ID), nil
}

// Import merges exported wallet data into the wallet, like lbry-sdk's wallet_import: an account the wallet does
// not have (matched by its public key) is added, one it has is left alone, and a preference is taken when the
// wallet has none under that key or the imported one is newer. Accounts that are encrypted in the data need the
// password they were encrypted with, and are added unencrypted. Nothing changes unless all of it can be applied
// and saved.
func (walletManager *DefaultWalletManager) Import(wallet *Wallet, data []byte, password string) (Imported, error) {
	var result Imported
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(data), &raw); err != nil {
		return result, fmt.Errorf("the data is not a wallet: %w", err)
	}
	if _, has := raw["accounts"]; !has {
		return result, errors.New("the data is not a wallet: it has no accounts")
	}
	incoming := &Wallet{}
	if err := json.Unmarshal(data, incoming); err != nil {
		return result, fmt.Errorf("the data is not a wallet: %w", err)
	}

	walletManager.mutex.Lock()
	defer walletManager.mutex.Unlock()
	if _, err := walletManager.pathOf(wallet); err != nil {
		return result, err
	}

	have := map[string]bool{}
	for _, account := range wallet.Accounts {
		have[account.PublicKey] = true
	}
	var added []*Account
	for _, account := range incoming.Accounts {
		if account == nil || account.PublicKey == "" {
			return result, errors.New("the data has an account without a public key")
		}
		if have[account.PublicKey] {
			result.AccountsSkipped++
			continue
		}
		have[account.PublicKey] = true
		if account.Locked {
			if password == "" {
				return result, fmt.Errorf("the account %q is encrypted: give the password it was encrypted with", account.Name)
			}
			if !account.canUnlockWith(password) {
				return result, fmt.Errorf("the password does not decrypt the account %q", account.Name)
			}
			if err := account.Unlock(password); err != nil {
				return result, err
			}
		}
		if err := account.CalculateID(); err != nil {
			return result, fmt.Errorf("the account %q has a public key that is not valid: %w", account.Name, err)
		}
		added = append(added, account)
	}
	if len(added) > 0 && wallet.isLocked() {
		return result, errors.New("this wallet is encrypted: unlock it before importing accounts into it")
	}

	previousAccounts := wallet.Accounts
	previousPreferences := wallet.Preferences
	merged := map[string]*Preference{}
	for key, preference := range wallet.Preferences {
		merged[key] = preference
	}
	for key, preference := range incoming.Preferences {
		if preference == nil {
			continue
		}
		current, has := merged[key]
		if !has || current == nil || preference.TimeStamp > current.TimeStamp {
			merged[key] = preference
			result.PreferencesUpdated++
		}
	}
	wallet.Accounts = append(append([]*Account{}, wallet.Accounts...), added...)
	wallet.Preferences = merged
	result.AccountsAdded = len(added)

	if len(added) == 0 && result.PreferencesUpdated == 0 {
		wallet.Accounts, wallet.Preferences = previousAccounts, previousPreferences
		return result, nil
	}
	walletManager.mutex.Unlock()
	err := walletManager.Save(wallet)
	walletManager.mutex.Lock()
	if err != nil {
		wallet.Accounts, wallet.Preferences = previousAccounts, previousPreferences
		return Imported{}, err
	}
	return result, nil
}
