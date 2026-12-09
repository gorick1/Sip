// Package ha talks to Home Assistant: it fires the webhooks behind phone
// buttons and, when given a token, creates the matching automations.
package ha

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

var client = &http.Client{
	Timeout: 6 * time.Second,
	// Never follow redirects: a webhook URL must not bounce us elsewhere.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// BaseURL is the Home Assistant address: the configured one, or the scheme
// and host of the older event-webhook setting.
func BaseURL(s store.Settings) string {
	if s.HAURL != "" {
		return strings.TrimRight(s.HAURL, "/")
	}
	if s.HAWebhookURL != "" {
		if u, err := url.Parse(s.HAWebhookURL); err == nil && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	return ""
}

// WebhookURL is where a button's webhook lives.
func WebhookURL(base, id string) string { return base + "/api/webhook/" + id }

// Fire posts a JSON body to a Home Assistant webhook and waits for the answer.
func Fire(ctx context.Context, base, webhookID string, body map[string]any) error {
	if base == "" {
		return errors.New("Home Assistant address is not set (Settings → Home Assistant)")
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, WebhookURL(base, webhookID), bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach Home Assistant: %s", shortErr(err))
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	// HA answers 200 whether or not an automation uses the webhook.
	if resp.StatusCode >= 300 {
		return fmt.Errorf("Home Assistant answered %d", resp.StatusCode)
	}
	return nil
}

func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 {
		s = s[i+2:]
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

// AutomationID is the id SipDeck uses for a button's automation in HA, so
// pushing again updates it instead of making a copy.
func AutomationID(a store.HAAction) string { return "sipdeck_" + a.ID }

// Automation is the automation config for a button.
func Automation(a store.HAAction) map[string]any {
	actions := []any{}
	if a.Service != "" {
		act := map[string]any{"action": a.Service}
		if a.EntityID != "" {
			act["target"] = map[string]any{"entity_id": strings.Split(a.EntityID, ",")}
		}
		actions = append(actions, act)
	}
	return map[string]any{
		"id":          AutomationID(a),
		"alias":       "Phone button: " + a.Name,
		"description": "Runs when someone presses the “" + a.Name + "” key on a phone. Made by SipDeck.",
		"mode":        "single",
		"triggers": []any{map[string]any{
			"trigger":         "webhook",
			"webhook_id":      a.WebhookID,
			"allowed_methods": []string{"POST", "GET"},
			"local_only":      true,
		}},
		"conditions": []any{},
		"actions":    actions,
	}
}

// YAML renders the automation for pasting into Home Assistant's YAML editor.
// Every value has already been validated to a plain character set.
func YAML(a store.HAAction) string {
	var b strings.Builder
	fmt.Fprintf(&b, "alias: \"Phone button: %s\"\n", a.Name)
	fmt.Fprintf(&b, "description: \"Runs when the %s key is pressed on a phone. Made by SipDeck.\"\n", a.Name)
	b.WriteString("mode: single\ntriggers:\n  - trigger: webhook\n")
	fmt.Fprintf(&b, "    webhook_id: %s\n", a.WebhookID)
	b.WriteString("    allowed_methods:\n      - POST\n      - GET\n    local_only: true\nconditions: []\nactions:\n")
	if a.Service == "" {
		b.WriteString("  # Add what should happen. The phone's extension is in\n")
		b.WriteString("  # {{ trigger.query.extension }} (Yealink URL key) or {{ trigger.json.extension }}.\n")
		b.WriteString("  - action: persistent_notification.create\n    data:\n")
		fmt.Fprintf(&b, "      message: \"%s pressed on extension {{ trigger.query.extension | default(trigger.json.extension) }}\"\n", a.Name)
		return b.String()
	}
	fmt.Fprintf(&b, "  - action: %s\n", a.Service)
	if a.EntityID != "" {
		b.WriteString("    target:\n      entity_id:\n")
		for _, e := range strings.Split(a.EntityID, ",") {
			fmt.Fprintf(&b, "        - %s\n", e)
		}
	}
	return b.String()
}

// call makes an authenticated Home Assistant REST call.
func call(ctx context.Context, base, token, method, path string, body any, out any) error {
	if base == "" || token == "" {
		return errors.New("add the Home Assistant address and an access token in Settings first")
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach Home Assistant: %s", shortErr(err))
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return errors.New("Home Assistant refused the access token")
	case resp.StatusCode >= 300:
		return fmt.Errorf("Home Assistant answered %d", resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
	}
	return nil
}

// PushAutomation creates or updates the button's automation in Home Assistant.
func PushAutomation(ctx context.Context, base, token string, a store.HAAction) error {
	return call(ctx, base, token, http.MethodPost, "/api/config/automation/config/"+AutomationID(a), Automation(a), nil)
}

// Check verifies the address and token.
func Check(ctx context.Context, base, token string) error {
	return call(ctx, base, token, http.MethodGet, "/api/", nil, nil)
}

// Entity is a Home Assistant entity, for pickers.
type Entity struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Entities lists entities (lights, switches, scripts…) for the button editor.
func Entities(ctx context.Context, base, token string) ([]Entity, error) {
	var states []struct {
		EntityID   string         `json:"entity_id"`
		Attributes map[string]any `json:"attributes"`
	}
	if err := call(ctx, base, token, http.MethodGet, "/api/states", nil, &states); err != nil {
		return nil, err
	}
	out := make([]Entity, 0, len(states))
	for _, s := range states {
		name, _ := s.Attributes["friendly_name"].(string)
		if len(name) > 80 {
			name = name[:80]
		}
		out = append(out, Entity{ID: s.EntityID, Name: name})
	}
	return out, nil
}

// Imported is a webhook-triggered automation found in Home Assistant.
type Imported struct {
	Name       string `json:"name"`
	WebhookID  string `json:"webhook_id"`
	Automation string `json:"automation"` // entity id
}

// WebhookAutomations finds existing automations triggered by a webhook, so
// they can become phone buttons without rebuilding them.
func WebhookAutomations(ctx context.Context, base, token string) ([]Imported, error) {
	var states []struct {
		EntityID   string         `json:"entity_id"`
		Attributes map[string]any `json:"attributes"`
	}
	if err := call(ctx, base, token, http.MethodGet, "/api/states", nil, &states); err != nil {
		return nil, err
	}
	var out []Imported
	for _, s := range states {
		if !strings.HasPrefix(s.EntityID, "automation.") {
			continue
		}
		id, _ := s.Attributes["id"].(string)
		if id == "" || len(id) > 100 || strings.ContainsAny(id, "/?#") {
			continue // automations made in YAML without an id can't be read
		}
		var cfg map[string]any
		if call(ctx, base, token, http.MethodGet, "/api/config/automation/config/"+url.PathEscape(id), nil, &cfg) != nil {
			continue
		}
		name, _ := cfg["alias"].(string)
		for _, key := range []string{"triggers", "trigger"} {
			list, _ := cfg[key].([]any)
			for _, t := range list {
				m, _ := t.(map[string]any)
				kind, _ := m["trigger"].(string)
				if kind == "" {
					kind, _ = m["platform"].(string)
				}
				if wid, _ := m["webhook_id"].(string); kind == "webhook" && wid != "" {
					out = append(out, Imported{Name: name, WebhookID: wid, Automation: s.EntityID})
				}
			}
		}
	}
	return out, nil
}

// Notify sends a message through a Home Assistant service: a notify
// service (e.g. notify.mobile_app_iphone, a push to the companion app) or
// persistent_notification.create (a card in Home Assistant itself).
// tag lets a later message replace this one on the phone.
func Notify(ctx context.Context, base, token, service, title, message, tag string) error {
	domain, svc, ok := strings.Cut(service, ".")
	if !ok || (domain != "notify" && service != "persistent_notification.create") {
		return errors.New("bad notification service")
	}
	body := map[string]any{"title": title, "message": message}
	if domain == "notify" && tag != "" {
		body["data"] = map[string]any{"tag": tag, "group": "sipdeck"}
	}
	if domain == "persistent_notification" && tag != "" {
		body["notification_id"] = tag
	}
	return call(ctx, base, token, http.MethodPost, "/api/services/"+domain+"/"+svc, body, nil)
}

// NotifyServices lists Home Assistant's notification services, for the
// alert settings picker.
func NotifyServices(ctx context.Context, base, token string) ([]string, error) {
	var doms []struct {
		Domain   string                     `json:"domain"`
		Services map[string]json.RawMessage `json:"services"`
	}
	if err := call(ctx, base, token, http.MethodGet, "/api/services", nil, &doms); err != nil {
		return nil, err
	}
	out := []string{"persistent_notification.create"}
	for _, d := range doms {
		if d.Domain != "notify" {
			continue
		}
		for name := range d.Services {
			if name != "persistent_notification" && name != "send_message" {
				out = append(out, "notify."+name)
			}
		}
	}
	sort.Strings(out[1:])
	return out, nil
}
