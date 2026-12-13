package web

import (
	"encoding/csv"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/calls"
	"github.com/gorick1/Sip/internal/store"
)

// Call history and live calls.
func (s *Server) callRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/calls", a(s.handleCalls))
	s.mux.HandleFunc("GET /api/calls.csv", a(s.handleCallsCSV))
	s.mux.HandleFunc("DELETE /api/calls", a(s.handleCallsClear))
	s.mux.HandleFunc("GET /api/live", a(s.handleLive))
	s.mux.HandleFunc("POST /api/live/hangup", a(s.handleLiveHangup))
	s.mux.HandleFunc("POST /api/live/transfer", a(s.handleLiveTransfer))
}

// CallView is a record with the names SipDeck knows for its numbers.
type CallView struct {
	calls.Record
	FromLabel       string `json:"from_label,omitempty"`
	ToLabel         string `json:"to_label,omitempty"`
	AnsweredByLabel string `json:"answered_by_label,omitempty"`
	TrunkLabel      string `json:"trunk_label,omitempty"`
}

// namer maps numbers to extension and contact names.
type namer struct {
	ext    map[string]string
	people map[string]string // last 10 digits → contact name
	trunks map[string]string
}

func lastDigits(n string) string {
	d := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, n)
	if len(d) > 10 {
		d = d[len(d)-10:]
	}
	return d
}

func (s *Server) namer() *namer {
	n := &namer{ext: map[string]string{}, people: map[string]string{}, trunks: map[string]string{}}
	s.Store.Read(func(st *store.State) {
		for _, e := range st.Extensions {
			n.ext[e.Number] = e.Name
		}
		for _, c := range st.Contacts {
			for _, num := range c.Numbers {
				if d := lastDigits(num.Number); len(d) >= 7 {
					n.people[d] = c.Name
				}
			}
		}
		for _, t := range st.Trunks {
			n.trunks["trunk-"+t.ID] = t.Name
		}
	})
	return n
}

func (n *namer) name(num string) string {
	if num == "" {
		return ""
	}
	if v, ok := n.ext[num]; ok {
		return v
	}
	if d := lastDigits(num); len(d) >= 7 {
		return n.people[d]
	}
	return ""
}

func (n *namer) view(r calls.Record) CallView {
	v := CallView{Record: r, FromLabel: n.name(r.From), ToLabel: n.name(r.To), AnsweredByLabel: n.name(r.AnsweredBy), TrunkLabel: n.trunks[r.Trunk]}
	if r.Direction == "door" {
		v.FromLabel = ""
	}
	return v
}

func (n *namer) match(r calls.Record, text string) bool {
	for _, x := range []string{r.From, r.To, r.AnsweredBy} {
		if l := n.name(x); l != "" && strings.Contains(strings.ToLower(l), text) {
			return true
		}
	}
	return false
}

func (s *Server) callsOn(w http.ResponseWriter) bool {
	if s.Calls == nil {
		jsonErr(w, http.StatusServiceUnavailable, "call history isn't running")
		return false
	}
	return true
}

var errBadQuery = errors.New("bad query")

func parseCallQuery(r *http.Request) (calls.Query, error) {
	v := r.URL.Query()
	q := calls.Query{Text: v.Get("q"), Direction: v.Get("dir"), Disposition: v.Get("disp"), Ext: v.Get("ext")}
	if len(q.Text) > 60 {
		return q, errBadQuery
	}
	switch q.Direction {
	case "", "in", "out", "internal", "door":
	default:
		return q, errBadQuery
	}
	switch q.Disposition {
	case "", "answered", "missed", "voicemail", "busy", "failed":
	default:
		return q, errBadQuery
	}
	if q.Ext != "" && !store.ValidExtNum(q.Ext) {
		return q, errBadQuery
	}
	for k, dst := range map[string]*time.Time{"since": &q.Since, "until": &q.Until} {
		if x := v.Get(k); x != "" {
			t, err := time.Parse(time.RFC3339, x)
			if err != nil {
				return q, errBadQuery
			}
			*dst = t
		}
	}
	q.Limit, _ = strconv.Atoi(v.Get("limit"))
	q.Offset, _ = strconv.Atoi(v.Get("offset"))
	if q.Offset < 0 || q.Offset > 1000000 {
		return q, errBadQuery
	}
	return q, nil
}

func (s *Server) handleCalls(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.callsOn(w) {
		return
	}
	q, err := parseCallQuery(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "bad filter")
		return
	}
	n := s.namer()
	recs, total := s.Calls.Find(q, n.match)
	out := make([]CallView, 0, len(recs))
	for _, rec := range recs {
		out = append(out, n.view(rec))
	}
	jsonOut(w, http.StatusOK, map[string]any{"calls": out, "total": total})
}

