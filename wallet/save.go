package wallet

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"lbry/daemon/crypto"
	"os"
	"path/filepath"
)

// savedAccountKeys are the keys of an account the daemon changes in a wallet file that already has the
// account. The secrets (seed, private_key) and whether they are encrypted are never among them: they only
// change when an account is added, and the decrypted ones must not reach the disk because a wallet was
// unlocked.
var savedAccountKeys = []string{"name", "public_key", "ledger", "address_generator", "modified_on", "certificates"}

// savedWalletKeys are the keys of the wallet itself the daemon changes.
var savedWalletKeys = []string{"name", "preferences"}

// patchWallet puts the wallet's changes into the content of its file and leaves everything the daemon does not
// know about as it is: a wallet file also holds fields of other versions of lbry-sdk, and writing the wallet
// back whole would lose them. Accounts are matched by their public key, the order is the wallet's.
func patchWallet(existing []byte, wallet *Wallet) ([]byte, error) {
	file := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(existing)) > 0 {
		if err := json.Unmarshal(existing, &file); err != nil {
			return nil, fmt.Errorf("the wallet file is not JSON: %w", err)
		}
	}
	changes, err := toObject(wallet)
	if err != nil {
		return nil, err
	}
	for _, key := range savedWalletKeys {
		if value, has := changes[key]; has {
			file[key] = value
		} else {
			delete(file, key)
		}
	}

	var existingAccounts []json.RawMessage
	if raw, has := file["accounts"]; has {
		if err := json.Unmarshal(raw, &existingAccounts); err != nil {
			return nil, fmt.Errorf("the wallet file's accounts are not a list: %w", err)
		}
	}
	byKey := map[string]map[string]json.RawMessage{}
	for _, raw := range existingAccounts {
		object := map[string]json.RawMessage{}
		if json.Unmarshal(raw, &object) != nil {
			continue
		}
		var publicKey string
		_ = json.Unmarshal(object["public_key"], &publicKey)
		byKey[publicKey] = object
	}

	accounts := make([]map[string]json.RawMessage, 0, len(wallet.Accounts))
	for _, account := range wallet.Accounts {
		changes, err := toObject(account)
		if err != nil {
			return nil, err
		}
		object, found := byKey[account.PublicKey]
		if !found {
			// A new account is written whole. In a wallet that has a password its secrets are written
			// encrypted with it, like those of the others: they must not be plain next to them.
			password, locked := wallet.passwordForNewAccount()
			if locked || account.Locked {
				return nil, errors.New("adding an account to a locked wallet is not supported")
			}
			if password != "" {
				if err := encryptSecrets(changes, account, password); err != nil {
					return nil, err
				}
			}
			accounts = append(accounts, changes)
			continue
		}
		for _, key := range savedAccountKeys {
			if value, has := changes[key]; has {
				object[key] = value
			} else {
				delete(object, key)
			}
		}
		accounts = append(accounts, object)
	}
	encodedAccounts, err := json.Marshal(accounts)
	if err != nil {
		return nil, err
	}
	file["accounts"] = encodedAccounts

	// Like lbry-sdk: indented by 4, keys sorted.
	return json.MarshalIndent(file, "", "    ")
}

// passwordForNewAccount is the password a new account's secrets are written with, which is empty for a wallet
// without one, and whether the wallet is locked, when nothing can be added.
func (wallet *Wallet) passwordForNewAccount() (password string, locked bool) {
	lockState.Lock()
	defer lockState.Unlock()
	return wallet.password, wallet.isLocked()
}

// encryptSecrets replaces the secrets in an account's object for the file with encrypted ones.
func encryptSecrets(object map[string]json.RawMessage, account *Account, password string) error {
	for key, value := range map[string]string{"seed": account.Seed, "private_key": account.PrivateKey} {
		if value == "" {
			continue
		}
		iv, err := crypto.NewIV()
		if err != nil {
			return err
		}
		object[key], _ = json.Marshal(crypto.Encrypt(password, value, iv[:]))
	}
	object["encrypted"] = json.RawMessage("true")
	return nil
}

func toObject(value any) (map[string]json.RawMessage, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	object := map[string]json.RawMessage{}
	if err := json.Unmarshal(encoded, &object); err != nil {
		return nil, err
	}
	return object, nil
}

// writeFileAtomically writes next to the file and renames over it, so a failure or a crash leaves the old
// content, and keeps the file's mode.
func writeFileAtomically(path string, content []byte) error {
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	name := temporary.Name()
	fail := func(err error) error {
		temporary.Close()
		os.Remove(name)
		return err
	}
	if _, err := temporary.Write(content); err != nil {
		return fail(err)
	}
	if err := temporary.Chmod(mode); err != nil {
		return fail(err)
	}
	if err := temporary.Sync(); err != nil {
		return fail(err)
	}
	if err := temporary.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// Save writes the wallet's changes to its file.
func (walletManager *DefaultWalletManager) Save(wallet *Wallet) error {
	walletManager.mutex.Lock()
	defer walletManager.mutex.Unlock()

	known := false
	for _, loaded := range walletManager.wallets {
		if loaded == wallet {
			known = true
		}
	}
	if !known || wallet.ID == "" || filepath.Base(wallet.ID) != wallet.ID {
		return errors.New("the wallet is not one of the loaded wallets")
	}
	path := filepath.Join(walletManager.directory, wallet.ID)
	existing, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	patched, err := patchWallet(existing, wallet)
	if err != nil {
		return err
	}
	return writeFileAtomically(path, append(patched, '\n'))
}
