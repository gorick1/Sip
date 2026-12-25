package music

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeServer speaks the server side of Slimproto the way aioslimproto
// (Music Assistant's Squeezebox provider) does.
type fakeServer struct {
	t      *testing.T
	ln     net.Listener
	conn   net.Conn
	mu     sync.Mutex
	helo   []byte
	name   string
	events []string
	stamps map[string]uint32
	got    chan string
	seen   map[string]int // events not yet waited for
}

func newFakeServer(t *testing.T) *fakeServer {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeServer{t: t, ln: ln, got: make(chan string, 200), stamps: map[string]uint32{}, seen: map[string]int{}}
	t.Cleanup(func() { ln.Close() })
	return f
}

func (f *fakeServer) frame(cmd string, data []byte) {
	b := binary.BigEndian.AppendUint16(nil, uint16(len(data)+4))
	f.conn.Write(append(append(b, cmd...), data...))
}

// strm packs like aioslimproto._send_strm ("!cc5sBcBcBBBLHL").
func (f *fakeServer) strm(cmd, autostart byte, codec string, port uint16, ip net.IP, ts uint32, req string) {
	b := []byte{cmd, autostart}
	b = append(b, codec...)
	b = append(b, 200, '0', 0, '0', 0x20, 20, 0)
	b = binary.BigEndian.AppendUint32(b, ts)
	b = binary.BigEndian.AppendUint16(b, port)
	b = append(b, ip.To4()...)
	f.frame("strm", append(b, req...))
}

func (f *fakeServer) accept() {
	c, err := f.ln.Accept()
	if err != nil {
		f.t.Error(err)
		return
	}
	f.conn = c
	go func() {
		for {
			var h [8]byte
			if _, err := io.ReadFull(c, h[:]); err != nil {
				return
			}
			n := binary.BigEndian.Uint32(h[4:])
			p := make([]byte, n)
			if _, err := io.ReadFull(c, p); err != nil {
				return
			}
			op := string(h[:4])
			f.mu.Lock()
			switch op {
			case "HELO":
				f.helo = p
			case "SETD":
				if p[0] == 0 {
					f.name = string(bytes.TrimRight(p[1:], "\x00"))
				}
			case "STAT":
				ev := string(p[:4])
				f.events = append(f.events, ev)
				// aioslimproto: event + "!BBBLLLLHLLLLHLL" (47 bytes); server_timestamp last
				if len(p) >= 51 {
					f.stamps[ev] = binary.BigEndian.Uint32(p[4+43 : 4+47])
				}
				f.seen[ev]++
				f.got <- ev
			case "RESP":
				// as aioslimproto._process_resp: codc for the content type, then cont
				if strings.Contains(strings.ToLower(string(p)), "content-type: audio/wav") {
					f.frame("codc", []byte("p1321"))
				}
				f.frame("cont", []byte{0, 0, 0, 0, 0, 0, 0})
				f.seen["RESP"]++
				f.got <- "RESP"
			}
			f.mu.Unlock()
		}
	}()
}

func (f *fakeServer) waitFor(t *testing.T, ev string, d time.Duration) {
	t.Helper()
	f.mu.Lock()
	seen := f.seen[ev]
	if seen > 0 {
		f.seen[ev]--
	}
	f.mu.Unlock()
	if seen > 0 {
		return
	}
	deadline := time.After(d)
	for {
		select {
		case e := <-f.got:
			if e == ev {
				f.mu.Lock()
				f.seen[ev]--
				f.mu.Unlock()
				return
			}
		case <-deadline:
			f.mu.Lock()
			defer f.mu.Unlock()
			t.Fatalf("no %s within %s (events %v)", ev, d, f.events)
		}
	}
}

type captureSink struct {
	mu      sync.Mutex
	started int
	stopped int
	frames  [][]byte
}

