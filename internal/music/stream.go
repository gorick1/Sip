package music

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const frameMS = 20

// stream is one track: HTTP from Music Assistant → ffmpeg → frames.
type stream struct {
	player   *Player
	cancel   context.CancelFunc
	done     chan struct{}
	cont     chan struct{}
	contOnce sync.Once
	addr     string
	req      string
	waitCont bool
	params   strm
	codc     []byte
	resume   chan struct{}

	received atomic.Uint64 // HTTP body bytes
	buffered atomic.Int64
	played   atomic.Int64 // frames output
	started  atomic.Bool  // STMs sent
	decoded  atomic.Bool  // ffmpeg finished (STMd sent)
	ended    atomic.Bool  // STMu sent
	dead     atomic.Bool  // flushed/replaced
	thresh   atomic.Bool  // STMl sent
}

func (s *stream) setPaused(bool) {}

type frame struct {
	b []byte
	s *stream
}

// frameBytes is 20 ms of 16-bit mono at the player's rate.
func (p *Player) frameBytes() int { return p.rate() / 1000 * frameMS * 2 }

func (s *stream) run(ctx context.Context) {
	defer close(s.done)
	p := s.player
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "tcp", s.addr)
	if err != nil {
		p.logf("stream connect failed", "err", err)
		p.send("DSCO", []byte{2}) // 2 = connection failed
		s.decoded.Store(true)
		return
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	req := s.req
	if req == "" {
		return
	}
	if _, err := io.WriteString(c, req); err != nil {
		return
	}
	br := bufio.NewReaderSize(c, 64<<10)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		p.send("DSCO", []byte{4})
		s.decoded.Store(true)
		return
	}
	defer resp.Body.Close()
	p.sendResp(resp)
	if s.waitCont {
		select {
		case <-s.cont:
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
			return
		}
	}
	if resp.StatusCode >= 300 {
		s.decoded.Store(true)
		p.send("DSCO", []byte{4})
		return
	}
	p.stat("STMh", 0)
	err = s.decode(ctx, resp)
	if ctx.Err() != nil {
		return
	}
	p.send("DSCO", []byte{0})
	if err != nil {
		p.logf("decode failed", "err", err)
		p.stat("STMn", 0)
	}
	s.decoded.Store(true)
	p.stat("STMd", 0) // decoder ready for the next track
}

// ffmpegInput picks ffmpeg's input format: raw PCM needs to be described,
// anything with a header (WAV, FLAC, MP3) is probed.
func (s *stream) ffmpegInput(contentType string, peek []byte) []string {
	// Formats with a header get their demuxer forced (never probed), so a
	// stream can't make ffmpeg read a playlist or anything else.
	if len(peek) >= 4 {
		switch {
		case string(peek[:4]) == "RIFF":
			return []string{"-f", "wav"}
		case string(peek[:4]) == "fLaC":
			return []string{"-f", "flac"}
		case string(peek[:3]) == "ID3" || (peek[0] == 0xff && peek[1]&0xe0 == 0xe0):
			return []string{"-f", "mp3"}
		}
	}
	s.player.mu.Lock() // codc arrives on the control connection's goroutine
	codc := s.codc
	s.player.mu.Unlock()
	if codc == nil {
		p := s.params
		codc = []byte{p.format, p.size, p.rate, p.channels, p.end}
	}
	switch {
	case codc[0] == 'f':
		return []string{"-f", "flac"}
	case codc[0] == 'm':
		return []string{"-f", "mp3"}
	}
	// Anything else is read as raw PCM (the codec's parameters, or CD audio).
	rates := map[byte]string{'0': "11025", '1': "22050", '2': "32000", '3': "44100", '4': "48000", '5': "8000",
		'6': "12000", '7': "16000", '8': "24000", '9': "96000"}
	sizes := map[byte]string{'0': "8", '1': "16", '2': "24", '3': "32"}
	rate, ok1 := rates[codc[2]]
	bits, ok2 := sizes[codc[1]]
	ch := string(codc[3])
	if !ok1 || !ok2 || (ch != "1" && ch != "2") {
		rate, bits, ch = "44100", "16", "2"
	}
	end := "le"
	if codc[4] == '0' {
		end = "be"
	}
	f := "s" + bits + end
	if bits == "8" {
		f = "u8"
	}
	return []string{"-f", f, "-ar", rate, "-ac", ch}
}

