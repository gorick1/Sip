package music

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Ringtones: a short-lived player plays a track, skips to the chosen spot
// and records a few seconds of it.

type recSink struct {
	mu      sync.Mutex
	armNext bool // start recording at the next track start
	armed   bool
	want    int
	buf     []byte
	done    chan struct{}
	starts  chan struct{}
}

func (c *recSink) Start(context.Context) error { return nil }
func (c *recSink) Stop()                       {}
func (c *recSink) Write(b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.armed || len(c.buf) >= c.want {
		return nil
	}
	c.buf = append(c.buf, b...)
	if len(c.buf) >= c.want {
		c.buf = c.buf[:c.want]
		close(c.done)
	}
	return nil
}

func (c *recSink) onTrack() {
	c.mu.Lock()
	if c.armNext {
		c.armNext, c.armed = false, true
	}
	c.mu.Unlock()
	select {
	case c.starts <- struct{}{}:
	default:
	}
}

// ErrBusy means another ringtone is being recorded.
var ErrBusy = errors.New("another ringtone is being made; try again in a moment")

// Capture records seconds of a track (by Music Assistant URI), starting
// offset seconds in. It returns 8 kHz 16-bit mono samples.
func (m *Manager) Capture(ctx context.Context, uri string, offset, seconds int) ([]byte, error) {
	if !m.capMu.TryLock() {
		return nil, ErrBusy
	}
	defer m.capMu.Unlock()
	m.mu.Lock()
	cfg, base := m.cfg, m.ctx
	m.mu.Unlock()
	if base == nil || !cfg.Enabled {
		return nil, errors.New("turn on Music Assistant first")
	}
	server := SlimServer(cfg)
	if server == "" {
		return nil, errors.New("set Music Assistant's address first")
	}
	sink := &recSink{want: seconds * 8000 * 2, done: make(chan struct{}), starts: make(chan struct{}, 4), armNext: offset == 0}
	p := &Player{Name: "SipDeck ringtone maker", MAC: macFor("capture", "1"), Server: server, Rate: 8000, FFmpeg: m.FFmpeg,
		Log: m.Log, FixedVolume: true, Sink: sink, OnTrack: sink.onTrack}
	pctx, stop := context.WithCancel(base)
	defer stop()
	go p.Run(pctx)

	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second+70*time.Second)
	defer cancel()
	s, err := m.Session(ctx)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if err := s.WaitPlayer(ctx, p.PlayerID(), 15*time.Second); err != nil {
		return nil, err
	}
	defer func() {
		c2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
		s.Queue(c2, p.PlayerID(), "stop")
		cancel2()
	}()
	if err := s.Play(ctx, p.PlayerID(), uri, PlayOptions{}); err != nil {
		return nil, err
	}
	wait := func(ch <-chan struct{}, d time.Duration, what string) error {
		select {
		case <-ch:
			return nil
		case <-ctx.Done():
			return errors.New("Music Assistant took too long " + what)
		case <-time.After(d):
			return errors.New("Music Assistant took too long " + what)
		}
	}
	if err := wait(sink.starts, 30*time.Second, "to start the track"); err != nil {
		return nil, err
	}
	if offset > 0 {
		sink.mu.Lock()
		sink.armNext = true
		sink.mu.Unlock()
		if err := s.Seek(ctx, p.PlayerID(), offset); err != nil {
			return nil, err
		}
		if err := wait(sink.starts, 30*time.Second, "to skip ahead"); err != nil {
			return nil, err
		}
	}
	if err := wait(sink.done, time.Duration(seconds)*time.Second+15*time.Second, "to play the track"); err != nil {
		return nil, err
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	return sink.buf, nil
}
