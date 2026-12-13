// Package aitools lets an AI assistant act in the house: text a person, send
// an alert, ring a room or page with a spoken message, and read recent calls
// and texts. The tools are served on the public door. Each request carries
// the assistant's own token; SipDeck keeps only its hash. The token picks the
// assistant, the assistant's ticked tools decide what it may do, and SipDeck
// (never the agent's prompt) limits who can be reached and how often.
package aitools

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gorick1/Sip/internal/alerts"
	"github.com/gorick1/Sip/internal/calls"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/texting"
)

const (
	TokenHeader     = "X-SipDeck-Token"
	SignatureHeader = "X-ThunderPhone-Signature-V2"

	maxBody       = 8 << 10
	perHour       = 20
	maxSkew       = 300 * time.Second
	maxText       = 500
	maxSpoken     = 300
	ringErrOff    = "Spoken messages aren't set up in SipDeck."
	tooManyText   = "I've sent too many texts this hour. Try again later."
	tooManyAlerts = "I've sent too many alerts this hour. Try again later."
)

// ErrNoSpeech is what Ring returns when text-to-speech isn't set up.
var ErrNoSpeech = errors.New(ringErrOff)

// NewToken makes a token (32 random bytes, base64url, prefixed sdt_) and its
// hex SHA-256 hash. Only the hash is kept.
func NewToken() (token, hash string) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	token = "sdt_" + base64.RawURLEncoding.EncodeToString(b)
	return token, HashToken(token)
}

// HashToken is the hex SHA-256 of a token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Sign is ThunderPhone's V2 signature over "<t>\n<METHOD>\n<path and query>\n<body>".
func Sign(secret string, t int64, method, uri string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(m, "%d\n%s\n%s\n", t, method, uri)
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// Server answers the five tool paths.
type Server struct {
	State func() *store.State
	Text  func(ctx context.Context, extID, text, reason string) error // Sender.ToPerson, from the first texting number
	Alert func(ctx context.Context, e alerts.Event)
	// Ring plays message in a room or page group. target is an extension id or
	// a page group id (already checked here to be one of those).
	Ring  func(ctx context.Context, target string, message string) error
	Calls func(limit int) []calls.Record // newest first, calls into the house
	Texts func(limit int) []texting.Message
	Audit func(action, detail string)
	Now   func() time.Time
	Loc   *time.Location

	mu   sync.Mutex
	used map[string][]time.Time // assistant id + "|" + tool -> allowed uses
	seen map[string]*seenReply  // repeat requests within dedupFor
}

// seenReply is the answer given to a request, kept so a repeat of it (a
// ThunderPhone retry, or a replay) does nothing twice.
type seenReply struct {
	at   time.Time
	out  reply
	done chan struct{} // closed when out is ready
}

const dedupFor = 10 * time.Minute

// Tools do not look at an assistant's Reach list: Reach says who it may
// transfer callers to, nothing more. Who a tool can text or ring is decided
// by the rules in this file.

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) audit(action, detail string) {
	if s.Audit != nil {
		s.Audit(action, detail)
	}
}

// Handler serves one tool.
func (s *Server) Handler(tool string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.serve(w, r, tool) })
}

type reply struct {
	OK    bool           `json:"ok"`
	Said  string         `json:"said"`
	Calls []callLine     `json:"calls,omitempty"`
	Texts []textLine     `json:"texts,omitempty"`
	More  map[string]any `json:"-"`
}

type callLine struct {
	Time   string `json:"time"`
	Who    string `json:"who"`
	Result string `json:"result"`
}

type textLine struct {
	Time string `json:"time"`
	Who  string `json:"who"`
	Text string `json:"text"`
}

