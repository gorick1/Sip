// Package music makes SipDeck's phones and hold music Music Assistant
// players. Each one is a virtual Squeezebox: it connects to Music Assistant's
// Slimproto server (TCP 3483), is told where to fetch the stream over HTTP,
// decodes it with ffmpeg to 8 or 16 kHz mono and hands 20 ms frames to a
// Sink (a page to the phones, the hold-music feed, or a capture).
package music

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sink receives decoded audio: signed 16-bit little-endian mono at the
// player's Rate, in 20 ms frames, paced in real time.
type Sink interface {
	// Start is called when audio is about to flow (e.g. page the phones).
	Start(ctx context.Context) error
	Write(frame []byte) error
	// Stop is called when playback stops or pauses for a while.
	Stop()
}

// Player is one virtual Squeezebox.
type Player struct {
	Name   string
	MAC    [6]byte
	Server string // host:3483
	Rate   int    // 8000 or 16000
	FFmpeg string
	Sink   Sink
	Log    *slog.Logger
	// PauseHangup is how long a pause may last before the sink is stopped;
	// 0 stops it at once.
	PauseHangup time.Duration
	// FixedVolume ignores Music Assistant's volume (hold music, ringtones).
	FixedVolume bool
	// OnTrack, if set, is called as each new stream's first audio plays.
	OnTrack func()

	mu        sync.Mutex
	conn      net.Conn
	wmu       sync.Mutex
	peer      net.IP // address of the Slimproto server we are connected to
	stream    *stream
	gain      float64 // 0..1+
	connected bool
	state     string // idle|playing|paused
	held      bool   // paused only until the server starts the new stream
	start     time.Time
	out       chan frame
	flushed   chan struct{}
}

// PlayerID is the id this player connects with (its MAC). Music Assistant 2.11
// and later has its own id for the player: see Session.WaitPlayer.
func (p *Player) PlayerID() string {
	m := p.MAC
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", m[0], m[1], m[2], m[3], m[4], m[5])
}

// Status is shown in the web page.
type Status struct {
	Connected bool   `json:"connected"`
	State     string `json:"state"`
}

func (p *Player) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.state
	if st == "" {
		st = "idle"
	}
	return Status{Connected: p.connected, State: st}
}

func (p *Player) logf(msg string, args ...any) {
	if p.Log != nil {
		p.Log.Debug(msg, append([]any{"player", p.Name}, args...)...)
	}
}

