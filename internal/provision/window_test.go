package provision

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

func TestSetupWindow(t *testing.T) {
	const (
		macA, macB, macC = "805ec0112233", "805ec0445566", "805ec0778899"
		ipA              = "192.0.2.10"
		ipElsewhere      = "192.0.2.77"
		ipMoved          = "192.0.2.88"
		pic              = "0123456789abcdef"
		ring             = "0123456789abcdef"
	)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ext := store.Extension{ID: store.NewID(), Number: "100", Name: "Kitchen", Secret: "Abcdefgh1234xyz", Codecs: []string{"ulaw"}, MaxContacts: 1}
	const shared = "SharedPassword9999"
	if err := st.Update(false, func(s *store.State) error {
		s.Extensions = append(s.Extensions, ext)
		s.Provisioning = store.Provisioning{Username: "provuser", Password: shared}
		s.Media = append(s.Media, store.Media{ID: ring, Name: "r", Category: "ringtone"})
		for _, m := range []string{macA, macB, macC} {
			s.Phones = append(s.Phones, store.Phone{ID: store.NewID(), MAC: m, Vendor: "yealink", ExtensionID: ext.ID})
		}
		s.Phones[0].IP = ipA
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	arp := map[string]string{ipA: macA, ipMoved: macA, ipElsewhere: "805ec0999999"}
	srv := &Server{Store: st, Allow: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}, Log: slog.New(slog.DiscardHandler),
		Server:    func() string { return "192.0.2.1" },
		LookupMAC: func(ip string) string { return arp[ip] },
	}
	get := func(path, ip, u, p string) (int, string) {
		r := httptest.NewRequest("GET", path, nil)
		r.RemoteAddr = ip + ":5000"
		if u != "" {
			r.SetBasicAuth(u, p)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		b, _ := io.ReadAll(w.Result().Body)
		return w.Code, string(b)
	}
	openWindow := func(mac, ip string, at time.Time) {
		st.Update(false, func(s *store.State) error { OpenWindow(s, mac, ip, at); return nil })
	}
	phone := func(mac string) (p store.Phone) {
		st.Read(func(s *store.State) {
			for _, q := range s.Phones {
				if q.MAC == mac {
					p = q
				}
			}
		})
		return
	}
	cfgA, cfgB, cfgC := "/"+macA+".cfg", "/"+macB+".cfg", "/"+macC+".cfg"
	wpA := "/wp-" + macA + "-" + pic + ".jpg"
	rtA := "/sipdeck-" + ring + ".wav"
	// The picture and ringtone have no files behind them here; what matters
	// is 401 (refused) versus anything else (let in).
	refused := func(code int) bool { return code == http.StatusUnauthorized }

	// No password, no window.
	if code, body := get(cfgA, ipA, "", ""); code != 401 || strings.Contains(body, "account.1.password") {
		t.Fatalf("no password, no window: %d", code)
	}
	if p := phone(macA); p.FilePass != "" {
		t.Fatal("a phone got a password without Set up")
	}

	// Window open, from the found IP.
	openWindow(macA, ipA, time.Now())
	pa := phone(macA)
	if len(pa.FileUser) != 9 || pa.FileUser[0] != 'p' || len(pa.FilePass) != 24 {
		t.Fatalf("own login has the wrong shape: %q %d", pa.FileUser, len(pa.FilePass))
	}
	code, body := get(cfgA, ipA, "", "")
	if code != 200 || !strings.Contains(body, "static.auto_provision.server.username = "+pa.FileUser) ||
		!strings.Contains(body, "static.auto_provision.server.password = "+pa.FilePass) {
		t.Fatalf("window, found IP: %d\n%s", code, body)
	}
	// Fetching the file did not close the window.
	if !refusedNot(get(cfgA, ipA, "", "")) {
		t.Fatal("window closed at first fetch")
	}
	// Another IP that ARP doesn't tie to this MAC: nothing.
	if code, _ := get(cfgA, ipElsewhere, "", ""); code != 401 {
		t.Fatalf("spoofed IP: %d", code)
	}
	// An IP that ARP ties to this MAC: served.
	if code, _ := get(cfgA, ipMoved, "", ""); code != 200 {
		t.Fatalf("ARP-tied IP: %d", code)
	}
	// Another phone's window does not open this phone's file.
	if code, _ := get(cfgB, ipA, "", ""); code != 401 {
		t.Fatalf("window leaked to another MAC: %d", code)
	}

	// Expired window.
	openWindow(macB, ipA, time.Now().Add(-time.Hour))
	if code, _ := get(cfgB, ipA, "", ""); code != 401 {
		t.Fatalf("expired window: %d", code)
	}
	if WindowOpen(mustSnap(st), macB, time.Now()) {
		t.Fatal("expired window reported open")
	}
	if !WindowOpen(mustSnap(st), macA, time.Now()) {
		t.Fatal("window not reported open")
	}

	// Phone B gets its own login too, so phone A's can be tried on it.
	openWindow(macB, "192.0.2.20", time.Now())
	pb := phone(macB)
	if pb.FilePass == "" || pb.FilePass == pa.FilePass {
		t.Fatal("phones share a login")
	}

	// Phone A's password asking for phone B's file: refused and counted.
	if code, _ := get(cfgB, ipA, pa.FileUser, pa.FilePass); code != 401 {
		t.Fatalf("A's login on B's file: %d", code)
	}
	if code, _ := get(cfgB, ipA, pb.FileUser, pa.FilePass); code != 401 {
		t.Fatalf("B's name with A's password: %d", code)
	}
	if n := srv.guard.m[netip.MustParseAddr(ipA)]; n == nil || n.n < 2 {
		t.Fatal("wrong passwords were not counted")
	}

	// Before the phone moves, the shared password still opens its file.
	if code, _ := get(cfgA, ipA, "provuser", shared); code != 200 {
		t.Fatalf("shared password before the move: %d", code)
	}
	if phone(macA).FileUsed {
		t.Fatal("the shared password counted as using the own one")
	}

	// Own password: served, FileUsed, window closed.
	if code, _ := get(cfgA, ipA, pa.FileUser, pa.FilePass); code != 200 {
		t.Fatalf("own password: %d", code)
	}
	if !phone(macA).FileUsed || WindowOpen(mustSnap(st), macA, time.Now()) {
		t.Fatal("own password did not set FileUsed and close the window")
	}
	// After the move: no more file without a password...
	if code, _ := get(cfgA, ipA, "", ""); code != 401 {
		t.Fatalf("window still open after the move: %d", code)
	}
	// ...and the shared password no longer opens this phone's file, picture
	// or ringtone.
	if code, _ := get(cfgA, ipA, "provuser", shared); code != 401 {
		t.Fatalf("shared password on a moved phone's file: %d", code)
	}
	if code, _ := get(wpA, ipA, "provuser", shared); !refused(code) {
		t.Fatalf("shared password on a moved phone's picture: %d", code)
	}
	if code, _ := get(rtA, ipA, "provuser", shared); !refused(code) {
		t.Fatalf("shared password on a moved phone's ringtone: %d", code)
	}
	// Its own password still opens the picture and ringtone path.
	if code, _ := get(wpA, ipA, pa.FileUser, pa.FilePass); refused(code) {
		t.Fatalf("own password on the picture: %d", code)
	}
	if code, _ := get(rtA, ipA, pa.FileUser, pa.FilePass); refused(code) {
		t.Fatalf("own password on the ringtone: %d", code)
	}
	// Another phone's password never opens it.
	if code, _ := get(wpA, ipA, pb.FileUser, pb.FilePass); !refused(code) {
		t.Fatalf("B's password on A's picture: %d", code)
	}
	if code, _ := get(rtA, ipA, pb.FileUser, pb.FilePass); !refused(code) {
		t.Fatalf("B's password on A's ringtone: %d", code)
	}
	// A phone without its own password still works with the shared one.
	if code, _ := get(cfgC, "192.0.2.30", "provuser", shared); code != 200 {
		t.Fatalf("shared password for a phone with no own login: %d", code)
	}
}

// refusedNot reports whether a request was let in.
func refusedNot(code int, _ string) bool { return code == 200 }

func mustSnap(st *store.Store) *store.State { return st.Snapshot() }