func (c *captureSink) Start(context.Context) error {
	c.mu.Lock()
	c.started++
	c.mu.Unlock()
	return nil
}
func (c *captureSink) Stop() { c.mu.Lock(); c.stopped++; c.mu.Unlock() }
func (c *captureSink) Write(b []byte) error {
	c.mu.Lock()
	c.frames = append(c.frames, append([]byte(nil), b...))
	c.mu.Unlock()
	return nil
}

func (c *captureSink) loudFrames() (n int, peak int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range c.frames {
		loud := false
		for i := 0; i+1 < len(f); i += 2 {
			v := int(int16(binary.LittleEndian.Uint16(f[i:])))
			if v < 0 {
				v = -v
			}
			if v > peak {
				peak = v
			}
			if v > 500 {
				loud = true
			}
		}
		if loud {
			n++
		}
	}
	return
}

func sineWAV(t *testing.T, seconds string) []byte {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	out, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000:duration="+seconds,
		"-af", "volume=0.9", "-ac", "2", "-f", "wav", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPlayerPlaysAStream(t *testing.T) {
	wav := sineWAV(t, "1")
	var reqLine string
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqLine = r.Method + " " + r.URL.Path
		w.Header().Set("Content-Type", "audio/wav")
		w.Write(wav)
	}))
	defer hs.Close()
	srv := newFakeServer(t)
	sink := &captureSink{}
	p := &Player{Name: "Kitchen phones", MAC: [6]byte{0x02, 0x5d, 1, 2, 3, 4}, Server: srv.ln.Addr().String(), Sink: sink, Rate: 8000}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.Run(ctx)
	srv.accept()
	time.Sleep(200 * time.Millisecond)

	// HELO as aioslimproto parses it.
	srv.mu.Lock()
	helo := srv.helo
	srv.mu.Unlock()
	if len(helo) < 36 || helo[0] != 12 || !bytes.Equal(helo[2:8], p.MAC[:]) {
		t.Fatalf("bad HELO %q", helo)
	}
	caps := string(helo[36:])
	for _, want := range []string{"MaxSampleRate=8000", "pcm", "flc", "mp3", "Model=squeezelite"} {
		if !strings.Contains(caps, want) {
			t.Fatalf("capabilities %q missing %s", caps, want)
		}
	}
	if p.PlayerID() != "02:5d:01:02:03:04" {
		t.Fatal(p.PlayerID())
	}
	// Startup as in aioslimproto._process_helo.
	srv.frame("vers", []byte("7.9"))
	srv.frame("setd", []byte{0xFE})
	srv.frame("setd", []byte{0})
	srv.frame("aude", []byte{1, 1})
	half := uint32(math.Pow(10, -74*0.301/20) * 65536) // slider at 70: half volume on phones
	g := binary.BigEndian.AppendUint32(nil, half)
	audg := append(append(append(binary.BigEndian.AppendUint32(nil, 0), binary.BigEndian.AppendUint32(nil, 0)...), 1, 255), g...)
	srv.frame("audg", append(audg, g...))
	// play_url: flush, stop, then strm s with autostart 3 (wait for cont).
	srv.strm('f', '0', "p1321", 0, net.IPv4zero, 0, "")
	srv.strm('q', '0', "p1321", 0, net.IPv4zero, 0, "")
	hp := hs.Listener.Addr().(*net.TCPAddr)
	req := "GET /flow/abc.wav HTTP/1.0\r\nHost: x\r\nConnection: close\r\n\r\n"
	srv.strm('s', '3', "?????", uint16(hp.Port), hp.IP, 0, req)
	srv.waitFor(t, "STMc", 2*time.Second)
	srv.waitFor(t, "RESP", 2*time.Second)
	srv.waitFor(t, "STMs", 3*time.Second)
	// heartbeat
	srv.strm('t', '0', "p1321", 0, net.IPv4zero, 424242, "")
	srv.waitFor(t, "STMt", 2*time.Second)
	srv.waitFor(t, "STMd", 3*time.Second)
	srv.waitFor(t, "STMu", 4*time.Second)
	srv.mu.Lock()
	name, stamp := srv.name, srv.stamps["STMt"]
	srv.mu.Unlock()
	if name != "Kitchen phones" {
		t.Fatalf("player name %q", name)
	}
	if stamp != 424242 {
		t.Fatalf("heartbeat echoed %d", stamp)
	}
	if reqLine != "GET /flow/abc.wav" {
		t.Fatalf("stream request %q", reqLine)
	}
	loud, peak := sink.loudFrames()
	if loud < 40 || loud > 55 {
		t.Fatalf("expected ~50 frames of tone, got %d", loud)
	}
	// ffmpeg's sine is 1/8 full scale, ×0.9, −3 dB stereo→mono ≈ 2606; half volume ≈ 1303
	if math.Abs(float64(peak)-1303) > 200 {
		t.Fatalf("volume not applied: peak %d", peak)
	}
	sink.mu.Lock()
	fsize := len(sink.frames[0])
	sink.mu.Unlock()
	if fsize != 320 {
		t.Fatalf("frame size %d", fsize)
	}
	// The sink is stopped after a few seconds of silence.
	time.Sleep(3500 * time.Millisecond)
	sink.mu.Lock()
	started, stopped := sink.started, sink.stopped
	sink.mu.Unlock()
	if started != 1 || stopped != 1 {
		t.Fatalf("sink started %d stopped %d", started, stopped)
	}
}

