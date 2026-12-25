package music

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/ami"
	"github.com/gorick1/Sip/internal/store"
)

// PBX is what the music manager needs from Asterisk.
type PBX interface {
	// OriginateMusic pages a group, with AudioSocket (uuid at addr) as the
	// one speaking.
	OriginateMusic(ctx context.Context, groupID, uuid, addr string) error
}

// Manager runs SipDeck's Music Assistant players: one per speaker (a page
// group), one per Music Assistant hold-music class, and one, briefly, to
// record ringtones.
type Manager struct {
	Store     *store.Store
	PBX       PBX
	FFmpeg    string
	SoundsDir string
	AudioAddr string // AudioSocket listener for speakers
	Log       *slog.Logger

	ctx     context.Context
	mu      sync.Mutex
	cfg     store.MusicSettings
	players map[string]*managed // "spk:<id>" / "moh:<id>"
	holds   map[string]*holdFeed
	pending map[string]*pageSess
	capMu   sync.Mutex
	loadMu  sync.Mutex
}

type managed struct {
	sig    string
	p      *Player
	cancel context.CancelFunc
	kind   string // speaker|hold
	ref    string // speaker or class id
	label  string
}

// Start begins work; call Reload after every settings change.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	m.players = map[string]*managed{}
	m.holds = map[string]*holdFeed{}
	m.pending = map[string]*pageSess{}
	m.mu.Unlock()
	m.Reload()
	go func() {
		<-ctx.Done()
		m.mu.Lock()
		for k, mp := range m.players {
			mp.cancel()
			delete(m.players, k)
		}
		m.mu.Unlock()
	}()
}

// macFor gives each player a stable, locally administered MAC address,
// which Music Assistant uses as its id.
func macFor(kind, id string) [6]byte {
	h := sha256.Sum256([]byte("sipdeck-music:" + kind + ":" + id))
	return [6]byte{0x02, 0x5d, 0xec, h[0], h[1], h[2]}
}

// SlimServer is where Music Assistant's Slimproto server is.
func SlimServer(c store.MusicSettings) string {
	if c.Server != "" {
		return c.Server
	}
	u, err := url.Parse(c.URL)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return net.JoinHostPort(u.Hostname(), "3483")
}

