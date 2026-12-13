package provision

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// After a reset the window has no address of its own (the found one wasn't
// tied to the MAC), so only ARP admits a request: an arrival from an untied
// address gets 401, one ARP ties to the MAC gets the file.
func TestResetArrivalNeedsARP(t *testing.T) {
	const mac, tied, other = "805ec0112233", "192.0.2.10", "192.0.2.66"
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ext := store.Extension{ID: store.NewID(), Number: "100", Name: "Kitchen", Secret: "Abcdefgh1234xyz", Codecs: []string{"ulaw"}, MaxContacts: 1}
	st.Update(false, func(s *store.State) error {
		s.Extensions = append(s.Extensions, ext)
		s.Provisioning = store.Provisioning{Username: "provuser", Password: "SharedPassword9999"}
		s.Phones = append(s.Phones, store.Phone{ID: store.NewID(), MAC: mac, Vendor: "yealink", ExtensionID: ext.ID})
		OpenWindow(s, mac, "", time.Now())
		return nil
	})
	srv := &Server{Store: st, Allow: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}, Log: slog.New(slog.DiscardHandler),
		Server:    func() string { return "192.0.2.1" },
		LookupMAC: func(ip string) string { return map[string]string{tied: mac}[ip] }}
	get := func(ip string) int {
		r := httptest.NewRequest("GET", "/"+mac+".cfg", nil)
		r.RemoteAddr = ip + ":5000"
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w.Code
	}
	if c := get(other); c != http.StatusUnauthorized {
		t.Fatalf("an untied address got %d, want 401", c)
	}
	if c := get(tied); c != http.StatusOK {
		t.Fatalf("the ARP-tied address got %d", c)
	}
}
