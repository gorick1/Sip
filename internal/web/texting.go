package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/texting"
)

// Texting: settings for the numbers that get texts, the Messages page, and
// the one way to send. There is no route that sends to a number the caller
// names: a send names a person or a conversation.

const statusCache = 10 * time.Minute

type textStatus struct {
	At  time.Time
	Out numberStatusView
}

type numberStatusView struct {
	Number  string `json:"number"`
	CanText bool   `json:"can_text"`
	Kind    string `json:"kind,omitempty"`
	Detail  string `json:"detail,omitempty"`
	FixURL  string `json:"fix_url,omitempty"`
	Error   string `json:"error,omitempty"`
}

func (s *Server) textingRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/texting", a(s.handleTextingGet))
	s.mux.HandleFunc("PUT /api/texting", a(s.handleTextingPut))
	s.mux.HandleFunc("DELETE /api/texting/key", a(s.handleTextingKeyDelete))
	s.mux.HandleFunc("GET /api/messages", a(s.handleMessages))
	s.mux.HandleFunc("GET /api/messages/{conv}", a(s.handleThread))
	s.mux.HandleFunc("POST /api/messages/{conv}/reply", a(s.handleReply))
	s.mux.HandleFunc("POST /api/messages/new", a(s.handleNewText))
}

// prepareTexts keeps the texting fields of a person honest on save: the cell
// is normalised, and what only SipDeck sets (STOP, the first-text line, when
// they agreed) can't be set from outside.
func prepareTexts(e, old *store.Extension) error {
	e.Cell = strings.TrimSpace(e.Cell)
	if e.Cell != "" {
		n, ok := store.NormalizeNumber(e.Cell)
		if !ok {
			return &store.ValidationError{Msg: "The cell number doesn't look right. Use something like (555) 555-0123."}
		}
		e.Cell = n
	}
	e.TextsStopped, e.TextsIntroduced, e.TextsAgreedAt = false, false, nil
	if old != nil {
		e.TextsStopped, e.TextsIntroduced, e.TextsAgreedAt = old.TextsStopped, old.TextsIntroduced, old.TextsAgreedAt
		if old.Cell != e.Cell { // a new number starts clean, and its owner has to agree again
			e.TextsStopped, e.TextsIntroduced, e.TextsAgreedAt = false, false, nil
			if old.Cell != "" && e.Cell != "" {
				e.TextsAgreed = false
			}
		}
	}
	switch {
	case !e.TextsAgreed:
		e.TextsAgreedAt = nil
	case e.TextsAgreedAt == nil:
		now := time.Now().UTC()
		e.TextsAgreedAt = &now
	}
	return nil
}

type textingView struct {
	Enabled     bool               `json:"enabled"`
	Provider    string             `json:"provider"`
	APIKey      string             `json:"api_key"`    // masked
	PublicKey   string             `json:"public_key"` // masked
	Numbers     []store.TextNumber `json:"numbers"`
	WebhookURL  string             `json:"webhook_url"`
	TunnelReady bool               `json:"tunnel_ready"`
	Status      []numberStatusView `json:"status"`
}

func (s *Server) textingView(ctx context.Context, withStatus bool) textingView {
	var t store.Texting
	var host string
	var tunnelOn bool
	s.Store.Read(func(st *store.State) {
		if st.Texting != nil {
			t = *st.Texting
			t.Numbers = append([]store.TextNumber(nil), t.Numbers...)
		}
		if st.Tunnel != nil {
			host, tunnelOn = st.Tunnel.Hostname, st.Tunnel.Enabled
		}
	})
	v := textingView{Enabled: t.Enabled, Provider: "telnyx", Numbers: t.Numbers, Status: []numberStatusView{}}
	if v.Numbers == nil {
		v.Numbers = []store.TextNumber{}
	}
	for i := range v.Numbers {
		if v.Numbers[i].Forward == nil {
			v.Numbers[i].Forward = []string{}
		}
	}
	if t.APIKey != "" {
		v.APIKey = Mask
	}
	if t.PublicKey != "" {
		v.PublicKey = Mask
	}
	v.TunnelReady = tunnelOn && host != ""
	if v.TunnelReady {
		v.WebhookURL = "https://" + host + "/hooks/texts/telnyx"
	}
	if withStatus && t.Enabled && s.Texting != nil {
		for _, n := range t.Numbers {
			v.Status = append(v.Status, s.numberStatus(ctx, n.Number))
		}
	}
	return v
}

