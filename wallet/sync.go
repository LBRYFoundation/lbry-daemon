package wallet

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"lbry/daemon/crypto"
	"sort"
	"strings"
)

// ENCRYPT_ON_DISK is the preference lbry-sdk sets on a wallet that is kept encrypted.
const ENCRYPT_ON_DISK = "encrypt-on-disk"

// syncVersion is the version lbry-sdk writes into packed wallet data (WalletStorage.LATEST_VERSION).
const syncVersion = 1

// maximumSyncSize bounds what packed wallet data may unpack to: it is compressed, and comes from outside.
const maximumSyncSize = 64 << 20

// ErrWalletLocked is returned for what needs the accounts' secrets while they are encrypted.
var ErrWalletLocked = errors.New("the wallet is locked: unlock it first")

// addressGeneratorDict is lbry-sdk's AddressManager.to_dict: the name, and the two chains unless the account
// has a single address.
func (account *Account) addressGeneratorDict() orderedObject {
	name := account.AddressGenerator.Name
	if name == "" {
		name = ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN
	}
	dict := orderedObject{{"name", name}}
	if account.UsesSingleAddress() {
		return dict
	}
	chain := func(chain uint32, settings AddressGeneratorChain) orderedObject {
		uses := settings.MaximumUsesPerAddress
		if account.AddressGenerator.Name == "" {
			uses = 1
		}
		return orderedObject{{"gap", account.Gap(chain)}, {"maximum_uses_per_address", uses}}
	}
	return append(dict,
		orderedField{"receiving", chain(ReceivingChain, account.AddressGenerator.Receiving)},
		orderedField{"change", chain(ChangeChain, account.AddressGenerator.Change)},
	)
}

// dict is lbry-sdk's Account.to_dict of an account that is not encrypted, with its keys in the same order.
func (account *Account) dict(includeCertificates bool) (orderedObject, error) {
	if account.Locked {
		return nil, ErrWalletLocked
	}
	privateKey := account.PrivateKey
	if privateKey == "" && account.Seed != "" {
		// lbry-sdk derives the key from the phrase when the file only has the phrase.
		root, err := RootKeyOfSeed(account.Seed)
		if err != nil {
			return nil, err
		}
		privateKey = root.String()
	}
	ledger := account.Ledger
	if ledger == "" {
		ledger = LEDGER_MAINNET
	}
	dict := orderedObject{
		{"ledger", ledger},
		{"name", account.Name},
		{"seed", account.Seed},
		{"encrypted", false},
		{"private_key", privateKey},
		{"public_key", account.PublicKey},
		{"address_generator", account.addressGeneratorDict()},
		{"modified_on", account.ModifiedOn},
	}
	if includeCertificates {
		certificates := map[string]any{}
		for key, value := range account.Certificates {
			certificates[key] = value
		}
		dict = append(dict, orderedField{"certificates", certificates})
	}
	return dict, nil
}

// hash is lbry-sdk's Account.hash: the account without its channel keys, then the names the channel keys are
// under, sorted.
func (account *Account) hash() ([]byte, error) {
	dict, err := account.dict(false)
	if err != nil {
		return nil, err
	}
	sum := sha256.New()
	sum.Write(pythonJSON(dict))
	names := make([]string, 0, len(account.Certificates))
	for name := range account.Certificates {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		sum.Write([]byte(name))
	}
	return sum.Sum(nil), nil
}

func (wallet *Wallet) preferencesDict() map[string]any {
	preferences := map[string]any{}
	for key, preference := range wallet.Preferences {
		if preference == nil {
			continue
		}
		preferences[key] = map[string]any{"ts": preference.TimeStamp, "value": preference.Value}
	}
	return preferences
}

// Hash is lbry-sdk's Wallet.hash, which sync_hash gives: it changes when the preferences, an account or the
// channel keys change, and sync compares it with the hash of what the server has. The password is part of it
// for a wallet that has one, and the accounts go in by their ID. A locked wallet has no hash.
//
// The text hashed is the text lbry-sdk hashes for a wallet it has just read from its file, so the two give the
// same hash for the same wallet. (lbry-sdk's own hash moves when it restarts after a preference was set: it
// hashes its dicts in the order they were filled, and the file is written sorted.)
func (wallet *Wallet) Hash() ([]byte, error) {
	if wallet == nil {
		return nil, errors.New("there is no wallet")
	}
	lockState.Lock()
	defer lockState.Unlock()
	return wallet.hashLocked()
}

