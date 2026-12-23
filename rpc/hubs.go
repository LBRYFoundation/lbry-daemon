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
	now    func() time.Time
}

func newHubPool(servers func() []hubServer) *hubPool {
	return &hubPool{servers: servers, send: SendJSON, failed: map[string]time.Time{}, now: time.Now}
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
