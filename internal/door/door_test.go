package door

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// fakeDoorbell is a tiny RTSP server that behaves like an ONVIF doorbell:
// digest auth, a PCMU microphone track and a PCMU backchannel track that
// is only offered when the client sends the ONVIF Require header.
type fakeDoorbell struct {
	ln        net.Listener
	user      string
	pass      string
	noBack    bool // answer 551 to the backchannel Require header
	micCodec  string
	mu        sync.Mutex
	got       []byte // backchannel payload received (PCMU)
	teardowns int
	requires  int
}

func newFake(t *testing.T) *fakeDoorbell {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeDoorbell{ln: ln, user: "admin", pass: "p@ss:w0rd", micCodec: "PCMU/8000"}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return f
}

func (f *fakeDoorbell) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

const fakeNonce = "abc123nonce"

func (f *fakeDoorbell) serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	playing := make(chan struct{})
	var once sync.Once
	var wmu sync.Mutex
	write := func(s string) { wmu.Lock(); io.WriteString(c, s); wmu.Unlock() }
	for {
		b, err := br.Peek(1)
		if err != nil {
			return
		}
		if b[0] == '$' {
			var h [4]byte
			io.ReadFull(br, h[:])
			p := make([]byte, binary.BigEndian.Uint16(h[2:]))
			io.ReadFull(br, p)
			if h[1] == 2 {
				if _, pl, ok := rtpPayload(p); ok {
					f.mu.Lock()
					f.got = append(f.got, pl...)
					f.mu.Unlock()
				}
			}
			continue
		}
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		method, uri, _ := strings.Cut(strings.TrimSpace(line), " ")
		uri, _, _ = strings.Cut(uri, " ")
		hdr := map[string]string{}
		for {
			l, err := br.ReadString('\n')
			if err != nil {
				return
			}
			l = strings.TrimSpace(l)
			if l == "" {
				break
			}
			k, v, _ := strings.Cut(l, ":")
			hdr[strings.ToLower(k)] = strings.TrimSpace(v)
		}
		cseq := hdr["cseq"]
		back := hdr["require"] == backchannelTag
		if back {
			f.mu.Lock()
			f.requires++
			f.mu.Unlock()
		}
		if method == "TEARDOWN" {
			f.mu.Lock()
			f.teardowns++
			f.mu.Unlock()
			return
		}
		if method == "OPTIONS" {
			write("RTSP/1.0 200 OK\r\nCSeq: " + cseq + "\r\n\r\n")
			continue
		}
		if !f.authOK(method, uri, hdr["authorization"]) {
			write("RTSP/1.0 401 Unauthorized\r\nCSeq: " + cseq + "\r\nWWW-Authenticate: Basic realm=\"x\"\r\nWWW-Authenticate: Digest realm=\"IPC\", nonce=\"" + fakeNonce + "\"\r\n\r\n")
			continue
		}
		if back && f.noBack {
			write("RTSP/1.0 551 Option not supported\r\nCSeq: " + cseq + "\r\nUnsupported: " + backchannelTag + "\r\n\r\n")
			continue
		}
		switch method {
		case "DESCRIBE":
			sdp := "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=doorbell\r\nt=0 0\r\n" +
				"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=control:trackID=0\r\n" +
				"m=audio 0 RTP/AVP 97\r\na=rtpmap:97 " + f.micCodec + "\r\na=control:trackID=1\r\na=recvonly\r\n"
			if back {
				sdp += "m=audio 0 RTP/AVP 0\r\na=control:trackID=2\r\na=sendonly\r\n"
			}
			write(fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nContent-Base: %s/\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s", cseq, uri, len(sdp), sdp))
		case "SETUP":
			write("RTSP/1.0 200 OK\r\nCSeq: " + cseq + "\r\nSession: 4242;timeout=60\r\nTransport: " + hdr["transport"] + "\r\n\r\n")
		case "PLAY":
			if hdr["session"] != "4242" {
				write("RTSP/1.0 454 Session Not Found\r\nCSeq: " + cseq + "\r\n\r\n")
				continue
			}
			write("RTSP/1.0 200 OK\r\nCSeq: " + cseq + "\r\n\r\n")
			once.Do(func() { close(playing) })
			go func() { // the doorbell microphone: a 1 kHz tone in PCMU
				<-playing
				s := newRTPSender(97)
				for i := 0; i < 400; i++ {
					pl := make([]byte, 160)
					for j := range pl {
						pl[j] = ulawEncode(int16(8000 * math.Sin(2*math.Pi*1000*float64(i*160+j)/8000)))
					}
					pkt := s.packet(pl, 160)
					fr := append([]byte{'$', 0, byte(len(pkt) >> 8), byte(len(pkt))}, pkt...)
					wmu.Lock()
					_, err := c.Write(fr)
					wmu.Unlock()
					if err != nil {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
			}()
		default:
			write("RTSP/1.0 405 Method Not Allowed\r\nCSeq: " + cseq + "\r\n\r\n")
		}
	}
}

func (f *fakeDoorbell) authOK(method, uri, h string) bool {
	if !strings.HasPrefix(h, "Digest ") {
		return false
	}
	p := parseAuthParams(h[7:])
	ha1 := md5hex(f.user + ":IPC:" + f.pass)
	ha2 := md5hex(method + ":" + p["uri"])
	return p["username"] == f.user && p["nonce"] == fakeNonce && p["uri"] == uri && p["response"] == md5hex(ha1+":"+fakeNonce+":"+ha2)
}

func testDoor(f *fakeDoorbell) store.Doorbell {
	return store.Doorbell{ID: "0123456789abcdef", Name: "Front Door", Number: "199", Host: "127.0.0.1", RTSPPort: f.port(),
		Username: f.user, Password: f.pass, StreamPath: "h264Preview_01_sub", Talk: true, RingSeconds: 30,
		UnlockEntity: "lock.front_door", UnlockKey: "#", HookKey: strings.Repeat("k", 32)}
}

func TestConnectionTest(t *testing.T) {
	f := newFake(t)
	r := Test(context.Background(), testDoor(f), true)
	if !r.OK || !r.Backchannel || !r.MicUsable || !r.TalkUsable || r.MicCodec != "PCMU/8000" || r.TalkCodec != "PCMU/8000" || r.VideoCodec != "H264" {
		t.Fatalf("%+v", r)
	}
	f.noBack = true
	r = Test(context.Background(), testDoor(f), true)
	if !r.OK || r.Backchannel || r.TalkUsable || !r.MicUsable {
		t.Fatalf("no backchannel: %+v", r)
	}
	d := testDoor(f)
	d.Password = "wrong"
	if r := Test(context.Background(), d, true); r.OK || !strings.Contains(r.Error, "password") {
		t.Fatalf("bad password: %+v", r)
	}
	d.RTSPPort = 1
	if r := Test(context.Background(), d, true); r.OK {
		t.Fatalf("closed port: %+v", r)
	}
}

type nopOriginator struct{ calls []string }

func (n *nopOriginator) OriginateDoor(_ context.Context, doorID, uuid, name, number string, ring int, pic string) error {
	n.calls = append(n.calls, doorID+" "+name+" "+number)
	return nil
}

// TestCall plays Asterisk's part: AudioSocket in, audio both ways, # to unlock.
func TestCall(t *testing.T) {
	f := newFake(t)
	var unlocked sync.WaitGroup
	unlocked.Add(1)
	var haPath, haBody string
	ha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		haPath, haBody = r.URL.Path, string(b)
		if r.Header.Get("Authorization") == "Bearer "+strings.Repeat("t", 30) {
			unlocked.Done()
		}
	}))
	defer ha.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := testDoor(f)
	if err := st.Update(false, func(s *store.State) error {
		s.Extensions = append(s.Extensions, store.Extension{ID: "fedcba9876543210", Number: "101", Name: "Kitchen", Secret: "Secret101abcdefgh", Codecs: []string{"ulaw"}, MaxContacts: 1})
		d.Ring = store.Dest{Type: "extension", Target: "fedcba9876543210"}
		d.Transcribe = true
		s.Doorbells = []store.Doorbell{d}
		s.Settings.HAURL, s.Settings.HAToken = ha.URL, strings.Repeat("t", 30)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	orig := &nopOriginator{}
	// The fake transcriber names the side by pitch: the doorbell's
	// microphone plays 1 kHz, the phone 500 Hz (16 kHz after upsampling).
	finished := make(chan Visit, 1)
	b := &Bridge{Store: st, PBX: orig, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Visits: &Visits{Dir: t.TempDir()},
		Transcriber: func() TranscribeFunc {
			return func(_ context.Context, pcm []byte, rate int) (string, error) {
				smp := pcmToSamples(pcm)
				cross := 0
				for i := 1; i < len(smp); i++ {
					if (smp[i] >= 0) != (smp[i-1] >= 0) {
						cross++
					}
				}
				hz := float64(cross) / 2 / (float64(len(smp)) / float64(rate))
				if hz > 750 {
					return "Hi, I have a parcel for you.", nil
				}
				return "Leave it on the porch, thanks!", nil
			}
		},
		OnVisit: func(v Visit) { finished <- v }}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Serve(ctx, ln)

	// A press rings once; a second press straight after is ignored.
	if err := b.Ring(ctx, d.ID, "test"); err != nil {
		t.Fatal(err)
	}
	b.Ring(ctx, d.ID, "test")
	if len(orig.calls) != 1 || orig.calls[0] != d.ID+" Front Door 199" {
		t.Fatalf("originate calls %v", orig.calls)
	}
	if !b.RingByKey(ctx, d.HookKey) || b.RingByKey(ctx, strings.Repeat("x", 32)) {
		t.Fatal("webhook key check")
	}
	var id string
	b.mu.Lock()
	for k := range b.pending {
		id = k
	}
	b.mu.Unlock()

	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	raw, _ := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	writeFrame(c, kindUUID, raw)

	// Phone talks: a 500 Hz tone for 1 s, while reading the doorbell audio.
	heard := make(chan float64, 1)
	go func() {
		var energy float64
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			c.SetReadDeadline(deadline)
			kind, p, err := readFrame(c)
			if err != nil {
				break
			}
			if kind == kindAudio {
				for _, s := range pcmToSamples(p) {
					energy += math.Abs(float64(s))
				}
			}
		}
		heard <- energy
	}()
	for i := 0; i < 50; i++ {
		fr := make([]int16, frameSamples)
		for j := range fr {
			fr[j] = int16(6000 * math.Sin(2*math.Pi*500*float64(i*frameSamples+j)/8000))
		}
		writeFrame(c, kindAudio, samplesToPCM(fr))
		time.Sleep(20 * time.Millisecond)
	}
	writeFrame(c, kindDTMF, []byte("#"))
	done := make(chan struct{})
	go func() { unlocked.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("unlock never reached Home Assistant")
	}
	if haPath != "/api/services/lock/unlock" || !strings.Contains(haBody, `"lock.front_door"`) {
		t.Fatalf("unlock call %s %s", haPath, haBody)
	}
	if e := <-heard; e < 1e6 {
		t.Fatalf("phone heard almost nothing from the doorbell (energy %.0f)", e)
	}
	writeFrame(c, kindHangup, nil)
	time.Sleep(300 * time.Millisecond)

	f.mu.Lock()
	got, teardowns, requires := append([]byte(nil), f.got...), f.teardowns, f.requires
	f.mu.Unlock()
	if len(got) < 40*160 {
		t.Fatalf("doorbell speaker got only %d samples", len(got))
	}
	// The doorbell must have received the 500 Hz tone: count zero crossings.
	cross := 0
	win := got[160:]
	prev := ulawDecode(win[0])
	for _, u := range win {
		s := ulawDecode(u)
		if (s >= 0) != (prev >= 0) {
			cross++
		}
		prev = s
	}
	want := len(win) / 8 // 500 Hz: two crossings per 16 samples
	if cross < want*9/10 || cross > want*11/10 {
		t.Fatalf("speaker audio isn't the phone's tone: %d crossings, want ~%d", cross, want)
	}
	if teardowns != 1 || requires == 0 {
		t.Fatalf("teardowns %d requires %d", teardowns, requires)
	}
	b.mu.Lock()
	active := b.active[d.ID]
	b.mu.Unlock()
	if active != 0 {
		t.Fatalf("call still counted as active")
	}

	// The visit log has the call, the unlock and both sides' words.
	var v Visit
	select {
	case v = <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("visit never finished")
	}
	if v.Kind != "ring" || v.Via != "test" || v.Answered == nil || v.Ended == nil || !v.Unlocked || v.Status != "answered" || v.Pending != 0 {
		t.Fatalf("visit %+v", v)
	}
	var who []string
	for _, l := range v.Lines {
		who = append(who, l.Who+": "+l.Text)
	}
	said := strings.Join(who, " | ")
	if !strings.Contains(said, "visitor: Hi, I have a parcel for you.") || !strings.Contains(said, "you: Leave it on the porch, thanks!") {
		t.Fatalf("transcript %q", said)
	}
	if l := b.Visits.List("", 0); len(l) != 1 || l[0].ID != v.ID {
		t.Fatalf("visit list %+v", l)
	}
}

