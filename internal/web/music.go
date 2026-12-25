package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/media"
	"github.com/gorick1/Sip/internal/music"
	"github.com/gorick1/Sip/internal/store"
)

// Music Assistant: settings, speakers, playlists for hold music, ringtones.
func (s *Server) musicRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/music", a(s.handleMusicGet))
	s.mux.HandleFunc("PUT /api/music", a(s.handleMusicPut))
	s.mux.HandleFunc("POST /api/music/check", a(s.handleMusicCheck))
	s.mux.HandleFunc("GET /api/music/playlists", a(s.handleMusicPlaylists))
	s.mux.HandleFunc("GET /api/music/tracks", a(s.handleMusicTracks))
	s.mux.HandleFunc("POST /api/music/speakers/{id}/play", a(s.handleMusicPlay))
	s.mux.HandleFunc("POST /api/music/speakers/{id}/stop", a(s.handleMusicStop))
	s.mux.HandleFunc("POST /api/music/ringtone", a(s.handleMusicRingtone))
}

func (s *Server) musicView() map[string]any {
	var cfg store.MusicSettings
	var classes []map[string]any
	s.Store.Read(func(st *store.State) {
		cfg = st.Music
		cfg.Speakers = append([]store.Speaker{}, st.Music.Speakers...)
		for _, c := range st.MOHClasses {
			if c.Source != "ma" {
				continue
			}
			// Who hears it: a playlist nobody has chosen never plays.
			own := 0
			for _, e := range st.Extensions {
				if e.MOHClass == c.ID {
					own++
				}
			}
			classes = append(classes, map[string]any{"id": c.ID, "name": c.Name, "playlist": c.PlaylistName,
				"everyone": st.Settings.DefaultMOH == c.ID, "phones": own})
		}
	})
	if cfg.Token != "" {
		cfg.Token = Mask
	}
	players := []music.PlayerStatus{}
	if s.Music != nil {
		players = s.Music.Players()
	}
	return map[string]any{"settings": cfg, "players": players, "hold_classes": classes, "slim_server": music.SlimServer(cfg),
		"ringtone_seconds": media.RingtoneSeconds}
}

func (s *Server) handleMusicGet(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	jsonOut(w, http.StatusOK, s.musicView())
}

func (s *Server) handleMusicPut(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in store.MusicSettings
	if !readJSON(w, r, &in) {
		return
	}
	in.URL = strings.TrimRight(strings.TrimSpace(in.URL), "/")
	if in.URL != "" && !strings.Contains(in.URL, "://") {
		in.URL = "http://" + in.URL
	}
	if u, err := url.Parse(in.URL); err == nil && u.Scheme == "http" && u.Port() == "" && u.Path == "" && u.Host != "" {
		in.URL += ":8095" // Music Assistant's port
	}
	in.Token = strings.TrimSpace(in.Token)
	in.Server = strings.TrimSpace(in.Server)
	if in.Speakers == nil {
		in.Speakers = []store.Speaker{}
	}
	for i := range in.Speakers {
		in.Speakers[i].Name = strings.TrimSpace(in.Speakers[i].Name)
		if in.Speakers[i].ID == "" {
			in.Speakers[i].ID = store.NewID()
		}
	}
	err := s.Store.Update(false, func(st *store.State) error {
		if in.Token == Mask {
			in.Token = st.Music.Token
		}
		st.Music = in
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("music settings changed", "user", sess.Username, "enabled", in.Enabled, "speakers", len(in.Speakers))
	if s.Music != nil {
		s.Music.Reload()
	}
	jsonOut(w, http.StatusOK, s.musicView())
}

var musicCheckMu sync.Mutex

// handleMusicCheck connects to Music Assistant and says what it sees.
func (s *Server) handleMusicCheck(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if s.Music == nil {
		jsonErr(w, http.StatusServiceUnavailable, "Music isn't available on this server.")
		return
	}
	if !musicCheckMu.TryLock() {
		jsonErr(w, http.StatusTooManyRequests, "Already checking.")
		return
	}
	defer musicCheckMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	ms, err := s.Music.Session(ctx)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, maMsg(err))
		return
	}
	defer ms.Close()
	ps, err := ms.Players(ctx)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, maMsg(err))
		return
	}
	ours := []map[string]any{}
	for _, p := range s.Music.Players() {
		ours = append(ours, map[string]any{"name": p.Name, "kind": p.Kind, "connected": p.Connected, "in_music_assistant": music.FindPlayer(ps, p.ID) != ""})
	}
	jsonOut(w, http.StatusOK, map[string]any{"version": ms.Info.Version, "players": ours})
}

func maMsg(err error) string {
	m := err.Error()
	if m == "" {
		return "Music Assistant didn't answer."
	}
	return strings.ToUpper(m[:1]) + m[1:] + "."
}

func (s *Server) musicSession(w http.ResponseWriter, r *http.Request, d time.Duration) (*music.Session, context.Context, func()) {
	if s.Music == nil {
		jsonErr(w, http.StatusServiceUnavailable, "Music isn't available on this server.")
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), d)
	ms, err := s.Music.Session(ctx)
	if err != nil {
		cancel()
		jsonErr(w, http.StatusBadGateway, maMsg(err))
		return nil, nil, nil
	}
	return ms, ctx, func() { ms.Close(); cancel() }
}