func TestPauseFlushAndRawPCM(t *testing.T) {
	// 3 s of raw 16 kHz mono PCM (no header), described only by codc.
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	raw, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=300:sample_rate=16000:duration=3",
		"-f", "s16le", "-ac", "1", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/pcm;rate=16000;bitrate=16;channels=1")
		w.Write(raw)
	}))
	defer hs.Close()
	srv := newFakeServer(t)
	sink := &captureSink{}
	p := &Player{Name: "Hold", MAC: [6]byte{2, 0, 0, 0, 0, 9}, Server: srv.ln.Addr().String(), Sink: sink, Rate: 16000}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.Run(ctx)
	srv.accept()
	hp := hs.Listener.Addr().(*net.TCPAddr)
	// autostart '1' (no cont) with the format in strm: 16-bit, 16 kHz, mono, little-endian
	srv.strm('s', '1', "p1711", uint16(hp.Port), hp.IP, 0, "GET /x HTTP/1.0\r\n\r\n")
	srv.waitFor(t, "STMs", 3*time.Second)
	time.Sleep(300 * time.Millisecond)
	srv.strm('p', '0', "p1321", 0, net.IPv4zero, 0, "")
	srv.waitFor(t, "STMp", time.Second)
	if p.Status().State != "paused" {
		t.Fatal("not paused")
	}
	n1, _ := sink.loudFrames()
	time.Sleep(400 * time.Millisecond)
	n2, _ := sink.loudFrames()
	if n2-n1 > 1 {
		t.Fatalf("audio kept flowing while paused (%d frames)", n2-n1)
	}
	srv.strm('u', '0', "p1321", 0, net.IPv4zero, 0, "")
	srv.waitFor(t, "STMr", time.Second)
	time.Sleep(300 * time.Millisecond)
	n3, _ := sink.loudFrames()
	if n3-n2 < 10 {
		t.Fatalf("audio didn't resume (%d frames)", n3-n2)
	}
	sink.mu.Lock()
	fsize := len(sink.frames[0])
	sink.mu.Unlock()
	if fsize != 640 {
		t.Fatalf("16 kHz frame size %d", fsize)
	}
	// stop: flushed and no more audio
	srv.strm('q', '0', "p1321", 0, net.IPv4zero, 0, "")
	srv.waitFor(t, "STMf", time.Second)
	time.Sleep(100 * time.Millisecond)
	n4, _ := sink.loudFrames()
	time.Sleep(300 * time.Millisecond)
	n5, _ := sink.loudFrames()
	if n5 != n4 {
		t.Fatalf("audio after stop (%d frames)", n5-n4)
	}
	if p.Status().State != "idle" {
		t.Fatal("not idle after stop")
	}
}

