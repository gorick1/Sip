package web

import (
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// The public door is the one listener the internet may reach (through the
// Cloudflare Tunnel). It sits on loopback, serves only paths that were
// registered for it, and knows nothing about the admin page.

const (
	publicMaxBody    = 64 << 10 // bytes a request to the door may carry
	publicRatePerMin = 60       // requests a minute per client
	publicMaxClients = 16384    // clients tracked at once; more new ones are refused
	checkPath        = "/.well-known/sipdeck-check"
)

// PublicDoor answers requests that came in through the tunnel.
type PublicDoor struct {
	mu    sync.RWMutex
	paths map[string]http.Handler

	rateMu    sync.Mutex
	rate      map[string]*rateWindow
	lastSweep time.Time
	now       func() time.Time
}

type rateWindow struct {
	start time.Time
	n     int
}

// NewPublicDoor makes a door with only the check path registered.
// checkValue returns the random value that proves the tunnel reaches this door.
func NewPublicDoor(checkValue func() string) *PublicDoor {
	d := &PublicDoor{paths: map[string]http.Handler{}, rate: map[string]*rateWindow{}, now: time.Now}
	d.Handle(checkPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		v := checkValue()
		if v == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, v)
	}))
	return d
}

// Handle registers an exact path. Call it at start-up.
func (d *PublicDoor) Handle(path string, h http.Handler) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.paths[path] = h
}

func (d *PublicDoor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	// Exact match on the path as sent: nothing is cleaned or decoded, so
	// tricks like /hooks/../api or encoded slashes never match.
	d.mu.RLock()
	handler := d.paths[r.URL.EscapedPath()]
	d.mu.RUnlock()
	if handler == nil {
		http.NotFound(w, r)
		return
	}
	if !d.allow(r) {
		h.Set("Retry-After", "60")
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, publicMaxBody)
	handler.ServeHTTP(w, r)
}

// clientKey names a client for the rate limit: the address Cloudflare saw,
// with IPv6 grouped by /64 (one person controls a whole /64).
func clientKey(r *http.Request) string {
	key := r.Header.Get("Cf-Connecting-Ip")
	if key == "" {
		key, _, _ = net.SplitHostPort(r.RemoteAddr)
	}
	if a, err := netip.ParseAddr(key); err == nil {
		a = a.Unmap()
		if a.Is6() {
			if p, err := a.Prefix(64); err == nil {
				return p.String()
			}
		}
		return a.String()
	}
	return key
}

// allow is a simple per-client limit: publicRatePerMin requests a minute.
func (d *PublicDoor) allow(r *http.Request) bool {
	key := clientKey(r)
	now := d.now()
	d.rateMu.Lock()
	defer d.rateMu.Unlock()
	if now.Sub(d.lastSweep) >= time.Minute { // forget finished windows, at most once a minute
		d.lastSweep = now
		for k, w := range d.rate {
			if now.Sub(w.start) >= time.Minute {
				delete(d.rate, k)
			}
		}
	}
	w := d.rate[key]
	if w == nil || now.Sub(w.start) >= time.Minute {
		if w == nil && len(d.rate) >= publicMaxClients {
			return false
		}
		w = &rateWindow{start: now}
		d.rate[key] = w
	}
	w.n++
	return w.n <= publicRatePerMin
}
