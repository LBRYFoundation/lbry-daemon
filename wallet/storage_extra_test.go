package wallet

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCovHistoryDuplicateHeightAndOrders(t *testing.T) {
	hub := newLedgerHub()
	account := ledgerAccount(t, publicKeyG)
	k0 := keyAt(t, publicKeyG, ReceivingChain, 0)
	k1 := keyAt(t, publicKeyG, ReceivingChain, 1)
	txid := strings.Repeat("ab", 32)
	hub.txs[txid] = rawTransaction([]outPoint{{strings.Repeat("ee", 32), 0}}, []txOutput{pay(k0, 100)})
	hub.history[k0.ScriptHash()] = append(hub.history[k0.ScriptHash()], map[string]any{"tx_hash": txid, "height": 0.0})
	hub.history[k1.ScriptHash()] = append(hub.history[k1.ScriptHash()], map[string]any{"tx_hash": txid, "height": 90.0})
	hub.times[90] = 1_700_000_090
	ledger, err := LoadLedger(hub, []*Account{account})
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Txs) != 1 || ledger.Txs[0].Height != 90 {
		t.Errorf("a transaction seen at two heights: %+v", ledger.Txs)
	}

	hub2 := newLedgerHub()
	account2 := ledgerAccount(t, publicKeyG)
	k := keyAt(t, publicKeyG, ReceivingChain, 0)
	hub2.add(50, []outPoint{{strings.Repeat("ee", 32), 0}}, []txOutput{pay(k, 10)}, k)
	hub2.add(50, []outPoint{{strings.Repeat("ef", 32), 0}}, []txOutput{pay(k, 20), pay(k, 30)}, k)
	ledger2, err := LoadLedger(hub2, []*Account{account2})
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger2.Txs) != 2 || len(ledger2.Txos) != 3 {
		t.Errorf("two transactions at one height: %d txs, %d txos", len(ledger2.Txs), len(ledger2.Txos))
	}
}

