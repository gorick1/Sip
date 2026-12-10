package provision

import (
	"net/netip"
	"sync"
	"time"
)

// guard throttles an address that keeps presenting wrong secrets
// (provisioning password, phone book key, setup link, doorbell key).
// The secrets are long and random, so this is defence in depth: it keeps a
// misbehaving device or scanner from hammering the server.
type guard struct {
	mu sync.Mutex
	m  map[netip.Addr]*strikes
}

type strikes struct {
	n       int
	first   time.Time
	blocked time.Time // blocked until
}

const (
	guardFree   = 20               // wrong secrets allowed per window
	guardWindow = 10 * time.Minute // counting window
	guardBlock  = 15 * time.Minute // block after that
)

func (g *guard) blocked(ip netip.Addr) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.m[ip]
	return s != nil && time.Now().Before(s.blocked)
}

// fail records a wrong secret; it reports whether ip is now blocked.
func (g *guard) fail(ip netip.Addr) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if g.m == nil {
		g.m = map[netip.Addr]*strikes{}
	}
	if len(g.m) > 4096 { // drop stale entries, bounding memory
		for k, s := range g.m {
			if now.Sub(s.first) > guardWindow && now.After(s.blocked) {
				delete(g.m, k)
			}
		}
	}
	s := g.m[ip]
	if s == nil || (now.Sub(s.first) > guardWindow && now.After(s.blocked)) {
		s = &strikes{first: now}
		g.m[ip] = s
	}
	s.n++
	if s.n > guardFree {
		s.blocked = now.Add(guardBlock)
		return true
	}
	return false
}

func (g *guard) ok(ip netip.Addr) {
	g.mu.Lock()
	delete(g.m, ip)
	g.mu.Unlock()
}
