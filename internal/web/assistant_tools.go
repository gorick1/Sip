package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/aitools"
	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/thunderphone"
)

// AI tools: the tick-boxes live on the assistant (PUT /api/assistants/<id>).
// These routes make its token, say how to set the tools up, and, with a
// ThunderPhone key, add them to the agent after the page has asked.

const (
	msgToolsNeedTunnel = "Tools need Reach from the internet. Set it up under Connections."
	msgToolsDraft      = "Your agent has changes that aren't published. Publish or discard them in ThunderPhone, then try again."
	msgToolsNotPub     = "SipDeck added the tools to your agent but couldn't publish it. Publish it in ThunderPhone."
)

// cleanTools keeps the known tools once each, in the order the page shows them.
func cleanTools(in []string) []string {
	var out []string
	for _, name := range store.AssistantTools {
		for _, t := range in {
			if t == name {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

// toolBase is https://<tunnel hostname>, or "" while the tunnel is off.
func toolBase(st *store.State) string {
	if st.Tunnel == nil || !st.Tunnel.Enabled || st.Tunnel.Hostname == "" {
		return ""
	}
	return "https://" + st.Tunnel.Hostname
}

func (s *Server) assistantToolRoutes() {
	a := s.authed
	s.mux.HandleFunc("POST /api/assistants/{id}/tool-token", a(s.handleToolToken))
	s.mux.HandleFunc("GET /api/assistants/{id}/tool-setup", a(s.handleToolSetup))
	s.mux.HandleFunc("POST /api/assistants/{id}/tools-to-thunderphone", a(s.handleToolsToThunderPhone))
}

// handleToolToken makes a new token. It is in the answer once; only its hash
// is kept. Tools SipDeck already added in ThunderPhone get the new token too.
func (s *Server) handleToolToken(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	if !store.ValidID(id) {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	token, hash := aitools.NewToken()
	now := time.Now()
	var integrations map[string]string
	err := s.Store.Update(false, func(st *store.State) error {
		a := st.Assistant(id)
		if a == nil {
			return errNotFound
		}
		a.ToolTokenHash, a.ToolTokenAt = hash, &now
		integrations = a.Integrations
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	out := map[string]any{"token": token, "made_at": now}
	if key := s.tpKey(); key != "" && len(integrations) > 0 {
		ctx, cancel := withTimeout(r, 30*time.Second)
		defer cancel()
		c := thunderphone.New(key)
		failed := false
		s.tpSync.Lock()
		defer s.tpSync.Unlock()
		for _, intID := range integrations {
			if err := c.SetIntegrationHeaders(ctx, intID, []thunderphone.Header{{Key: thunderphone.TokenHeader, Value: token}}); err != nil {
				failed = true
			}
		}
		if failed {
			out["warning"] = "SipDeck couldn't put the new token into its tools in ThunderPhone. Press Add these tools in ThunderPhone to try again."
		}
	}
	jsonOut(w, http.StatusOK, out)
}

type toolSetupView struct {
	Name        string         `json:"name"`
	Label       string         `json:"label"`
	URL         string         `json:"url"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"schema"`
}

// handleToolSetup lists, for each ticked tool, what to put in ThunderPhone by hand.
func (s *Server) handleToolSetup(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	var a store.Assistant
	var base string
	found := false
	s.Store.Read(func(st *store.State) {
		if p := st.Assistant(id); p != nil {
			a, found = *p, true
		}
		base = toolBase(st)
	})
	if !found {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	out := map[string]any{"header": thunderphone.TokenHeader, "tunnel_on": base != ""}
	tools := []toolSetupView{}
	for _, t := range thunderphone.Tools {
		if !a.HasTool(t.Name) {
			continue
		}
		v := toolSetupView{Name: t.Name, Label: t.Label, Description: t.Description, Schema: t.Spec()}
		if base != "" {
			v.URL = base + "/tools/" + t.Name
		}
		tools = append(tools, v)
	}
	out["tools"] = tools
	if base == "" {
		out["reason"] = msgToolsNeedTunnel
	}
	jsonOut(w, http.StatusOK, out)
}

func toolsMessage(err error) (int, string) {
	switch {
	case errors.Is(err, thunderphone.ErrAuth):
		return http.StatusBadGateway, thunderphone.ErrAuth.Error()
	case errors.Is(err, thunderphone.ErrDraft):
		return http.StatusConflict, msgToolsDraft
	case errors.Is(err, thunderphone.ErrNotPublished):
		return http.StatusBadGateway, msgToolsNotPub
	}
	return http.StatusBadGateway, "Couldn't update ThunderPhone: " + strings.TrimRight(err.Error(), ". ") + "."
}

// handleToolsToThunderPhone makes or updates SipDeck's tools on the agent. The
// page makes a fresh token just before and sends it here, so SipDeck never
// has to keep the token itself.
func (s *Server) handleToolsToThunderPhone(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	var req struct {
		Token string `json:"token"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	var a store.Assistant
	var key, base string
	found := false
	s.Store.Read(func(st *store.State) {
		if p := st.Assistant(id); p != nil {
			a, found = *p, true
		}
		key, base = st.ThunderPhoneKey(), toolBase(st)
	})
	switch {
	case !found:
		jsonErr(w, http.StatusNotFound, "not found")
		return
	case a.Provider != "thunderphone" || a.AgentID == 0:
		jsonErr(w, http.StatusBadRequest, "Only ThunderPhone assistants can have tools added there.")
		return
	case key == "":
		jsonErr(w, http.StatusBadRequest, "Add your ThunderPhone key under Connections first.")
		return
	}
	ticked := cleanTools(a.Tools)
	if len(ticked) > 0 {
		if base == "" {
			jsonErr(w, http.StatusUnprocessableEntity, msgToolsNeedTunnel)
			return
		}
		if a.ToolTokenHash == "" || aitools.HashToken(strings.TrimSpace(req.Token)) != a.ToolTokenHash {
			jsonErr(w, http.StatusUnprocessableEntity, "That token isn't the current one. Make a new token and try again.")
			return
		}
	}
	s.tpSync.Lock() // never alongside a transfer-list update of the same agent
	defer s.tpSync.Unlock()
	ctx, cancel := withTimeout(r, 90*time.Second)
	defer cancel()
	c := thunderphone.New(key)
	ids, err := thunderphone.AddTools(ctx, c, a.AgentID, ticked, base, strings.TrimSpace(req.Token), a.Integrations)
	// Keep what was made even when publishing failed, so nothing is made twice.
	if len(ids) > 0 {
		s.Store.Update(false, func(st *store.State) error {
			if p := st.Assistant(id); p != nil {
				p.Integrations = ids
			}
			return nil
		})
	}
	if err != nil {
		status, msg := toolsMessage(err)
		jsonErr(w, status, msg)
		return
	}
	out := map[string]any{"ok": true, "added": toolLabels(ticked)}
	if len(ticked) > 0 {
		out["warning"] = s.saveWebhookSecret(ctx, c)
	}
	jsonOut(w, http.StatusOK, out)
}

func toolLabels(names []string) []string {
	out := []string{}
	for _, n := range names {
		if t, ok := thunderphone.FindTool(n); ok {
			out = append(out, t.Label)
		}
	}
	return out
}

// saveWebhookSecret fetches the secret that signs tool calls, so SipDeck can
// check them. It returns a plain warning when that didn't work.
func (s *Server) saveWebhookSecret(ctx context.Context, c *thunderphone.Client) string {
	secret, err := c.WebhookSecret(ctx)
	if err != nil || secret == "" {
		return "The tools were added, but SipDeck couldn't read ThunderPhone's signing secret, so it only checks the token for now."
	}
	err = s.Store.Update(false, func(st *store.State) error {
		if st.ThunderPhone != nil {
			st.ThunderPhone.WebhookSecret = secret
		}
		return nil
	})
	if err != nil {
		return "The tools were added, but SipDeck couldn't save ThunderPhone's signing secret."
	}
	return ""
}