// Run keeps the player connected until ctx ends.
func (p *Player) Run(ctx context.Context) {
	p.start = time.Now()
	p.gain = 1
	p.out = make(chan frame, 50) // 1 s
	p.flushed = make(chan struct{}, 1)
	go p.output(ctx)
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		began := time.Now()
		err := p.session(ctx)
		p.mu.Lock()
		p.connected = false
		p.mu.Unlock()
		p.stopStream()
		if ctx.Err() != nil {
			return
		}
		if time.Since(began) > time.Minute {
			backoff = 2 * time.Second
		}
		p.logf("slimproto disconnected", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (p *Player) jiffies() uint32 { return uint32(time.Since(p.start).Milliseconds()) }

// ---- client → server ----

func (p *Player) send(op string, payload []byte) error {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if p.conn == nil {
		return errors.New("not connected")
	}
	b := make([]byte, 8, 8+len(payload))
	copy(b, op)
	binary.BigEndian.PutUint32(b[4:], uint32(len(payload)))
	p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := p.conn.Write(append(b, payload...))
	return err
}

// Capabilities: a squeezelite-style player that can play up to 16 kHz, so
// Music Assistant resamples for the phones itself.
func (p *Player) helo() []byte {
	b := make([]byte, 36)
	b[0] = 12 // squeezeplay (not "Logitech firmware": any format/rate is offered)
	b[1] = 0
	copy(b[2:8], p.MAC[:])
	copy(b[8:24], p.MAC[:]) // uuid
	caps := "Model=squeezelite,ModelName=SipDeck,Firmware=sipdeck," +
		"MaxSampleRate=" + strconv.Itoa(p.rate()) + ",pcm,flc,mp3"
	return append(b, caps...)
}

func (p *Player) rate() int {
	if p.Rate == 16000 {
		return 16000
	}
	return 8000
}

// stat sends a STAT event with the current stream counters.
func (p *Player) stat(event string, serverTS uint32) {
	var recv uint64
	var elapsedMS uint32
	var bufFull uint32
	p.mu.Lock()
	if s := p.stream; s != nil {
		recv = s.received.Load()
		elapsedMS = uint32(s.played.Load() * 20)
		bufFull = uint32(s.buffered.Load())
	}
	p.mu.Unlock()
	b := make([]byte, 4, 53)
	copy(b, event)
	b = append(b, 0, 0, 0)                        // crlf, mas init, mas mode
	b = binary.BigEndian.AppendUint32(b, 1<<20)   // stream buffer size
	b = binary.BigEndian.AppendUint32(b, bufFull) // fullness
	b = binary.BigEndian.AppendUint64(b, recv)    // bytes received
	b = binary.BigEndian.AppendUint16(b, 0xffff)  // signal strength (wired)
	b = binary.BigEndian.AppendUint32(b, p.jiffies())
	b = binary.BigEndian.AppendUint32(b, 1<<16) // output buffer size
	b = binary.BigEndian.AppendUint32(b, 0)     // output fullness
	b = binary.BigEndian.AppendUint32(b, elapsedMS/1000)
	b = binary.BigEndian.AppendUint16(b, 0)         // voltage
	b = binary.BigEndian.AppendUint32(b, elapsedMS) // elapsed ms
	b = binary.BigEndian.AppendUint32(b, serverTS)
	b = binary.BigEndian.AppendUint16(b, 0) // error code
	p.send("STAT", b)
}

// ---- the control connection ----

func (p *Player) session(ctx context.Context) error {
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "tcp", p.Server)
	if err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	p.wmu.Lock()
	p.conn = c
	p.wmu.Unlock()
	var peer net.IP
	if ta, ok := c.RemoteAddr().(*net.TCPAddr); ok {
		peer = ta.IP
	}
	p.mu.Lock()
	p.peer = peer
	p.mu.Unlock()
	defer func() { p.wmu.Lock(); p.conn = nil; p.wmu.Unlock() }()
	if err := p.send("HELO", p.helo()); err != nil {
		return err
	}
	p.mu.Lock()
	p.connected = true
	p.mu.Unlock()
	br := bufio.NewReader(c)
	for {
		// The server sends a heartbeat (strm t) every 5 s.
		c.SetReadDeadline(time.Now().Add(35 * time.Second))
		var hdr [2]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return err
		}
		n := int(binary.BigEndian.Uint16(hdr[:]))
		if n < 4 || n > 4096 {
			return errors.New("bad frame from server")
		}
		f := make([]byte, n)
		if _, err := io.ReadFull(br, f); err != nil {
			return err
		}
		p.handle(ctx, string(f[:4]), f[4:])
	}
}

// strm layout (aioslimproto _send_strm, "!cc5sBcBcBBBLHL" + HTTP request).
type strm struct {
	cmd, autostart byte
	format         byte // p m f ...
	size, rate     byte // pcm codes
	channels, end  byte
	timestamp      uint32 // replay_gain field: server time for strm t, or ms for pause/unpause
	port           uint16
	ip             net.IP
	request        string
}

func parseStrm(b []byte) (strm, bool) {
	if len(b) < 24 {
		return strm{}, false
	}
	s := strm{cmd: b[0], autostart: b[1], format: b[2], size: b[3], rate: b[4], channels: b[5], end: b[6],
		timestamp: binary.BigEndian.Uint32(b[14:18]), port: binary.BigEndian.Uint16(b[18:20]),
		ip: net.IP(append([]byte(nil), b[20:24]...)), request: string(b[24:])}
	return s, true
}

