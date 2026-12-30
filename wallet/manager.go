package wallet

import (
	"encoding/json"
	"errors"
	"fmt"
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

// Create makes the file of a new wallet and loads it. It gives nil when Add refuses.
func (walletManager *DefaultWalletManager) Create(user *auth.User, wallet *Wallet) *Wallet {
	if err := walletManager.Add(wallet); err != nil {
		log.Printf("Could not create the wallet: %v", err)
		return nil
	}
	return wallet
}

// Add makes the file of a new wallet and loads it, and says why when it cannot. The wallet's ID is the name of
// its file in the wallet directory, which is made when it is not there yet: a new computer has none. A wallet
// that is loaded, or a file that is already there, is never written over.
func (walletManager *DefaultWalletManager) Add(wallet *Wallet) error {
	if wallet == nil || !validWalletID(wallet.ID) {
		return errors.New("the wallet ID must be a plain file name")
	}
	walletManager.mutex.Lock()
	defer walletManager.mutex.Unlock()

	path := filepath.Join(walletManager.directory, wallet.ID)
	for _, loaded := range walletManager.wallets {
		if loaded.ID == wallet.ID {
			return fmt.Errorf("Wallet %s is already loaded.", path)
		}
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("Wallet %s already exists.", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if wallet.Name == nil {
		name := "Wallet"
		wallet.Name = &name
	}
	if wallet.Preferences == nil {
		wallet.Preferences = map[string]*Preference{}
	}
	if wallet.Accounts == nil {
		wallet.Accounts = []*Account{}
	}
	for _, account := range wallet.Accounts {
		if account == nil || account.Locked {
			return errors.New("a new wallet cannot have an encrypted account")
		}
		if err := account.CalculateID(); err != nil {
			return fmt.Errorf("the account %q has a public key that is not valid: %w", account.Name, err)
		}
	}
	// Like lbry-sdk's wallet file. A new wallet has no password, so its accounts are written whole.
	content, err := patchWallet([]byte(`{"version": 1}`), wallet)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(walletManager.directory, 0o700); err != nil {
		return err
	}
	if err := writeFileAtomically(path, append(content, '\n')); err != nil {
		return err
	}
	walletManager.wallets = append(walletManager.wallets, wallet)
	return nil
}

// validWalletID tells whether an ID can be the name of a wallet's file: a name and not a path, and not one of
// the dot-files, which are the temporary files of a save.
func validWalletID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.HasPrefix(id, ".") &&
		filepath.Base(id) == id && !strings.ContainsAny(id, `/\`)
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
