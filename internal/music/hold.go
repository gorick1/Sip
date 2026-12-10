package music

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Hold music from Music Assistant. Asterisk plays a "custom" class by
// running `sipdeck moh-stream <hub> <class>`, which copies the class's
// audio from the hub (a loopback socket here) to Asterisk. Each class has
// its own virtual player in Music Assistant; it plays while anyone is on
// hold and pauses a little after the last caller leaves. When Music
// Assistant isn't delivering, the class's own files play instead.

const (
	holdFrame    = 320 // 20 ms at 8 kHz, 16-bit
	holdFallback = 4 * time.Second
)

// holdPauseWait is how long Music Assistant keeps playing after the last
// caller leaves hold, so the next one picks up mid-song.
var holdPauseWait = 20 * time.Second

type holdFeed struct {
	m      *Manager
	id     string
	player *Player
	cancel context.CancelFunc

	in chan []byte // from Music Assistant

	mu       sync.Mutex
	class    store.MOHClass
	clients  map[chan []byte]struct{}
	channels map[string]bool // channels on hold (AMI unique ids)
	lastMA   time.Time
	asked    bool // we asked MA to play (and haven't paused)
	idleAt   time.Time
	fb       *wavLoop
	fbOn     bool
}

// holdSink takes the player's audio into the feed.
type holdSink struct{ f *holdFeed }

func (h holdSink) Start(context.Context) error { return nil }
func (h holdSink) Stop()                       {}
func (h holdSink) Write(b []byte) error {
	f := append([]byte(nil), b...)
	select {
	case h.f.in <- f:
	default:
		select { // running a little fast: drop the oldest
		case <-h.f.in:
		default:
		}
		select {
		case h.f.in <- f:
		default:
		}
	}
	return nil
}

func (f *holdFeed) setPlayer(p *Player) {
	f.mu.Lock()
	f.player = p
	f.asked = false
	f.mu.Unlock()
}

func (f *holdFeed) getPlayer() *Player {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.player
}

func (f *holdFeed) run(ctx context.Context) {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	silence := make([]byte, holdFrame)
	for {
		select {
		case <-ctx.Done():
			f.mu.Lock()
			if f.fb != nil {
				f.fb.close()
			}
			f.mu.Unlock()
			return
		case <-t.C:
		}
		var frame []byte
		select {
		case frame = <-f.in:
			// Keep latency low if the two clocks drift apart.
			for len(f.in) > 10 {
				<-f.in
			}
		default:
		}
		f.mu.Lock()
		now := time.Now()
		if frame != nil {
			f.lastMA = now
			if f.fbOn {
				f.fbOn = false
			}
		} else if len(f.channels) > 0 && now.Sub(f.lastMA) > holdFallback && (f.player == nil || now.Sub(f.idleAt) > holdFallback) {
			if !f.fbOn {
				f.fbOn = true
				if f.fb == nil {
					f.fb = &wavLoop{files: f.m.fallbackFiles(f.class)}
				}
				if f.m.Log != nil && len(f.fb.files) > 0 {
					f.m.Log.Info("hold music: Music Assistant isn't playing, using the class's own files", "class", f.class.Name)
				}
			}
			frame = f.fb.next()
		}
		if frame == nil {
			frame = silence
		}
		for c := range f.clients {
			select {
			case c <- frame:
			default: // a stalled listener doesn't hold up the others
			}
		}
		f.mu.Unlock()
	}
}

// onHold records a channel starting or stopping hold music, and starts or
// (a little later) pauses Music Assistant.
func (f *holdFeed) onHold(uid string, on bool) {
	f.mu.Lock()
	was := len(f.channels)
	if on {
		f.channels[uid] = true
	} else {
		delete(f.channels, uid)
	}
	now := len(f.channels)
	if was == 0 && now > 0 {
		f.idleAt = time.Now()
	}
	f.mu.Unlock()
	switch {
	case was == 0 && now > 0:
		go f.play()
	case was > 0 && now == 0:
		go func() {
			time.Sleep(holdPauseWait)
			f.mu.Lock()
			still := len(f.channels) == 0 && f.asked && f.player != nil
			var p *Player
			if still {
				f.asked = false
				p = f.player
			}
			f.mu.Unlock()
			if still {
				f.m.queue(p.PlayerID(), "pause")
			}
		}()
	}
}

