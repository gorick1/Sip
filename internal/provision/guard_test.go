package provision

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestGuardBlocksAfterRepeatedWrongSecrets(t *testing.T) {
	var g guard
	ip := netip.MustParseAddr("192.168.1.50")
	for i := 0; i < guardFree; i++ {
		if g.fail(ip) {
			t.Fatalf("blocked after %d failures", i+1)
		}
	}
	if !g.fail(ip) || !g.blocked(ip) {
		t.Fatal("not blocked after too many failures")
	}
	if g.blocked(netip.MustParseAddr("192.168.1.51")) {
		t.Fatal("another address blocked")
	}
	g.ok(ip)
	if g.blocked(ip) {
		t.Fatal("still blocked after a success")
	}
}

func TestProvisioningGuard(t *testing.T) {
	srv, _, _ := testServer(t)
	// Asking without a password (the normal first request) never counts.
	for i := 0; i < guardFree+5; i++ {
		if code, _ := get(srv, "/y000000000000.cfg"); code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated request %d: %d", i, code)
		}
	}
	ip := netip.MustParseAddr("127.0.0.1")
	if srv.guard.blocked(ip) {
		t.Fatal("blocked for challenge requests")
	}
	// Wrong secrets do.
	for i := 0; i < guardFree; i++ {
		srv.guard.fail(ip)
	}
	r := httptest.NewRequest("GET", "/y000000000000.cfg", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.SetBasicAuth("prov", "wrong")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if code, _ := get(srv, "/pb/000000000000000000000000/yealink.xml"); code != http.StatusTooManyRequests {
		t.Fatalf("blocked address served: %d", code)
	}
}