func write(w http.ResponseWriter, status int, r reply) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(r)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request, tool string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		write(w, http.StatusMethodNotAllowed, reply{Said: "POST only"})
		return
	}
	st := s.State()
	if st.Tunnel == nil || !st.Tunnel.Enabled {
		write(w, http.StatusServiceUnavailable, reply{Said: "Tools need Reach from the internet."})
		return
	}
	a := findByToken(st, r.Header.Get(TokenHeader))
	if a == nil {
		write(w, http.StatusUnauthorized, reply{Said: "Unknown token"})
		return
	}
	if !a.HasTool(tool) {
		s.audit("AI tool refused", fmt.Sprintf("%s: %s is off", a.Name, tool))
		write(w, http.StatusForbidden, reply{Said: "This tool is off for " + a.Name})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		write(w, http.StatusRequestEntityTooLarge, reply{Said: "That request is too big."})
		return
	}
	if st.ThunderPhone != nil && st.ThunderPhone.WebhookSecret != "" {
		if !s.signatureOK(st.ThunderPhone.WebhookSecret, r, body) {
			s.audit("AI tool refused", fmt.Sprintf("%s: %s had no valid signature", a.Name, tool))
			write(w, http.StatusUnauthorized, reply{Said: "Bad signature"})
			return
		}
	}
	var args struct {
		Person  string `json:"person"`
		Room    string `json:"room"`
		Message string `json:"message"`
		Limit   int    `json:"limit"`
	}
	if len(strings.TrimSpace(string(body))) > 0 {
		if json.Unmarshal(body, &args) != nil {
			write(w, http.StatusOK, reply{Said: "I couldn't read that request."})
			return
		}
	}
	ctx := r.Context()
	var out reply
	var claim *seenReply
	if tool == "text_person" || tool == "send_alert" || tool == "ring_room" {
		sum := sha256.Sum256(body)
		key := ""
		if ts := signatureT(r.Header.Get(SignatureHeader)); st.ThunderPhone != nil && st.ThunderPhone.WebhookSecret != "" && ts != "" {
			// A checked signature can't be changed by a replayer.
			key = a.ID + "|" + tool + "|t" + ts + "|" + hex.EncodeToString(sum[:])
		} else if callID := r.Header.Get("X-ThunderPhone-Call-ID"); callID != "" {
			cs := sha256.Sum256([]byte(callID))
			key = a.ID + "|" + tool + "|c" + hex.EncodeToString(cs[:8]) + "|" + hex.EncodeToString(sum[:])
		}
		if key != "" {
			e, first := s.claimKey(key)
			if !first {
				select {
				case <-e.done:
					write(w, http.StatusOK, e.out)
				case <-ctx.Done():
					write(w, http.StatusOK, noMsg("Already working on that."))
				}
				return
			}
			claim = e
			defer func() {
				if claim != nil { // left without an answer: let a retry run
					claim.out = noMsg("That didn't finish. Try again.")
					s.release(key, claim)
				}
			}()
		}
	}
	switch tool {
	case "text_person":
		out = s.textPerson(ctx, st, a, args.Person, args.Message)
	case "send_alert":
		out = s.sendAlert(ctx, a, args.Message)
	case "ring_room":
		out = s.ringRoom(ctx, st, a, args.Room, args.Message)
	case "recent_calls", "recent_texts":
		if !s.mayRead(st, a, r.Header.Get("X-ThunderPhone-From-Number")) {
			s.refuse(a, tool, "the caller", "not a house phone or saved cell")
			out = noMsg("I can only read that to people in the house.")
		} else if tool == "recent_calls" {
			out = s.recentCalls(st, a, args.Limit)
		} else {
			out = s.recentTexts(st, a, args.Limit)
		}
	default:
		write(w, http.StatusNotFound, reply{Said: "No such tool"})
		return
	}
	if claim != nil {
		claim.out = out
		close(claim.done)
		claim = nil
	}
	write(w, http.StatusOK, out)
}

// signatureT is the t= value of a V2 signature header, or "".
func signatureT(hdr string) string {
	for _, part := range strings.Split(hdr, ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok && k == "t" {
			if _, err := strconv.ParseInt(v, 10, 64); err == nil {
				return v
			}
		}
	}
	return ""
}

