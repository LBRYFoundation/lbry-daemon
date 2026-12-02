package rpc

import (
	"errors"
	"lbry/daemon/settings"
	"reflect"
	"testing"
	"time"
)

func testPool(down map[string]bool, tried *[]string) *hubPool {
	pool := newHubPool(func() []hubServer {
		return []hubServer{{"a", 1}, {"b", 1}, {"c", 1}}
	})
	pool.send = func(host string, port int, req any) (map[string]any, error) {
		*tried = append(*tried, host)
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
