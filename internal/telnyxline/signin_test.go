package telnyxline

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/telnyxline/fake"
)

const redirectURL = "https://192.168.1.50:8443/api/telnyx/callback"

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// begin starts a sign-in and plays the browser: it follows the fake's
// authorize page and returns the state and code Telnyx would send back.
func begin(t *testing.T, f *fake.Telnyx, h *Holder, session string) (state, code string) {
	t.Helper()
	id, err := Register(context.Background(), f.URL, redirectURL)
	if err != nil {
		t.Fatal(err)
	}
	authURL, err := h.Start(session, redirectURL, id, "wizard")
	if err != nil {
		t.Fatal(err)
	}
	cl := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Get(authURL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || loc.Query().Get("code") == "" {
		t.Fatalf("authorize answered %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	return loc.Query().Get("state"), loc.Query().Get("code")
}

func newHolder(f *fake.Telnyx) (*Holder, *clock) {
	c := &clock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	if f.URL == "" {
		panic("the fake Telnyx has no address")
	}
	return &Holder{BaseURL: f.URL, Now: c.now}, c
}

func TestCallbackStateSingleUse(t *testing.T) {
	f := fake.New()
	defer f.Close()
	h, _ := newHolder(f)
	state, code := begin(t, f, h, "A")
	if _, err := h.Finish(context.Background(), state, code); err != nil {
		t.Fatal(err)
	}
	h.Forget("A")
	if _, err := h.Finish(context.Background(), state, code); err == nil {
		t.Fatal("a used state finished a second sign-in")
	}
	if _, _, ok := h.Client("A"); ok {
		t.Fatal("a replayed callback stored a sign-in")
	}
	if _, err := h.Finish(context.Background(), "not-a-state", code); err == nil {
		t.Fatal("an unknown state was accepted")
	}
}

func TestCallbackStaleState(t *testing.T) {
	f := fake.New()
	defer f.Close()
	h, c := newHolder(f)
	state, code := begin(t, f, h, "A")
	c.t = c.t.Add(11 * time.Minute)
	if _, err := h.Finish(context.Background(), state, code); err == nil {
		t.Fatal("a stale state was accepted")
	}
	if _, _, ok := h.Client("A"); ok {
		t.Fatal("a stale callback stored a sign-in")
	}
}

func TestCallbackBoundToSession(t *testing.T) {
	f := fake.New()
	defer f.Close()
	h, _ := newHolder(f)
	state, code := begin(t, f, h, "A")
	if _, err := h.Finish(context.Background(), state, code); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := h.Client("B"); ok {
		t.Fatal("another session can use the sign-in")
	}
	if _, _, ok := h.Client("A"); !ok {
		t.Fatal("the session that started it can't")
	}
	// A key pasted by B stays B's.
	f.APIKeys["KEY-B"] = true
	if err := h.UseKey(context.Background(), "B", "KEY-B"); err != nil {
		t.Fatal(err)
	}
	h.Forget("B")
	if _, _, ok := h.Client("A"); !ok {
		t.Fatal("B signing out ended A's sign-in")
	}
}

// A sign-in that finishes after its admin session ended is revoked, not kept.
func TestFinishForEndedSessionIsRevoked(t *testing.T) {
	f := fake.New()
	defer f.Close()
	h, _ := newHolder(f)
	h.Live = func(string) bool { return false }
	state, code := begin(t, f, h, "A")
	if _, err := h.Finish(context.Background(), state, code); err == nil {
		t.Fatal("a sign-in for an ended session was accepted")
	}
	if _, _, ok := h.Client("A"); ok {
		t.Fatal("it was kept")
	}
	select {
	case <-f.Revoked:
	case <-time.After(3 * time.Second):
		t.Fatal("not revoked")
	}
}

func TestSignInExpiresAfterHour(t *testing.T) {
	f := fake.New()
	defer f.Close()
	h, c := newHolder(f)
	state, code := begin(t, f, h, "A")
	if _, err := h.Finish(context.Background(), state, code); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(59 * time.Minute)
	if _, _, ok := h.Client("A"); !ok {
		t.Fatal("ended early")
	}
	c.t = c.t.Add(2 * time.Minute)
	if _, _, ok := h.Client("A"); ok {
		t.Fatal("still signed in after an hour")
	}
	select {
	case <-f.Revoked:
	case <-time.After(3 * time.Second):
		t.Fatal("the sign-in was not revoked at Telnyx")
	}
}

func TestPendingCapAndUnknownClient(t *testing.T) {
	f := fake.New()
	defer f.Close()
	h, _ := newHolder(f)
	id, _ := Register(context.Background(), f.URL, redirectURL)
	for i := 0; i < 8; i++ {
		if _, err := h.Start("A", redirectURL, id, "wizard"); err != nil {
			t.Fatal(err)
		}
	}
	h.mu.Lock()
	n := len(h.pending)
	h.mu.Unlock()
	if n != maxPending {
		t.Fatalf("%d pending, want %d", n, maxPending)
	}
	f.ForgetClientNext(1)
	if _, err := h.Start("A", redirectURL, id, "wizard"); err != ErrClientUnknown {
		t.Fatalf("got %v", err)
	}
}
