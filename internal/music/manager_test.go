package music

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/ami"
	"github.com/gorick1/Sip/internal/music/matest"
	"github.com/gorick1/Sip/internal/store"
)

// fakeAsterisk answers OriginateMusic the way the page dialplan does:
// it connects to the AudioSocket address and listens.
type fakeAsterisk struct {
	mu     sync.Mutex
	pages  []string
	frames int
	loud   int
	ended  int
}

func (a *fakeAsterisk) OriginateMusic(ctx context.Context, group, uuid, addr string) error {
	a.mu.Lock()
	a.pages = append(a.pages, group)
	a.mu.Unlock()
	go func() {
		time.Sleep(300 * time.Millisecond) // phones answering
		c, err := net.Dial("tcp", addr)
		if err != nil {
			return
		}
		defer c.Close()
		u := strings.ReplaceAll(uuid, "-", "")
		var b [16]byte
		for i := range b {
			var x byte
			for _, ch := range u[2*i : 2*i+2] {
				x <<= 4
				if ch <= '9' {
					x |= byte(ch - '0')
				} else {
					x |= byte(ch-'a') + 10
				}
			}
			b[i] = x
		}
		writeFrame(c, kindUUID, b[:])
		for {
			k, p, err := readFrame(c)
			if err != nil || k == kindHangup {
				a.mu.Lock()
				a.ended++
				a.mu.Unlock()
				return
			}
			a.mu.Lock()
			a.frames++
			if peak(p) > 1000 { // 8000 at volume 20
				a.loud++
			}
			a.mu.Unlock()
		}
	}()
	return nil
}

func peak(p []byte) int {
	m := 0
	for i := 0; i+1 < len(p); i += 2 {
		v := int(int16(binary.LittleEndian.Uint16(p[i:])))
		if v < 0 {
			v = -v
		}
		m = max(m, v)
	}
	return m
}

