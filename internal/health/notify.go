package health

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Destinations delivers alerts where AlertSettings says.
type Destinations struct {
	Store Reader
	Host  string // this box's name, for the message text
	// Notify calls a Home Assistant notification service (ha.Notify).
	Notify func(ctx context.Context, base, token, service, title, message, tag string) error
	// Email sends a plain-text message with the mail server settings.
	Email func(ctx context.Context, m store.MailSettings, to, subject, body string) error
	// Webhook posts JSON; nil uses a plain HTTP POST.
	Webhook func(ctx context.Context, url string, body map[string]any) error
	// HABase returns the Home Assistant address (ha.BaseURL).
	HABase func(store.Settings) string
}

// Policy decides whether a check may alert now (alerts on, warnings wanted).
func (d *Destinations) Policy(c Check) bool {
	var a store.AlertSettings
	d.Store.Read(func(s *store.State) { a = s.Alerts })
	if !a.Enabled {
		return false
	}
	return c.Level == Bad || (c.Level == Warn && a.Warnings) || (strings.HasPrefix(c.ID, "phone-") && a.PhonesOffline)
}

// PhoneAlerts reports whether offline desk phones should alert.
func (d *Destinations) PhoneAlerts() bool {
	on := false
	d.Store.Read(func(s *store.State) { on = s.Alerts.Enabled && s.Alerts.PhonesOffline })
	return on
}

// Text is the title and body people see.
func Text(a Alert) (title, body string) {
	switch {
	case a.Test:
		return "SipDeck test alert", a.Detail
	case a.Recovered:
		return "✅ " + a.Title + " is OK again", "Fixed: " + a.Detail
	case a.Level == Bad:
		return "⚠️ " + a.Title, a.Detail
	}
	return "⚠ " + a.Title, a.Detail
}

// Deliver sends the alert to every configured destination.
func (d *Destinations) Deliver(ctx context.Context, a Alert) (sent, errs []string) {
	var al store.AlertSettings
	var set store.Settings
	var mail store.MailSettings
	d.Store.Read(func(s *store.State) { al, set, mail = s.Alerts, s.Settings, s.Mail })
	if !al.Enabled && !a.Test {
		return nil, nil
	}
	title, body := Text(a)
	if d.Host != "" {
		body += "\n\n— SipDeck on " + d.Host
	}
	fail := func(where string, err error) { errs = append(errs, where+": "+err.Error()) }
	if al.Webhook && set.HAWebhookURL != "" {
		ev := map[string]any{"event": "health", "check": a.Check, "title": a.Title, "level": string(a.Level),
			"detail": a.Detail, "recovered": a.Recovered, "test": a.Test, "time": a.Time.Format(time.RFC3339)}
		post := d.Webhook
		if post == nil {
			post = postJSON
		}
		if err := post(ctx, set.HAWebhookURL, ev); err != nil {
			fail("Home Assistant webhook", err)
		} else {
			sent = append(sent, "Home Assistant webhook")
		}
	}
	if al.Notify != "" && d.Notify != nil {
		base := ""
		if d.HABase != nil {
			base = d.HABase(set)
		}
		// Same tag for a problem and its recovery: the recovery replaces
		// the problem on the phone instead of piling up.
		if err := d.Notify(ctx, base, set.HAToken, al.Notify, title, body, "sipdeck-"+a.Check); err != nil {
			fail("Home Assistant notification", err)
		} else {
			sent = append(sent, "Home Assistant notification")
		}
	}
	if al.Email != "" && d.Email != nil {
		if err := d.Email(ctx, mail, al.Email, title, body); err != nil {
			fail("e-mail", err)
		} else {
			sent = append(sent, "e-mail")
		}
	}
	if len(sent) == 0 && len(errs) == 0 && a.Test {
		errs = append(errs, "no destination is set up: choose a Home Assistant notification, the webhook or an e-mail address")
	}
	return sent, errs
}

// PostJSON posts a JSON body to a webhook address.
func PostJSON(ctx context.Context, url string, body map[string]any) error {
	return postJSON(ctx, url, body)
}

var webhookClient = &http.Client{Timeout: 8 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func postJSON(ctx context.Context, url string, body map[string]any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := webhookClient.Do(req)
	if err != nil {
		return fmt.Errorf("couldn't reach it")
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("answered %d", resp.StatusCode)
	}
	return nil
}
