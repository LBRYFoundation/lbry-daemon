package rpc

import "testing"

func TestChannelSearchParamsNamesTheIdsAsAList(t *testing.T) {
	params := channelSearchParams([]string{"aa", "bb"})
	if _, single := params["claim_id"]; single {
		t.Error("a list under claim_id makes the hub fail")
	}
	ids, _ := params["claim_ids"].([]string)
	if len(ids) != 2 || ids[0] != "aa" || params["claim_type"] != "channel" || params["page_size"] != 2 {
		t.Errorf("params %v", params)
	}
}