func searchArg(r *http.Request) string {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 100 {
		q = q[:100]
	}
	return q
}

func (s *Server) handleMusicPlaylists(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	ms, ctx, done := s.musicSession(w, r, 15*time.Second)
	if ms == nil {
		return
	}
	defer done()
	pl, err := ms.Playlists(ctx, searchArg(r))
	if err != nil {
		jsonErr(w, http.StatusBadGateway, maMsg(err))
		return
	}
	if len(pl) > 500 {
		pl = pl[:500]
	}
	jsonOut(w, http.StatusOK, pl)
}

func (s *Server) handleMusicTracks(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	q := searchArg(r)
	if q == "" {
		jsonOut(w, http.StatusOK, []music.Track{})
		return
	}
	ms, ctx, done := s.musicSession(w, r, 15*time.Second)
	if ms == nil {
		return
	}
	defer done()
	tr, err := ms.SearchTracks(ctx, q, 25)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, maMsg(err))
		return
	}
	jsonOut(w, http.StatusOK, tr)
}

// validMAURI is what store validation accepts for a playlist.
func validMAURI(u string) bool { return store.ValidMAURI(u) }

func (s *Server) handleMusicPlay(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		URI     string `json:"uri"`
		Shuffle bool   `json:"shuffle"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !validMAURI(in.URI) {
		jsonErr(w, http.StatusUnprocessableEntity, "Pick something to play.")
		return
	}
	if s.Music == nil {
		jsonErr(w, http.StatusServiceUnavailable, "Music isn't available on this server.")
		return
	}
	pid, ok := s.Music.SpeakerPlayer(r.PathValue("id"))
	if !ok {
		jsonErr(w, http.StatusNotFound, "That speaker isn't running. Turn Music Assistant on and save first.")
		return
	}
	ms, ctx, done := s.musicSession(w, r, 20*time.Second)
	if ms == nil {
		return
	}
	defer done()
	pid, err := ms.WaitPlayer(ctx, pid, 8*time.Second)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, maMsg(err))
		return
	}
	if err := ms.Play(ctx, pid, in.URI, music.PlayOptions{Shuffle: in.Shuffle, Repeat: true}); err != nil {
		jsonErr(w, http.StatusBadGateway, maMsg(err))
		return
	}
	s.Log.Info("music played on a speaker", "user", sess.Username)
	jsonOut(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMusicStop(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if s.Music == nil {
		jsonErr(w, http.StatusServiceUnavailable, "Music isn't available on this server.")
		return
	}
	pid, ok := s.Music.SpeakerPlayer(r.PathValue("id"))
	if !ok {
		jsonErr(w, http.StatusNotFound, "That speaker isn't running.")
		return
	}
	ms, ctx, done := s.musicSession(w, r, 15*time.Second)
	if ms == nil {
		return
	}
	defer done()
	pid, err := ms.WaitPlayer(ctx, pid, 0)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, maMsg(err))
		return
	}
	if err := ms.Queue(ctx, pid, "stop"); err != nil {
		jsonErr(w, http.StatusBadGateway, maMsg(err))
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"ok": true})
}

// handleMusicRingtone records a few seconds of a track as a ringtone.
func (s *Server) handleMusicRingtone(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		URI   string `json:"uri"`
		Name  string `json:"name"`
		Start int    `json:"start"` // seconds into the track
	}
	if !readJSON(w, r, &in) {
		return
	}
	name := media.CleanName(strings.TrimSpace(in.Name))
	if !validMAURI(in.URI) {
		jsonErr(w, http.StatusUnprocessableEntity, "Pick a song first.")
		return
	}
	if strings.TrimSpace(in.Name) == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "Give the ringtone a name.")
		return
	}
	if in.Start < 0 || in.Start > 3600 {
		jsonErr(w, http.StatusUnprocessableEntity, "Start must be within the song.")
		return
	}
	if s.Music == nil {
		jsonErr(w, http.StatusServiceUnavailable, "Music isn't available on this server.")
		return
	}
	pcm, err := s.Music.Capture(r.Context(), in.URI, in.Start, media.RingtoneSeconds)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, music.ErrBusy) {
			status = http.StatusTooManyRequests
		}
		jsonErr(w, status, maMsg(err))
		return
	}
	id := store.NewID()
	secs, size, err := s.Media.SaveWAV8k(id, pcm)
	if err != nil {
		s.fail(w, err)
		return
	}
	m := store.Media{ID: id, Name: name, Category: "ringtone", Seconds: secs, Bytes: size, CreatedAt: time.Now()}
	if err := s.Store.Update(false, func(st *store.State) error {
		st.Media = append(st.Media, m)
		return nil
	}); err != nil {
		s.Media.Remove(id)
		s.fail(w, err)
		return
	}
	s.Log.Info("ringtone made from Music Assistant", "user", sess.Username, "name", name)
	jsonOut(w, http.StatusCreated, m)
}
