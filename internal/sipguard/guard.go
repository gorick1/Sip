// Package sipguard blocks addresses that keep failing SIP sign-in.
//
// Asterisk reports each failed attempt as an AMI security event. When an
// address fails too often within the window it is written to a PJSIP ACL
// (sipdeck_acl.conf, included by sipdeck_pjsip.conf) and res_pjsip is
// reloaded, so Asterisk answers it with 403 before any account lookup. Blocks
// expire on their own; repeat offenders are blocked 4× longer each time.
package sipguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Block is one blocked address or network.
type Block struct {
	Prefix   string     `json:"prefix"` // 203.0.113.9/32 or 203.0.113.0/24
	Reason   string     `json:"reason"` // "auto" | "manual"
	Note     string     `json:"note,omitempty"`
	Account  string     `json:"account,omitempty"` // last account it tried
	Failures int        `json:"failures,omitempty"`
	At       time.Time  `json:"at"`
	Until    *time.Time `json:"until,omitempty"` // nil: until removed
	By       string     `json:"by,omitempty"`
}

// Failure is one failed attempt, shown on the Security page.
type Failure struct {
	Time    time.Time `json:"time"`
	IP      string    `json:"ip"`
	Account string    `json:"account"`
	Event   string    `json:"event"`
	Blocked bool      `json:"blocked,omitempty"` // this attempt caused a block
	Trusted bool      `json:"trusted,omitempty"` // never blocked (trusted address)
}

type fileData struct {
	Blocks  []Block              `json:"blocks"`
	Strikes map[string]time.Time `json:"strikes"` // last automatic block per address, for escalation
	Lengths map[string]int64     `json:"lengths"` // its length in seconds
}

type Guard struct {
	Store   *store.Store
	File    string // DataDir/sip-blocks.json
	ACLPath string // AsteriskDir/sipdeck_acl.conf
	Reload  func(ctx context.Context) error
	OnBlock func(b Block) // e.g. Home Assistant webhook
	Log     *slog.Logger
	Now     func() time.Time

	mu        sync.Mutex
	data      fileData
	fails     map[string][]time.Time // ip -> recent failure times
	sessions  map[string]time.Time   // ip|session already counted
	recent    []Failure
	reloadMu  sync.Mutex
	reloadErr string
}

var (
	ErrInvalid  = errors.New("enter an address like 203.0.113.9 or a network like 203.0.113.0/24")
	ErrTooWide  = errors.New("that network is too large to block (at most /16 for IPv4, /48 for IPv6)")
	ErrLoopback = errors.New("this computer's own addresses can't be blocked")
	ErrNotFound = errors.New("that address isn't blocked")
)

const maxBlock = 7 * 24 * time.Hour

func (g *Guard) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// Load reads saved blocks and writes the ACL. Call once at start.
func (g *Guard) Load() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fails = map[string][]time.Time{}
	g.sessions = map[string]time.Time{}
	if b, err := os.ReadFile(g.File); err == nil {
		json.Unmarshal(b, &g.data)
	}
	if g.data.Strikes == nil {
		g.data.Strikes = map[string]time.Time{}
	}
	if g.data.Lengths == nil {
		g.data.Lengths = map[string]int64{}
	}
	g.expireLocked()
	if err := g.writeACLLocked(); err != nil && g.Log != nil {
		g.Log.Error("writing SIP block list", "err", err)
	}
}

// ParsePrefix accepts an address or a network and returns it masked.
func ParsePrefix(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	var p netip.Prefix
	if strings.Contains(s, "/") {
		var err error
		if p, err = netip.ParsePrefix(s); err != nil {
			return p, ErrInvalid
		}
	} else {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			return p, ErrInvalid
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if p.Addr().Is4In6() {
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
	}
	p = p.Masked()
	if !p.IsValid() {
		return p, ErrInvalid
	}
	if (p.Addr().Is4() && p.Bits() < 16) || (p.Addr().Is6() && p.Bits() < 48) {
		return p, ErrTooWide
	}
	if p.Addr().IsLoopback() || p.Addr().IsUnspecified() || p.Contains(netip.MustParseAddr("127.0.0.1")) {
		return p, ErrLoopback
	}
	return p, nil
}

func (g *Guard) settings() store.SIPGuard {
	var s store.SIPGuard
	g.Store.Read(func(st *store.State) { s = st.SIPGuard })
	return s
}

// Trusted reports whether ip is never blocked.
func Trusted(s store.SIPGuard, ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsUnspecified() {
		return true
	}
	if s.TrustLAN && (ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return true
	}
	for _, t := range s.Trusted {
		if p, err := netip.ParsePrefix(t); err == nil && p.Contains(ip) {
			return true
		}
		if a, err := netip.ParseAddr(t); err == nil && a.Unmap() == ip {
			return true
		}
	}
	return false
}

// OnAMI handles an AMI event; only failed sign-ins count.
func (g *Guard) OnAMI(m map[string]string) {
	ev := m["Event"]
	switch ev {
	case "ChallengeResponseFailed", "InvalidAccountID", "InvalidPassword":
	default:
		return
	}
	parts := strings.Split(m["RemoteAddress"], "/") // IPV4/UDP/203.0.113.9/5060
	if len(parts) < 3 {
		return
	}
	ip, err := netip.ParseAddr(parts[2])
	if err != nil {
		return
	}
	account := m["AccountID"]
	if len(account) > 64 || account == "<unknown>" {
		account = ""
	}
	account = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, account)
	g.Fail(ip.Unmap(), m["SessionID"], account, ev)
}

