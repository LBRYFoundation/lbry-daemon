package wallet

import (
	"encoding/json"
	"errors"
	"fmt"
	"lbry/daemon/crypto"
	"os"
)

// secrets are the fields of an account in the wallet file that a password protects.
type secrets struct {
	Seed       string
	PrivateKey string
	Encrypted  bool
}

// patchSecrets writes the secrets of every account into the content of a wallet file, and leaves the rest of
// the file as it is. Accounts are matched by their public key. All of them must be given: a file with some
// accounts encrypted and others not, or under two passwords, could not be unlocked.
func patchSecrets(existing []byte, byPublicKey map[string]secrets) ([]byte, error) {
	file := map[string]json.RawMessage{}
	if err := json.Unmarshal(existing, &file); err != nil {
		return nil, fmt.Errorf("the wallet file is not JSON: %w", err)
	}
	var accounts []map[string]json.RawMessage
	if raw, has := file["accounts"]; has {
		if err := json.Unmarshal(raw, &accounts); err != nil {
			return nil, fmt.Errorf("the wallet file's accounts are not a list of accounts: %w", err)
		}
	}
	for _, account := range accounts {
		var publicKey string
		_ = json.Unmarshal(account["public_key"], &publicKey)
		secret, found := byPublicKey[publicKey]
		if !found {
			return nil, errors.New("the wallet file has an account the loaded wallet does not have")
		}
		account["seed"], _ = json.Marshal(secret.Seed)
		account["private_key"], _ = json.Marshal(secret.PrivateKey)
		account["encrypted"], _ = json.Marshal(secret.Encrypted)
	}
	encoded, err := json.Marshal(accounts)
	if err != nil {
		return nil, err
	}
	if accounts == nil {
		encoded = []byte("[]")
	}
	file["accounts"] = encoded
	return json.MarshalIndent(file, "", "    ")
}

// Encrypt puts the wallet under a password, like lbry-sdk's wallet_encrypt: the seed and the private key of
// every account are written to the file encrypted. The wallet stays unlocked and can be locked from then on.
// A wallet that already has a password gets the new one. A locked wallet has to be unlocked first.
func (walletManager *DefaultWalletManager) Encrypt(wallet *Wallet, password string) error {
	if password == "" {
		return errors.New("the password is empty")
	}
	return walletManager.writeSecrets(wallet, password)
}

// Decrypt takes the password off the wallet, like lbry-sdk's wallet_decrypt: the secrets are written to the
// file in the clear. A locked wallet has to be unlocked first; one without a password is left as it is.
func (walletManager *DefaultWalletManager) Decrypt(wallet *Wallet) error {
	return walletManager.writeSecrets(wallet, "")
}

// writeSecrets writes the accounts' secrets to the wallet's file, encrypted with the password or in the clear
// without one, and then makes that the wallet's password. Nothing changes when the file cannot be written.
func (walletManager *DefaultWalletManager) writeSecrets(wallet *Wallet, password string) error {
	walletManager.mutex.Lock()
	defer walletManager.mutex.Unlock()
	path, err := walletManager.pathOf(wallet)
	if err != nil {
		return err
	}
	lockState.Lock()
	defer lockState.Unlock()
	if wallet.isLocked() {
		return errors.New("the wallet is locked: unlock it first")
	}

	byPublicKey := map[string]secrets{}
	for _, account := range wallet.Accounts {
		secret := secrets{Seed: account.Seed, PrivateKey: account.PrivateKey}
		if password != "" {
			secret.Encrypted = true
			for _, value := range []*string{&secret.Seed, &secret.PrivateKey} {
				if *value == "" {
					continue
				}
				iv, err := crypto.NewIV()
				if err != nil {
					return err
				}
				*value = crypto.Encrypt(password, *value, iv[:])
			}
		}
		byPublicKey[account.PublicKey] = secret
	}

	existing, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	patched, err := patchSecrets(existing, byPublicKey)
	if err != nil {
		return err
	}
	if err := writeFileAtomically(path, append(patched, '\n')); err != nil {
		return err
	}
	wallet.password = password
	return nil
}
