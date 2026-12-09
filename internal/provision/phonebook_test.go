package provision

import (
	"encoding/xml"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/gorick1/Sip/internal/mobile"
	"github.com/gorick1/Sip/internal/store"
)

func testServer(t *testing.T) (*Server, *store.Store, string) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ext := store.Extension{ID: store.NewID(), Number: "100", Name: "Kitchen", Secret: "Abcdefgh1234xyz", Codecs: []string{"ulaw"}, MaxContacts: 2}
	err = st.Update(false, func(s *store.State) error {
		s.Extensions = append(s.Extensions, ext)
		s.Contacts = []store.Contact{{ID: store.NewID(), Name: "Zoë & <Co>", Favorite: true,
			Numbers: []store.ContactNumber{{Label: "mobile", Number: "+15550001111"}, {Label: "home", Number: "5552223333"}}}}
		return nil
	})
	if err == nil {
		t.Fatal("contact name with <> should be rejected")
	}
	if err := st.Update(false, func(s *store.State) error {
		s.Extensions = append(s.Extensions, ext)
		s.Contacts = []store.Contact{{ID: store.NewID(), Name: "Zoë & Co", Favorite: true,
			Numbers: []store.ContactNumber{{Label: "mobile", Number: "+15550001111"}, {Label: "home", Number: "5552223333"}}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	srv := &Server{Store: st, Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Log: slog.New(slog.DiscardHandler),
		Server: func() string { return "192.168.1.10" }, Mobile: mobile.NewTokens()}
	return srv, st, ext.ID
}

func get(srv *Server, path string) (int, string) {
	r := httptest.NewRequest("GET", path, nil)
	r.RemoteAddr = "127.0.0.1:5000"
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	b, _ := io.ReadAll(w.Result().Body)
	return w.Code, string(b)
}

func TestPhonebookRoutes(t *testing.T) {
	srv, st, _ := testServer(t)
	var key string
	st.Read(func(s *store.State) { key = PhonebookKey(s.Provisioning) })
	if code, _ := get(srv, "/pb/000000000000000000000000/yealink.xml"); code != http.StatusNotFound {
		t.Fatalf("wrong key served: %d", code)
	}
	for _, kind := range []string{"yealink", "phonebook"} {
		code, body := get(srv, "/pb/"+key+"/"+kind+".xml")
		if code != 200 || !strings.Contains(body, "Zoë &amp; Co") || !strings.Contains(body, "+15550001111") || !strings.Contains(body, "Kitchen") {
			t.Fatalf("%s: %d %s", kind, code, body)
		}
		if err := xml.Unmarshal([]byte(body), new(struct{})); err != nil {
			t.Fatalf("%s not XML: %v", kind, err)
		}
	}
	// Poly's directory needs the provisioning password.
	if code, _ := get(srv, "/805ec0112233-directory.xml"); code != http.StatusUnauthorized {
		t.Fatalf("poly directory without auth: %d", code)
	}
	out := PolyDirectory(Phonebook(mustState(st)))
	if !strings.Contains(out, "<fn>Zoë &amp; Co Mobile</fn><ct>+15550001111</ct><bw>1</bw>") {
		t.Fatal(out)
	}
}

func mustState(st *store.Store) *store.State {
	var c store.State
	st.Read(func(s *store.State) { c = *s })
	return &c
}

func TestMobileLinkIsOneTime(t *testing.T) {
	srv, _, extID := testServer(t)
	tok, _, err := srv.Mobile.Issue(extID, "192.168.1.10", "udp")
	if err != nil {
		t.Fatal(err)
	}
	code, body := get(srv, "/m/"+tok)
	if code != 200 || !strings.Contains(body, `<entry name="username" overwrite="true">100</entry>`) ||
		!strings.Contains(body, "Abcdefgh1234xyz") || !strings.Contains(body, "&lt;sip:192.168.1.10;transport=udp&gt;") ||
		!strings.Contains(body, `<entry name="config-uri" overwrite="true"></entry>`) {
		t.Fatalf("%d %s", code, body)
	}
	if err := xml.Unmarshal([]byte(body), new(struct{})); err != nil {
		t.Fatal(err)
	}
	if code, _ := get(srv, "/m/"+tok); code != http.StatusNotFound {
		t.Fatalf("link worked twice: %d", code)
	}
	if code, _ := get(srv, "/m/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"); code != http.StatusNotFound {
		t.Fatal("made-up token worked")
	}
	// A new link replaces the old one.
	t1, _, _ := srv.Mobile.Issue(extID, "192.168.1.10", "udp")
	t2, _, _ := srv.Mobile.Issue(extID, "192.168.1.10", "tcp")
	if code, _ := get(srv, "/m/"+t1); code != http.StatusNotFound {
		t.Fatal("replaced link still works")
	}
	if code, body := get(srv, "/m/"+t2); code != 200 || !strings.Contains(body, "transport=tcp") {
		t.Fatal("new link failed")
	}
}

func TestYealinkPhonebookConfig(t *testing.T) {
	in := input("yealink")
	in.Phonebook = "http://192.168.1.10:8088/pb/abc"
	out, _ := Render(in)
	if !strings.Contains(out, "remote_phonebook.data.1.url = http://192.168.1.10:8088/pb/abc/yealink.xml") {
		t.Fatal(out)
	}
	in = input("grandstream")
	in.Phonebook = "http://192.168.1.10:8088/pb/abc"
	out, _ = Render(in)
	if !strings.Contains(out, "<P331>192.168.1.10:8088/pb/abc</P331>") || !strings.Contains(out, "<P330>1</P330>") {
		t.Fatal(out)
	}
}
