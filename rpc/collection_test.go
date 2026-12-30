package rpc

import (
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"lbry/daemon/wallet"
)

var (
	listedFirst  = "0102030405060708090a0b0c0d0e0f1011121314"
	listedSecond = strings.Repeat("ab", 20)
	listedThird  = strings.Repeat("cd", 20)
)

// collectionIDs is the claims the collection in a transaction's first output lists.
func collectionIDs(t *testing.T, rawHex string) ([]string, []byte) {
	t.Helper()
	outputs, err := parseTxOutputs(rawHex)
	if err != nil {
		t.Fatal(err)
	}
	script, err := parseClaimScript(outputs[0].Script)
	if err != nil {
		t.Fatal(err)
	}
	if claimValueType(script.ClaimData) != "collection" {
		t.Fatalf("the claim is a %q", claimValueType(script.ClaimData))
	}
	// An edit that changes nothing gives the value unsigned, which is the protobuf to read the list from.
	unsigned, err := wallet.UpdateCollectionValue(script.ClaimData, wallet.CollectionEdit{})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeRawProto(unsigned[1:])
	if err != nil {
		t.Fatal(err)
	}
	list, _ := protoBytes(decoded, 3)
	ids, err := wallet.CollectionClaimIDs(list)
	if err != nil {
		t.Fatal(err)
	}
	return ids, script.ClaimData
}

// walletWithCollection is a wallet with 10 LBC, the channel "@me" (and its key when asked for) and the
// collection "mix" of two claims, signed by the channel when signed is set.
func walletWithCollection(t *testing.T, signed bool, withKey bool) (*historyHub, *RPCServer, string, *wallet.ChannelKey) {
	t.Helper()
	hub := fundedHub(t)
	key, err := wallet.NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	channelValue, _ := wallet.ChannelClaimValue(key.PublicKey(), wallet.ChannelDetails{Title: "Me"})
	owner := keyOf(t, sendXpub, 0, 1)
	hub.add(60, [][2]any{{"cc" + strings.Repeat("00", 31), 0}}, []txOut{{2_00000000, claimScriptFor(owner, "@me", channelValue)}}, owner)

	value, err := wallet.CollectionClaimValue([]string{listedFirst, listedSecond}, wallet.ChannelDetails{Title: "Mix", Tags: []string{"music"}})
	if err != nil {
		t.Fatal(err)
	}
	holder := keyOf(t, sendXpub, 0, 2)
	collectionFunding := [][2]any{{"ee" + strings.Repeat("00", 31), 0}}
	add := func(data []byte) {
		hub.add(61, collectionFunding, []txOut{{1_00000000, claimScriptFor(holder, "mix", data)}}, holder)
	}
	if !signed {
		add(value)
	}
	dir := t.TempDir()
	var server *RPCServer
	if signed {
		// The channel's id is only known once the wallet lists it, so the channel is read first.
		probe := sendServerIn(t, t.TempDir(), hub, false)
		channels := resultOf(t, historyCall(t, probe, "txo_list", map[string]any{"type": "channel"}))["items"].([]any)
		channelID, _ := hex.DecodeString(channels[0].(map[string]any)["claim_id"].(string))
		slices.Reverse(channelID)
		// A signature that is not checked here: the update has to make a new one anyway.
		data := append(append(append([]byte{1}, channelID...), make([]byte, 64)...), value[1:]...)
		add(data)
	}
	server = sendServerIn(t, dir, hub, false)
	if withKey {
		for _, account := range server.walletManager.Read(nil, wallet.DEFAULT_WALLET).Accounts {
			account.AddChannelKey(key)
		}
	}
	collections := resultOf(t, historyCall(t, server, "txo_list", map[string]any{"type": "collection"}))["items"].([]any)
	if len(collections) != 1 {
		t.Fatalf("collections %v", collections)
	}
	return hub, server, collections[0].(map[string]any)["claim_id"].(string), key
}

