package thunderphone

import (
	"context"
	"errors"
	"sort"
)

// TokenHeader is the header every tool call carries SipDeck's token in.
const TokenHeader = "X-SipDeck-Token"

// Tool is one of SipDeck's AI tools as it is described to the model.
type Tool struct {
	Name        string
	Label       string
	Description string
	Parameters  map[string]any
}

func obj(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

func limit() map[string]any {
	return map[string]any{"type": "integer", "minimum": 1, "maximum": 10, "description": "How many to list (1 to 10). Defaults to 5."}
}

// Tools lists every tool, in the order the page shows them.
var Tools = []Tool{
	{"text_person", "Text a person", "Text a person who lives in the house. Use their name as saved in SipDeck. You can't text phone numbers.",
		obj(map[string]any{"person": str("The person's name, as saved in SipDeck."), "message": str("What to say, up to 500 characters.")}, "person", "message")},
	{"send_alert", "Send an alert", "Send an alert to the people in the house who get alerts.",
		obj(map[string]any{"message": str("What to say, up to 500 characters.")}, "message")},
	{"ring_room", "Ring a room and speak", "Ring a room's phone or a paging group in the house and play a short spoken message.",
		obj(map[string]any{"room": str("The room or paging group's name, as saved in SipDeck."), "message": str("What to say, up to 300 characters.")}, "room", "message")},
	{"recent_calls", "Read recent calls", "List recent calls to the house: who called, when, and whether anyone answered.",
		obj(map[string]any{"limit": limit()})},
	{"recent_texts", "Read recent texts", "List recent texts to the house.",
		obj(map[string]any{"limit": limit()})},
}

// FindTool is the tool with this name.
func FindTool(name string) (Tool, bool) {
	for _, t := range Tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// Spec is the function description ThunderPhone's integrations take.
func (t Tool) Spec() map[string]any {
	return map[string]any{"type": "function", "function": map[string]any{
		"name": t.Name, "description": t.Description, "parameters": t.Parameters}}
}

// DisplayName is what SipDeck calls the tool in ThunderPhone.
func (t Tool) DisplayName() string { return "SipDeck: " + t.Label }

// Def is the tool as an integration, sent to base (https://host) with token.
// An empty token leaves the header's saved value alone.
func (t Tool) Def(base, token string) IntegrationDef {
	return IntegrationDef{DisplayName: t.DisplayName(), Spec: t.Spec(), EndpointURL: base + "/tools/" + t.Name,
		EndpointMethod: "POST", Headers: []Header{{Key: TokenHeader, Value: token}}}
}

// AddTools makes or updates one integration per ticked tool, attaches them to
// the agent and publishes it. SipDeck's tools that aren't ticked come off the
// agent; every other tool stays. ids is the tool name to integration id map
// SipDeck kept; the answer is that map with anything made now, even on an
// error, so nothing is made twice. An agent with unpublished changes is left
// alone (ErrDraft) before anything is made.
func AddTools(ctx context.Context, c *Client, agentID int, ticked []string, base, token string, ids map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range ids {
		out[k] = v
	}
	var err error
	for try := 0; try < 2; try++ {
		err = addToolsOnce(ctx, c, agentID, ticked, base, token, out)
		var ae *APIError
		if !(errors.As(err, &ae) && ae.Status == 409) { // someone changed the agent since we read it: read again once
			break
		}
	}
	return out, err
}

func addToolsOnce(ctx context.Context, c *Client, agentID int, ticked []string, base, token string, ids map[string]string) error {
	a, err := c.Agent(ctx, agentID)
	if err != nil {
		return err
	}
	if a.HasDraft {
		return ErrDraft
	}
	var want []string
	for _, name := range ticked {
		t, ok := FindTool(name)
		if !ok {
			continue
		}
		id := ids[name]
		if id != "" {
			if err := c.UpdateIntegration(ctx, id, t.Def(base, token)); err != nil {
				var ae *APIError
				if !errors.As(err, &ae) || ae.Status != 404 {
					return err
				}
				id = "" // gone in ThunderPhone: make it again
			}
		}
		if id == "" {
			nid, err := c.CreateIntegration(ctx, t.Def(base, token))
			if err != nil {
				return err
			}
			ids[name] = nid
		}
		want = append(want, ids[name])
	}
	var ours []string
	for _, id := range ids {
		ours = append(ours, id)
	}
	sort.Strings(ours)
	return c.SetIntegrations(ctx, a, ours, want)
}

// RemoveTools takes SipDeck's tools (ids) off the agent and publishes. An
// agent with unpublished changes is left alone (ErrDraft).
func RemoveTools(ctx context.Context, c *Client, agentID int, ids []string) error {
	a, err := c.Agent(ctx, agentID)
	if err != nil {
		return err
	}
	if a.HasDraft {
		return ErrDraft
	}
	return c.SetIntegrations(ctx, a, ids, nil)
}