// numberStatus asks the phone company, at most once in ten minutes a number.
func (s *Server) numberStatus(ctx context.Context, number string) numberStatusView {
	s.textMu.Lock()
	c, ok := s.textStat[number]
	s.textMu.Unlock()
	if ok && time.Since(c.At) < statusCache {
		return c.Out
	}
	out := numberStatusView{Number: number}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	st, err := s.Texting.P.NumberStatus(cctx, number)
	if err != nil {
		out.Error = "Couldn't check this number: " + err.Error() + "."
	} else {
		out.CanText, out.Kind, out.Detail, out.FixURL = st.CanText, st.Kind, st.Detail, st.FixURL
	}
	s.textMu.Lock()
	if s.textStat == nil {
		s.textStat = map[string]textStatus{}
	}
	s.textStat[number] = textStatus{At: time.Now(), Out: out}
	s.textMu.Unlock()
	return out
}

func (s *Server) forgetTextStatus() {
	s.textMu.Lock()
	s.textStat = nil
	s.textMu.Unlock()
}

func (s *Server) handleTextingGet(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	jsonOut(w, http.StatusOK, s.textingView(r.Context(), r.URL.Query().Get("status") != "0"))
}

func (s *Server) handleTextingPut(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Enabled   bool   `json:"enabled"`
		APIKey    string `json:"api_key"`
		PublicKey string `json:"public_key"`
		Numbers   []struct {
			Number  string   `json:"number"`
			Name    string   `json:"name"`
			Forward []string `json:"forward"`
		} `json:"numbers"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	err := s.Store.Update(false, func(st *store.State) error {
		cur := store.Texting{}
		if st.Texting != nil {
			cur = *st.Texting
		}
		key, pub := strings.TrimSpace(in.APIKey), strings.TrimSpace(in.PublicKey)
		if key == Mask {
			key = cur.APIKey
		}
		if pub == Mask {
			pub = cur.PublicKey
		}
		if !in.Enabled {
			key = "" // the key is kept only while texting is on
		}
		nums := []store.TextNumber{}
		for _, n := range in.Numbers {
			num, ok := store.NormalizeNumber(n.Number)
			if !ok {
				return &store.ValidationError{Msg: "The number " + strings.TrimSpace(n.Number) + " doesn't look right. Use something like (555) 555-0123."}
			}
			fwd := []string{}
			for _, id := range n.Forward {
				p := extByID(st, id)
				if p == nil {
					return &store.ValidationError{Msg: "A person to forward texts to isn't in SipDeck any more."}
				}
				if p.Cell == "" || !p.TextsAgreed {
					return &store.ValidationError{Msg: p.Name + " needs a cell number and agreement before they can get forwarded texts."}
				}
				fwd = append(fwd, id)
			}
			nums = append(nums, store.TextNumber{Number: num, Name: strings.TrimSpace(n.Name), Forward: fwd})
		}
		st.Texting = &store.Texting{Enabled: in.Enabled, Provider: "telnyx", APIKey: key, PublicKey: pub, Numbers: nums}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.forgetTextStatus()
	s.Log.Info("texting settings changed", "user", sess.Username, "enabled", in.Enabled)
	jsonOut(w, http.StatusOK, s.textingView(r.Context(), true))
}

func (s *Server) handleTextingKeyDelete(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	err := s.Store.Update(false, func(st *store.State) error {
		if st.Texting != nil {
			st.Texting.APIKey, st.Texting.Enabled = "", false
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.forgetTextStatus()
	s.Log.Info("telnyx key removed", "user", sess.Username)
	jsonOut(w, http.StatusOK, s.textingView(r.Context(), false))
}

func extByID(st *store.State, id string) *store.Extension {
	for i := range st.Extensions {
		if st.Extensions[i].ID == id {
			return &st.Extensions[i]
		}
	}
	return nil
}

// ---------------- Messages ----------------

type convView struct {
	Conv     string    `json:"conv"`
	House    string    `json:"house"`
	Other    string    `json:"other"`
	Name     string    `json:"name"`
	LastText string    `json:"last_text"`
	LastDir  string    `json:"last_dir"`
	LastAt   time.Time `json:"last_at"`
	Unread   int       `json:"unread"`
}

// nameOf is a person's name for a number, or "" when it isn't a saved cell.
func (s *Server) nameOf(st *store.State, other string) string {
	if p := texting.PersonByCell(st, other); p != nil {
		return p.Name
	}
	return ""
}

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	out := []convView{}
	if s.Texting != nil {
		convs := s.Texting.Msgs.Conversations()
		s.Store.Read(func(st *store.State) {
			for _, c := range convs {
				out = append(out, convView{Conv: c.Conv, House: c.House, Other: c.Other, Name: s.nameOf(st, c.Other),
					LastText: c.LastText, LastDir: c.LastDir, LastAt: c.LastAt, Unread: c.Unread})
			}
		})
	}
	jsonOut(w, http.StatusOK, out)
}

type threadMsg struct {
	ID     string    `json:"id"`
	Dir    string    `json:"dir"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
	Status string    `json:"status"`
}

