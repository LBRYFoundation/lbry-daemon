package rpc

import (
	"encoding/json"
	"reflect"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func mustQuery(t *testing.T, params any) *claimSearchQuery {
	t.Helper()
	query, err := newClaimSearchQuery(params)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return query
}

func TestNoParametersIsTheFirstPageOfTen(t *testing.T) {
	for _, params := range []any{nil, map[string]any{}} {
		query := mustQuery(t, params)
		if query.page != 1 || query.pageSize != 10 || query.hubParams["limit"] != int64(10) || query.hubParams["offset"] != int64(0) {
			t.Fatalf("%+v %v", query, query.hubParams)
		}
	}
}

func TestPageAndPageSizeBecomeLimitAndOffsetForTheHub(t *testing.T) {
	query := mustQuery(t, map[string]any{
		"page": json.Number("3"), "page_size": json.Number("30"), "wallet_id": "default", "text": "cats",
	})
	if query.page != 3 || query.pageSize != 30 {
		t.Fatalf("%d %d", query.page, query.pageSize)
	}
	if query.hubParams["limit"] != int64(30) || query.hubParams["offset"] != int64(60) {
		t.Fatalf("%v", query.hubParams)
	}
	// The hub has no such parameters.
	for _, key := range []string{"page", "page_size", "wallet_id"} {
		if _, ok := query.hubParams[key]; ok {
			t.Errorf("%s was sent to the hub", key)
		}
	}
	if query.hubParams["text"] != "cats" {
		t.Fatalf("%v", query.hubParams)
	}
}

func TestThePageSizeIsAtMostFifty(t *testing.T) {
	query := mustQuery(t, map[string]any{"page_size": json.Number("500"), "page": json.Number("2")})
	if query.pageSize != 50 || query.hubParams["limit"] != int64(50) || query.hubParams["offset"] != int64(50) {
		t.Fatalf("%d %v", query.pageSize, query.hubParams)
	}
}

func TestInvalidPagingIsTheDefaultAsBeforeAndAHugePageDoesNotOverflow(t *testing.T) {
	for _, params := range []map[string]any{
		{"page": json.Number("0"), "page_size": json.Number("-1")},
		{"page": "2"},
		{"page": json.Number("2.5")},
		{"page": json.Number("9223372036854775807"), "page_size": json.Number("50")},
	} {
		query := mustQuery(t, params)
		if query.page != 1 || query.pageSize != 10 && query.pageSize != 50 || query.hubParams["offset"] != int64(0) {
			t.Errorf("%v: page %d size %d offset %v", params, query.page, query.pageSize, query.hubParams["offset"])
		}
	}
}

func TestParamsThatAreNotAnObjectAreAnError(t *testing.T) {
	for _, params := range []any{[]any{json.Number("1")}, "text", json.Number("5"), true} {
		if _, err := newClaimSearchQuery(params); err == nil {
			t.Errorf("accepted %v", params)
		}
	}
}

func TestTheSignatureFlagsBecomeSignatureValid(t *testing.T) {
	valid := mustQuery(t, map[string]any{"valid_channel_signature": true})
	if valid.hubParams["signature_valid"] != 1 {
		t.Fatalf("%v", valid.hubParams)
	}
	invalid := mustQuery(t, map[string]any{"invalid_channel_signature": true})
	if invalid.hubParams["signature_valid"] != 0 {
		t.Fatalf("%v", invalid.hubParams)
	}
	none := mustQuery(t, map[string]any{"valid_channel_signature": false, "invalid_channel_signature": false})
	if _, ok := none.hubParams["signature_valid"]; ok {
		t.Fatalf("%v", none.hubParams)
	}
	for _, query := range []*claimSearchQuery{valid, invalid, none} {
		for _, key := range []string{"valid_channel_signature", "invalid_channel_signature"} {
			if _, ok := query.hubParams[key]; ok {
				t.Errorf("%s was sent to the hub", key)
			}
		}
	}
}

func TestHasNoSourceBecomesHasSource(t *testing.T) {
	if query := mustQuery(t, map[string]any{"has_no_source": true}); query.hubParams["has_source"] != false {
		t.Fatalf("%v", query.hubParams)
	}
	query := mustQuery(t, map[string]any{"has_no_source": false})
	if query.hubParams["has_source"] != true {
		t.Fatalf("%v", query.hubParams)
	}
	if _, ok := query.hubParams["has_no_source"]; ok {
		t.Fatal("has_no_source was sent to the hub")
	}
}

func TestAFlagOfTheWrongTypeIsAnError(t *testing.T) {
	for _, params := range []map[string]any{
		{"valid_channel_signature": "yes"},
		{"invalid_channel_signature": json.Number("1")},
		{"has_no_source": "true"},
		{"no_totals": "true"},
	} {
		if _, err := newClaimSearchQuery(params); err == nil {
			t.Errorf("accepted %v", params)
		}
	}
}

func TestOldTrendingOrdersBecomeTrendingScoreOnceAndOrderByIsAList(t *testing.T) {
	query := mustQuery(t, map[string]any{"order_by": []any{"trending_group", "trending_mixed", "release_time", "trending_global"}})
	if !reflect.DeepEqual(query.hubParams["order_by"], []any{"trending_score", "release_time"}) {
		t.Fatalf("%v", query.hubParams["order_by"])
	}
	single := mustQuery(t, map[string]any{"order_by": "trending_local"})
	if !reflect.DeepEqual(single.hubParams["order_by"], []any{"trending_score"}) {
		t.Fatalf("%v", single.hubParams["order_by"])
	}
	untouched := mustQuery(t, map[string]any{"order_by": []any{"release_time", "name"}})
	if !reflect.DeepEqual(untouched.hubParams["order_by"], []any{"release_time", "name"}) {
		t.Fatalf("%v", untouched.hubParams["order_by"])
	}
}

func TestAnOrderByThatIsNotNamesDoesNotPanic(t *testing.T) {
	// A value from JSON can be a list or an object, which cannot be compared. It is left for the hub to refuse.
	query := mustQuery(t, map[string]any{"order_by": []any{map[string]any{"a": 1}, []any{"b"}, "x", "x"}})
	list, _ := query.hubParams["order_by"].([]any)
	if len(list) != 3 {
		t.Fatalf("%v", list)
	}
}

func TestAnEmptyClaimIDsIsNoFilterAndClaimIDWithClaimIDsIsAConflict(t *testing.T) {
	query := mustQuery(t, map[string]any{"claim_ids": []any{}, "claim_id": "abc"})
	if _, ok := query.hubParams["claim_ids"]; ok {
		t.Fatalf("%v", query.hubParams)
	}
	if query.hubParams["claim_id"] != "abc" {
		t.Fatalf("%v", query.hubParams)
	}
	if _, err := newClaimSearchQuery(map[string]any{"claim_ids": []any{"a"}, "claim_id": "b"}); err == nil {
		t.Fatal("accepted claim_id with claim_ids")
	}
	kept := mustQuery(t, map[string]any{"claim_ids": []any{"a", "b"}})
	if !reflect.DeepEqual(kept.hubParams["claim_ids"], []any{"a", "b"}) {
		t.Fatalf("%v", kept.hubParams)
	}
}

func TestTheOtherParametersGoToTheHubAsTheyAre(t *testing.T) {
	original := map[string]any{
		"channel":      "@lbry",
		"any_tags":     []any{"gaming"},
		"claim_type":   []any{"stream"},
		"text":         "bitcoin",
		"no_totals":    true,
		"release_time": ">1700000000",
	}
	query := mustQuery(t, original)
	for key, value := range original {
		if !reflect.DeepEqual(query.hubParams[key], value) {
			t.Errorf("%s: %v, want %v", key, query.hubParams[key], value)
		}
	}
	// The caller's object is not changed.
	if _, ok := original["limit"]; ok {
		t.Fatal("the parameters that were passed in were changed")
	}
	if !query.noTotals {
		t.Fatal("no_totals was not read")
	}
	if mustQuery(t, map[string]any{}).noTotals {
		t.Fatal("totals are on by default")
	}
}

func TestTotalPages(t *testing.T) {
	query := mustQuery(t, map[string]any{"page_size": json.Number("20")})
	for total, want := range map[uint64]uint64{0: 0, 1: 1, 19: 1, 20: 1, 21: 2, 10000: 500} {
		if got := query.totalPages(total); got != want {
			t.Errorf("%d items: %d pages, want %d", total, got, want)
		}
	}
	fifty := mustQuery(t, map[string]any{"page_size": json.Number("50")})
	if fifty.totalPages(101) != 3 {
		t.Fatalf("%d", fifty.totalPages(101))
	}
}

// A search with one result decodes to a single message, not a list of one: it must still be a result.
func TestHubClaimsReadsOneResultTwoResultsAndNone(t *testing.T) {
	claim := func(txidByte byte) []byte {
		return protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), append([]byte{txidByte}, make([]byte, 31)...))
	}
	reply := func(claims ...[]byte) map[int]any {
		var raw []byte
		for _, c := range claims {
			raw = protowire.AppendBytes(protowire.AppendTag(raw, 1, protowire.BytesType), c)
		}
		raw = protowire.AppendVarint(protowire.AppendTag(raw, 3, protowire.VarintType), 7)
		decoded, err := DecodeRawProto(raw)
		if err != nil {
			t.Fatal(err)
		}
		return decoded
	}

	for count := 0; count <= 3; count++ {
		var claims [][]byte
		for i := 0; i < count; i++ {
			claims = append(claims, claim(byte(i+1)))
		}
		got := hubClaims(reply(claims...))
		if len(got) != count {
			t.Fatalf("%d claims in the reply, read %d", count, len(got))
		}
		for _, one := range got {
			if _, ok := one.(map[int]any); !ok {
				t.Fatalf("a claim is %T, want a message", one)
			}
		}
	}
}