func TestCovLedgerLoadChainAndQueryErrors(t *testing.T) {
	badCount := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		return make([]HubResponse, len(req)-1), nil
	}}
	if err := (&Ledger{Timestamps: map[int]int64{}}).loadChain(badCount, map[string]int{"a": 5}); err == nil {
		t.Error("too few chain responses were accepted")
	}
	headersErr := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		responses := make([]HubResponse, len(req))
		responses[0].Err = errors.New("tip failed")
		return responses, nil
	}}
	if err := (&Ledger{Timestamps: map[int]int64{}}).loadChain(headersErr, map[string]int{}); err == nil {
		t.Error("a headers.subscribe error was ignored")
	}
	badTip := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		return []HubResponse{{Result: "nonsense"}}, nil
	}}
	if err := (&Ledger{Timestamps: map[int]int64{}}).loadChain(badTip, map[string]int{}); err == nil {
		t.Error("a non-map chain tip was accepted")
	}
	headerErr := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		responses := make([]HubResponse, len(req))
		responses[0].Result = map[string]any{"block_height": 100.0}
		responses[1].Err = errors.New("header failed")
		return responses, nil
	}}
	if err := (&Ledger{Timestamps: map[int]int64{}}).loadChain(headerErr, map[string]int{"a": 5}); err == nil {
		t.Error("a block header error was ignored")
	}
	badHeader := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		responses := make([]HubResponse, len(req))
		responses[0].Result = map[string]any{"block_height": 100.0}
		responses[1].Result = map[string]any{"no_timestamp": true}
		return responses, nil
	}}
	if err := (&Ledger{Timestamps: map[int]int64{}}).loadChain(badHeader, map[string]int{"a": 5}); err == nil {
		t.Error("a header without a timestamp was accepted")
	}

	single := &Account{ID: "id", PublicKey: publicKeyG, AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS}}
	if _, err := LoadLedger(newLedgerHub(), []*Account{single}); err != nil {
		t.Errorf("a single-address ledger: %v", err)
	}
	badSingle := &Account{ID: "id", PublicKey: "bad", AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS}}
	if _, err := LoadLedger(newLedgerHub(), []*Account{badSingle}); err == nil {
		t.Error("a single-address account with a bad key loaded a ledger")
	}
	failing := newLedgerHub()
	failing.failOn = "blockchain.scripthash.get_history"
	if _, err := LoadLedger(failing, []*Account{single}); err == nil {
		t.Error("a single-address ledger ignored a hub failure")
	}
	gapZero := &Account{ID: "id", PublicKey: publicKeyG, AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN}}
	if _, err := LoadLedger(newLedgerHub(), []*Account{gapZero}); err != nil {
		t.Errorf("gap zero ledger: %v", err)
	}
	badDet := &Account{ID: "id", PublicKey: "bad", AddressGenerator: AddressGenerator{
		Name:      ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN,
		Receiving: AddressGeneratorChain{Gap: 1},
		Change:    AddressGeneratorChain{Gap: 1},
	}}
	if _, err := LoadLedger(newLedgerHub(), []*Account{badDet}); err == nil {
		t.Error("a deterministic account with a bad key loaded a ledger")
	}

	key, _ := ParseExtendedPublicKey(publicKeyG)
	if _, err := queryHistories(&covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		return []HubResponse{}, nil
	}}, []*ExtendedPublicKey{key}); err == nil {
		t.Error("too few history responses were accepted")
	}
	if _, err := queryHistories(&covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		return []HubResponse{{Err: errors.New("bad")}}, nil
	}}, []*ExtendedPublicKey{key}); err == nil {
		t.Error("a history response error was ignored")
	}
	if _, err := queryHistories(&fakeHub{badFormat: true}, []*ExtendedPublicKey{key}); err == nil {
		t.Error("a non-list history was accepted")
	}
	badEntry := &covFuncHub{call: func(req []HubRequest) ([]HubResponse, error) {
		return []HubResponse{{Result: []any{map[string]any{"tx_hash": "x"}}}}, nil
	}}
	if _, err := queryHistories(badEntry, []*ExtendedPublicKey{key}); err == nil {
		t.Error("a malformed history entry was accepted")
	}
}

func TestCovLedgerMethods(t *testing.T) {
	if firstUnusedOf(-1, 7) != 7 || firstUnusedOf(2, 7) != 2 {
		t.Error("firstUnusedOf")
	}
	tx := &Tx{Outputs: []txOutput{{amount: 5}, {amount: 7}}}
	if tx.TotalOutput() != 12 {
		t.Errorf("TotalOutput = %d", tx.TotalOutput())
	}
	key := keyAt(t, publicKeyG, ReceivingChain, 0)
	ledger := &Ledger{Paths: map[string]KeyPath{string(key.Hash160()): {}}}
	if !ledger.OwnsAddress(key.Address()) {
		t.Error("the ledger does not own its address")
	}
	other := keyAt(t, publicKeyTwoReal, ReceivingChain, 0)
	if ledger.OwnsAddress(other.Address()) {
		t.Error("the ledger owns an address it does not know")
	}
	if ledger.OwnsAddress("bad") {
		t.Error("an invalid address is owned")
	}
	p2sh := base58CheckEncode(append([]byte{scriptAddressPrefix}, bytes.Repeat([]byte{1}, 20)...))
	if ledger.OwnsAddress(p2sh) {
		t.Error("a script address is owned")
	}
}

func TestCovPatchSecretsErrors(t *testing.T) {
	if _, err := patchSecrets([]byte("not json"), map[string]secrets{}); err == nil {
		t.Error("invalid JSON was patched")
	}
	if _, err := patchSecrets([]byte(`{"accounts": 5}`), map[string]secrets{}); err == nil {
		t.Error("a non-list accounts field was patched")
	}
	if _, err := patchSecrets([]byte(`{"accounts":[{"public_key":"other"}]}`), map[string]secrets{"mine": {}}); err == nil {
		t.Error("an account the wallet does not have was patched")
	}
	out, err := patchSecrets([]byte(`{}`), map[string]secrets{})
	if err != nil || !strings.Contains(string(out), `"accounts": []`) {
		t.Errorf("a wallet without accounts: %s %v", out, err)
	}
}