func TestCollectionCreate(t *testing.T) {
	t.Run("makes a claim that lists the claims in order", func(t *testing.T) {
		hub, server, _ := walletWithChannel(t, t.TempDir())
		result := resultOf(t, historyCall(t, server, "collection_create", map[string]any{
			"name": "mix", "bid": "0.5", "claims": []any{listedSecond, listedFirst}, "title": "Mix", "tags": []any{"music"},
		}))
		if len(hub.broadcasts) != 1 || hub.broadcasts[0] != result["hex"] {
			t.Fatalf("broadcast %v", hub.broadcasts)
		}
		output := result["outputs"].([]any)[0].(map[string]any)
		if output["type"] != "claim" || output["value_type"] != "collection" || output["name"] != "mix" || output["amount"] != "0.5" {
			t.Fatalf("output %v", output)
		}
		if url, _ := output["permanent_url"].(string); !strings.HasPrefix(url, "lbry://mix#") {
			t.Errorf("permanent_url %v", output["permanent_url"])
		}
		ids, data := collectionIDs(t, result["hex"].(string))
		if !slices.Equal(ids, []string{listedSecond, listedFirst}) {
			t.Errorf("claims %v", ids)
		}
		if data[0] != 0 || !strings.Contains(string(data), "Mix") || !strings.Contains(string(data), "music") {
			t.Errorf("claim data %x", data)
		}
	})

	t.Run("signed by a channel of the wallet", func(t *testing.T) {
		hub, server, channelID, key := walletWithChannelKey(t, t.TempDir())
		params := map[string]any{"name": "mix", "bid": "0.5", "claims": []any{listedFirst}, "channel_id": channelID}
		if message := errorOf(historyCall(t, server, "collection_create", params)); !strings.Contains(message, "does not have the key") {
			t.Fatalf("message %q", message)
		}
		for _, account := range server.walletManager.Read(nil, wallet.DEFAULT_WALLET).Accounts {
			account.AddChannelKey(key)
		}
		result := resultOf(t, historyCall(t, server, "collection_create", params))
		if len(hub.broadcasts) != 1 {
			t.Fatalf("broadcast %v", hub.broadcasts)
		}
		_, data := collectionIDs(t, result["hex"].(string))
		first := result["inputs"].([]any)[0].(map[string]any)
		if !wallet.VerifyClaimSignature(first["txid"].(string), uint32(first["nout"].(float64)), key.PublicKey(), data) {
			t.Error("the claim's signature does not verify against the transaction's first input")
		}
		if wallet.ClaimChannelID(data) != channelID {
			t.Errorf("channel in the claim: %s", wallet.ClaimChannelID(data))
		}
	})

	t.Run("refuses what it should", func(t *testing.T) {
		for name, params := range map[string]map[string]any{
			"no name":        {"bid": "1", "claims": []any{listedFirst}},
			"no claims":      {"name": "m", "bid": "1"},
			"empty claims":   {"name": "m", "bid": "1", "claims": []any{}},
			"not a claim id": {"name": "m", "bid": "1", "claims": []any{"abcd"}},
			"not a list":     {"name": "m", "bid": "1", "claims": 7},
			"no bid":         {"name": "m", "claims": []any{listedFirst}},
			"not a channel":  {"name": "m", "bid": "1", "claims": []any{listedFirst}, "channel_id": strings.Repeat("11", 20)},
			"duplicate":      {"name": "@me", "bid": "1", "claims": []any{listedFirst}},
			"languages":      {"name": "m", "bid": "1", "claims": []any{listedFirst}, "languages": []any{"en"}},
		} {
			hub, server, _ := walletWithChannel(t, t.TempDir())
			if errorOf(historyCall(t, server, "collection_create", params)) == "" || len(hub.broadcasts) != 0 {
				t.Errorf("%s was accepted", name)
			}
		}
	})
}

