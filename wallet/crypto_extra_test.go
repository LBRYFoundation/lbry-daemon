package wallet

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type covFuncHub struct {
	call func([]HubRequest) ([]HubResponse, error)
}

func (h *covFuncHub) CallMany(requests []HubRequest) ([]HubResponse, error) {
	return h.call(requests)
}

func covExpectPanic(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Error("expected a panic")
		}
	}()
	fn()
}

func TestCovDefaultWalletDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", "")

	// The dispatch of the current OS.
	var wantDispatch string
	switch runtime.GOOS {
	case "darwin":
		wantDispatch = GetDefaultWalletDirectoryForDarwin()
	case "windows":
		wantDispatch = GetDefaultWalletDirectoryForWindows()
	default:
		wantDispatch = GetDefaultWalletDirectoryForOther()
	}
	if got := GetDefaultWalletDirectory(); got != wantDispatch {
		t.Errorf("GetDefaultWalletDirectory() = %q, want %q", got, wantDispatch)
	}

	if got, want := GetDefaultWalletDirectoryForDarwin(), filepath.Join(home, ".lbryum", "wallets"); got != want {
		t.Errorf("darwin = %q, want %q", got, want)
	}
	if got, want := GetDefaultWalletDirectoryForOther(), filepath.Join(home, ".local", "share", "lbry", "lbryum", "wallets"); got != want {
		t.Errorf("other default = %q, want %q", got, want)
	}

	// A file where a directory is expected does not count as an old directory.
	if err := os.WriteFile(filepath.Join(home, ".lbrynet"), []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := GetDefaultWalletDirectoryForOther(), filepath.Join(home, ".local", "share", "lbry", "lbryum", "wallets"); got != want {
		t.Errorf("other with a .lbrynet file = %q, want %q", got, want)
	}
	_ = os.Remove(filepath.Join(home, ".lbrynet"))

	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	if got, want := GetDefaultWalletDirectoryForOther(), filepath.Join(xdg, "lbry", "lbryum", "wallets"); got != want {
		t.Errorf("other XDG = %q, want %q", got, want)
	}

	if err := os.MkdirAll(filepath.Join(home, ".lbryum"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(home, ".lbryum", "wallets")
	if got := GetDefaultWalletDirectoryForOther(); got != old {
		t.Errorf("other with .lbryum = %q, want %q", got, old)
	}
	_ = os.RemoveAll(filepath.Join(home, ".lbryum"))
	if err := os.MkdirAll(filepath.Join(home, ".lbrynet"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := GetDefaultWalletDirectoryForOther(); got != old {
		t.Errorf("other with .lbrynet = %q, want %q", got, old)
	}
	_ = os.RemoveAll(filepath.Join(home, ".lbrynet"))

	if got, want := GetDefaultWalletDirectoryForWindows(), filepath.Join(home, "AppData", "Local", "lbry", "lbryum", "wallets"); got != want {
		t.Errorf("windows default = %q, want %q", got, want)
	}
	roaming, local := t.TempDir(), t.TempDir()
	t.Setenv("APPDATA", roaming)
	t.Setenv("LOCALAPPDATA", local)
	if got, want := GetDefaultWalletDirectoryForWindows(), filepath.Join(local, "lbry", "lbryum", "wallets"); got != want {
		t.Errorf("windows with env = %q, want %q", got, want)
	}
	if err := os.MkdirAll(filepath.Join(roaming, "lbryum"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldRoaming := filepath.Join(roaming, "lbryum", "wallets")
	if got := GetDefaultWalletDirectoryForWindows(); got != oldRoaming {
		t.Errorf("windows with old = %q, want %q", got, oldRoaming)
	}
	_ = os.RemoveAll(filepath.Join(roaming, "lbryum"))
	if err := os.MkdirAll(filepath.Join(roaming, "lbrynet"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := GetDefaultWalletDirectoryForWindows(); got != oldRoaming {
		t.Errorf("windows with lbrynet = %q, want %q", got, oldRoaming)
	}

	// No home directory at all.
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if got := GetDefaultWalletDirectoryForDarwin(); got != "" {
		t.Errorf("darwin without home = %q", got)
	}
	if got := GetDefaultWalletDirectoryForOther(); got != "" {
		t.Errorf("other without home = %q", got)
	}
	if got := GetDefaultWalletDirectoryForWindows(); got != "" {
		t.Errorf("windows without home = %q", got)
	}
}

func TestCovAddressBranches(t *testing.T) {
	// Leading zero bytes in a base58check payload.
	encoded := base58CheckEncode([]byte{0, 0, 1})
	if decoded, err := base58CheckDecode(encoded); err != nil || !bytes.Equal(decoded, []byte{0, 0, 1}) {
		t.Errorf("leading zeros: %x %v", decoded, err)
	}

	wrongVersion := make([]byte, 78)
	if _, err := AddressFromExtendedPublicKey(base58CheckEncode(wrongVersion)); err == nil {
		t.Error("an extended public key with another version was accepted")
	}

	badKey := make([]byte, 78)
	copy(badKey, extendedPublicKeyPrefix)
	badKey[45] = 0x04
	if _, err := AddressFromExtendedPublicKey(base58CheckEncode(badKey)); err == nil {
		t.Error("an extended public key with an invalid key was accepted")
	}
}

func TestCovDeriveBranches(t *testing.T) {
	badPoint := make([]byte, 78)
	copy(badPoint, extendedPublicKeyPrefix)
	if _, err := ParseExtendedPublicKey(base58CheckEncode(badPoint)); err == nil {
		t.Error("an extended public key with an invalid point was accepted")
	}
	bad := &ExtendedPublicKey{chainCode: [32]byte{1}}
	if _, err := bad.Child(0); err == nil {
		t.Error("a child of a key with an invalid point was accepted")
	}
	if _, err := DeriveKeys(publicKeyG, 1<<31, 0, 1); err == nil {
		t.Error("a hardened chain was derived")
	}
	if _, err := DeriveKeys(publicKeyG, ReceivingChain, 1<<31, 1); err == nil {
		t.Error("a hardened index was derived")
	}
	if _, err := DeriveAddresses(publicKeyG, 1<<31, 0, 1); err == nil {
		t.Error("addresses were derived on a hardened chain")
	}
	single := &Account{PublicKey: "not a key", AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS}}
	if _, err := single.Addresses(ReceivingChain, 1); err == nil {
		t.Error("a single-address account with a bad public key gave an address")
	}
}

func TestCovPrivateKeyBranches(t *testing.T) {
	payload := make([]byte, 78)
	copy(payload, extendedPrivateKeyPrefix)
	payload[45] = 1
	if _, err := ParseExtendedPrivateKey(base58CheckEncode(payload)); err == nil {
		t.Error("a private key with a bad marker byte was accepted")
	}
	zero := make([]byte, 78)
	copy(zero, extendedPrivateKeyPrefix)
	if _, err := ParseExtendedPrivateKey(base58CheckEncode(zero)); err == nil {
		t.Error("a zero private key was accepted")
	}
	key := testPrivateKey(t)
	if _, err := key.Child(1 << 31); err == nil {
		t.Error("a hardened private child was derived")
	}
	if _, err := key.Derive(1 << 31, 0); err == nil {
		t.Error("a private key was derived on a hardened chain")
	}
	hash := doubleSHA256([]byte("hash"))
	if err := VerifySignature([]byte{1, 2, 3}, hash[:], []byte("signature")); err == nil {
		t.Error("a signature with an invalid public key verified")
	}
	if err := VerifySignature(key.PublicKey(), hash[:], []byte{1, 2, 3}); err == nil {
		t.Error("an invalid signature verified")
	}
}

func TestCovSeedBranches(t *testing.T) {
	saved := seedWords
	seedWords = saved[:2]
	if _, err := phraseOf(make([]byte, 16)); err == nil {
		t.Error("a short word list made a phrase")
	}
	if _, err := NewAccount(false); err == nil {
		t.Error("a new account was made from a short word list")
	}
	seedWords = saved
	if _, err := AccountOfSeed(" \n\t", false); err == nil {
		t.Error("an account was made from an empty phrase")
	}

	savedPrefix := append([]byte(nil), extendedPublicKeyPrefix...)
	extendedPublicKeyPrefix = []byte{0x01, 0x02}
	if _, err := AccountOfSeed(sdkSeed, false); err == nil {
		t.Error("an account was made with an invalid extended public key prefix")
	}
	extendedPublicKeyPrefix = savedPrefix
}

func TestCovInterfaceBranches(t *testing.T) {
	empty := &Wallet{}
	if empty.GetDefaultAccount() != nil {
		t.Error("an empty wallet has a default account")
	}
	one, two := &Account{ID: "one"}, &Account{ID: "two"}
	wallet := &Wallet{Accounts: []*Account{one, two}}
	if wallet.GetDefaultAccount() != one {
		t.Error("the default account is not the first")
	}
	if wallet.GetAccountByID("two") != two || wallet.GetAccountByID("three") != nil {
		t.Error("GetAccountByID")
	}
	if wallet.IsSyncing() {
		t.Error("IsSyncing is false")
	}
	var missing *Wallet
	if missing.IsEncrypted() || missing.IsLocked() || missing.Lock() || missing.Unlock("x") {
		t.Error("methods on a nil wallet")
	}

	account := &Account{}
	if err := account.Lock("pw"); err != nil {
		t.Fatal(err)
	}
	if err := account.Lock("pw"); err == nil {
		t.Error("an account was locked twice")
	}
}

func TestCovChannelHelpers(t *testing.T) {
	badPoint := append(append([]byte{}, publicKeyPrefix...), make([]byte, 65)...)
	if _, err := PublicKeyAddress(badPoint); err == nil {
		t.Error("an invalid public key point was accepted")
	}
	if err := ValidChannelName("@" + strings.Repeat("a", 255)); err == nil {
		t.Error("a channel name that is too long was accepted")
	}
	address := AddressFromHash160(bytes.Repeat([]byte{7}, 20))
	if _, err := ClaimNameOutput(5, "", nil, address); err == nil {
		t.Error("an empty claim name was accepted")
	}
	if _, err := ClaimNameOutput(5, "@a", nil, "bad"); err == nil {
		t.Error("a bad payment address was accepted")
	}
	covExpectPanic(t, func() { mustHex("zz") })

	key, err := NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	account := &Account{}
	if _, err := account.ChannelKeyOf(key.PublicKey()); err == nil {
		t.Error("an account without the key returned it")
	}
	if _, err := account.ChannelKeyOf([]byte("bad")); err == nil {
		t.Error("a bad public key was accepted")
	}
	if err := account.AddChannelKey(key); err != nil {
		t.Fatal(err)
	}
	if found, err := account.ChannelKeyOf(key.PublicKey()); err != nil || found == nil || found.Address() != key.Address() {
		t.Errorf("ChannelKeyOf: %v %v", found, err)
	}

	if _, err := RepostClaimValue("short", ChannelDetails{}); err == nil {
		t.Error("a bad claim id was accepted")
	}
	value, err := RepostClaimValue(strings.Repeat("ab", 20), ChannelDetails{
		Title: "T", Description: "D", ThumbnailURL: "https://t", Tags: []string{"a", "b"},
	})
	if err != nil || len(value) == 0 {
		t.Errorf("repost value: %v %v", value, err)
	}
}

func TestCovChannelKeyBranches(t *testing.T) {
	if _, err := ChannelPublicKey(make([]byte, 33)); err == nil {
		t.Error("33 zero bytes were accepted as a public key")
	}
	badDER := append(append([]byte{}, publicKeyPrefix...), make([]byte, 65)...)
	if _, err := ChannelPublicKey(badDER); err == nil {
		t.Error("a DER public key with an invalid point was accepted")
	}

	publicKey, _ := hex.DecodeString(throwawayPublicKey)
	address := AddressFromPublicKey(publicKey)
	account := &Account{Certificates: map[string]json.RawMessage{address: json.RawMessage(`123`)}}
	if _, err := account.ChannelPrivateKey(publicKey); err == nil {
		t.Error("a certificate that is not a JSON string was accepted")
	}
	account = accountWithCertificate(t, address, "not a pem")
	if _, err := account.ChannelPrivateKey(publicKey); err == nil {
		t.Error("a certificate that is not PEM was accepted")
	}
	account = &Account{PrivateKey: "not a key"}
	if _, err := account.ChannelPrivateKey(publicKey); err == nil {
		t.Error("an invalid account private key was not refused")
	}

	if _, err := privateKeyFromPEM("-----BEGIN PRIVATE KEY-----\n/w==\n-----END PRIVATE KEY-----\n"); err == nil {
		t.Error("an invalid PKCS8 key was accepted")
	}
	if _, err := privateKeyFromPEM("-----BEGIN EC PRIVATE KEY-----\n/w==\n-----END EC PRIVATE KEY-----\n"); err == nil {
		t.Error("an invalid SEC1 key was accepted")
	}
}

func TestCovChannelImportUndoExisting(t *testing.T) {
	account := holder(t)
	wallet := &Wallet{Accounts: []*Account{account}}
	export, _ := exportOf(t, account, 3)
	keyAddress, err := export.KeyAddress()
	if err != nil {
		t.Fatal(err)
	}
	undoFirst, err := wallet.ImportChannel(export, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, has := account.Certificates[keyAddress]; !has {
		t.Fatal("the key was not added")
	}
	undoSecond, err := wallet.ImportChannel(export, "")
	if err != nil {
		t.Fatal(err)
	}
	undoSecond()
	if _, has := account.Certificates[keyAddress]; !has {
		t.Error("undoing a second import removed the first key")
	}
	undoFirst()
	if _, has := account.Certificates[keyAddress]; has {
		t.Error("undoing the first import left the key")
	}

	bad := &Wallet{Accounts: []*Account{
		{PublicKey: "bad", AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS}},
		{PublicKey: "bad", AddressGenerator: AddressGenerator{Name: ADDRESS_GENERATOR_NAME_DETERMINISTIC_CHAIN, Receiving: AddressGeneratorChain{Gap: 1}, Change: AddressGeneratorChain{Gap: 1}}},
	}}
	if bad.AccountForAddress("anything") != nil {
		t.Error("an account with a bad public key was found")
	}
}

func TestCovChannelUpdateBranches(t *testing.T) {
	if _, err := readFields([]byte{0x0a, 0x10, 0x01}); err == nil {
		t.Error("a truncated field was read")
	}
	if _, err := ChannelClaimPublicKey(nil); err == nil {
		t.Error("an empty value is a channel")
	}
	if _, err := ChannelClaimPublicKey(append([]byte{0}, 0x0a, 0x10, 0x01)); err == nil {
		t.Error("a channel with truncated fields was accepted")
	}
	nonChannel := append([]byte{0}, textField(8, "x").raw...)
	if _, err := ChannelClaimPublicKey(nonChannel); err == nil {
		t.Error("a claim without a channel field is a channel")
	}
	badInner := append([]byte{0}, messageField(2, []byte{0xff}).raw...)
	if _, err := ChannelClaimPublicKey(badInner); err == nil {
		t.Error("a channel with an invalid inner value was accepted")
	}
	if _, err := UpdateChannelValue(badInner, ChannelEdit{}); err == nil {
		t.Error("an invalid channel value was updated")
	}

	public, _ := hex.DecodeString(openSSLPublic)
	original, err := ChannelClaimValue(public, ChannelDetails{
		Title: "Old", Description: "D", CoverURL: "https://c", ThumbnailURL: "https://t", Tags: []string{"a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateChannelValue(original, ChannelEdit{
		Title: text("T"), Description: text("D2"), Email: text("e@x"), WebsiteURL: text("https://w"),
		ThumbnailURL: text("https://t2"), CoverURL: text("https://c2"), AddTags: []string{"b"},
	}); err != nil {
		t.Errorf("editing all fields: %v", err)
	}

	address := AddressFromHash160(bytes.Repeat([]byte{7}, 20))
	claimID := strings.Repeat("ab", 20)
	if _, err := ClaimUpdateOutput(0, "@a", claimID, []byte{0}, address); err == nil {
		t.Error("an update with no amount was accepted")
	}
	if _, err := ClaimUpdateOutput(5, "", claimID, []byte{0}, address); err == nil {
		t.Error("an update with an empty name was accepted")
	}
	if _, err := ClaimUpdateOutput(5, "@a", claimID, []byte{0}, "bad"); err == nil {
		t.Error("an update with a bad address was accepted")
	}
}

func TestCovClaimSignBranches(t *testing.T) {
	key, err := NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	first := outPoint{strings.Repeat("ab", 32), 0}
	if _, err := signedData(&SigningChannel{ClaimID: "short", Key: key}, first, []byte{0}); err == nil {
		t.Error("a short channel id signed data")
	}
	if _, err := signedData(&SigningChannel{ClaimID: strings.Repeat("ab", 20), Key: key}, outPoint{"zz", 0}, []byte{0}); err == nil {
		t.Error("a bad first input signed data")
	}

	address := AddressFromHash160(bytes.Repeat([]byte{7}, 20))
	claimID := strings.Repeat("ab", 20)
	value := []byte{0, 0x08, 0x01}
	if _, err := NewClaimOutput(ClaimSpec{Amount: 5, Name: "@a", ClaimID: claimID, Value: value, Address: address}); err != nil {
		t.Errorf("an unsigned update: %v", err)
	}
	signedUpdate, err := NewClaimOutput(ClaimSpec{Amount: 5, Name: "@a", ClaimID: claimID, Value: value, Address: address, Channel: &SigningChannel{ClaimID: claimID, Key: key}})
	if err != nil {
		t.Fatal(err)
	}
	if script, err := signedUpdate.finish(first); err != nil || len(script) == 0 {
		t.Errorf("finishing a signed update: %v %v", script, err)
	}
	if _, err := NewClaimOutput(ClaimSpec{Amount: 0, Name: "@a", Value: value, Address: address, Channel: &SigningChannel{ClaimID: claimID, Key: key}}); err == nil {
		t.Error("a signed claim with no amount was made")
	}
	badSigned, err := NewClaimOutput(ClaimSpec{Amount: 5, Name: "@a", Value: value, Address: address, Channel: &SigningChannel{ClaimID: "short", Key: key}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badSigned.finish(first); err == nil {
		t.Error("finishing with a bad channel id succeeded")
	}

	badPublic := make([]byte, 100)
	data := make([]byte, 100)
	data[0] = 1
	if VerifyClaimSignature(first.txid, first.index, badPublic, data) {
		t.Error("a bad public key verified")
	}
	txid, index, realData, realPublic := realSignedClaim(t)
	modified := append([]byte{}, realData...)
	for i := 21; i < 53; i++ {
		modified[i] = 0xff
	}
	if VerifyClaimSignature(txid, index, realPublic, modified) {
		t.Error("an overflowing r verified")
	}
}