func (wallet *Wallet) hashLocked() ([]byte, error) {
	if wallet.isLocked() {
		return nil, ErrWalletLocked
	}
	sum := sha256.New()
	sum.Write([]byte(wallet.password))
	preferences := sha256.Sum256(pythonJSON(wallet.preferencesDict()))
	sum.Write(preferences[:])

	accounts := append([]*Account{}, wallet.Accounts...)
	sort.SliceStable(accounts, func(i, j int) bool { return accounts[i].ID < accounts[j].ID })
	for _, account := range accounts {
		hash, err := account.hash()
		if err != nil {
			return nil, err
		}
		sum.Write(hash)
	}
	return sum.Sum(nil), nil
}

// Pack is lbry-sdk's Wallet.pack, the data sync keeps on the server and moves a wallet to another device with:
// the whole wallet with its secrets in the clear, compressed, and encrypted with the password. A locked wallet
// cannot be packed.
func (wallet *Wallet) Pack(password string) (string, error) {
	if wallet == nil {
		return "", errors.New("there is no wallet")
	}
	text, err := wallet.packedText()
	if err != nil {
		return "", err
	}
	return packText(password, text)
}

// packText compresses and encrypts the text of a wallet.
func packText(password string, text []byte) (string, error) {
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write(text); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	iv, err := crypto.NewIV()
	if err != nil {
		return "", err
	}
	return crypto.EncryptScrypt(password, compressed.Bytes(), iv[:])
}

// packedText is lbry-sdk's Wallet.to_json: the wallet as it goes into packed data, secrets in the clear.
func (wallet *Wallet) packedText() ([]byte, error) {
	lockState.Lock()
	defer lockState.Unlock()
	if wallet.isLocked() {
		return nil, ErrWalletLocked
	}
	accounts := make([]any, 0, len(wallet.Accounts))
	for _, account := range wallet.Accounts {
		dict, err := account.dict(true)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, dict)
	}
	name := "Wallet"
	if wallet.Name != nil {
		name = *wallet.Name
	}
	return pythonJSON(orderedObject{
		{"version", syncVersion},
		{"name", name},
		{"preferences", wallet.preferencesDict()},
		{"accounts", accounts},
	}), nil
}

// unpack is lbry-sdk's Wallet.unpack. A wrong password gives crypto.ErrInvalidPassword, also when it only shows
// in what comes out not being compressed data.
func unpack(password string, data string) ([]byte, error) {
	compressed, err := crypto.DecryptScrypt(password, strings.TrimSpace(data))
	if err != nil {
		return nil, err
	}
	reader, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, crypto.ErrInvalidPassword
	}
	defer reader.Close()
	text, err := io.ReadAll(io.LimitReader(reader, maximumSyncSize+1))
	if err != nil {
		return nil, crypto.ErrInvalidPassword
	}
	if len(text) > maximumSyncSize {
		return nil, errors.New("the sync data is too large")
	}
	return text, nil
}

// syncAccount is an account as it is in packed data. The chains are pointers because lbry-sdk only takes over
// the ones that are there.
type syncAccount struct {
	Account
	AddressGenerator struct {
		Name      string                 `json:"name"`
		Change    *AddressGeneratorChain `json:"change"`
		Receiving *AddressGeneratorChain `json:"receiving"`
	} `json:"address_generator"`
}

