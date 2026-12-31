package wallet

import (
	crand "crypto/rand"
	"errors"
	"testing"
)

type covFailingReader struct{}

func (covFailingReader) Read([]byte) (int, error) {
	return 0, errors.New("randomness is unavailable")
}

func TestCovRandomSourceFailures(t *testing.T) {
	manager, wallet, _ := newWallet(t)

	// NewChannelKey and crypto.NewIV use io.ReadFull(rand.Reader), which returns an error.
	// crypto/rand.Read (used by NewSeedPhrase) fatals the process instead of returning an
	// error on current Go versions, so its error path cannot be exercised in-process.
	original := crand.Reader
	crand.Reader = covFailingReader{}
	t.Cleanup(func() { crand.Reader = original })

	if _, err := NewChannelKey(); err == nil {
		t.Error("a channel key was made without randomness")
	}
	if err := manager.Encrypt(wallet, "pw"); err == nil {
		t.Error("a wallet was encrypted without randomness")
	}
}

func TestCovWalletLockRepeatedAccount(t *testing.T) {
	account := &Account{Seed: "seed", PrivateKey: "key"}
	wallet := &Wallet{Accounts: []*Account{account, account}, password: "pw"}
	if wallet.Lock() {
		t.Error("a wallet with the same account twice locked")
	}
}