func TestCollectionUpdate(t *testing.T) {
	t.Run("adds claims at the end and changes the named details", func(t *testing.T) {
		hub, server, id, _ := walletWithCollection(t, false, false)
		result := resultOf(t, historyCall(t, server, "collection_update", map[string]any{
			"claim_id": id, "claims": []any{listedSecond, listedThird}, "title": "New",
		}))
		if len(hub.broadcasts) != 1 || hub.broadcasts[0] != result["hex"] {
			t.Fatalf("broadcast %v", hub.broadcasts)
		}
		output := result["outputs"].([]any)[0].(map[string]any)
		if output["claim_id"] != id || output["name"] != "mix" || output["amount"] != "1.0" || output["value_type"] != "collection" {
			t.Fatalf("output %v", output)
		}
		if inputs := result["inputs"].([]any); inputs[0].(map[string]any)["type"] != "claim" {
			t.Errorf("inputs %v", inputs)
		}
		ids, data := collectionIDs(t, result["hex"].(string))
		if !slices.Equal(ids, []string{listedFirst, listedSecond, listedThird}) {
			t.Errorf("claims %v", ids)
		}
		if data[0] != 0 || !strings.Contains(string(data), "New") || strings.Contains(string(data), "Mix") || !strings.Contains(string(data), "music") {
			t.Errorf("claim data %x", data)
		}
	})

	t.Run("clear_claims puts the given claims in place of the old ones", func(t *testing.T) {
		_, server, id, _ := walletWithCollection(t, false, false)
		result := resultOf(t, historyCall(t, server, "collection_update", map[string]any{
			"claim_id": id, "claims": []any{listedThird, listedFirst}, "clear_claims": true, "bid": "2",
		}))
		ids, _ := collectionIDs(t, result["hex"].(string))
		if !slices.Equal(ids, []string{listedThird, listedFirst}) {
			t.Errorf("claims %v", ids)
		}
		if amount := result["outputs"].([]any)[0].(map[string]any)["amount"]; amount != "2.0" {
			t.Errorf("amount %v", amount)
		}
	})

	t.Run("a signed collection is signed again by its channel", func(t *testing.T) {
		_, server, id, key := walletWithCollection(t, true, true)
		result := resultOf(t, historyCall(t, server, "collection_update", map[string]any{"claim_id": id, "title": "New"}))
		_, data := collectionIDs(t, result["hex"].(string))
		first := result["inputs"].([]any)[0].(map[string]any)
		if !wallet.VerifyClaimSignature(first["txid"].(string), uint32(first["nout"].(float64)), key.PublicKey(), data) {
			t.Error("the update's signature does not verify against the transaction's first input")
		}
	})

	t.Run("without the channel's key a signed collection is not updated, unless the channel is cleared", func(t *testing.T) {
		hub, server, id, _ := walletWithCollection(t, true, false)
		if message := errorOf(historyCall(t, server, "collection_update", map[string]any{"claim_id": id, "title": "New"})); !strings.Contains(message, "does not have the key") || len(hub.broadcasts) != 0 {
			t.Fatalf("message %q, broadcast %v", message, hub.broadcasts)
		}
		result := resultOf(t, historyCall(t, server, "collection_update", map[string]any{"claim_id": id, "title": "New", "clear_channel": true}))
		if _, data := collectionIDs(t, result["hex"].(string)); data[0] != 0 {
			t.Error("the claim is still signed")
		}
	})

	t.Run("refuses what it should", func(t *testing.T) {
		for name, params := range map[string]map[string]any{
			"no claim id":        {"title": "New"},
			"not a collection":   {"claim_id": "channel", "title": "New"},
			"not there":          {"claim_id": strings.Repeat("11", 20), "title": "New"},
			"no claims left":     {"claim_id": "mix", "clear_claims": true},
			"not a claim id":     {"claim_id": "mix", "claims": []any{"abcd"}},
			"replace":            {"claim_id": "mix", "replace": true},
			"a bid of nothing":   {"claim_id": "mix", "bid": "0"},
			"not a channel here": {"claim_id": "mix", "channel_id": strings.Repeat("11", 20)},
		} {
			hub, server, id, _ := walletWithCollection(t, false, false)
			switch params["claim_id"] {
			case "mix":
				params["claim_id"] = id
			case "channel":
				channels := resultOf(t, historyCall(t, server, "txo_list", map[string]any{"type": "channel"}))["items"].([]any)
				params["claim_id"] = channels[0].(map[string]any)["claim_id"]
			}
			if errorOf(historyCall(t, server, "collection_update", params)) == "" || len(hub.broadcasts) != 0 {
				t.Errorf("%s was accepted", name)
			}
		}
	})
}

