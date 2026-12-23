package rpc

import (
	"encoding/json"
	"lbry/daemon/auth"
	"lbry/daemon/blob"
	"lbry/daemon/settings"
	"lbry/daemon/wallet"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestListsThatHaveNothingYetAreEmptyPages(t *testing.T) {
	server := NewRPCServer(settings.InitializeConfiguration(), &auth.DefaultAuthManager{}, blob.NewDefaultAuthManager(), nil, wallet.NewDefaultWalletManager(t.TempDir()))
	for _, method := range []string{"file_list", "collection_list"} {
		for name, tc := range map[string]struct {
			params          string
			page, page_size float64
		}{
			"defaults":  {`{}`, 1, 20},
			"asked for": {`{"page":3,"page_size":5}`, 3, 5},
			"no params": {``, 1, 20},
		} {
			body := `{"jsonrpc":"2.0","id":1,"method":"` + method + `"`
			if tc.params != "" {
				body += `,"params":` + tc.params
			}
			req := httptest.NewRequest("POST", "/", strings.NewReader(body+`}`))
			rec := httptest.NewRecorder()
			server.httpServer.Handler.ServeHTTP(rec, req)
			var reply map[string]any
			json.Unmarshal(rec.Body.Bytes(), &reply)
			result, _ := reply["result"].(map[string]any)
			items, isList := result["items"].([]any)
			if result == nil || !isList || len(items) != 0 || result["page"] != tc.page || result["page_size"] != tc.page_size || result["total_items"] != float64(0) {
				t.Errorf("%s %s: got %v", method, name, reply)
			}
		}
	}
}
