package health

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

func TestDeliver(t *testing.T) {
	st := testStore(t, func(s *store.State) {
		s.Alerts = store.AlertSettings{Enabled: true, Webhook: true, Notify: "notify.mobile_app_phone", Email: "me@example.com"}
		s.Settings.HAWebhookURL = "http://ha.local:8123/api/webhook/sipdeck"
		s.Settings.HAToken = "tok"
	})
	var hook map[string]any
	var notified, mailed []string
	d := &Destinations{Store: st, Host: "pbx",
		HABase:  func(store.Settings) string { return "http://ha.local:8123" },
		Webhook: func(_ context.Context, url string, b map[string]any) error { hook = b; return nil },
		Notify: func(_ context.Context, base, token, svc, title, msg, tag string) error {
			notified = []string{base, token, svc, title, msg, tag}
			return nil
		},
		Email: func(_ context.Context, m store.MailSettings, to, subj, body string) error {
			mailed = []string{to, subj, body}
			return errors.New("refused")
		}}
	a := Alert{Time: time.Now(), Check: "trunk-a", Title: "Main line isn't signed in", Level: Bad, Detail: "rejected"}
	sent, errs := d.Deliver(context.Background(), a)
	if strings.Join(sent, ",") != "Home Assistant webhook,Home Assistant notification" || len(errs) != 1 || errs[0] != "e-mail: refused" {
		t.Fatalf("sent %v errs %v", sent, errs)
	}
	if hook["event"] != "health" || hook["check"] != "trunk-a" || hook["level"] != "bad" {
		t.Fatalf("webhook %v", hook)
	}
	if notified[2] != "notify.mobile_app_phone" || notified[3] != "⚠️ Main line isn't signed in" || notified[5] != "sipdeck-trunk-a" ||
		!strings.Contains(notified[4], "SipDeck on pbx") {
		t.Fatalf("notify %v", notified)
	}
	if mailed[0] != "me@example.com" {
		t.Fatalf("mail %v", mailed)
	}
	a.Recovered = true
	a.Title = "Main line"
	d.Deliver(context.Background(), a)
	if notified[3] != "✅ Main line is OK again" || notified[5] != "sipdeck-trunk-a" {
		t.Fatalf("recovery %v", notified)
	}
	// Alerts off: nothing goes out, except a test.
	st.s.Alerts.Enabled = false
	if sent, _ := d.Deliver(context.Background(), a); sent != nil {
		t.Fatal("sent while off")
	}
	if sent, _ := d.Deliver(context.Background(), Alert{Test: true, Detail: "x"}); len(sent) != 2 {
		t.Fatalf("test while off: %v", sent)
	}
	if _, errs := (&Destinations{Store: testStore(t, func(s *store.State) { s.Alerts.Enabled = true })}).Deliver(context.Background(), Alert{Test: true}); len(errs) != 1 {
		t.Fatal("test with nothing set up should say so")
	}
}

func TestPolicy(t *testing.T) {
	st := testStore(t, func(s *store.State) { s.Alerts = store.AlertSettings{Enabled: true, PhonesOffline: true} })
	d := &Destinations{Store: st}
	if !d.Policy(Check{ID: "trunk-a", Level: Bad}) || d.Policy(Check{ID: "mail", Level: Warn}) || !d.Policy(Check{ID: "phone-1", Level: Warn}) {
		t.Fatal("policy")
	}
	st.s.Alerts.Warnings = true
	if !d.Policy(Check{ID: "mail", Level: Warn}) {
		t.Fatal("warnings on")
	}
	st.s.Alerts.Enabled = false
	if d.Policy(Check{ID: "trunk-a", Level: Bad}) || d.PhoneAlerts() {
		t.Fatal("off")
	}
}