// account is the account the data describes, with its keys worked out like lbry-sdk's Account.keys_from_dict:
// from the phrase, else from the private key, else the public key as given. So the account's ID is that of the
// key that spends, whatever public key the data claims.
func (incoming *syncAccount) account() (*Account, error) {
	if incoming.Locked {
		return nil, errors.New("the sync data has an encrypted account, which is not supported")
	}
	account := incoming.Account
	account.AddressGenerator = AddressGenerator{Name: incoming.AddressGenerator.Name}
	if incoming.AddressGenerator.Change != nil {
		account.AddressGenerator.Change = *incoming.AddressGenerator.Change
	}
	if incoming.AddressGenerator.Receiving != nil {
		account.AddressGenerator.Receiving = *incoming.AddressGenerator.Receiving
	}
	if account.AddressGenerator.Name == "" {
		// lbry-sdk's defaults, written out so the account reads the same everywhere.
		account.AddressGenerator.Name = ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN
		if incoming.AddressGenerator.Receiving == nil {
			account.AddressGenerator.Receiving = AddressGeneratorChain{Gap: 20, MaximumUsesPerAddress: 1}
		}
		if incoming.AddressGenerator.Change == nil {
			account.AddressGenerator.Change = AddressGeneratorChain{Gap: 6, MaximumUsesPerAddress: 1}
		}
	}
	switch account.AddressGenerator.Name {
	case ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN, ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS:
	default:
		return nil, fmt.Errorf("the sync data has an account with the unknown address generator %q", account.AddressGenerator.Name)
	}

	var root *ExtendedPrivateKey
	var err error
	if account.Seed != "" {
		root, err = RootKeyOfSeed(account.Seed)
	} else if account.PrivateKey != "" {
		root, err = ParseExtendedPrivateKey(account.PrivateKey)
	}
	if err != nil {
		return nil, fmt.Errorf("the sync data has an account whose key is not understood: %w", err)
	}
	if root != nil {
		derived := root.Public().String()
		derivedID, err := AddressFromExtendedPublicKey(derived)
		if err != nil {
			return nil, err
		}
		// The public key is kept as given when it is the key's own (it can carry a depth the key does not).
		if givenID, err := AddressFromExtendedPublicKey(account.PublicKey); err != nil || givenID != derivedID {
			account.PublicKey = derived
		}
		if account.PrivateKey == "" {
			account.PrivateKey = root.String()
		}
	}
	if err := account.CalculateID(); err != nil {
		return nil, fmt.Errorf("the sync data has an account without a valid public key: %w", err)
	}
	if account.Name == "" {
		account.Name = fmt.Sprintf("Account #%s", account.ID)
	}
	if account.Ledger == "" {
		account.Ledger = LEDGER_MAINNET
	}
	if account.Certificates == nil {
		account.Certificates = map[string]json.RawMessage{}
	}
	return &account, nil
}

// migratedCertificates is lbry-sdk's Account.maybe_migrate_certificates: every channel key goes under the
// address of its public key, which is how they are looked up. (Older wallets have them under the channel's
// claim.) An entry that is not a readable key is kept where it is; lbry-sdk drops those.
func migratedCertificates(certificates map[string]json.RawMessage) map[string]json.RawMessage {
	migrated := map[string]json.RawMessage{}
	for name, raw := range certificates {
		var text string
		if json.Unmarshal(raw, &text) == nil && strings.HasPrefix(text, "-----BEGIN") {
			if key, err := privateKeyFromPEM(text); err == nil {
				name = AddressFromPublicKey(key.PubKey().SerializeCompressed())
			}
		}
		migrated[name] = raw
	}
	return migrated
}

// Synced says what applying sync data did.
type Synced struct {
	AccountsAdded  []*Account
	AccountsMerged []*Account
}