func TestCovEncryptWriteErrors(t *testing.T) {
	manager, wallet, _ := newWallet(t)
	wallet.Accounts[0].Seed = ""
	if err := manager.Encrypt(wallet, "pw"); err != nil {
		t.Errorf("encrypting with an empty seed: %v", err)
	}

	manager, wallet, path := newWallet(t)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := manager.Encrypt(wallet, "pw"); err == nil {
		t.Error("encrypting a missing wallet file succeeded")
	}

	manager, wallet, path = newWallet(t)
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manager.Encrypt(wallet, "pw"); err == nil {
		t.Error("encrypting a corrupt wallet file succeeded")
	}

	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	manager, wallet, path = newWallet(t)
	if runtime.GOOS == "windows" {
		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(path, 0o600)
	} else {
		if err := os.Chmod(filepath.Dir(path), 0o500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(filepath.Dir(path), 0o700)
	}
	if err := manager.Encrypt(wallet, "pw"); err == nil {
		t.Error("encrypting a file that cannot be replaced succeeded")
	}
}

func TestCovManagerBranches(t *testing.T) {
	badDir := NewDefaultWalletManager("bad\x00dir").(*DefaultWalletManager)
	if err := badDir.Load(); err == nil {
		t.Error("loading a directory that is not valid succeeded")
	}
	if err := badDir.Add(&Wallet{ID: "w"}); err == nil {
		t.Error("adding to a directory that is not valid succeeded")
	}
	if _, err := badDir.Open("w"); err == nil {
		t.Error("opening in a directory that is not valid succeeded")
	}

	base := t.TempDir()
	blocker := filepath.Join(base, "block")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	underFile := NewDefaultWalletManager(filepath.Join(blocker, "wallets")).(*DefaultWalletManager)
	if err := underFile.Add(&Wallet{ID: "w"}); err == nil {
		t.Error("adding under a file succeeded")
	}

	manager := NewDefaultWalletManager(t.TempDir()).(*DefaultWalletManager)
	if err := manager.Add(&Wallet{ID: "bad", Accounts: []*Account{{PublicKey: "bad"}}}); err == nil || !strings.Contains(err.Error(), "public key") {
		t.Errorf("adding an account with a bad public key: %v", err)
	}
	if err := manager.Add(&Wallet{ID: "badpref", Preferences: map[string]*Preference{"x": {Value: make(chan int)}}}); err == nil {
		t.Error("adding a wallet that cannot be encoded succeeded")
	}
	if runtime.GOOS == "windows" {
		if err := manager.Add(&Wallet{ID: "ab:c"}); err == nil {
			t.Error("adding a wallet with an invalid Windows file name succeeded")
		}
	} else if os.Geteuid() != 0 {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0o700)
		ro := NewDefaultWalletManager(dir).(*DefaultWalletManager)
		if err := ro.Add(&Wallet{ID: "w"}); err == nil {
			t.Error("adding a wallet to a read-only directory succeeded")
		}
	}
	created := manager.Create(nil, &Wallet{ID: "new"})
	if created == nil || manager.Read(nil, "new") != created {
		t.Errorf("Create = %+v", created)
	}
	if _, err := manager.readFile("missing"); err == nil {
		t.Error("reading a missing wallet file succeeded")
	}
}

