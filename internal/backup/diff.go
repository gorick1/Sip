package backup

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/gorick1/Sip/internal/store"
)

// Change is one difference between two configurations.
type Change struct {
	Section string        `json:"section"`
	Item    string        `json:"item,omitempty"`
	Kind    string        `json:"kind"` // added|removed|changed
	Fields  []FieldChange `json:"fields,omitempty"`
}

// FieldChange is one changed setting. Secrets show as "(hidden)".
type FieldChange struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// Sections that are not compared: runtime data or kept on rollback.
var skipSections = map[string]bool{"version": true, "dirty": true, "applied_at": true, "emergency_until": true, "users": true, "discovered": true,
	"screen_log": true, "wakeup_calls": true, "provisioning": true, "contacts": true, "screen_list": true, "media": true, "pictures": true,
	"backup": true, "setup_windows": true, "phone_admin": true, "mail": true, "sip_guard": true, "alerts": true, "thunderphone": true, "tunnel": true, "texting": true}

var sectionNames = map[string]string{
	"settings": "Settings", "extensions": "People & rooms", "mailboxes": "Shared mailboxes", "assistants": "AI assistants", "ring_groups": "Ring groups", "phones": "Phones",
	"key_profiles": "Phone buttons", "setting_profiles": "Saved phone settings", "trunks": "Phone lines",
	"outbound_routes": "Outgoing calls", "inbound_routes": "Incoming calls", "ivrs": "Call menus",
	"page_groups": "Page groups", "ha_actions": "Home Assistant buttons", "screening": "Spam screening",
	"doorbells": "Doorbells", "time_rules": "Schedules", "feature_codes": "Star codes",
	"moh_classes": "Hold music", "wakeup": "Wake-up calls", "speech": "Voices",
}

func secretKey(k string) bool {
	k = strings.ToLower(k)
	for _, s := range []string{"secret", "password", "token", "pin", "hash", "key", "pass"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

func show(v any) string {
	switch x := v.(type) {
	case nil:
		return "—"
	case string:
		if x == "" {
			return "—"
		}
		if len(x) > 80 {
			return x[:80] + "…"
		}
		return x
	case bool:
		if x {
			return "on"
		}
		return "off"
	case float64:
		return fmt.Sprint(x)
	case []any:
		parts := []string{}
		for _, e := range x {
			switch e.(type) {
			case map[string]any, []any:
				return fmt.Sprintf("%d items", len(x))
			}
			parts = append(parts, show(e))
		}
		s := strings.Join(parts, ", ")
		if s == "" {
			return "—"
		}
		return show(s)
	default:
		return "(changed)"
	}
}

func eq(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func fieldDiff(a, b map[string]any) []FieldChange {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	var out []FieldChange
	for _, k := range names {
		if eq(a[k], b[k]) || k == "file_used" || k == "integrations" || k == "tool_token_at" || k == "file_auth_ok" {
			continue
		}
		fc := FieldChange{Field: strings.ReplaceAll(k, "_", " "), From: show(a[k]), To: show(b[k])}
		if secretKey(k) {
			fc.From, fc.To = "(hidden)", "(hidden)"
		}
		out = append(out, fc)
	}
	return out
}

func label(m map[string]any) string {
	name, _ := m["name"].(string)
	for _, k := range []string{"number", "did", "code", "username"} {
		if v, ok := m[k].(string); ok && v != "" {
			if name != "" && name != v {
				return v + " · " + name
			}
			return v
		}
	}
	if name != "" {
		return name
	}
	if v, ok := m["mac"].(string); ok && v != "" {
		return v
	}
	id, _ := m["id"].(string)
	return id
}

// Diff lists what changes going from a to b.
func Diff(a, b *store.State) []Change {
	var am, bm map[string]any
	ja, _ := json.Marshal(configOnly(a))
	jb, _ := json.Marshal(configOnly(b))
	json.Unmarshal(ja, &am)
	json.Unmarshal(jb, &bm)
	keys := make([]string, 0, len(bm))
	for k := range bm {
		if !skipSections[k] {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return sectionNames[keys[i]] < sectionNames[keys[j]] })
	var out []Change
	for _, k := range keys {
		sec := sectionNames[k]
		if sec == "" {
			sec = strings.ReplaceAll(k, "_", " ")
		}
		av, bv := am[k], bm[k]
		if eq(av, bv) {
			continue
		}
		ao, aObj := av.(map[string]any)
		bo, bObj := bv.(map[string]any)
		if aObj || bObj {
			if f := fieldDiff(ao, bo); len(f) > 0 {
				out = append(out, Change{Section: sec, Kind: "changed", Fields: f})
			}
			continue
		}
		al, _ := av.([]any)
		bl, _ := bv.([]any)
		out = append(out, listDiff(sec, al, bl)...)
	}
	return out
}

func listDiff(sec string, a, b []any) []Change {
	byID := func(l []any) (map[string]map[string]any, []string) {
		m := map[string]map[string]any{}
		var order []string
		for i, e := range l {
			o, ok := e.(map[string]any)
			if !ok {
				continue
			}
			id, _ := o["id"].(string)
			if id == "" {
				id = fmt.Sprintf("#%d", i)
			}
			m[id] = o
			order = append(order, id)
		}
		return m, order
	}
	am, aorder := byID(a)
	bm, border := byID(b)
	var out []Change
	for _, id := range border {
		if old, ok := am[id]; !ok {
			out = append(out, Change{Section: sec, Item: label(bm[id]), Kind: "added"})
		} else if f := fieldDiff(old, bm[id]); len(f) > 0 {
			out = append(out, Change{Section: sec, Item: label(bm[id]), Kind: "changed", Fields: f})
		}
	}
	for _, id := range aorder {
		if _, ok := bm[id]; !ok {
			out = append(out, Change{Section: sec, Item: label(am[id]), Kind: "removed"})
		}
	}
	return out
}

// Summarize turns changes into one short line.
func Summarize(cs []Change) string {
	if len(cs) == 0 {
		return "No configuration changes"
	}
	var parts []string
	for i, c := range cs {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("and %d more", len(cs)-3))
			break
		}
		switch {
		case c.Item == "":
			parts = append(parts, c.Section+" changed")
		default:
			parts = append(parts, fmt.Sprintf("%s %s %s", strings.TrimSuffix(c.Section, "s"), c.Item, c.Kind))
		}
	}
	return strings.Join(parts, "; ")
}