func (p *Player) handle(ctx context.Context, cmd string, b []byte) {
	switch cmd {
	case "strm":
		s, ok := parseStrm(b)
		if !ok {
			return
		}
		switch s.cmd {
		case 't':
			p.stat("STMt", s.timestamp)
		case 's':
			p.startStream(ctx, s)
		case 'q', 'f':
			p.stopStream()
			p.stat("STMf", 0)
		case 'p':
			p.pause(true)
			p.stat("STMp", 0)
		case 'u':
			p.pause(false)
			p.stat("STMr", 0)
		case 'a':
			// skip ahead: not needed for phones
		}
	case "codc":
		// The server tells us the format after our RESP; ffmpeg probes it.
		p.mu.Lock()
		if s := p.stream; s != nil && len(b) >= 5 {
			s.codc = append([]byte(nil), b[:5]...)
		}
		p.mu.Unlock()
	case "cont":
		p.mu.Lock()
		if s := p.stream; s != nil {
			s.contOnce.Do(func() { close(s.cont) })
		}
		p.mu.Unlock()
	case "audg":
		if len(b) >= 18 {
			// new left gain, 16.16 fixed point
			g := float64(binary.BigEndian.Uint32(b[10:14])) / 65536
			p.mu.Lock()
			p.gain = phoneGain(g)
			p.mu.Unlock()
		}
	case "aude":
		if len(b) >= 1 && b[0] == 0 {
			p.stopStream()
		}
	case "setd":
		if len(b) >= 1 && b[0] == 0 {
			p.send("SETD", append([]byte{0}, append([]byte(p.Name), 0)...))
		}
	case "vers", "serv", "grfe", "grfb", "grfd", "ledc", "visu", "rtsp", "body":
	}
}

// phoneRange is how much quieter, in dB, the bottom of the volume slider is.
const phoneRange = 20

// phoneGain turns the gain Music Assistant sends into one that suits phones.
// Its volume slider covers 74 dB, made for hi-fi: at 20 (where new players
// start) that is -59 dB, which on a phone call is silence. Work out where the
// slider is and spread it over phoneRange instead; 0 is still silent.
func phoneGain(g float64) float64 {
	if g <= 0 {
		return 0
	}
	level := math.Max(0, math.Min(1, 1+20*math.Log10(g)/74))
	return math.Pow(10, -phoneRange*(1-level)/20)
}

func (p *Player) volume() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gain
}

func (p *Player) pause(on bool) {
	p.mu.Lock()
	s := p.stream
	p.held = false
	if s != nil {
		if on {
			p.state = "paused"
		} else {
			p.state = "playing"
		}
	}
	p.mu.Unlock()
	if s != nil {
		s.setPaused(on)
	}
}

// stopStream drops the current stream and any audio queued from it.
func (p *Player) stopStream() {
	p.mu.Lock()
	st := p.stream
	p.stream = nil
	p.state = "idle"
	p.mu.Unlock()
	if st != nil {
		st.dead.Store(true)
		st.cancel()
		<-st.done
	}
	select {
	case p.flushed <- struct{}{}:
	default:
	}
}

func (p *Player) startStream(ctx context.Context, s strm) {
	p.mu.Lock()
	prev := p.stream
	p.mu.Unlock()
	if prev != nil && !prev.decoded.Load() {
		// replaced mid-track (a flush normally comes first)
		p.stopStream()
	}
	host := s.ip.String()
	if s.ip.IsUnspecified() {
		host, _, _ = net.SplitHostPort(p.Server)
	} else if !p.streamHostAllowed(s.ip) {
		// A strm names any address to fetch audio from; only ever connect
		// back to the server itself, so the player can't be used to reach
		// other hosts or ports on the network.
		p.logf("refused stream from another host", "ip", s.ip.String())
		p.send("DSCO", []byte{2})
		return
	}
	sctx, cancel := context.WithCancel(ctx)
	st := &stream{player: p, cancel: cancel, done: make(chan struct{}), cont: make(chan struct{}),
		addr: net.JoinHostPort(host, strconv.Itoa(int(s.port))), req: s.request, waitCont: s.autostart >= '2',
		resume: make(chan struct{}, 1), params: s}
	p.mu.Lock()
	p.stream = st
	p.held = s.autostart != '1' && s.autostart != '3'
	if !p.held {
		p.state = "playing"
	} else {
		p.state = "paused" // held until the server says unpause (after STMl)
	}
	p.mu.Unlock()
	p.stat("STMc", 0)
	go st.run(sctx)
}

// streamHostAllowed reports whether ip is the Slimproto server we are
// connected to (Music Assistant serves audio from the same host).
func (p *Player) streamHostAllowed(ip net.IP) bool {
	p.mu.Lock()
	peer := p.peer
	p.mu.Unlock()
	return peer != nil && peer.Equal(ip)
}

// sendResp forwards the HTTP response head to the server (RESP), which
// answers with codc and cont.
func (p *Player) sendResp(resp *http.Response) {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP/1.%d %s\r\n", resp.ProtoMinor, resp.Status)
	for k, vs := range resp.Header {
		for _, v := range vs {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	b.WriteString("\r\n")
	p.send("RESP", []byte(b.String()))
}