func (s *Server) handleCallsCSV(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.callsOn(w) {
		return
	}
	q, err := parseCallQuery(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "bad filter")
		return
	}
	q.Limit = 500
	n := s.namer()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="sipdeck-calls.csv"`)
	cw := csv.NewWriter(w)
	cw.Write([]string{"start", "direction", "result", "from", "from_name", "to", "to_name", "answered_by", "ring_and_talk_seconds", "talk_seconds", "trunk"})
	for q.Offset = 0; q.Offset < 100000; q.Offset += q.Limit {
		recs, _ := s.Calls.Find(q, n.match)
		for _, rec := range recs {
			v := n.view(rec)
			name := v.FromLabel
			if name == "" {
				name = rec.FromName
			}
			cw.Write([]string{rec.Start.Format(time.RFC3339), rec.Direction, rec.Disposition, csvSafe(rec.From), csvSafe(name),
				csvSafe(rec.To), csvSafe(v.ToLabel), csvSafe(rec.AnsweredBy), strconv.Itoa(rec.Duration), strconv.Itoa(rec.Talk), csvSafe(v.TrunkLabel)})
		}
		if len(recs) < q.Limit {
			break
		}
	}
	cw.Flush()
}

func (s *Server) handleCallsClear(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.callsOn(w) {
		return
	}
	if err := s.Calls.Clear(); err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("call history cleared", "user", sess.Username)
	w.WriteHeader(http.StatusNoContent)
}

// LiveView adds names to each live channel.
type liveChannel struct {
	calls.Channel
	Label     string `json:"label,omitempty"`
	ConnLabel string `json:"connected_label,omitempty"`
}

type liveCall struct {
	calls.Call
	Channels []liveChannel `json:"channels"`
}

func (s *Server) handleLive(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.PBX.AMI.Connected() {
		jsonOut(w, http.StatusOK, map[string]any{"connected": false, "calls": []liveCall{}})
		return
	}
	ctx, cancel := withTimeout(r, 5*time.Second)
	defer cancel()
	cs, err := calls.Live(ctx, s.PBX.AMI)
	if err != nil {
		s.fail(w, err)
		return
	}
	n := s.namer()
	out := make([]liveCall, 0, len(cs))
	for _, c := range cs {
		lc := liveCall{Call: c, Channels: make([]liveChannel, 0, len(c.Channels))}
		for _, ch := range c.Channels {
			l := liveChannel{Channel: ch, Label: n.name(ch.Number), ConnLabel: n.name(ch.Connected)}
			if v, ok := n.trunks[ch.Endpoint]; ok && l.Label == "" {
				l.Label = v
			}
			lc.Channels = append(lc.Channels, l)
		}
		out = append(out, lc)
	}
	jsonOut(w, http.StatusOK, map[string]any{"connected": true, "calls": out})
}

func (s *Server) liveErr(w http.ResponseWriter, err error) {
	if errors.Is(err, calls.ErrNoChannel) {
		jsonErr(w, http.StatusNotFound, err.Error())
		return
	}
	if errors.Is(err, calls.ErrNotParkable) {
		jsonErr(w, http.StatusConflict, err.Error())
		return
	}
	if strings.HasPrefix(err.Error(), "invalid channel") || strings.HasPrefix(err.Error(), "enter ") {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.fail(w, err)
}

func (s *Server) handleLiveHangup(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Channel string `json:"channel"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx, cancel := withTimeout(r, 5*time.Second)
	defer cancel()
	if err := calls.Hangup(ctx, s.PBX.AMI, in.Channel); err != nil {
		s.liveErr(w, err)
		return
	}
	s.Log.Info("call hung up from the web", "user", sess.Username, "channel", in.Channel)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLiveTransfer(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Channel string `json:"channel"`
		To      string `json:"to"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	var park string
	to := strings.TrimSpace(in.To)
	outside := false
	s.Store.Read(func(st *store.State) { park, outside = st.ParkCode(), st.WhatHappens(to, "").Kind == "outside" })
	ctx, cancel := withTimeout(r, 5*time.Second)
	defer cancel()
	if err := calls.Transfer(ctx, s.PBX.AMI, in.Channel, to, park, outside); err != nil {
		s.liveErr(w, err)
		return
	}
	s.Log.Info("call transferred from the web", "user", sess.Username, "channel", in.Channel, "to", in.To)
	w.WriteHeader(http.StatusNoContent)
}