func waitUntil(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for !ok() {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestManager(t *testing.T) {
	if _, err := os.Stat("/usr/bin/ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	ma := &matest.Server{Token: "tok-abcdefghijklmnopqrstuvwxyz",
		Playlists: []matest.Playlist{{Name: "Lobby", URI: "library://playlist/1"}},
		Tracks:    []matest.Track{{Name: "Bells", URI: "library://track/7", Artist: "Ringers"}}}
	if err := ma.Start("127.0.0.1:0", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer ma.Close()

	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	sounds := filepath.Join(dir, "sounds")
	os.MkdirAll(sounds, 0o755)
	// a fallback file for the hold class: 1 s of a loud square wave
	pcm := make([]byte, 16000)
	for i := 0; i < 8000; i++ {
		v := int16(12000)
		if i%20 < 10 {
			v = -12000
		}
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(v))
	}
	fbID, grp, spk, cls := store.NewID(), store.NewID(), store.NewID(), store.NewID()
	os.WriteFile(filepath.Join(sounds, fbID+".wav"), WAV8k(pcm), 0o644)
	err = st.Update(false, func(s *store.State) error {
		s.Media = append(s.Media, store.Media{ID: fbID, Name: "Backup tune", Category: "moh", Seconds: 1, CreatedAt: time.Now()})
		ext := store.NewID()
		s.Extensions = append(s.Extensions, store.Extension{ID: ext, Number: "201", Name: "Kitchen", Secret: "abcdefghijkl12", Codecs: []string{"ulaw"}, MaxContacts: 1})
		s.PageGroups = append(s.PageGroups, store.PageGroup{ID: grp, Name: "Kitchen", Number: "7001", Members: []string{ext}})
		s.MOHClasses = append(s.MOHClasses, store.MOHClass{ID: cls, Name: "Lobby", Source: "ma", Playlist: "library://playlist/1",
			PlaylistName: "Lobby", Media: []string{fbID}, Shuffle: true})
		s.Music = store.MusicSettings{Enabled: true, URL: ma.URL, Token: ma.Token, Server: ma.SlimAddr,
			Speakers: []store.Speaker{{ID: spk, Name: "Kitchen phones", PageGroup: grp}}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ast := &fakeAsterisk{}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	hub, _ := net.Listen("tcp", "127.0.0.1:0")
	defer hub.Close()
	holdPauseWait = time.Second
	m := &Manager{Store: st, PBX: ast, FFmpeg: "/usr/bin/ffmpeg", SoundsDir: sounds, AudioAddr: ln.Addr().String()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.ServeAudio(ln)
	go m.ServeHold(hub)
	m.Start(ctx)

	waitUntil(t, 5*time.Second, "both players in MA", func() bool { return len(ma.Players()) == 2 })
	names := map[string]bool{}
	for _, p := range ma.Players() {
		names[p.Name] = true
	}
	if !names["Kitchen phones"] || !names["SipDeck hold: Lobby"] {
		t.Fatalf("player names %v", names)
	}
	ps := m.Players()
	if len(ps) != 2 {
		t.Fatalf("players %+v", ps)
	}

	// --- Music Assistant plays to the speaker: the page group is paged
	spkID, _ := m.SpeakerPlayer(spk)
	s, err := m.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if spkID, err = s.WaitPlayer(ctx, spkID, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := s.Play(ctx, spkID, "library://playlist/1", PlayOptions{}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 8*time.Second, "music on the page", func() bool { ast.mu.Lock(); defer ast.mu.Unlock(); return ast.loud > 50 })
	ast.mu.Lock()
	if len(ast.pages) != 1 || ast.pages[0] != grp {
		t.Errorf("pages %v", ast.pages)
	}
	ast.mu.Unlock()
	s.Queue(ctx, spkID, "stop")
	waitUntil(t, 8*time.Second, "page to hang up", func() bool { ast.mu.Lock(); defer ast.mu.Unlock(); return ast.ended == 1 })
	s.Close()

	// --- hold music: a caller goes on hold, MA starts the playlist
	c, err := net.Dial("tcp", hub.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte(cls + "\n"))
	var mu sync.Mutex
	loud, quiet, fbLoud := 0, 0, 0
	go func() {
		b := make([]byte, holdFrame)
		for {
			c.SetReadDeadline(time.Now().Add(10 * time.Second))
			if _, err := readFull(c, b); err != nil {
				return
			}
			mu.Lock()
			if pk := peak(b); pk > 2000 && pk < 11000 {
				loud++ // MA's tone (the fallback is louder)
			} else if pk >= 11000 && pk <= 12500 {
				fbLoud++
			} else if pk == 0 {
				quiet++
			}
			mu.Unlock()
		}
	}()
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	if loud > 0 || quiet < 5 {
		t.Errorf("before hold: loud %d quiet %d", loud, quiet)
	}
	mu.Unlock()
	m.OnAMI(ami.Message{"Event": "MusicOnHoldStart", "Class": "sipdeck-" + cls, "Uniqueid": "1.1"})
	waitUntil(t, 10*time.Second, "hold music from MA", func() bool { mu.Lock(); defer mu.Unlock(); return loud > 50 })
	hp := matest.PlayerID(holdPlayerID(m, cls))
	if !hasCommand(ma.Commands(), "player_queues/play_media "+hp+" library://playlist/1") ||
		!hasCommand(ma.Commands(), "player_queues/shuffle "+hp) {
		t.Errorf("commands %v", ma.Commands())
	}
	if ps := m.Players(); !anyOnHold(ps) {
		t.Errorf("on-hold count not shown: %+v", ps)
	}

	// --- the caller leaves: MA is paused after a while (shortened here)
	m.OnAMI(ami.Message{"Event": "MusicOnHoldStop", "Uniqueid": "1.1"})
	waitUntil(t, holdPauseWait+5*time.Second, "pause", func() bool { return hasCommand(ma.Commands(), "player_queues/pause "+hp) })

	// --- a ringtone: 2 s from 5 s into a track (the fake plays louder
	// after a seek, so the recording must come from after it)
	rt, err := m.Capture(ctx, "library://track/7", 5, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(rt) != 2*8000*2 {
		t.Errorf("ringtone is %d bytes", len(rt))
	}
	if pk := peak(rt[4000:]); pk < 13000 {
		t.Errorf("ringtone peak %d: recorded before the seek?", pk)
	}
	if !hasCommand(ma.Commands(), "player_queues/seek "+matest.PlayerID(macString(macFor("capture", "1")))) {
		t.Errorf("no seek: %v", ma.Commands())
	}

	// --- MA goes away: the class's own file plays instead
	ma.Close()
	time.Sleep(500 * time.Millisecond)
	m.OnAMI(ami.Message{"Event": "MusicOnHoldStart", "Class": "sipdeck-" + cls, "Uniqueid": "1.2"})
	waitUntil(t, 10*time.Second, "fallback file", func() bool { mu.Lock(); defer mu.Unlock(); return fbLoud > 25 })
}

func macString(m [6]byte) string { return (&Player{MAC: m}).PlayerID() }
func readFull(c net.Conn, b []byte) (int, error) {
	n := 0
	for n < len(b) {
		k, err := c.Read(b[n:])
		n += k
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func holdPlayerID(m *Manager, cls string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.players["moh:"+cls].p.PlayerID()
}

func hasCommand(cmds []string, want string) bool {
	for _, c := range cmds {
		if c == want {
			return true
		}
	}
	return false
}

func anyOnHold(ps []PlayerStatus) bool {
	for _, p := range ps {
		if p.OnHold > 0 {
			return true
		}
	}
	return false
}

// With Music Assistant off, a Music Assistant class still plays its own files.
func TestHoldFallbackWhileOff(t *testing.T) {
	dir := t.TempDir()
	st, _ := store.Open(dir)
	pcm := make([]byte, 16000)
	for i := 0; i < 8000; i++ {
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16(12000)))
	}
	fb, cls := store.NewID(), store.NewID()
	os.WriteFile(filepath.Join(dir, fb+".wav"), WAV8k(pcm), 0o644)
	if err := st.Update(false, func(s *store.State) error {
		s.Media = append(s.Media, store.Media{ID: fb, Name: "Tune", Category: "moh", Seconds: 1, CreatedAt: time.Now()})
		s.MOHClasses = append(s.MOHClasses, store.MOHClass{ID: cls, Name: "Lobby", Source: "ma", Playlist: "library://playlist/1", PlaylistName: "Lobby", Media: []string{fb}})
		s.Music = store.MusicSettings{Enabled: false, URL: "http://127.0.0.1:1"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	hub, _ := net.Listen("tcp", "127.0.0.1:0")
	defer hub.Close()
	m := &Manager{Store: st, SoundsDir: dir}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.ServeHold(hub)
	m.Start(ctx)
	if len(m.Players()) != 0 {
		t.Fatalf("players while off: %+v", m.Players())
	}
	c, err := net.Dial("tcp", hub.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte(cls + "\n"))
	m.OnAMI(ami.Message{"Event": "MusicOnHoldStart", "Class": "sipdeck-" + cls, "Uniqueid": "9.1"})
	b := make([]byte, holdFrame)
	start := time.Now()
	for {
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := readFull(c, b); err != nil {
			t.Fatal(err)
		}
		if peak(b) == 12000 {
			break
		}
		if time.Since(start) > holdFallback {
			t.Fatal("fallback files didn't play right away")
		}
	}
	// The class going back to files removes the feed.
	st.Update(false, func(s *store.State) error {
		s.MOHClasses[0].Source, s.MOHClasses[0].Playlist, s.MOHClasses[0].PlaylistName = "", "", ""
		return nil
	})
	m.Reload()
	m.mu.Lock()
	n := len(m.holds)
	m.mu.Unlock()
	if n != 0 {
		t.Error("feed kept for a files class")
	}
}
