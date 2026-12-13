package thunderphone

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/gorick1/Sip/internal/store"
)

// ErrDraft means the agent has changes that aren't published; SipDeck leaves
// it alone rather than deploy someone's half-finished edits.
var ErrDraft = errors.New("the agent has unpublished changes")

// Transfer is one entry SipDeck manages in an agent's transfer list.
type Transfer struct{ Name, Number string }

var reManaged = regexp.MustCompile(`^sip:[0-9]+@` + regexp.QuoteMeta(store.TransferHost) + `$`)

// Want lists what the assistant may transfer to: each ticked extension, ring
// group or other assistant that exists, by exact number, sorted by number.
func Want(st *store.State, a *store.Assistant) []Transfer {
	var out []Transfer
	seen := map[string]bool{}
	add := func(name, number string) {
		if seen[number] || number == a.Number {
			return
		}
		seen[number] = true
		if name == "" {
			name = "Extension " + number
		}
		out = append(out, Transfer{Name: name, Number: "sip:" + number + "@" + store.TransferHost})
	}
	for _, id := range a.Reach {
		switch {
		case findExt(st, id) != nil:
			e := findExt(st, id)
			n := e.Name
			if n == "" {
				n = "Extension " + e.Number
			}
			add(n, e.Number)
		default:
			for _, g := range st.RingGroups {
				if g.ID == id {
					add(g.Name, g.Number)
				}
			}
			if o := st.Assistant(id); o != nil {
				add(o.Name, o.Number)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	// Names are unique on an agent, ignoring case.
	names := map[string]bool{}
	for i := range out {
		n := out[i].Name
		if names[strings.ToLower(n)] {
			n += " " + strings.TrimSuffix(strings.TrimPrefix(out[i].Number, "sip:"), "@"+store.TransferHost)
		}
		names[strings.ToLower(n)] = true
		out[i].Name = n
	}
	return out
}

func findExt(st *store.State, id string) *store.Extension {
	for i := range st.Extensions {
		if st.Extensions[i].ID == id {
			return &st.Extensions[i]
		}
	}
	return nil
}

// Setup gives the agent a SipDeck endpoint with a password SipDeck knows: it
// reuses the agent's endpoint named SipDeck (rotating its password) or makes
// one. Other endpoints are never touched.
func Setup(ctx context.Context, c *Client, agentID int) (Endpoint, error) {
	eps, err := c.Endpoints(ctx)
	if err != nil {
		return Endpoint{}, err
	}
	for _, e := range eps {
		if e.AgentID == agentID && e.Name == EndpointName && e.Auth == "digest" && e.Status == "active" {
			return c.RotatePassword(ctx, e.ID)
		}
	}
	return c.CreateEndpoint(ctx, agentID)
}

func clipTo(name string, n int) string {
	if r := []rune(name); len(r) > n {
		return string(r[:n])
	}
	return name
}

func clip(name string) string { return clipTo(name, 60) }

// Sync makes the SipDeck entries in the agent's transfer list match want and
// deploys. Every other entry is sent back byte for byte. Nothing is written
// when the list is already right, or when the agent has unpublished changes
// (ErrDraft).
func Sync(ctx context.Context, c *Client, agentID int, want []Transfer) (bool, error) {
	changed, err := syncOnce(ctx, c, agentID, want)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == 409 { // someone changed the agent since we read it: read again
		return syncOnce(ctx, c, agentID, want)
	}
	return changed, err
}

func syncOnce(ctx context.Context, c *Client, agentID int, want []Transfer) (changed bool, err error) {
	a, err := c.Agent(ctx, agentID)
	if err != nil {
		return false, err
	}
	if a.HasDraft {
		return false, ErrDraft
	}
	type entry struct {
		Name   string `json:"name"`
		Number string `json:"number"`
	}
	var kept []json.RawMessage
	keptNames := map[string]bool{}
	cur := map[string]entry{} // managed entries now on the agent
	var curOrder []json.RawMessage
	for _, raw := range a.Transfers {
		var e entry
		if json.Unmarshal(raw, &e) == nil && reManaged.MatchString(e.Number) {
			cur[e.Number] = e
			curOrder = append(curOrder, raw)
			continue
		}
		kept = append(kept, raw)
		keptNames[strings.ToLower(e.Name)] = true
	}
	// Wanted entries, renamed where a kept entry already has the name.
	wanted := map[string]string{}
	for _, w := range want {
		n := w.Name
		if keptNames[strings.ToLower(n)] {
			n = clipTo(strings.TrimSpace(n), 48) + " (SipDeck)"
		}
		wanted[w.Number] = clip(n)
	}
	same := len(cur) == len(wanted)
	for num, name := range wanted {
		if e, ok := cur[num]; !ok || e.Name != name {
			same = false
		}
	}
	if same {
		return false, nil
	}
	var list []json.RawMessage
	list = append(list, kept...)
	have := map[string]bool{}
	for _, raw := range curOrder {
		var e entry
		json.Unmarshal(raw, &e)
		if n, ok := wanted[e.Number]; ok && n == e.Name {
			list = append(list, raw)
			have[e.Number] = true
		}
	}
	for _, w := range want {
		if have[w.Number] {
			continue
		}
		b, _ := json.Marshal(entry{Name: wanted[w.Number], Number: w.Number})
		list = append(list, b)
	}
	if len(list) > 50 {
		return false, errors.New("the agent would have " + strconv.Itoa(len(list)) + " transfer entries (50 at most)")
	}
	if err := c.SetTransfers(ctx, a, list); err != nil {
		return false, err
	}
	return true, nil
}