// A speaker's phones hang up as soon as someone pauses, and are paged again
// when the music goes on. A stream that is only waiting to start is no pause.
func TestPauseHangsUp(t *testing.T) {
	p := &Player{Name: "x", Rate: 8000, Sink: &captureSink{}, out: make(chan frame, 50), flushed: make(chan struct{}, 1)}
	sink := p.Sink.(*captureSink)
	counts := func() (int, int) { sink.mu.Lock(); defer sink.mu.Unlock(); return sink.started, sink.stopped }
	expect := func(what string, starts, stops int) {
		t.Helper()
		end := time.Now().Add(time.Second)
		for {
			a, b := counts()
			if a == starts && b == stops {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%s: started %d stopped %d, want %d and %d", what, a, b, starts, stops)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.stream = &stream{player: p}
	p.state = "playing"
	go p.output(ctx)
	play := func() { p.out <- frame{b: make([]byte, 320), s: p.stream} }
	play()
	expect("playing", 1, 0)
	p.pause(true)
	expect("paused", 1, 1)
	p.pause(false)
	play()
	expect("resumed", 2, 1)
	p.mu.Lock()
	p.state, p.held = "paused", true // the next track, buffering
	p.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	expect("next track loading", 2, 1)
}

func TestReconnects(t *testing.T) {
	srv := newFakeServer(t)
	p := &Player{Name: "x", MAC: [6]byte{2, 0, 0, 0, 0, 1}, Server: srv.ln.Addr().String(), Sink: &captureSink{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.Run(ctx)
	srv.accept()
	time.Sleep(100 * time.Millisecond)
	if !p.Status().Connected {
		t.Fatal("not connected")
	}
	srv.conn.Close()
	srv.accept() // comes back after the back-off
	time.Sleep(100 * time.Millisecond)
	if !p.Status().Connected {
		t.Fatal("didn't reconnect")
	}
}

// A strm naming another host must not make the player connect there.
func TestStreamOnlyFromServerHost(t *testing.T) {
	other, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skip("no 127.0.0.2 on this host")
	}
	defer other.Close()
	hit := make(chan struct{}, 1)
	go func() {
		if c, err := other.Accept(); err == nil {
			c.Close()
			hit <- struct{}{}
		}
	}()
	srv := newFakeServer(t)
	p := &Player{Name: "Spk", MAC: [6]byte{2, 0, 0, 0, 0, 7}, Server: srv.ln.Addr().String(), Sink: &captureSink{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.Run(ctx)
	srv.accept()
	time.Sleep(200 * time.Millisecond)
	oa := other.Addr().(*net.TCPAddr)
	srv.strm('s', '1', "p1321", uint16(oa.Port), oa.IP, 0, "GET /x HTTP/1.0\r\n\r\n")
	select {
	case <-hit:
		t.Fatal("player connected to a host other than the server")
	case <-time.After(800 * time.Millisecond):
	}
	if st := p.Status().State; st == "playing" {
		t.Fatalf("state %q after refused strm", st)
	}
}

func TestPhoneGain(t *testing.T) {
	// What Music Assistant sends at each slider position, and what phones get.
	for _, c := range []struct{ sent, min, max float64 }{
		{0, 0, 0}, {77.0 / 65536, 0.14, 0.18}, {966.0 / 65536, 0.29, 0.34}, {1, 1, 1}, {1.9, 1, 1},
	} {
		if g := phoneGain(c.sent); g < c.min || g > c.max {
			t.Errorf("phoneGain(%v) = %v, want %v to %v", c.sent, g, c.min, c.max)
		}
	}
}