// claimKey registers a request before it runs. The first caller gets
// first=true and must close done once out is set; a repeat gets the entry
// and waits for it.
func (s *Server) claimKey(key string) (e *seenReply, first bool) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]*seenReply{}
	}
	for k, v := range s.seen {
		if now.Sub(v.at) >= dedupFor {
			delete(s.seen, k)
		}
	}
	if v, ok := s.seen[key]; ok {
		return v, false
	}
	e = &seenReply{at: now, done: make(chan struct{})}
	s.seen[key] = e
	return e, true
}

// release forgets an entry whose request didn't finish and wakes the waiters.
func (s *Server) release(key string, e *seenReply) {
	s.mu.Lock()
	if s.seen[key] == e {
		delete(s.seen, key)
	}
	s.mu.Unlock()
	close(e.done)
}

// mayRead says whether the read tools may answer. An assistant that outside
// callers can reach answers only when the call comes from a house extension
// or a saved person's cell. Caller ID can be faked, so the page says so.
func (s *Server) mayRead(st *store.State, a *store.Assistant, from string) bool {
	if a.PhonesOnly {
		return true
	}
	from = strings.TrimSpace(from)
	if from == "" {
		return false
	}
	norm, _ := store.NormalizeNumber(from)
	for _, e := range st.Extensions {
		if e.Number == from || (norm != "" && e.Cell != "" && e.Cell == norm) {
			return true
		}
	}
	return false
}

// findByToken picks the assistant whose stored hash matches. Every assistant
// is compared, so the time taken doesn't say which one matched.
func findByToken(st *store.State, token string) *store.Assistant {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	h := HashToken(token)
	var found *store.Assistant
	for i := range st.Assistants {
		a := &st.Assistants[i]
		if a.ToolTokenHash != "" && subtle.ConstantTimeCompare([]byte(a.ToolTokenHash), []byte(h)) == 1 {
			found = a
		}
	}
	return found
}

func (s *Server) signatureOK(secret string, r *http.Request, body []byte) bool {
	hdr := r.Header.Get(SignatureHeader)
	if hdr == "" {
		return false
	}
	var ts string
	var sigs []string
	for _, part := range strings.Split(hdr, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	t, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || len(sigs) == 0 {
		return false
	}
	d := s.now().Sub(time.Unix(t, 0))
	if d < 0 {
		d = -d
	}
	if d > maxSkew {
		return false
	}
	want := Sign(secret, t, r.Method, r.URL.RequestURI(), body)
	ok := false
	for _, sig := range sigs {
		if hmac.Equal([]byte(sig), []byte(want)) {
			ok = true
		}
	}
	return ok
}

// allow counts an allowed use of a limited tool; false means the hour's limit
// is used up.
func (s *Server) allow(a *store.Assistant, tool string) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.used == nil {
		s.used = map[string][]time.Time{}
	}
	key := a.ID + "|" + tool
	recent := s.used[key][:0]
	for _, t := range s.used[key] {
		if now.Sub(t) < time.Hour {
			recent = append(recent, t)
		}
	}
	if len(recent) >= perHour {
		s.used[key] = recent
		return false
	}
	s.used[key] = append(recent, now)
	return true
}

// clean trims a message and drops control characters.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

func digits(s string) int {
	n := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			n++
		}
	}
	return n
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func okMsg(s string) reply { return reply{OK: true, Said: s} }
func noMsg(s string) reply { return reply{Said: s} }
func (s *Server) refuse(a *store.Assistant, tool, who, why string) {
	s.audit("AI tool refused", fmt.Sprintf("%s: %s, %s (%s)", a.Name, tool, who, why))
}