func TestUnknownUUIDRejected(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	b := &Bridge{Store: st, PBX: &nopOriginator{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Serve(ctx, ln)
	c, _ := net.Dial("tcp", ln.Addr().String())
	defer c.Close()
	writeFrame(c, kindUUID, make([]byte, 16))
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected the connection to be closed")
	}
}

func TestParseSDPAndControl(t *testing.T) {
	m := parseSDP("m=audio 0 RTP/AVP 8\r\na=control:rtsp://evil.example/x\r\nm=audio 0 RTP/AVP 0\r\na=sendonly\r\na=control:track2\r\n", "rtsp://10.0.0.5:554/h264Preview_01_sub")
	if m.Mic == nil || m.Mic.Codec != "PCMA" || m.Mic.Control != "rtsp://10.0.0.5:554/h264Preview_01_sub" {
		t.Fatalf("mic %+v (control on another host must be ignored)", m.Mic)
	}
	if m.Back == nil || m.Back.Codec != "PCMU" || m.Back.Control != "rtsp://10.0.0.5:554/h264Preview_01_sub/track2" {
		t.Fatalf("back %+v", m.Back)
	}
}

func TestAACDepack(t *testing.T) {
	// AAC-LC, 16 kHz (index 8), mono: config 1408
	d, err := newAACDepack(&Track{Fmtp: map[string]string{"config": "1408", "sizelength": "13", "indexlength": "3", "indexdeltalength": "3"}})
	if err != nil {
		t.Fatal(err)
	}
	// two AUs of 5 and 3 bytes
	au1, au2 := []byte{1, 2, 3, 4, 5}, []byte{6, 7, 8}
	p := []byte{0, 32, byte(5 >> 5), byte(5<<3) | 0, byte(3 >> 5), byte(3<<3) | 0}
	p = append(append(p, au1...), au2...)
	fr := d.frames(p)
	if len(fr) != 2 || len(fr[0]) != 12 || len(fr[1]) != 10 || fr[0][0] != 0xff || fr[0][1] != 0xf1 {
		t.Fatalf("frames %x", fr)
	}
	if fr[0][2] != 0x60 { // profile LC(1)<<6 | freq 8<<2 | ch>>2
		t.Fatalf("adts byte2 %#x", fr[0][2])
	}
	if l := int(fr[0][3]&3)<<11 | int(fr[0][4])<<3 | int(fr[0][5]>>5); l != 12 {
		t.Fatalf("adts length %d", l)
	}
	_ = strconv.Itoa
}

func TestOnAMIUnlock(t *testing.T) {
	var cmu sync.Mutex
	var calls []string
	ha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cmu.Lock()
		calls = append(calls, r.URL.Path)
		cmu.Unlock()
	}))
	defer ha.Close()
	st, _ := store.Open(t.TempDir())
	d := store.Doorbell{ID: "0123456789abcdef", Name: "Front Door", Number: "199", Host: "127.0.0.1", RTSPPort: 554, Username: "admin",
		StreamPath: "x", RingSeconds: 30, UnlockEntity: "switch.gate", UnlockKey: "#", HookKey: strings.Repeat("k", 32)}
	if err := st.Update(false, func(s *store.State) error {
		s.Extensions = append(s.Extensions, store.Extension{ID: "fedcba9876543210", Number: "101", Name: "Kitchen", Secret: "Secret101abcdefgh", Codecs: []string{"ulaw"}, MaxContacts: 1})
		d.Ring = store.Dest{Type: "extension", Target: "fedcba9876543210"}
		s.Doorbells = []store.Doorbell{d}
		s.Settings.HAURL, s.Settings.HAToken = ha.URL, strings.Repeat("t", 30)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b := &Bridge{Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ev := map[string]string{"Event": "DTMFEnd", "Direction": "Received", "Channel": "PJSIP/101-00000001", "Digit": "#", "ConnectedLineNum": "199"}
	b.OnAMI(ev) // no live call: nothing happens
	b.mu.Lock()
	b.init()
	b.active[d.ID], b.bufs[d.ID] = 1, &pcmBuf{}
	b.mu.Unlock()
	b.OnAMI(map[string]string{"Event": "DTMFEnd", "Direction": "Received", "Channel": "PJSIP/101-1", "Digit": "5", "ConnectedLineNum": "199"}) // wrong key
	b.OnAMI(map[string]string{"Event": "DTMFEnd", "Direction": "Received", "Channel": "PJSIP/102-1", "Digit": "#", "ConnectedLineNum": "555"}) // another call
	b.OnAMI(map[string]string{"Event": "DTMFEnd", "Direction": "Received", "Channel": "Local/s@x-1;1", "Digit": "#", "ConnectedLineNum": "199"})
	b.OnAMI(ev)
	b.OnAMI(ev) // same press seen again: ignored
	time.Sleep(300 * time.Millisecond)
	cmu.Lock()
	if len(calls) != 1 || calls[0] != "/api/services/switch/turn_on" {
		t.Fatalf("calls %v", calls)
	}
	cmu.Unlock()
	b.mu.Lock()
	pb := b.bufs[d.ID]
	b.mu.Unlock()
	pb.mu.Lock()
	tones := len(pb.tones)
	pb.mu.Unlock()
	if tones == 0 {
		t.Fatal("no confirmation beep")
	}
}

func TestReadKeyframe(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	rc := &rtspConn{conn: b, br: bufio.NewReader(b)}
	s := newRTPSender(96)
	send := func(pl []byte, marker bool) {
		p := s.packet(pl, 0)
		if marker {
			p[1] |= 0x80
		}
		a.Write(append([]byte{'$', 0, byte(len(p) >> 8), byte(len(p))}, p...))
	}
	go func() {
		send([]byte{0x41, 0xaa}, true) // a P-frame before any keyframe: skipped
		// STAP-A with SPS (7) and PPS (8)
		send([]byte{0x18, 0, 3, 0x67, 1, 2, 0, 2, 0x68, 3}, false)
		// IDR slice split in an FU-A: start, middle, end
		send([]byte{0x7c, 0x85, 0x10, 0x11}, false)
		send([]byte{0x7c, 0x05, 0x12}, false)
		send([]byte{0x7c, 0x45, 0x13}, true)
	}()
	au, err := readKeyframe(rc, &Track{Fmtp: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0, 0, 0, 1, 0x67, 1, 2, 0, 0, 0, 1, 0x68, 3, 0, 0, 0, 1, 0x65, 0x10, 0x11, 0x12, 0x13}
	if hex.EncodeToString(au) != hex.EncodeToString(want) {
		t.Fatalf("got  %x\nwant %x", au, want)
	}
}
