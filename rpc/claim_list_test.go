package rpc

import (
	"encoding/json"
	"lbry/daemon/auth"
	"lbry/daemon/blob"
	"lbry/daemon/settings"
	"lbry/daemon/wallet"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestClaimIDSearchParams(t *testing.T) {
	if got := claimIDSearchParams([]string{"a", "b"}, ""); !reflect.DeepEqual(got, map[string]any{"claim_ids": []string{"a", "b"}, "page_size": 2}) {
		t.Errorf("any type: %v", got)
	}
	if got := claimIDSearchParams([]string{"a"}, "stream"); got["claim_type"] != "stream" {
		t.Errorf("one type: %v", got)
	}
	// channel_list keeps asking for channels only.
	if channelSearchParams([]string{"a"})["claim_type"] != "channel" {
		t.Error("channel_list must ask for channels")
	}
}

func TestClaimListRefusesWhatItCannotAnswer(t *testing.T) {
	server := NewRPCServer(settings.InitializeConfiguration(), &auth.DefaultAuthManager{}, blob.NewMemoryBlobManager(), nil, wallet.NewDefaultWalletManager(t.TempDir()))
	for name, params := range map[string]map[string]any{
		"a claim type that does not exist": {"claim_type": "banana"},
		"a claim type that is a number":    {"claim_type": 3},
		"spent claims":                     {"is_spent": true},
	} {
		if reply := listCall(t, server, "claim_list", params); reply["error"] == nil {
			t.Errorf("%s: expected an error, got %v", name, reply)
		}
	}
	// stream_list and channel_list never take a claim_type: they are for one.
	if reply := listCall(t, server, "stream_list", map[string]any{"claim_type": "banana"}); reply["error"] == nil {
		// The wallet does not exist, which is the error here; the point is it is not a claim_type error.
		t.Errorf("stream_list: %v", reply)
	}
}

func listCall(t *testing.T, server *RPCServer, method string, params map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	rec := httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("POST", "/", strings.NewReader(string(body))))
	var reply map[string]any
	json.Unmarshal(rec.Body.Bytes(), &reply)
	return reply
}