func (s *stream) decode(ctx context.Context, resp *http.Response) error {
	p := s.player
	body := bufio.NewReaderSize(resp.Body, 32<<10)
	peek, _ := body.Peek(4)
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-protocol_whitelist", "pipe"}
	args = append(args, s.ffmpegInput(resp.Header.Get("Content-Type"), peek)...)
	args = append(args, "-i", "pipe:0", "-vn", "-ac", "1", "-ar", fmt.Sprint(p.rate()), "-f", "s16le", "pipe:1")
	ff := p.FFmpeg
	if ff == "" {
		ff = "ffmpeg"
	}
	cmd := exec.CommandContext(ctx, ff, args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var errBuf strings.Builder
	cmd.Stderr = &limitWriter{w: &errBuf, n: 2000}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		n, _ := io.Copy(in, &countReader{r: body, n: &s.received})
		_ = n
		in.Close()
	}()
	fb := p.frameBytes()
	for {
		b := make([]byte, fb)
		n, err := io.ReadFull(out, b)
		if n > 0 {
			if n < fb {
				clear(b[n:])
			}
			select {
			case p.out <- frame{b: b, s: s}:
				s.buffered.Add(int64(fb))
				if a := s.params.autostart; (a == '0' || a == '2') && s.buffered.Load() >= int64(10*fb) && s.thresh.CompareAndSwap(false, true) {
					p.stat("STMl", 0) // buffer threshold reached: ready to start
				}
			case <-ctx.Done():
				cmd.Wait()
				return nil
			}
		}
		if err != nil {
			break
		}
	}
	if err := cmd.Wait(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(errBuf.String()))
	}
	return nil
}

type countReader struct {
	r io.Reader
	n *atomic.Uint64
}

func (c *countReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n.Add(uint64(n))
	return n, err
}

type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(b []byte) (int, error) {
	if l.n > 0 {
		k := min(len(b), l.n)
		l.w.Write(b[:k])
		l.n -= k
	}
	return len(b), nil
}

// ---- the output: one per player, real-time, shared by consecutive tracks ----

// output plays frames to the sink every 20 ms. The sink (e.g. a page to the
// phones) stays up across tracks, and is stopped after idleHangup of silence
// or PauseHangup of pause.
func (p *Player) output(ctx context.Context) {
	const idleHangup = 3 * time.Second
	const heldHangup = time.Minute // a new stream that never starts
	silence := make([]byte, p.frameBytes())
	active := false
	var lastAudio, pausedAt time.Time
	stopSink := func() {
		if active {
			p.Sink.Stop()
			active = false
		}
	}
	defer stopSink()
	next := time.Now()
	for {
		next = next.Add(frameMS * time.Millisecond)
		if d := time.Until(next); d > 0 {
			select {
			case <-ctx.Done():
				return
			case <-p.flushed:
				// drop queued audio from a flushed stream
				p.drain()
				continue
			case <-time.After(d):
			}
		} else if d < -time.Second {
			next = time.Now() // fell far behind (machine was busy): don't burst
		}
		p.mu.Lock()
		paused, limit := p.state == "paused", p.PauseHangup
		if p.held {
			limit = max(limit, heldHangup)
		}
		p.mu.Unlock()
		if paused {
			if pausedAt.IsZero() {
				pausedAt = time.Now()
			}
			if active && time.Since(pausedAt) >= limit {
				stopSink()
			} else if active {
				p.Sink.Write(silence)
			}
			continue
		}
		pausedAt = time.Time{}
		select {
		case f := <-p.out:
			f.s.buffered.Add(-int64(len(f.b)))
			if f.s.dead.Load() {
				continue
			}
			if !active {
				if err := p.Sink.Start(ctx); err != nil {
					p.logf("speaker start failed", "err", err)
					if p.Log != nil {
						p.Log.Warn("music: couldn't start playing on the phones", "player", p.Name, "err", err)
					}
				}
				active = true
			}
			if f.s.started.CompareAndSwap(false, true) {
				p.stat("STMs", 0)
				if p.OnTrack != nil {
					p.OnTrack()
				}
			}
			if !p.FixedVolume {
				applyGain(f.b, p.volume())
			}
			p.Sink.Write(f.b)
			f.s.played.Add(1)
			lastAudio = time.Now()
		default:
			p.mu.Lock()
			s := p.stream
			p.mu.Unlock()
			if s != nil && s.decoded.Load() && s.started.Load() && s.ended.CompareAndSwap(false, true) {
				p.stat("STMu", 0) // end of playback
			}
			if active && time.Since(lastAudio) > idleHangup {
				stopSink()
			} else if active {
				p.Sink.Write(silence)
			}
		}
	}
}

func (p *Player) drain() {
	for {
		select {
		case f := <-p.out:
			f.s.buffered.Add(-int64(len(f.b)))
		default:
			return
		}
	}
}

func applyGain(b []byte, g float64) {
	if g >= 0.999 && g <= 1.001 {
		return
	}
	for i := 0; i+1 < len(b); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(b[i:]))) * g
		if v > 32767 {
			v = 32767
		} else if v < -32768 {
			v = -32768
		}
		binary.LittleEndian.PutUint16(b[i:], uint16(int16(v)))
	}
}