// ApplySync merges packed wallet data into the wallet, like lbry-sdk's Wallet.merge followed by the save in
// sync_apply:
//
//   - a preference is taken unless the wallet has a newer one under that key;
//   - an account the wallet has (by its ID) takes the name and the address gaps of the data when the data's is
//     the newer, and always gets the data's channel keys added to its own;
//   - an account the wallet does not have is added.
//
// The wallet must be unlocked. Nothing changes unless all of it can be applied and saved. A wrong password
// gives crypto.ErrInvalidPassword.
func (walletManager *DefaultWalletManager) ApplySync(wallet *Wallet, password string, data string) (Synced, error) {
	var result Synced
	if wallet.IsLocked() {
		return result, ErrWalletLocked
	}
	text, err := unpack(password, data)
	if err != nil {
		return result, err
	}
	var incoming struct {
		Preferences map[string]*Preference `json:"preferences"`
		Accounts    *[]*syncAccount        `json:"accounts"`
	}
	if err := json.Unmarshal(text, &incoming); err != nil {
		return result, fmt.Errorf("the sync data is not a wallet: %w", err)
	}
	if incoming.Accounts == nil {
		return result, errors.New("the sync data is not a wallet: it has no accounts")
	}

	walletManager.mutex.Lock()
	if _, err := walletManager.pathOf(wallet); err != nil {
		walletManager.mutex.Unlock()
		return result, err
	}
	walletManager.mutex.Unlock()

	preferences := map[string]*Preference{}
	for key, preference := range wallet.Preferences {
		preferences[key] = preference
	}
	for key, preference := range incoming.Preferences {
		if preference == nil {
			continue
		}
		if current, has := preferences[key]; has && current != nil && preference.TimeStamp < current.TimeStamp {
			continue
		}
		preferences[key] = preference
	}

	accounts := append([]*Account{}, wallet.Accounts...)
	position := map[string]int{}
	for i, account := range accounts {
		position[account.ID] = i
	}
	for _, packed := range *incoming.Accounts {
		if packed == nil {
			return result, errors.New("the sync data has an account that is empty")
		}
		account, err := packed.account()
		if err != nil {
			return result, err
		}
		i, have := position[account.ID]
		if !have {
			account.Certificates = migratedCertificates(account.Certificates)
			position[account.ID] = len(accounts)
			accounts = append(accounts, account)
			result.AccountsAdded = append(result.AccountsAdded, account)
			continue
		}
		// A copy is changed, so the wallet keeps its own until the whole of it is saved.
		merged := *accounts[i]
		if account.ModifiedOn > merged.ModifiedOn {
			localName := merged.AddressGenerator.Name
			if localName == "" {
				localName = ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN
			}
			if localName != account.AddressGenerator.Name {
				return result, fmt.Errorf("the account %s has another address generator in the sync data", merged.ID)
			}
			merged.Name = account.Name
			merged.ModifiedOn = account.ModifiedOn
			if !merged.UsesSingleAddress() {
				if packed.AddressGenerator.Change != nil {
					merged.AddressGenerator.Change = *packed.AddressGenerator.Change
				}
				if packed.AddressGenerator.Receiving != nil {
					merged.AddressGenerator.Receiving = *packed.AddressGenerator.Receiving
				}
				if merged.AddressGenerator.Name == "" {
					// The chains are only read under a name; without one the defaults apply.
					merged.AddressGenerator.Name = ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN
					if packed.AddressGenerator.Change == nil {
						merged.AddressGenerator.Change = AddressGeneratorChain{Gap: 6, MaximumUsesPerAddress: 1}
					}
					if packed.AddressGenerator.Receiving == nil {
						merged.AddressGenerator.Receiving = AddressGeneratorChain{Gap: 20, MaximumUsesPerAddress: 1}
					}
				}
			}
		}
		certificates := map[string]json.RawMessage{}
		for name, key := range merged.Certificates {
			certificates[name] = key
		}
		for name, key := range account.Certificates {
			certificates[name] = key
		}
		merged.Certificates = migratedCertificates(certificates)
		accounts[i] = &merged
		result.AccountsMerged = append(result.AccountsMerged, &merged)
	}

	previousAccounts, previousPreferences := wallet.Accounts, wallet.Preferences
	wallet.Accounts, wallet.Preferences = accounts, preferences
	if err := walletManager.Save(wallet); err != nil {
		wallet.Accounts, wallet.Preferences = previousAccounts, previousPreferences
		return Synced{}, err
	}
	return result, nil
}

// PreferenceIsOn tells whether a preference is there with the value true.
func (wallet *Wallet) PreferenceIsOn(key string) bool {
	preference, has := wallet.Preferences[key]
	if !has || preference == nil {
		return false
	}
	on, _ := preference.Value.(bool)
	return on
}

// HasPassword tells whether the password is the one the wallet is unlocked with.
func (wallet *Wallet) HasPassword(password string) bool {
	lockState.Lock()
	defer lockState.Unlock()
	return wallet.password == password
}
