package wallet

import "testing"

func testAccount(t *testing.T, xpub string) *Account {
	t.Helper()
	account := &Account{Name: "a", PublicKey: xpub}
	if err := account.CalculateID(); err != nil {
		t.Fatal(err)
	}
	return account
}

func TestAccountAddressesGoTheGapPastTheLastUsed(t *testing.T) {
	hub := &fakeHub{}
	hub.use(t, publicKeyG, ReceivingChain, 0, 1, 0)
	hub.use(t, publicKeyG, ReceivingChain, 3, 1, 0)
	hub.use(t, publicKeyG, ChangeChain, 1, 1, 0)
	account := testAccount(t, publicKeyG)

	listed, err := AccountAddresses(hub, account)
	if err != nil {
		t.Fatal(err)
	}
	var receiving, change, used int
	for _, address := range listed {
		if address.Chain == ReceivingChain {
			receiving++
		} else {
			change++
		}
		if address.UsedTimes > 0 {
			used++
		}
		if address.AccountID != account.ID || address.Address == "" || address.PublicKey == "" {
			t.Fatalf("%+v", address)
		}
	}
	// 20 past the last used (index 3) on receiving, 6 past index 1 on change.
	if receiving != 4+20 || change != 2+6 || used != 3 {
		t.Errorf("receiving %d, change %d, used %d", receiving, change, used)
	}
}

func TestUnusedAddressIsTheFirstWithoutHistory(t *testing.T) {
	hub := &fakeHub{}
	account := testAccount(t, publicKeyG)
	first, err := UnusedAddress(hub, account)
	if err != nil || first != "bPG2gs7buobagNmQi2kmMNy3D7TjrwqbAG" {
		t.Fatalf("%q %v", first, err)
	}
	hub.use(t, publicKeyG, ReceivingChain, 0, 1, 0)
	second, err := UnusedAddress(hub, account)
	if err != nil || second == first || second == "" {
		t.Fatalf("%q %v", second, err)
	}
	keys, _ := DeriveKeys(publicKeyG, ReceivingChain, 1, 1)
	if second != keys[0].Address() {
		t.Errorf("got %s, want the second address %s", second, keys[0].Address())
	}
}

func TestSingleAddressAccount(t *testing.T) {
	hub := &fakeHub{}
	account := testAccount(t, publicKeyG)
	account.AddressGenerator.Name = ADDRESS_GENERATOR_NAME_SINGLE_ADDRESS
	listed, err := AccountAddresses(hub, account)
	if err != nil || len(listed) != 1 {
		t.Fatalf("%v %v", listed, err)
	}
	hub.use(t, publicKeyG, ReceivingChain, 0, 1, 0)
	// With history it is still the address to receive on.
	if address, err := UnusedAddress(hub, account); err != nil || address != listed[0].Address {
		t.Errorf("%q %v", address, err)
	}
}

func TestIsMine(t *testing.T) {
	hub := &fakeHub{}
	account := testAccount(t, publicKeyG)
	keys, _ := DeriveKeys(publicKeyG, ReceivingChain, 5, 1)
	other, _ := DeriveKeys(publicKeyTwoReal, ReceivingChain, 0, 1)
	for address, want := range map[string]bool{keys[0].Address(): true, other[0].Address(): false, "nonsense": false} {
		got, err := IsMine(hub, account, address)
		if err != nil || got != want {
			t.Errorf("%s: %v %v", address, got, err)
		}
	}
	// An address far beyond the gap is not one the wallet knows.
	far, _ := DeriveKeys(publicKeyG, ReceivingChain, 500, 1)
	if got, _ := IsMine(hub, account, far[0].Address()); got {
		t.Error("an address past the gap is not the wallet's")
	}
}

func TestAddressMethodsFailWhenTheHubDoes(t *testing.T) {
	hub := &fakeHub{failOn: "blockchain.scripthash.get_history"}
	account := testAccount(t, publicKeyG)
	if _, err := AccountAddresses(hub, account); err == nil {
		t.Error("AccountAddresses")
	}
	if _, err := UnusedAddress(hub, account); err == nil {
		t.Error("UnusedAddress")
	}
	if _, err := IsMine(hub, account, "x"); err == nil {
		t.Error("IsMine")
	}
	bad := &fakeHub{badFormat: true}
	if _, err := AccountAddresses(bad, account); err == nil {
		t.Error("a reply that is not a list")
	}
}