func TestCovSaveBranches(t *testing.T) {
	if _, err := patchWallet([]byte("not json"), &Wallet{}); err == nil {
		t.Error("invalid JSON was patched")
	}
	if _, err := patchWallet([]byte(`{}`), &Wallet{Preferences: map[string]*Preference{"x": {Value: make(chan int)}}}); err == nil {
		t.Error("a wallet that cannot be encoded was patched")
	}
	if _, err := patchWallet([]byte(`{"accounts": 5}`), &Wallet{}); err == nil {
		t.Error("a non-list accounts field was patched")
	}
	content := []byte(`{"accounts": [123, {"public_key": "pk", "name": "one"}]}`)
	if _, err := patchWallet(content, &Wallet{Accounts: []*Account{{PublicKey: "pk", Name: "renamed"}}}); err != nil {
		t.Errorf("patching past a non-object account: %v", err)
	}

	savedKeys := savedWalletKeys
	savedWalletKeys = append(append([]string{}, savedWalletKeys...), "field_that_is_not_there")
	t.Cleanup(func() { savedWalletKeys = savedKeys })
	patched, err := patchWallet([]byte(`{"field_that_is_not_there": "x"}`), &Wallet{})
	savedWalletKeys = savedKeys
	if err != nil || strings.Contains(string(patched), "field_that_is_not_there") {
		t.Errorf("deleting an absent wallet field: %s %v", patched, err)
	}
	if _, err := toObject(make(chan int)); err == nil {
		t.Error("encoding a channel succeeded")
	}
	if _, err := toObject(123); err == nil {
		t.Error("toObject of a number succeeded")
	}
	if _, err := patchWallet([]byte(`{}`), &Wallet{Accounts: []*Account{{PublicKey: "pk", Certificates: map[string]json.RawMessage{"x": json.RawMessage("{")}}}}); err == nil {
		t.Error("an account with an invalid certificate was patched")
	}

	missing := filepath.Join(t.TempDir(), "missing", "file")
	if err := writeFileAtomically(missing, []byte("x")); err == nil {
		t.Error("writing in a missing directory succeeded")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomically(target, []byte("x")); err == nil {
		t.Error("replacing a directory with a file succeeded")
	}

	manager, path := savedManager(t, savedFixture)
	wallet := manager.Read(nil, "w")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if manager.Update(nil, wallet) {
		t.Error("saving a wallet whose file is gone succeeded")
	}
}

func TestCovWriteFileChmodFailure(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires a Windows device path")
	}
	if err := writeFileAtomically(`\\.\NUL\file`, []byte("x")); err == nil {
		t.Error("writing to a device path succeeded")
	}
}

func TestCovTransferBranches(t *testing.T) {
	manager, path := savedManager(t, savedFixture)
	wallet := manager.Read(nil, "w")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Export(wallet); err == nil {
		t.Error("exporting a missing file succeeded")
	}

	manager, path = savedManager(t, savedFixture)
	wallet = manager.Read(nil, "w")
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Export(wallet); err == nil {
		t.Error("exporting a file that is not JSON succeeded")
	}

	manager, _ = savedManager(t, savedFixture)
	wallet = manager.Read(nil, "w")
	if _, err := manager.Import(wallet, []byte(`{"accounts": 5}`), ""); err == nil {
		t.Error("importing a non-list accounts field succeeded")
	}
	data := []byte(transferWallet(transferAccount("two", publicKeyTwoReal, "S"), `{}`))
	if _, err := manager.Import(&Wallet{ID: "w"}, data, ""); err == nil {
		t.Error("importing into a wallet that is not loaded succeeded")
	}

	manager, path = savedManager(t, transferWallet(transferAccount("one", publicKeyG, "SEED"), `{}`))
	wallet = manager.Read(nil, "w")
	data = []byte(transferWallet(transferAccount("two", publicKeyTwoReal, "S"), `{"nothing": null}`))
	result, err := manager.Import(wallet, data, "")
	if err != nil || result.AccountsAdded != 1 {
		t.Fatalf("import with a null preference: %+v %v", result, err)
	}
	if len(readObject(t, path)["accounts"].([]any)) != 2 {
		t.Error("the new account was not saved")
	}

	manager, path = savedManager(t, transferWallet(transferAccount("one", publicKeyG, "SEED"), `{}`))
	wallet = manager.Read(nil, "w")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	result, err = manager.Import(wallet, data, "")
	if err == nil || result != (Imported{}) || len(wallet.Accounts) != 1 {
		t.Errorf("a failed import: %+v %v, %d accounts", result, err, len(wallet.Accounts))
	}
}