func (s *Server) handleThread(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	conv := r.PathValue("conv")
	house, other, ok := texting.SplitConv(conv)
	if !ok || s.Texting == nil {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	msgs := s.Texting.Msgs.Thread(conv)
	if len(msgs) == 0 {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	s.Texting.Msgs.MarkRead(conv)
	out := struct {
		Conv      string      `json:"conv"`
		House     string      `json:"house"`
		Other     string      `json:"other"`
		Name      string      `json:"name"`
		CanReply  bool        `json:"can_reply"`
		ReplyNote string      `json:"reply_note,omitempty"`
		Messages  []threadMsg `json:"messages"`
	}{Conv: conv, House: house, Other: other, Messages: []threadMsg{}}
	for _, m := range msgs {
		out.Messages = append(out.Messages, threadMsg{ID: m.ID, Dir: m.Dir, Text: m.Text, At: m.At, Status: m.Status})
	}
	var ready, started, agreed, stopped bool
	s.Store.Read(func(st *store.State) {
		out.Name = s.nameOf(st, other)
		ready = st.TextingReady()
		if p := texting.PersonByCell(st, other); p != nil {
			agreed, stopped = p.TextsAgreed, p.TextsStopped
		}
	})
	started = s.Texting.Msgs.StartedIncoming(conv)
	stopped = stopped || s.Texting.Msgs.OptedOut(other)
	switch {
	case !ready:
		out.ReplyNote = "Texting is off. Set it up under Connections."
	case stopped:
		out.ReplyNote = "They replied STOP. Texts to them are off until they reply START."
	case !started && !agreed:
		out.ReplyNote = "You can only reply to a text someone sent you."
	default:
		out.CanReply = true
	}
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) sendFail(w http.ResponseWriter, err error) {
	if errors.Is(err, texting.ErrRefused) {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	jsonErr(w, http.StatusBadGateway, err.Error()+".")
}

func (s *Server) handleReply(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Text string `json:"text"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if s.Texting == nil {
		jsonErr(w, http.StatusServiceUnavailable, "Texting isn't available.")
		return
	}
	ctx, cancel := withTimeout(r, 30*time.Second)
	defer cancel()
	if err := s.Texting.Reply(texting.WithUser(ctx, sess.Username), r.PathValue("conv"), strings.TrimSpace(in.Text)); err != nil {
		s.sendFail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleNewText(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Person string `json:"person"`
		From   string `json:"from"`
		Text   string `json:"text"`
	}
	if !readJSON(w, r, &in) { // anything else, such as a bare number, is refused here
		return
	}
	if s.Texting == nil {
		jsonErr(w, http.StatusServiceUnavailable, "Texting isn't available.")
		return
	}
	ctx, cancel := withTimeout(r, 30*time.Second)
	defer cancel()
	if err := s.Texting.ToPerson(texting.WithUser(ctx, sess.Username), in.Person, in.From, strings.TrimSpace(in.Text), "new text"); err != nil {
		s.sendFail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}