func (f *holdFeed) play() {
	f.mu.Lock()
	cl, p := f.class, f.player
	asked := f.asked
	if p != nil {
		f.asked = true
	}
	f.mu.Unlock()
	if p == nil {
		return // Music Assistant is off: the class's files play
	}
	st := p.Status()
	if asked && st.State == "playing" {
		return // still playing from the last caller
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := f.m.api().Open(ctx)
	if err != nil {
		f.m.warn("hold music: couldn't reach Music Assistant", err)
		return
	}
	defer s.Close()
	if err := s.WaitPlayer(ctx, p.PlayerID(), 8*time.Second); err != nil {
		f.m.warn("hold music", err)
		return
	}
	// Resume where the last caller left off; start the playlist otherwise.
	if st.State == "paused" && s.Queue(ctx, p.PlayerID(), "play") == nil {
		return
	}
	if err := s.Play(ctx, p.PlayerID(), cl.Playlist, PlayOptions{Shuffle: cl.Shuffle, Repeat: true}); err != nil {
		f.m.warn("hold music: Music Assistant wouldn't play "+cl.PlaylistName, err)
	}
}

func (f *holdFeed) setClass(c store.MOHClass) {
	f.mu.Lock()
	old := f.class
	changed := old.Playlist != c.Playlist || old.Shuffle != c.Shuffle
	if !changed && old.Name == c.Name && strings.Join(old.Media, ",") == strings.Join(c.Media, ",") {
		f.mu.Unlock()
		return
	}
	f.class = c
	if f.fb != nil {
		f.fb.close()
		f.fb = nil
	}
	busy := len(f.channels) > 0
	if changed {
		f.asked = false
	}
	f.mu.Unlock()
	if changed && busy {
		go f.play()
	}
}

// ServeHold answers moh-stream: one line with the class id, then audio.
func (m *Manager) ServeHold(ln net.Listener) {
	sem := make(chan struct{}, maxLocalConns)
	for {
		sem <- struct{}{}
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { <-sem }()
			m.holdClient(c)
		}()
	}
}

func (m *Manager) holdClient(c net.Conn) {
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReaderSize(io.LimitReader(c, 64), 64).ReadString('\n')
	if err != nil {
		return
	}
	id := strings.TrimSpace(line)
	m.mu.Lock()
	f := m.holds[id]
	m.mu.Unlock()
	if f == nil {
		return
	}
	ch := make(chan []byte, 50)
	f.mu.Lock()
	f.clients[ch] = struct{}{}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.clients, ch)
		f.mu.Unlock()
	}()
	gone := make(chan struct{})
	go func() {
		c.SetReadDeadline(time.Time{})
		io.Copy(io.Discard, c)
		close(gone)
	}()
	for {
		select {
		case <-gone:
			return
		case b := <-ch:
			c.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := c.Write(b); err != nil {
				return
			}
		}
		m.mu.Lock()
		cur := m.holds[id]
		m.mu.Unlock()
		if cur != f {
			return // class removed or player restarted
		}
	}
}

func (m *Manager) fallbackFiles(c store.MOHClass) []string {
	var out []string
	for _, id := range c.Media {
		if store.ValidID(id) {
			out = append(out, filepath.Join(m.SoundsDir, id+".wav"))
		}
	}
	return out
}

// wavLoop plays 8 kHz 16-bit mono WAV files in turn, forever.
type wavLoop struct {
	files []string
	i     int
	f     *os.File
	left  int64
	fails int
}

func (w *wavLoop) close() {
	if w.f != nil {
		w.f.Close()
		w.f = nil
	}
}

func (w *wavLoop) next() []byte {
	if len(w.files) == 0 || w.fails > len(w.files) {
		return nil
	}
	for w.f == nil || w.left < holdFrame {
		w.close()
		path := w.files[w.i%len(w.files)]
		w.i++
		f, n, err := openWAVData(path)
		if err != nil {
			w.fails++
			if w.fails > len(w.files) {
				return nil
			}
			continue
		}
		w.fails = 0
		w.f, w.left = f, n
	}
	b := make([]byte, holdFrame)
	if _, err := io.ReadFull(w.f, b); err != nil {
		w.close()
		return nil
	}
	w.left -= holdFrame
	return b
}

// openWAVData opens a WAV file positioned at its sample data, which must be
// 8 kHz 16-bit mono PCM (what SipDeck converts every upload to).
func openWAVData(path string) (*os.File, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	var hdr [12]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil || string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		f.Close()
		return nil, 0, errors.New("not a WAV file")
	}
	okFmt := false
	for i := 0; i < 32; i++ {
		var ch [8]byte
		if _, err := io.ReadFull(f, ch[:]); err != nil {
			break
		}
		n := int64(binary.LittleEndian.Uint32(ch[4:]))
		switch string(ch[0:4]) {
		case "fmt ":
			b := make([]byte, min(n, 64))
			if _, err := io.ReadFull(f, b); err != nil || len(b) < 16 {
				f.Close()
				return nil, 0, errors.New("bad WAV header")
			}
			okFmt = binary.LittleEndian.Uint16(b[0:]) == 1 && binary.LittleEndian.Uint16(b[2:]) == 1 &&
				binary.LittleEndian.Uint32(b[4:]) == 8000 && binary.LittleEndian.Uint16(b[14:]) == 16
			if n > int64(len(b)) {
				f.Seek(n-int64(len(b)), io.SeekCurrent)
			}
		case "data":
			if !okFmt {
				f.Close()
				return nil, 0, errors.New("WAV isn't 8 kHz 16-bit mono")
			}
			return f, n, nil
		default:
			f.Seek(n+n%2, io.SeekCurrent)
		}
	}
	f.Close()
	return nil, 0, errors.New("WAV has no audio")
}

// WAV8k wraps 8 kHz 16-bit mono samples in a WAV header.
func WAV8k(pcm []byte) []byte {
	b := make([]byte, 44, 44+len(pcm))
	copy(b[0:], "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+len(pcm)))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 8000)
	binary.LittleEndian.PutUint32(b[28:], 16000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(len(pcm)))
	return append(b, pcm...)
}