func TestCollectionAbandon(t *testing.T) {
	hub, server, id, _ := walletWithCollection(t, false, false)
	channels := resultOf(t, historyCall(t, server, "txo_list", map[string]any{"type": "channel"}))["items"].([]any)
	channelID := channels[0].(map[string]any)["claim_id"]
	if message := errorOf(historyCall(t, server, "collection_abandon", map[string]any{"claim_id": channelID})); !strings.Contains(message, "No unspent collection") || len(hub.broadcasts) != 0 {
		t.Fatalf("a channel is not a collection: %q", message)
	}
	result := resultOf(t, historyCall(t, server, "collection_abandon", map[string]any{"claim_id": id}))
	if len(hub.broadcasts) != 1 || result["total_input"] != "1.0" {
		t.Fatalf("%v, broadcast %v", result, hub.broadcasts)
	}
	if abandons := result["abandon_info"].([]any); len(abandons) != 1 || abandons[0].(map[string]any)["claim_name"] != "mix" {
		t.Errorf("abandon_info %v", abandons)
	}
}

func TestCollectionResolve(t *testing.T) {
	collection := strings.Repeat("ee", 20)
	claim := func(id string) map[string]any { return map[string]any{"claim_id": id, "name": "n" + id[:2]} }
	// The wallet server answers the search for the collection, then the search for its claims.
	answer := func(t *testing.T, listed []string, has ...map[string]any) *[]any {
		t.Helper()
		var asked []any
		previous := searchClaims
		searchClaims = func(params any) ([]map[string]any, uint64, bool, error) {
			asked = append(asked, params)
			if len(asked) == 1 {
				return []map[string]any{{"claim_id": collection, "value_type": "collection", "value": map[string]any{"claims": listed}}}, 1, true, nil
			}
			return has, uint64(len(has)), true, nil
		}
		t.Cleanup(func() { searchClaims = previous })
		return &asked
	}
	_, server, _ := walletWithChannel(t, t.TempDir())

	t.Run("the claims in the collection's order, without the ones that are gone", func(t *testing.T) {
		// The wallet server answers in its own order, and no longer has the second.
		answer(t, []string{listedFirst, listedSecond, listedThird}, claim(listedThird), claim(listedFirst))
		result := resultOf(t, historyCall(t, server, "collection_resolve", map[string]any{"claim_id": collection}))
		items := result["items"].([]any)
		if len(items) != 2 || items[0].(map[string]any)["claim_id"] != listedFirst || items[1].(map[string]any)["claim_id"] != listedThird {
			t.Errorf("items %v", items)
		}
		if result["total_items"] != float64(3) || result["page"] != float64(1) || result["page_size"] != float64(50) {
			t.Errorf("page %v", result)
		}
	})

	t.Run("a page asks only for that page's claims", func(t *testing.T) {
		asked := answer(t, []string{listedFirst, listedSecond, listedThird}, claim(listedThird))
		result := resultOf(t, historyCall(t, server, "collection_resolve", map[string]any{"claim_id": collection, "page": 2, "page_size": 2}))
		if items := result["items"].([]any); len(items) != 1 || result["total_pages"] != float64(2) {
			t.Errorf("result %v", result)
		}
		second, _ := (*asked)[1].(map[string]any)
		if ids, _ := second["claim_ids"].([]string); !slices.Equal(ids, []string{listedThird}) {
			t.Errorf("asked for %v", second)
		}
	})

	t.Run("refuses what it should", func(t *testing.T) {
		answerWith(t)
		if message := errorOf(historyCall(t, server, "collection_resolve", map[string]any{"claim_id": collection})); !strings.Contains(message, "does not exist") {
			t.Errorf("a collection that is not there: %q", message)
		}
		if errorOf(historyCall(t, server, "collection_resolve", map[string]any{})) == "" {
			t.Error("no claim id was accepted")
		}
		if message := errorOf(historyCall(t, server, "collection_resolve", map[string]any{"url": "lbry://mix"})); !strings.Contains(message, "not supported yet") {
			t.Errorf("a url: %q", message)
		}
	})
}

// A collection the wallet server lists shows the claims it holds.
func TestClaimOfACollectionShowsItsClaims(t *testing.T) {
	value, _ := wallet.CollectionClaimValue([]string{listedFirst, listedSecond}, wallet.ChannelDetails{Title: "Mix"})
	decoded, err := DecodeRawProto(value[1:])
	if err != nil {
		t.Fatal(err)
	}
	list, ok := protoBytes(decoded, 3)
	if !ok {
		t.Fatal("the collection is not read from the claim")
	}
	ids, err := wallet.CollectionClaimIDs(list)
	if err != nil || !slices.Equal(ids, []string{listedFirst, listedSecond}) {
		t.Errorf("claims %v, %v", ids, err)
	}
}