// Reload starts, stops and renames players to match the settings.
func (m *Manager) Reload() {
	m.loadMu.Lock()
	defer m.loadMu.Unlock()
	var cfg store.MusicSettings
	var classes []store.MOHClass
	groups := map[string]string{}
	m.Store.Read(func(st *store.State) {
		cfg = st.Music
		cfg.Speakers = append([]store.Speaker(nil), st.Music.Speakers...)
		for _, c := range st.MOHClasses {
			if c.Source == "ma" {
				c.Media = append([]string(nil), c.Media...)
				classes = append(classes, c)
			}
		}
		for _, g := range st.PageGroups {
			groups[g.ID] = g.Name
		}
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx == nil {
		return
	}
	m.cfg = cfg
	server := SlimServer(cfg)
	want := map[string]bool{}
	if cfg.Enabled && server != "" {
		for _, sp := range cfg.Speakers {
			if _, ok := groups[sp.PageGroup]; !ok {
				continue
			}
			key := "spk:" + sp.ID
			want[key] = true
			sig := server + "|" + sp.Name + "|" + sp.PageGroup
			if cur := m.players[key]; cur != nil && cur.sig == sig {
				continue
			}
			m.stopLocked(key)
			p := &Player{Name: sp.Name, MAC: macFor("speaker", sp.ID), Server: server, Rate: 8000, FFmpeg: m.FFmpeg, Log: m.Log}
			p.Sink = &pageSink{m: m, group: sp.PageGroup, name: sp.Name}
			m.startLocked(key, sig, p, "speaker", sp.ID, sp.Name)
		}
	}
	// Every Music Assistant class has a feed, so its own files still play
	// while Music Assistant is off; only the player needs it on.
	keep := map[string]bool{}
	for _, c := range classes {
		keep[c.ID] = true
		f := m.holds[c.ID]
		if f == nil {
			f = &holdFeed{m: m, id: c.ID, class: c, in: make(chan []byte, 25), clients: map[chan []byte]struct{}{}, channels: map[string]bool{}}
			fctx, cancel := context.WithCancel(m.ctx)
			f.cancel = cancel
			m.holds[c.ID] = f
			go f.run(fctx)
		} else {
			f.setClass(c)
		}
		if !cfg.Enabled || server == "" {
			continue
		}
		key := "moh:" + c.ID
		want[key] = true
		name := "SipDeck hold: " + c.Name
		sig := server + "|" + name
		if cur := m.players[key]; cur != nil && cur.sig == sig {
			continue
		}
		m.stopLocked(key)
		p := &Player{Name: name, MAC: macFor("hold", c.ID), Server: server, Rate: 8000, FFmpeg: m.FFmpeg, Log: m.Log,
			FixedVolume: true, PauseHangup: 365 * 24 * time.Hour}
		p.Sink = holdSink{f}
		f.setPlayer(p)
		m.startLocked(key, sig, p, "hold", c.ID, c.Name)
	}
	for id, f := range m.holds {
		if !keep[id] {
			f.cancel()
			delete(m.holds, id)
		}
	}
	for key := range m.players {
		if !want[key] {
			m.stopLocked(key)
		}
	}
}

func (m *Manager) startLocked(key, sig string, p *Player, kind, ref, label string) *managed {
	ctx, cancel := context.WithCancel(m.ctx)
	mp := &managed{sig: sig, p: p, cancel: cancel, kind: kind, ref: ref, label: label}
	m.players[key] = mp
	go p.Run(ctx)
	return mp
}

func (m *Manager) stopLocked(key string) {
	mp := m.players[key]
	if mp == nil {
		return
	}
	mp.cancel()
	delete(m.players, key)
	if mp.kind == "hold" {
		if f := m.holds[mp.ref]; f != nil {
			f.setPlayer(nil)
		}
	}
}

// PlayerStatus is one player, for the web page.
type PlayerStatus struct {
	Kind      string `json:"kind"` // speaker|hold
	Ref       string `json:"ref"`
	Name      string `json:"name"`
	ID        string `json:"player_id"`
	Connected bool   `json:"connected"`
	State     string `json:"state"`
	OnHold    int    `json:"on_hold,omitempty"`
}

// Players lists the running players.
func (m *Manager) Players() []PlayerStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []PlayerStatus{}
	for _, mp := range m.players {
		st := mp.p.Status()
		ps := PlayerStatus{Kind: mp.kind, Ref: mp.ref, Name: mp.label, ID: mp.p.PlayerID(), Connected: st.Connected, State: st.State}
		if f := m.holds[mp.ref]; f != nil && mp.kind == "hold" {
			f.mu.Lock()
			ps.OnHold = len(f.channels)
			f.mu.Unlock()
		}
		out = append(out, ps)
	}
	return out
}

func (m *Manager) api() API {
	m.mu.Lock()
	defer m.mu.Unlock()
	return API{URL: m.cfg.URL, Token: m.cfg.Token}
}

// Session opens Music Assistant's API with the saved settings.
func (m *Manager) Session(ctx context.Context) (*Session, error) {
	a := m.api()
	if a.URL == "" {
		return nil, errors.New("set Music Assistant's address first")
	}
	return a.Open(ctx)
}

func (m *Manager) queue(mac, cmd string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s, err := m.Session(ctx)
	if err != nil {
		m.warn("music: couldn't reach Music Assistant", err)
		return
	}
	defer s.Close()
	id, err := s.WaitPlayer(ctx, mac, 0)
	if err != nil {
		m.warn("music: "+cmd+" failed", err)
		return
	}
	if err := s.Queue(ctx, id, cmd); err != nil {
		m.warn("music: "+cmd+" failed", err)
	}
}

func (m *Manager) warn(msg string, err error) {
	if m.Log != nil {
		m.Log.Warn(msg, "err", err)
	}
}

// SpeakerPlayer returns the id (MAC) a speaker connects to Music Assistant
// with; Session.WaitPlayer turns it into Music Assistant's own id.
func (m *Manager) SpeakerPlayer(id string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mp := m.players["spk:"+id]
	if mp == nil {
		return "", false
	}
	return mp.p.PlayerID(), true
}

// OnAMI follows channels going on and off hold.
func (m *Manager) OnAMI(msg ami.Message) {
	ev := msg["Event"]
	if ev != "MusicOnHoldStart" && ev != "MusicOnHoldStop" {
		return
	}
	uid := msg["Uniqueid"]
	m.mu.Lock()
	if m.holds == nil {
		m.mu.Unlock()
		return
	}
	var f *holdFeed
	if ev == "MusicOnHoldStart" {
		f = m.holds[strings.TrimPrefix(msg["Class"], "sipdeck-")]
	} else {
		// Stop events don't always carry the class.
		for _, h := range m.holds {
			h.mu.Lock()
			if h.channels[uid] {
				f = h
			}
			h.mu.Unlock()
		}
	}
	m.mu.Unlock()
	if f != nil && uid != "" {
		f.onHold(uid, ev == "MusicOnHoldStart")
	}
}

// ServeAudio accepts AudioSocket connections from pages to speakers.
func (m *Manager) ServeAudio(ln net.Listener) {
	sem := make(chan struct{}, maxLocalConns)
	for {
		sem <- struct{}{}
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { <-sem }()
			c.SetReadDeadline(time.Now().Add(5 * time.Second))
			k, p, err := readFrame(c)
			c.SetReadDeadline(time.Time{})
			if err != nil || k != kindUUID {
				c.Close()
				return
			}
			id, err := uuidString(p)
			if err != nil {
				c.Close()
				return
			}
			m.mu.Lock()
			s := m.pending[id]
			delete(m.pending, id)
			m.mu.Unlock()
			if s == nil {
				writeFrame(c, kindHangup, nil)
				c.Close()
				return
			}
			s.serve(c)
		}()
	}
}

// maxLocalConns bounds connections to the loopback audio listeners (page
// audio and the hold hub), so a stray local client can't exhaust memory.
const maxLocalConns = 128

func (m *Manager) addPending(id string, s *pageSess) {
	m.mu.Lock()
	m.pending[id] = s
	m.mu.Unlock()
}

func (m *Manager) dropPending(id string) {
	m.mu.Lock()
	delete(m.pending, id)
	m.mu.Unlock()
}
