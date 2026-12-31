package rpc

import (
	"errors"
	"lbry/daemon/settings"
	"reflect"
	"sync"
	"testing"
	"time"
)

func testPool(down map[string]bool, tried *[]string) *hubPool {
	pool := newHubPool(func() []hubServer {
		return []hubServer{{"a", 1}, {"b", 1}, {"c", 1}}
	})
	var lock sync.Mutex
	pool.send = func(host string, port int, req any) (map[string]any, error) {
		lock.Lock()
		*tried = append(*tried, host)
		lock.Unlock()
		if down[host] {
			return nil, errors.New("dead")
		}
		return map[string]any{"from": host}, nil
	}
	return pool
}

func TestHubPoolFailsOverAndRemembersTheHubThatAnswered(t *testing.T) {
	var tried []string
	pool := testPool(map[string]bool{"a": true, "b": true}, &tried)

	resp, err := pool.Send("x")
	if err != nil || resp["from"] != "c" || !reflect.DeepEqual(tried, []string{"a", "b", "c"}) {
		t.Fatalf("first request: %v %v, tried %v", resp, err, tried)
	}
	// Next time the hub that answered goes first, and the dead ones are not tried at all.
	tried = nil
	if resp, err = pool.Send("x"); err != nil || resp["from"] != "c" || !reflect.DeepEqual(tried, []string{"c"}) {
		t.Fatalf("second request: %v %v, tried %v", resp, err, tried)
	}
}

func TestHubPoolTriesDeadHubsAgainAfterAWhile(t *testing.T) {
	var tried []string
	pool := testPool(map[string]bool{"a": true}, &tried)
	now := time.Now()
	pool.now = func() time.Time { return now }
	pool.Send("x") // a fails, b answers
	now = now.Add(hubRetryAfter + time.Second)
	tried = nil
	pool.send = func(host string, port int, req any) (map[string]any, error) {
		tried = append(tried, host)
		return map[string]any{"from": host}, nil
	}
	pool.last = ""
	pool.Send("x")
	if !reflect.DeepEqual(tried, []string{"a"}) {
		t.Errorf("a should be tried again in its place, tried %v", tried)
	}
}

func TestHubPoolReportsEveryHubWhenNoneAnswers(t *testing.T) {
	var tried []string
	pool := testPool(map[string]bool{"a": true, "b": true, "c": true}, &tried)
	if _, err := pool.Send("x"); err == nil || len(tried) != 3 {
		t.Errorf("err %v, tried %v", err, tried)
	}
	empty := newHubPool(func() []hubServer { return nil })
	if _, err := empty.Send("x"); err == nil {
		t.Error("an empty list should be an error")
	}
}

func TestServersFromSetting(t *testing.T) {
	got := serversFromSetting([]any{[]any{"hub.example", 50001}, []any{"bad"}, []any{"", 1}, "x", []any{"b", 2}})
	want := []hubServer{{"hub.example", 50001}, {"b", 2}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestTheDefaultSettingGivesTwelveHubs(t *testing.T) {
	servers := serversFromSetting(settings.InitializeConfiguration().Get("lbryum_servers"))
	if len(servers) != 12 || servers[0].port != 50001 {
		t.Errorf("got %v", servers)
	}
}

func TestHubStatusSaysWhichHubsAnswerAndWhichIsInUse(t *testing.T) {
	var tried []string
	pool := testPool(map[string]bool{"a": true}, &tried)
	servers, active := pool.Status()
	if len(servers) != 3 || servers[0]["availability"] != false || servers[1]["availability"] != true || active != "b:1" {
		t.Fatalf("got %v, active %q", servers, active)
	}
	// A second look inside the time to live does not ask the hubs again.
	tried = nil
	pool.Status()
	if len(tried) != 0 {
		t.Errorf("asked again: %v", tried)
	}
	// Once a request has used c, that is the hub in use.
	pool.last = "c:1"
	if _, active = pool.Status(); active != "c:1" {
		t.Errorf("active %q", active)
	}
}

func TestHubPoolResetTriesTheHubsThatFailedAgain(t *testing.T) {
	var tried []string
	down := map[string]bool{"a": true, "b": true}
	pool := testPool(down, &tried)
	if _, err := pool.Send("x"); err != nil {
		t.Fatal(err)
	}
	pool.Status()
	// The hubs come back, but the pool still goes to the one that answered and leaves the others.
	down["a"], down["b"] = false, false
	tried = nil
	if resp, _ := pool.Send("x"); resp["from"] != "c" || !reflect.DeepEqual(tried, []string{"c"}) {
		t.Fatalf("before the reset: %v, tried %v", resp, tried)
	}
	pool.Reset()
	tried = nil
	if resp, err := pool.Send("x"); err != nil || resp["from"] != "a" || !reflect.DeepEqual(tried, []string{"a"}) {
		t.Fatalf("after the reset: %v %v, tried %v", resp, err, tried)
	}
	if len(pool.probed) != 0 {
		t.Errorf("what Status found out was kept: %v", pool.probed)
	}
}

func TestWalletReconnect(t *testing.T) {
	server, _ := walletCreateServer(t)
	server.hubs.last = "a:1"
	server.hubs.failed["b:1"] = time.Now()
	hubAddressHealth.fail("203.0.113.1:50001")
	t.Cleanup(hubAddressHealth.reset)

	reply := map[string]any{}
	_, reply = callMethod(t, server, "wallet_reconnect", `{}`)
	if result, has := reply["result"]; !has || result != nil || reply["error"] != nil {
		t.Fatalf("wallet_reconnect: %v", reply)
	}
	if server.hubs.last != "" || len(server.hubs.failed) != 0 {
		t.Errorf("the pool remembers: last %q, failed %v", server.hubs.last, server.hubs.failed)
	}
	if order := hubAddressHealth.order([]string{"203.0.113.1:50001", "203.0.113.2:50001"}); order[0] != "203.0.113.1:50001" {
		t.Errorf("the address that failed is still last: %v", order)
	}
}