// Fail records one failed attempt from ip.
func (g *Guard) Fail(ip netip.Addr, session, account, event string) {
	cfg := g.settings()
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	// Several events can describe one attempt (unknown account: InvalidAccountID
	// then ChallengeResponseFailed): count each SIP session once.
	if session != "" {
		k := ip.String() + "|" + session
		if _, ok := g.sessions[k]; ok {
			if account != "" {
				for i := len(g.recent) - 1; i >= 0 && i >= len(g.recent)-20; i-- {
					if g.recent[i].IP == ip.String() && g.recent[i].Account == "" {
						g.recent[i].Account = account
						break
					}
				}
			}
			return
		}
		g.sessions[k] = now
		if len(g.sessions) > 5000 {
			for k, t := range g.sessions {
				if now.Sub(t) > time.Hour {
					delete(g.sessions, k)
				}
			}
		}
	}
	f := Failure{Time: now, IP: ip.String(), Account: account, Event: event}
	trusted := Trusted(cfg, ip)
	f.Trusted = trusted
	if g.blockedLocked(ip) {
		g.addRecent(f)
		return
	}
	window := time.Duration(cfg.WindowMinutes) * time.Minute
	list := g.fails[ip.String()]
	kept := list[:0]
	for _, t := range list {
		if now.Sub(t) < window {
			kept = append(kept, t)
		}
	}
	kept = append(kept, now)
	g.fails[ip.String()] = kept
	if len(g.fails) > 10000 {
		g.pruneFailsLocked(now, window)
	}
	if cfg.Enabled && !trusted && len(kept) >= cfg.MaxFailures {
		d := time.Duration(cfg.BlockMinutes) * time.Minute
		if last, ok := g.data.Strikes[ip.String()]; ok && now.Sub(last) < maxBlock {
			// Blocked before, recently: 4× the previous block.
			if prev := time.Duration(g.data.Lengths[ip.String()]) * time.Second; prev > 0 {
				d = min(prev*4, maxBlock)
			}
		}
		until := now.Add(d)
		b := Block{Prefix: netip.PrefixFrom(ip, ip.BitLen()).String(), Reason: "auto", Account: account, Failures: len(kept), At: now, Until: &until}
		g.data.Blocks = append(g.data.Blocks, b)
		g.data.Strikes[ip.String()] = now
		g.data.Lengths[ip.String()] = int64(d / time.Second)
		delete(g.fails, ip.String())
		f.Blocked = true
		g.saveLocked()
		if err := g.writeACLLocked(); err != nil && g.Log != nil {
			g.Log.Error("writing SIP block list", "err", err)
		}
		if g.Log != nil {
			g.Log.Warn("SIP address blocked after failed sign-ins", "ip", ip.String(), "failures", len(kept), "account", account, "minutes", int(d.Minutes()))
		}
		if g.OnBlock != nil {
			go g.OnBlock(b)
		}
	}
	g.addRecent(f)
}

func (g *Guard) pruneFailsLocked(now time.Time, window time.Duration) {
	for k, l := range g.fails {
		if len(l) == 0 || now.Sub(l[len(l)-1]) > window {
			delete(g.fails, k)
		}
	}
}

func (g *Guard) addRecent(f Failure) {
	g.recent = append(g.recent, f)
	if len(g.recent) > 200 {
		g.recent = append([]Failure(nil), g.recent[len(g.recent)-200:]...)
	}
}

func (g *Guard) blockedLocked(ip netip.Addr) bool {
	now := g.now()
	for _, b := range g.data.Blocks {
		if b.Until != nil && !now.Before(*b.Until) {
			continue
		}
		if p, err := netip.ParsePrefix(b.Prefix); err == nil && p.Contains(ip) {
			return true
		}
	}
	return false
}

// Blocked reports whether ip is blocked now.
func (g *Guard) Blocked(ip netip.Addr) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.blockedLocked(ip.Unmap())
}

