package wallet

import (
	"encoding/json"
	"errors"
	"lbry/daemon/auth"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type DefaultWalletManager struct {
	mutex     sync.Mutex
	directory string
	wallets   []*Wallet
}

var _ WalletManager = (*DefaultWalletManager)(nil)

func NewDefaultWalletManager(directory string) WalletManager {
	return &DefaultWalletManager{
		directory: directory,
	}
}

func (walletManager *DefaultWalletManager) Load() error {
	entries, err := os.ReadDir(walletManager.directory)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}

	var wallets []*Wallet
	for _, entry := range entries {
		// Temporary files of a save start with a dot.
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		file := filepath.Join(walletManager.directory, entry.Name())

		content, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		wallet := &Wallet{
			ID: entry.Name(),
		}
		if json.Unmarshal(content, wallet) != nil {
			continue
		}
		if wallet.Name == nil {
			name := "Wallet"
			wallet.Name = &name
		}
		for _, account := range wallet.Accounts {
			err := account.CalculateID()
			if err != nil {
				continue
			}
		}
		if wallet.Preferences == nil {
			wallet.Preferences = map[string]*Preference{
				"local": {},
			}
		}
		wallets = append(wallets, wallet)
	}
	walletManager.wallets = wallets
	return nil
}

func (walletManager *DefaultWalletManager) Create(user *auth.User, wallet *Wallet) *Wallet {
	return nil
}

func (walletManager *DefaultWalletManager) Read(user *auth.User, id string) *Wallet {
	for _, wallet := range walletManager.wallets {
		if wallet.ID == id {
			return wallet
		}
	}
	return nil
}

func (walletManager *DefaultWalletManager) ReadList(user *auth.User) []*Wallet {
	result := make([]*Wallet, 0)
	for _, wallet := range walletManager.wallets {
		result = append(result, wallet)
	}
	return result
}

func (walletManager *DefaultWalletManager) Update(user *auth.User, wallet *Wallet) bool {
	if err := walletManager.Save(wallet); err != nil {
		log.Printf("Could not save the wallet %q: %v", wallet.ID, err)
		return false
	}
	return true
}

func (walletManager *DefaultWalletManager) Delete(user *auth.User, id string) bool {
	// TODO: Implement
	return false
}