func (s *Server) textPerson(ctx context.Context, st *store.State, a *store.Assistant, person, message string) reply {
	person, message = clip(clean(person), 100), clean(message)
	const tool = "text_person"
	if digits(person) >= 3 {
		s.refuse(a, tool, "a phone number", "numbers aren't texted")
		return noMsg("I can only text people saved in the house, by name.")
	}
	if n := utf8.RuneCountInString(message); n < 1 || n > maxText {
		s.refuse(a, tool, "message length", "1 to 500 characters")
		return noMsg("A text needs 1 to 500 characters.")
	}
	if person == "" {
		s.refuse(a, tool, "no name", "none given")
		return noMsg("Tell me which person to text, by name.")
	}
	var people []*store.Extension
	for i := range st.Extensions {
		p := &st.Extensions[i]
		if p.Cell != "" && p.TextsAgreed && !p.TextsStopped {
			people = append(people, p)
		}
	}
	var match []*store.Extension
	for _, p := range people {
		if strings.EqualFold(p.Name, person) {
			match = append(match, p)
		}
	}
	if len(match) == 0 {
		for _, p := range people {
			if strings.HasPrefix(strings.ToLower(p.Name), strings.ToLower(person)) {
				match = append(match, p)
			}
		}
	}
	switch len(match) {
	case 0:
		s.refuse(a, tool, "no one by that name", "no match")
		return noMsg("I can't text " + clip(person, 40) + ". They aren't saved in the house, or haven't agreed to texts.")
	case 1:
	default:
		var names []string
		for _, p := range match {
			names = append(names, p.Name)
		}
		s.refuse(a, tool, "two or more people", strings.Join(names, ", "))
		return noMsg("That could be " + strings.Join(names, " or ") + ". Which one?")
	}
	p := match[0]
	if s.Text == nil {
		s.refuse(a, tool, p.Name, "texting isn't set up")
		return noMsg("Texting isn't set up in SipDeck.")
	}
	if !s.allow(a, tool) {
		s.refuse(a, tool, p.Name, "hourly limit")
		return noMsg(tooManyText)
	}
	if err := s.Text(ctx, p.ID, a.Name+": "+message, "assistant"); err != nil {
		s.refuse(a, tool, p.Name, "texting said no: "+clip(err.Error(), 120))
		return noMsg("I couldn't send that text.")
	}
	s.audit("AI tool used", fmt.Sprintf("%s: text to %s", a.Name, p.Name))
	return okMsg("I texted " + p.Name + ".")
}

func (s *Server) sendAlert(ctx context.Context, a *store.Assistant, message string) reply {
	const tool = "send_alert"
	message = clean(message)
	if n := utf8.RuneCountInString(message); n < 1 || n > maxText {
		s.refuse(a, tool, "the people who get alerts", "1 to 500 characters")
		return noMsg("An alert needs 1 to 500 characters.")
	}
	if s.Alert == nil {
		return noMsg("Alerts aren't set up in SipDeck.")
	}
	if !s.allow(a, tool) {
		s.refuse(a, tool, "the people who get alerts", "hourly limit")
		return noMsg(tooManyAlerts)
	}
	s.Alert(ctx, alerts.Event{Kind: alerts.KindAssistant, Title: a.Name, Body: message, Key: "assistant-" + store.RandomString(12)})
	s.audit("AI tool used", fmt.Sprintf("%s: alert to the people who get alerts", a.Name))
	return okMsg("I sent the alert to the people in the house who get alerts.")
}

