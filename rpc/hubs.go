package rpc

import (
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"sync"
	"time"
)

// hubRetryAfter is how long a hub that did not answer is left until last, so a dead hub costs its dial timeout
// once and not on every request.
const hubRetryAfter = 5 * time.Minute

// hubServer is one entry of the lbryum_servers setting.
type hubServer struct {
	host string
	port int
}

func (s hubServer) String() string { return net.JoinHostPort(s.host, strconv.Itoa(s.port)) }

// hubPool sends requests to the hubs of the lbryum_servers setting. The setting is read on every request, so a change
// applies at once. A hub that answered is tried first next time, and one that did not is tried last for a while.
type hubPool struct {
	servers func() []hubServer
	send    func(host string, port int, req any) (map[string]any, error)

	mu     sync.Mutex
	last   string               // the hub that answered last
	failed map[string]time.Time // hubs that did not answer, and when
	probed map[string]hubProbe  // what Status last found out about each hub
	now    func() time.Time
}

func newHubPool(servers func() []hubServer) *hubPool {
	return &hubPool{servers: servers, send: SendJSON, failed: map[string]time.Time{}, probed: map[string]hubProbe{}, now: time.Now}
}

// serversFromSetting reads lbryum_servers as settings_get returns it: a list of [host, port] pairs.
func serversFromSetting(value any) []hubServer {
	list, _ := value.([]any)
	servers := []hubServer{}
	for _, entry := range list {
		pair, ok := entry.([]any)
		if !ok || len(pair) != 2 {
			continue
		}
		host, hostOk := pair[0].(string)
		port, portOk := pair[1].(int)
		if hostOk && portOk && host != "" {
			servers = append(servers, hubServer{host, port})
		}
	}
	return servers
}

// order puts the hub that answered last first, then the others in the setting's order, and those that failed
// recently at the end.
func (p *hubPool) order(servers []hubServer) []hubServer {
	p.mu.Lock()
	defer p.mu.Unlock()
	var first, good, bad []hubServer
	for _, s := range servers {
		key := s.String()
		switch {
		case key == p.last:
			first = append(first, s)
		case p.now().Sub(p.failed[key]) < hubRetryAfter && !p.failed[key].IsZero():
			bad = append(bad, s)
		default:
			good = append(good, s)
		}
	}
	return append(append(first, good...), bad...)
}

// Send tries the hubs in turn and returns the first reply.
func (p *hubPool) Send(req any) (map[string]any, error) {
	servers := p.order(p.servers())
	if len(servers) == 0 {
		return nil, errors.New("no hub is set in lbryum_servers")
	}
	errs := []error{}
	for _, s := range servers {
		resp, err := p.send(s.host, s.port, req)
		key := s.String()
		p.mu.Lock()
		if err == nil {
			if p.last != key {
				log.Printf("Hub: using %s", key)
			}
			p.last = key
			delete(p.failed, key)
			p.mu.Unlock()
			return resp, nil
		}
		p.failed[key] = p.now()
		if p.last == key {
			p.last = ""
		}
		p.mu.Unlock()
		errs = append(errs, fmt.Errorf("%s: %w", key, err))
	}
	return nil, fmt.Errorf("no hub answered: %w", errors.Join(errs...))
}

// Reset forgets which hub answered last, which did not answer and what Status found out, so the next request
// starts again from the setting's order and tries every hub.
func (p *hubPool) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.last = ""
	p.failed = map[string]time.Time{}
	p.probed = map[string]hubProbe{}
}

// Status probing: how long an answer is trusted, and how long a hub gets to answer one.
const (
	hubProbeTTL     = 30 * time.Second
	hubProbeTimeout = 3 * time.Second
)

type hubProbe struct {
	at      time.Time
	ok      bool
	latency time.Duration
}

// probe asks a hub for its version, which every hub answers, and times it.
func (p *hubPool) probe(s hubServer) hubProbe {
	started := p.now()
	done := make(chan error, 1)
	go func() {
		_, err := p.send(s.host, s.port, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "server.version", "params": []string{"lbry-daemon", "0.0"},
		})
		done <- err
	}()
	select {
	case err := <-done:
		return hubProbe{at: p.now(), ok: err == nil, latency: p.now().Sub(started)}
	case <-time.After(hubProbeTimeout):
		return hubProbe{at: p.now(), ok: false}
	}
}

// Status is the wallet part of the daemon's status: every hub of the setting with whether it answers and how fast,
// and the one in use. Answers are kept for hubProbeTTL, so polling it does not ask the hubs each time.
func (p *hubPool) Status() (servers []map[string]any, active string) {
	configured := p.servers()
	stale := []hubServer{}
	p.mu.Lock()
	for _, s := range configured {
		if probe, has := p.probed[s.String()]; !has || p.now().Sub(probe.at) > hubProbeTTL {
			stale = append(stale, s)
		}
	}
	p.mu.Unlock()

	results := make([]hubProbe, len(stale))
	var wg sync.WaitGroup
	for i, s := range stale {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = p.probe(s)
		}()
	}
	wg.Wait()

	p.mu.Lock()
	defer p.mu.Unlock()
	for i, s := range stale {
		p.probed[s.String()] = results[i]
		if results[i].ok {
			delete(p.failed, s.String())
		} else {
			p.failed[s.String()] = results[i].at
		}
	}
	servers = []map[string]any{}
	for _, s := range configured {
		probe := p.probed[s.String()]
		servers = append(servers, map[string]any{
			"host": s.host, "port": s.port, "availability": probe.ok, "latency": float64(probe.latency) / float64(time.Millisecond),
		})
		if active == "" && probe.ok {
			active = s.String()
		}
	}
	if p.last != "" {
		for _, s := range configured {
			if s.String() == p.last {
				active = p.last
			}
		}
	}
	return servers, active
}
