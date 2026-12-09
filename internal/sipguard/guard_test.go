package sipguard

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

func newGuard(t *testing.T) (*Guard, *time.Time, *atomic.Int32) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var reloads atomic.Int32
	g := &Guard{Store: st, File: filepath.Join(dir, "data", "sip-blocks.json"), ACLPath: filepath.Join(dir, "sipdeck_acl.conf"),
		Now: func() time.Time { return now }, Reload: func(context.Context) error { reloads.Add(1); return nil }}
	g.Load()
	return g, &now, &reloads
}

func ev(name, ip, sess, acct string) map[string]string {
	return map[string]string{"Event": name, "RemoteAddress": "IPV4/UDP/" + ip + "/5060", "SessionID": sess, "AccountID": acct}
}

func acl(t *testing.T, g *Guard) string {
	b, err := os.ReadFile(g.ACLPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func waitReloads(r *atomic.Int32, n int32) bool {
	for i := 0; i < 100; i++ {
		if r.Load() >= n {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func TestBlocksAfterFailures(t *testing.T) {
	g, now, reloads := newGuard(t)
	if a := acl(t, g); strings.Contains(a, "deny") || strings.Contains(a, "[") {
		t.Fatalf("empty list should have no section:\n%s", a)
	}
	// Unknown account: two events, one attempt.
	for i := 0; i < 4; i++ {
		s := "s" + string(rune('a'+i))
		g.OnAMI(ev("InvalidAccountID", "203.0.113.9", s, "777"))
		g.OnAMI(ev("ChallengeResponseFailed", "203.0.113.9", s, "<unknown>"))
		g.OnAMI(ev("ChallengeSent", "203.0.113.9", s, "777")) // not a failure
	}
	if g.Blocked(netip.MustParseAddr("203.0.113.9")) {
		t.Fatal("blocked after 4 attempts")
	}
	g.OnAMI(ev("ChallengeResponseFailed", "203.0.113.9", "se", "100"))
	if !g.Blocked(netip.MustParseAddr("203.0.113.9")) {
		t.Fatal("not blocked after 5 attempts")
	}
	if a := acl(t, g); !strings.Contains(a, "[sipdeck-blocked]\ntype=acl\ndeny=203.0.113.9/32\n") {
		t.Fatalf("acl:\n%s", a)
	}
	if !waitReloads(reloads, 1) {
		t.Fatal("Asterisk not reloaded")
	}
	if fi, _ := os.Stat(g.File); fi.Mode().Perm() != 0o600 {
		t.Fatal("blocks file not 0600")
	}
	if fi, _ := os.Stat(g.ACLPath); fi.Mode().Perm() != 0o640 {
		t.Fatal("acl not 0640")
	}
	bl, rec := g.List()
	if len(bl) != 1 || bl[0].Account != "100" || bl[0].Failures != 5 || bl[0].Until.Sub(*now) != time.Hour {
		t.Fatalf("%+v", bl)
	}
	if len(rec) != 5 || !rec[0].Blocked || rec[4].Account != "777" {
		t.Fatalf("recent %+v", rec)
	}
	// Expires; the second block is 4× longer.
	*now = now.Add(61 * time.Minute)
	g.mu.Lock()
	g.expireLocked()
	g.writeACLLocked()
	g.mu.Unlock()
	if g.Blocked(netip.MustParseAddr("203.0.113.9")) || strings.Contains(acl(t, g), "deny") {
		t.Fatal("block didn't expire")
	}
	for i := 0; i < 5; i++ {
		g.Fail(netip.MustParseAddr("203.0.113.9"), "t"+string(rune('a'+i)), "", "InvalidPassword")
	}
	bl, _ = g.List()
	if len(bl) != 1 || bl[0].Until.Sub(*now) != 4*time.Hour {
		t.Fatalf("no escalation: %+v", bl)
	}
	// Survives a restart.
	g2 := &Guard{Store: g.Store, File: g.File, ACLPath: g.ACLPath, Now: g.Now}
	g2.Load()
	if !g2.Blocked(netip.MustParseAddr("203.0.113.9")) {
		t.Fatal("block lost on restart")
	}
}

func TestWindowAndTrusted(t *testing.T) {
	g, now, _ := newGuard(t)
	// Spread over more than the window: never 5 within 10 minutes.
	for i := 0; i < 10; i++ {
		g.Fail(netip.MustParseAddr("198.51.100.7"), "w"+string(rune('a'+i)), "100", "ChallengeResponseFailed")
		*now = now.Add(3 * time.Minute)
	}
	if g.Blocked(netip.MustParseAddr("198.51.100.7")) {
		t.Fatal("slow failures blocked")
	}
	// LAN and loopback are trusted by default; listed addresses too.
	g.Store.Update(false, func(s *store.State) error { s.SIPGuard.Trusted = []string{"198.51.100.0/24"}; return nil })
	for _, ip := range []string{"192.168.1.20", "127.0.0.1", "198.51.100.8", "fe80::1"} {
		for i := 0; i < 20; i++ {
			g.Fail(netip.MustParseAddr(ip), ip+string(rune('a'+i)), "", "InvalidPassword")
		}
		if g.Blocked(netip.MustParseAddr(ip)) {
			t.Fatalf("%s blocked", ip)
		}
	}
	_, rec := g.List()
	if !rec[0].Trusted {
		t.Fatal("trusted not marked")
	}
	// With TrustLAN off a LAN address is blocked; with blocking off nothing is.
	g.Store.Update(false, func(s *store.State) error { s.SIPGuard.TrustLAN = false; return nil })
	for i := 0; i < 5; i++ {
		g.Fail(netip.MustParseAddr("192.168.1.30"), "x"+string(rune('a'+i)), "", "InvalidPassword")
	}
	if !g.Blocked(netip.MustParseAddr("192.168.1.30")) {
		t.Fatal("LAN not blocked with TrustLAN off")
	}
	g.Store.Update(false, func(s *store.State) error { s.SIPGuard.Enabled = false; return nil })
	for i := 0; i < 10; i++ {
		g.Fail(netip.MustParseAddr("203.0.113.50"), "y"+string(rune('a'+i)), "", "InvalidPassword")
	}
	if g.Blocked(netip.MustParseAddr("203.0.113.50")) {
		t.Fatal("blocked while off")
	}
}

func TestManualBlocks(t *testing.T) {
	g, now, _ := newGuard(t)
	for _, bad := range []string{"", "1.2.3", "1.2.3.4/8", "::/0", "127.0.0.1", "127.0.0.0/16", "0.0.0.0", "1.2.3.4\ndeny=0.0.0.0/0", "1.2.3.4]", "fe80::1%eth0", "2001:db8::/32"} {
		if _, err := g.Add(bad, 0, "", "admin"); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if _, err := g.Add("203.0.113.0/24", 0, "line1\nline2", "admin"); err == nil {
		t.Fatal("multi-line note accepted")
	}
	b, err := g.Add("203.0.113.77/24", 0, "scanner network", "admin")
	if err != nil || b.Prefix != "203.0.113.0/24" || b.Until != nil {
		t.Fatalf("%+v %v", b, err)
	}
	if _, err := g.Add("::ffff:198.51.100.1", 30, "", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Add("2001:db8:1::/48", 0, "", "admin"); err != nil {
		t.Fatal(err)
	}
	a := acl(t, g)
	for _, want := range []string{"deny=203.0.113.0/24", "deny=198.51.100.1/32", "deny=2001:db8:1::/48"} {
		if !strings.Contains(a, want) {
			t.Fatalf("missing %s:\n%s", want, a)
		}
	}
	if !g.Blocked(netip.MustParseAddr("203.0.113.200")) {
		t.Fatal("network block doesn't cover its addresses")
	}
	*now = now.Add(31 * time.Minute)
	g.mu.Lock()
	g.expireLocked()
	g.mu.Unlock()
	if g.Blocked(netip.MustParseAddr("198.51.100.1")) || !g.Blocked(netip.MustParseAddr("203.0.113.1")) {
		t.Fatal("timed block didn't expire, or the permanent one did")
	}
	if err := g.Remove("203.0.113.0/24"); err != nil {
		t.Fatal(err)
	}
	if err := g.Remove("203.0.113.0/24"); err != ErrNotFound {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(acl(t, g), "203.0.113") {
		t.Fatal("removed block still in the ACL")
	}
}