func (s *Server) ringRoom(ctx context.Context, st *store.State, a *store.Assistant, room, message string) reply {
	const tool = "ring_room"
	room, message = clip(clean(room), 100), clean(message)
	if room == "" || strings.HasPrefix(room, "*") || strings.HasPrefix(room, "+") || room == "911" || room == "933" || digits(room) > 6 {
		s.refuse(a, tool, "not a room", "only house rooms can be rung")
		return noMsg("I can only ring a room or paging group in the house, by name.")
	}
	spoken := "Message from " + a.Name + ". " + message
	if n := utf8.RuneCountInString(message); n < 1 || utf8.RuneCountInString(spoken) > maxSpoken {
		s.refuse(a, tool, "a room", "message length")
		return noMsg("A spoken message needs 1 to 300 characters.")
	}
	type target struct {
		id, name string
		person   *store.Extension
	}
	var match []target
	for i := range st.Extensions {
		e := &st.Extensions[i]
		if strings.EqualFold(e.Name, room) || e.Number == room {
			match = append(match, target{e.ID, e.Name, e})
		}
	}
	for _, g := range st.PageGroups {
		if strings.EqualFold(g.Name, room) {
			match = append(match, target{g.ID, g.Name, nil})
		}
	}
	switch len(match) {
	case 0:
		s.refuse(a, tool, "no such room", "no match")
		return noMsg("I don't know a room or paging group called " + clip(room, 40) + ".")
	case 1:
	default:
		var names []string
		for _, m := range match {
			names = append(names, m.name)
		}
		s.refuse(a, tool, "two or more rooms", strings.Join(names, ", "))
		return noMsg("That could be " + strings.Join(names, " or ") + ". Which one?")
	}
	t := match[0]
	if t.person != nil && alerts.Quiet(t.person.Alerts, s.now(), s.Loc) {
		s.refuse(a, tool, t.name, "quiet hours")
		return noMsg("It's quiet hours for " + t.name + ".")
	}
	if s.Ring == nil {
		return noMsg(ringErrOff)
	}
	if !s.allow(a, tool) {
		s.refuse(a, tool, t.name, "hourly limit")
		return noMsg("I've rung too many rooms this hour. Try again later.")
	}
	if err := s.Ring(ctx, t.id, spoken); err != nil {
		s.refuse(a, tool, t.name, "couldn't ring")
		if errors.Is(err, ErrNoSpeech) {
			return noMsg(ringErrOff)
		}
		return noMsg("I couldn't ring " + t.name + ".")
	}
	s.audit("AI tool used", fmt.Sprintf("%s: rang %s", a.Name, t.name))
	return okMsg("I'm ringing " + t.name + " with your message.")
}

func clampLimit(n int) int {
	if n < 1 {
		return 5
	}
	if n > 10 {
		return 10
	}
	return n
}

func (s *Server) when(t time.Time) string {
	if s.Loc != nil {
		t = t.In(s.Loc)
	}
	return t.Format("Monday 3:04 PM")
}

func (s *Server) recentCalls(st *store.State, a *store.Assistant, limit int) reply {
	if s.Calls == nil {
		return noMsg("Calls aren't available.")
	}
	limit = clampLimit(limit)
	recs := s.Calls(limit)
	if len(recs) > limit {
		recs = recs[:limit]
	}
	out := reply{OK: true, Calls: []callLine{}}
	for _, r := range recs {
		who := clip(r.FromName, 60)
		if who == "" {
			who = texting.Pretty(r.From)
		}
		res := "missed"
		if r.Answered {
			res = "answered"
		}
		out.Calls = append(out.Calls, callLine{Time: s.when(r.Start), Who: who, Result: res})
	}
	out.Said = fmt.Sprintf("There were %d recent calls.", len(out.Calls))
	if len(out.Calls) == 1 {
		out.Said = "There was 1 recent call."
	}
	s.audit("AI tool used", a.Name+": read recent calls")
	return out
}

func (s *Server) recentTexts(st *store.State, a *store.Assistant, limit int) reply {
	if s.Texts == nil {
		return noMsg("Texts aren't available.")
	}
	limit = clampLimit(limit)
	msgs := s.Texts(limit)
	if len(msgs) > limit {
		msgs = msgs[:limit]
	}
	out := reply{OK: true, Texts: []textLine{}}
	for _, m := range msgs {
		who := texting.Pretty(m.Other)
		if p := texting.PersonByCell(st, m.Other); p != nil {
			who = p.Name
		}
		if m.Dir == "out" {
			who = "to " + who
		} else {
			who = "from " + who
		}
		out.Texts = append(out.Texts, textLine{Time: s.when(m.At), Who: who, Text: clip(m.Text, 200)})
	}
	out.Said = fmt.Sprintf("There were %d recent texts.", len(out.Texts))
	if len(out.Texts) == 1 {
		out.Said = "There was 1 recent text."
	}
	s.audit("AI tool used", a.Name+": read recent texts")
	return out
}
