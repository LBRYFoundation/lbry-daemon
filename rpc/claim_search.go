package rpc

import (
	"errors"
	"slices"
)

// The most the SDK gives in a page.
const maxClaimSearchPageSize int64 = 50

// claimSearchQuery is a claim_search request as the SDK's API takes it, turned into what the hub takes. The two are
// not the same: the hub pages with limit and offset, and it has no page, page_size, wallet_id, valid_channel_signature,
// invalid_channel_signature or has_no_source. Sent as they are, the hub ignores them and answers with its own default
// page (10 claims), so the app gets a short list and cannot reach the next page.
//
// This does what the SDK does in jsonrpc_claim_search (lbry/extras/daemon/daemon.py).
type claimSearchQuery struct {
	// hubParams are the parameters for blockchain.claimtrie.search.
	hubParams map[string]any
	page      int64
	pageSize  int64
	// noTotals leaves total_items and total_pages out of the answer.
	noTotals bool
}

func newClaimSearchQuery(params any) (*claimSearchQuery, error) {
	hubParams := map[string]any{}

	switch typedParams := params.(type) {
	case nil:
	case map[string]any:
		for key, value := range typedParams {
			hubParams[key] = value
		}
	default:
		return nil, errors.New("Parameters must be an object.")
	}

	// An empty list of claim IDs is no filter.
	claimIDs, ok := hubParams["claim_ids"].([]any)
	if ok && len(claimIDs) == 0 {
		delete(hubParams, "claim_ids")
	}
	if HasParameter(hubParams, "claim_id") && HasParameter(hubParams, "claim_ids") {
		return nil, errors.New("Parameters 'claim_id' and 'claim_ids' conflict.")
	}

	validSignature, err := GetBooleanParameter(hubParams, "valid_channel_signature", false, false)
	if err != nil {
		return nil, err
	}
	invalidSignature, err := GetBooleanParameter(hubParams, "invalid_channel_signature", false, false)
	if err != nil {
		return nil, err
	}
	delete(hubParams, "valid_channel_signature")
	delete(hubParams, "invalid_channel_signature")
	if validSignature {
		hubParams["signature_valid"] = 1
	}
	if invalidSignature {
		hubParams["signature_valid"] = 0
	}

	if HasParameter(hubParams, "has_no_source") {
		hasNoSource, err := GetBooleanParameter(hubParams, "has_no_source", false, false)
		if err != nil {
			return nil, err
		}
		delete(hubParams, "has_no_source")
		hubParams["has_source"] = !hasNoSource
	}

	noTotals, err := GetBooleanParameter(hubParams, "no_totals", false, false)
	if err != nil {
		return nil, err
	}

	if HasParameter(hubParams, "order_by") {
		hubParams["order_by"] = migrateOrderBy(hubParams["order_by"])
	}

	// The paging as claimSearchPaging reads it: a missing or invalid value is the default.
	page, pageSize := claimSearchPaging(hubParams)
	if page > 1<<31 {
		page = 1
	}
	pageSize = min(pageSize, maxClaimSearchPageSize)
	delete(hubParams, "page")
	delete(hubParams, "page_size")
	delete(hubParams, "wallet_id")

	hubParams["offset"] = pageSize * (page - 1)
	hubParams["limit"] = pageSize

	return &claimSearchQuery{
		hubParams: hubParams,
		page:      page,
		pageSize:  pageSize,
		noTotals:  noTotals,
	}, nil
}

// totalPages is how many pages of the page size the total makes.
func (query *claimSearchQuery) totalPages(totalItems uint64) uint64 {
	pageSize := uint64(query.pageSize)
	return (totalItems + pageSize - 1) / pageSize
}

// migrateOrderBy turns the old trending orders into the hub's trending_score, once each, and makes a list of it,
// as the SDK does.
func migrateOrderBy(orderBy any) []any {
	values, ok := orderBy.([]any)
	if !ok {
		values = []any{orderBy}
	}
	migrated := []any{}
	seen := map[string]bool{}
	for _, value := range values {
		text, isText := value.(string)
		if !isText {
			// Not a name: the hub will refuse it. It is not compared, because a value from JSON may not be comparable.
			migrated = append(migrated, value)
			continue
		}
		if slices.Contains([]string{"trending_mixed", "trending_local", "trending_global", "trending_group"}, text) {
			text = "trending_score"
		}
		if !seen[text] {
			seen[text] = true
			migrated = append(migrated, text)
		}
	}
	return migrated
}

// hubClaims is the claims of a hub's search reply. The decoder gives a repeated field as a list only from the second
// value on, so a search with exactly one result has a single message in place of a list, which used to read as no
// results at all.
func hubClaims(decoded map[int]any) []any {
	switch claims := decoded[1].(type) {
	case []any:
		return claims
	case map[int]any:
		return []any{claims}
	}
	return nil
}