// Add blocks an address or network by hand. minutes 0 means until removed.
func (g *Guard) Add(prefix string, minutes int, note, by string) (Block, error) {
	p, err := ParsePrefix(prefix)
	if err != nil {
		return Block{}, err
	}
	if minutes < 0 || minutes > 525600 {
		return Block{}, errors.New("block time must be 0 (until removed) to 525600 minutes")
	}
	note = strings.TrimSpace(note)
	if len(note) > 100 || strings.ContainsAny(note, "\r\n\x00") {
		return Block{}, errors.New("note must be one line of at most 100 characters")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	b := Block{Prefix: p.String(), Reason: "manual", Note: note, At: now, By: by}
	if minutes > 0 {
		u := now.Add(time.Duration(minutes) * time.Minute)
		b.Until = &u
	}
	out := g.data.Blocks[:0]
	for _, x := range g.data.Blocks {
		if x.Prefix != b.Prefix {
			out = append(out, x)
		}
	}
	g.data.Blocks = append(out, b)
	g.saveLocked()
	return b, g.writeACLLocked()
}

// Remove unblocks an address or network and forgets its failures.
func (g *Guard) Remove(prefix string) error {
	p, err := ParsePrefix(prefix)
	if err != nil && !errors.Is(err, ErrLoopback) {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	found := false
	out := g.data.Blocks[:0]
	for _, x := range g.data.Blocks {
		if x.Prefix == p.String() {
			found = true
			continue
		}
		out = append(out, x)
	}
	if !found {
		return ErrNotFound
	}
	g.data.Blocks = out
	if p.IsSingleIP() {
		delete(g.fails, p.Addr().String())
		delete(g.data.Strikes, p.Addr().String())
		delete(g.data.Lengths, p.Addr().String())
	}
	g.saveLocked()
	return g.writeACLLocked()
}

// List returns current blocks (newest first) and recent failures (newest first).
func (g *Guard) List() ([]Block, []Failure) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	var bl []Block
	for _, b := range g.data.Blocks {
		if b.Until == nil || now.Before(*b.Until) {
			bl = append(bl, b)
		}
	}
	sort.Slice(bl, func(i, j int) bool { return bl[i].At.After(bl[j].At) })
	rec := make([]Failure, len(g.recent))
	for i, f := range g.recent {
		rec[len(g.recent)-1-i] = f
	}
	if bl == nil {
		bl = []Block{}
	}
	return bl, rec
}

// Run removes expired blocks every minute.
func (g *Guard) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			g.mu.Lock()
			if g.expireLocked() {
				g.saveLocked()
				if err := g.writeACLLocked(); err != nil && g.Log != nil {
					g.Log.Error("writing SIP block list", "err", err)
				}
			}
			now := g.now()
			for k, v := range g.data.Strikes {
				if now.Sub(v) > maxBlock*2 {
					delete(g.data.Strikes, k)
					delete(g.data.Lengths, k)
				}
			}
			g.mu.Unlock()
		}
	}
}

// expireLocked drops expired blocks; it reports whether any were dropped.
func (g *Guard) expireLocked() bool {
	now := g.now()
	out := g.data.Blocks[:0]
	for _, b := range g.data.Blocks {
		if b.Until != nil && !now.Before(*b.Until) {
			if g.Log != nil {
				g.Log.Info("SIP block expired", "prefix", b.Prefix)
			}
			continue
		}
		out = append(out, b)
	}
	changed := len(out) != len(g.data.Blocks)
	g.data.Blocks = out
	return changed
}

func (g *Guard) saveLocked() {
	b, _ := json.MarshalIndent(g.data, "", "  ")
	if err := store.WriteFileAtomic(g.File, b, 0o600); err != nil && g.Log != nil {
		g.Log.Error("saving SIP blocks", "err", err)
	}
}

// RenderACL returns the PJSIP ACL for the given blocks. Every line is a
// prefix produced by netip, so nothing user-typed reaches the file.
func RenderACL(blocks []Block) string {
	var b strings.Builder
	b.WriteString("; Managed by SipDeck (Security → Blocked addresses). Do not edit.\n")
	var lines []string
	for _, x := range blocks {
		if p, err := netip.ParsePrefix(x.Prefix); err == nil {
			lines = append(lines, p.Masked().String())
		}
	}
	sort.Strings(lines)
	if len(lines) == 0 {
		return b.String()
	}
	b.WriteString("[sipdeck-blocked]\ntype=acl\n")
	seen := map[string]bool{}
	for _, l := range lines {
		if !seen[l] {
			seen[l] = true
			fmt.Fprintf(&b, "deny=%s\n", l)
		}
	}
	return b.String()
}

func (g *Guard) writeACLLocked() error {
	if g.ACLPath == "" {
		return nil
	}
	content := []byte(RenderACL(g.data.Blocks))
	if old, err := os.ReadFile(g.ACLPath); err == nil && string(old) == string(content) {
		return nil
	}
	if err := store.WriteFileAtomic(g.ACLPath, content, 0o640); err != nil {
		return err
	}
	// Reloaded in the background: this may run on the AMI event path, and
	// the reload itself is an AMI command.
	if g.Reload != nil {
		go g.reload()
	}
	return nil
}

func (g *Guard) reload() {
	g.reloadMu.Lock()
	defer g.reloadMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := g.Reload(ctx)
	g.mu.Lock()
	g.reloadErr = ""
	if err != nil {
		g.reloadErr = "The block list was saved but Asterisk didn't load it: " + err.Error()
	}
	g.mu.Unlock()
	if err != nil && g.Log != nil {
		g.Log.Error("reloading SIP block list", "err", err)
	}
}

// ReloadError is the last reload problem, if any.
func (g *Guard) ReloadError() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.reloadErr
}
