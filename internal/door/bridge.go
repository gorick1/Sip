// Package door bridges video doorbells (Reolink PoE and other RTSP/ONVIF
// doorbells) to the phones. A press rings the phones as "Front Door";
// picking up connects the call to the doorbell: its microphone over RTSP
// to the phone, and the phone's audio to the doorbell speaker over the
// ONVIF RTSP backchannel. Asterisk hands SipDeck the call audio with
// AudioSocket, so no SIP stack is needed on the doorbell.
package door

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/agi"
	"github.com/gorick1/Sip/internal/ha"
	"github.com/gorick1/Sip/internal/store"
)

// Originator places the call that rings the phones (pbx.PBX).
type Originator interface {
	OriginateDoor(ctx context.Context, doorID, uuid, callerName, number string, ringSeconds int, picURL string) error
}

// Bridge owns doorbell calls.
type Bridge struct {
	Store  *store.Store
	PBX    Originator
	Log    *slog.Logger
	FFmpeg string
	Visits *Visits // visit log (nil = none)
	// Transcriber returns the speech-to-text engine, or nil when none is
	// configured.
	Transcriber func() TranscribeFunc
	OnVisit     func(Visit)            // called when a visit is over (and transcribed)
	OnPress     func(d store.Doorbell) // called when a press starts a ring (not for ignored repeats)
	// PicBase is the provisioning server's address as phones reach it
	// (http://host:port), for ring pictures; "" = no pictures.
	PicBase func() string

	mu       sync.Mutex
	pending  map[string]pendingCall // AudioSocket uuid -> doorbell
	lastRing map[string]time.Time   // doorbell id -> last press handled
	active   map[string]int         // doorbell id -> live calls
	bufs     map[string]*pcmBuf     // doorbell id -> audio to the phone (for beeps)
	unlocked map[string]time.Time   // doorbell id -> last unlock (de-duplicates key events)
	visit    map[string]string      // doorbell id -> visit ringing or in a call
	pics     map[string]*ringPic    // one-time ring picture token -> picture
	viewers  map[string]int         // doorbell id -> live video viewers
}

type pendingCall struct {
	door    string
	visit   string // "" for a call a phone made to the door
	expires time.Time
}

// Debounce: a press within this long of the last one (or during a call)
// is ignored, so a visitor leaning on the button rings once.
const debounce = 12 * time.Second

func (b *Bridge) init() {
	if b.pending == nil {
		b.pending = map[string]pendingCall{}
		b.lastRing = map[string]time.Time{}
		b.active = map[string]int{}
		b.bufs = map[string]*pcmBuf{}
		b.unlocked = map[string]time.Time{}
		b.visit = map[string]string{}
		b.pics = map[string]*ringPic{}
		b.viewers = map[string]int{}
	}
}

func newUUID() string {
	u := make([]byte, 16)
	rand.Read(u)
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	s, _ := uuidString(u)
	return s
}

func (b *Bridge) door(id string) (store.Doorbell, bool) {
	var d store.Doorbell
	ok := false
	b.Store.Read(func(st *store.State) {
		for _, x := range st.Doorbells {
			if x.ID == id {
				d, ok = x, true
			}
		}
	})
	return d, ok
}

func (b *Bridge) register(doorID, visit string, ttl time.Duration) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	now := time.Now()
	for k, p := range b.pending {
		if now.After(p.expires) {
			delete(b.pending, k)
		}
	}
	id := newUUID()
	b.pending[id] = pendingCall{door: doorID, visit: visit, expires: now.Add(ttl)}
	return id
}

// Ring handles a press: it rings the doorbell's phones unless it rang a
// moment ago or a call is already up. why is for the log.
func (b *Bridge) Ring(ctx context.Context, doorID, why string) error {
	d, ok := b.door(doorID)
	if !ok {
		return errors.New("doorbell not found")
	}
	b.mu.Lock()
	b.init()
	if time.Since(b.lastRing[doorID]) < debounce || b.active[doorID] > 0 {
		b.mu.Unlock()
		b.Log.Info("doorbell press ignored (already ringing)", "doorbell", d.Name, "via", why)
		return nil
	}
	b.lastRing[doorID] = time.Now()
	b.mu.Unlock()
	if b.OnPress != nil {
		go b.OnPress(d)
	}

	var visit string
	if b.Visits != nil {
		visit = b.Visits.add(Visit{Door: d.ID, DoorName: d.Name, Kind: "ring", Via: why, Time: time.Now().UTC(), RingSeconds: d.RingSeconds})
	}
	id := b.register(doorID, visit, time.Duration(d.RingSeconds+30)*time.Second)
	picURL, pic := b.newRingPic(d.RingSeconds)
	if b.FFmpeg != "" && (visit != "" || pic != nil) {
		// Take the picture now: the phones ask for it as soon as they ring.
		go func() {
			sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			jpg, err := Snapshot(sctx, d, b.FFmpeg)
			if err != nil {
				b.Log.Info("doorbell snapshot", "doorbell", d.Name, "err", err)
			}
			if pic != nil {
				pic.jpg = jpg
				close(pic.ready)
			}
			if err == nil && visit != "" {
				b.Visits.saveSnapshot(visit, jpg)
			}
		}()
	}
	err := b.PBX.OriginateDoor(ctx, d.ID, id, d.Name, d.Number, d.RingSeconds, picURL)
	now := time.Now().UTC()
	b.Store.Update(false, func(st *store.State) error {
		for i := range st.Doorbells {
			if st.Doorbells[i].ID == doorID {
				st.Doorbells[i].LastRing = &now
				st.Doorbells[i].LastError = errText(err)
			}
		}
		return nil
	})
	if err != nil {
		b.mu.Lock()
		delete(b.lastRing, doorID)
		b.mu.Unlock()
		if visit != "" {
			b.Visits.Delete(visit)
		}
		return err
	}
	b.Log.Info("doorbell pressed", "doorbell", d.Name, "via", why)
	if visit != "" {
		b.mu.Lock()
		b.visit[doorID] = visit
		b.mu.Unlock()
		time.AfterFunc(time.Duration(d.RingSeconds+15)*time.Second, func() { b.missed(doorID, visit) })
	}
	return nil
}

// RingByKey handles the webhook: the key is the doorbell's secret.
func (b *Bridge) RingByKey(ctx context.Context, key string) bool {
	var id string
	b.Store.Read(func(st *store.State) {
		for _, d := range st.Doorbells {
			if len(key) == len(d.HookKey) && subtle.ConstantTimeCompare([]byte(key), []byte(d.HookKey)) == 1 {
				id = d.ID
			}
		}
	})
	if id == "" {
		return false
	}
	if err := b.Ring(ctx, id, "Webhook"); err != nil {
		b.Log.Warn("doorbell webhook", "err", err)
	}
	return true
}

// HandleAGI serves agi://…/door,<id>: someone dialled the doorbell's
// number to talk at the door. It hands the dialplan an AudioSocket uuid.
func (b *Bridge) HandleAGI(ctx context.Context, a *agi.Session) error {
	if len(a.Args) == 0 || !store.ValidID(a.Args[0]) {
		return a.SetVariable("SIPDECK_DOORUUID", "")
	}
	d, ok := b.door(a.Args[0])
	if !ok {
		return a.SetVariable("SIPDECK_DOORUUID", "")
	}
	return a.SetVariable("SIPDECK_DOORUUID", b.register(d.ID, "", 30*time.Second))
}

// Serve accepts AudioSocket connections from Asterisk.
func (b *Bridge) Serve(ctx context.Context, ln net.Listener) {
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go b.handle(ctx, c)
	}
}

func (b *Bridge) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	kind, p, err := readFrame(c)
	if err != nil || kind != kindUUID {
		return
	}
	id, err := uuidString(p)
	if err != nil {
		return
	}
	b.mu.Lock()
	b.init()
	pc, ok := b.pending[id]
	delete(b.pending, id)
	if ok && time.Now().Before(pc.expires) {
		b.active[pc.door]++
	} else {
		ok = false
	}
	b.mu.Unlock()
	if !ok {
		b.Log.Warn("audiosocket connection with unknown id")
		return
	}
	defer func() {
		b.mu.Lock()
		b.active[pc.door]--
		b.mu.Unlock()
	}()
	d, found := b.door(pc.door)
	if !found {
		return
	}
	c.SetReadDeadline(time.Time{})
	b.Log.Info("doorbell call connected", "doorbell", d.Name)

	visit, tx := b.answered(d, pc.visit)
	err = b.talk(ctx, c, d, tx)
	b.finish(d, visit, tx)
	if err != nil {
		b.Log.Warn("doorbell call", "doorbell", d.Name, "err", err)
		b.Store.Update(false, func(st *store.State) error {
			for i := range st.Doorbells {
				if st.Doorbells[i].ID == d.ID {
					st.Doorbells[i].LastError = errText(err)
				}
			}
			return nil
		})
	}
}

// session is an open RTSP connection to a doorbell, set up for a call.
type session struct {
	rc      *rtspConn
	media   *Media
	mic     func([]byte) // decodes one RTP payload from the doorbell mic
	stopMic func()
	back    *codec // nil when the doorbell can't take audio
	backPT  int
	backX2  bool // backchannel runs at 16 kHz: double each sample
}

// open connects to the doorbell and starts its audio. Without a working
// backchannel the call still works one way (you hear the door).
func open(ctx context.Context, d store.Doorbell, ffmpeg string, out func([]int16)) (*session, error) {
	try := func(back bool) (*rtspConn, *Media, error) {
		rc, err := dialRTSP(ctx, d.Host, d.RTSPPort, d.StreamPath, d.Username, d.Password, back)
		if err != nil {
			return nil, nil, err
		}
		m, err := rc.describe()
		if err != nil {
			rc.close()
			return nil, nil, err
		}
		return rc, m, nil
	}
	rc, m, err := try(d.Talk)
	if errors.Is(err, errBackchannelRefused) {
		rc, m, err = try(false)
	}
	if err != nil {
		return nil, err
	}
	s := &session{rc: rc, media: m, stopMic: func() {}}
	fail := func(err error) (*session, error) { rc.close(); s.stopMic(); return nil, err }

	if t := m.Mic; t != nil {
		switch {
		case codecs[t.Codec].name != "" && t.Rate == 8000:
			cd := codecs[t.Codec]
			s.mic = func(p []byte) {
				smp := make([]int16, len(p))
				for i, v := range p {
					smp[i] = cd.decode(v)
				}
				out(smp)
			}
		case t.Codec == "MPEG4-GENERIC" && ffmpeg != "":
			dec, err := startAACDecoder(ctx, ffmpeg, t, out)
			if err != nil {
				return fail(fmt.Errorf("doorbell audio: %w", err))
			}
			s.mic, s.stopMic = dec.feed, dec.close
		}
		if s.mic != nil {
			if err := rc.setup(t, 0); err != nil {
				return fail(err)
			}
		}
	}
	if t := m.Back; t != nil && d.Talk {
		if cd, ok := codecs[t.Codec]; ok && (t.Rate == 8000 || t.Rate == 16000) {
			if err := rc.setup(t, 2); err == nil {
				s.back, s.backPT, s.backX2 = &cd, t.PT, t.Rate == 16000
			}
		}
	}
	if s.mic == nil && s.back == nil {
		return fail(errors.New("the doorbell offered no audio SipDeck can use"))
	}
	if err := rc.play(); err != nil {
		return fail(err)
	}
	return s, nil
}

func (s *session) close() {
	s.stopMic()
	s.rc.close()
}

// talk runs one call until either side hangs up.
func (b *Bridge) talk(ctx context.Context, c net.Conn, d store.Doorbell, tx *transcript) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	buf := &pcmBuf{}
	var wmu sync.Mutex
	send := func(kind byte, p []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		return writeFrame(c, kind, p)
	}

	b.mu.Lock()
	b.init()
	b.bufs[d.ID] = buf
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if b.bufs[d.ID] == buf {
			delete(b.bufs, d.ID)
		}
		b.mu.Unlock()
	}()

	in := buf.push
	if tx != nil {
		in = func(x []int16) { buf.push(x); tx.visitor.push(x) }
	}
	s, err := open(ctx, d, b.FFmpeg, in)
	if err != nil {
		// Tell the person who picked up, then hang up.
		for _, f := range tone(440, 1500, 0.25) {
			send(kindAudio, samplesToPCM(f))
			time.Sleep(20 * time.Millisecond)
		}
		send(kindHangup, nil)
		return err
	}
	defer s.close()

	// doorbell -> phone
	go func() {
		defer cancel()
		for {
			ch, p, err := s.rc.readPacket()
			if err != nil {
				return
			}
			if ch == 0 && s.mic != nil {
				if _, pl, ok := rtpPayload(p); ok {
					s.mic(pl)
				}
			}
		}
	}()
	// steady 20 ms frames to Asterisk, and RTSP keepalives
	go func() {
		defer cancel()
		t := time.NewTicker(20 * time.Millisecond)
		defer t.Stop()
		ka := time.NewTicker(20 * time.Second)
		defer ka.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ka.C:
				s.rc.keepalive()
			case <-t.C:
				if send(kindAudio, samplesToPCM(buf.pop(frameSamples))) != nil {
					return
				}
			}
		}
	}()

	// phone -> doorbell, and keys
	var rtp *rtpSender
	if s.back != nil {
		rtp = newRTPSender(s.backPT)
	}
	frames := make(chan [2]any)
	go func() {
		defer close(frames)
		for {
			kind, p, err := readFrame(c)
			if err != nil {
				return
			}
			select {
			case frames <- [2]any{kind, p}:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			send(kindHangup, nil)
			return nil
		case f, ok := <-frames:
			if !ok {
				return nil
			}
			kind, p := f[0].(byte), f[1].([]byte)
			switch kind {
			case kindHangup, kindError:
				return nil
			case kindAudio:
				smp := pcmToSamples(p)
				if tx != nil {
					tx.you.push(smp)
				}
				if rtp == nil {
					continue
				}
				n := len(smp)
				if s.backX2 {
					n *= 2
				}
				pl := make([]byte, 0, n)
				for _, v := range smp {
					e := s.back.encode(v)
					pl = append(pl, e)
					if s.backX2 {
						pl = append(pl, e)
					}
				}
				if s.rc.writePacket(2, rtp.packet(pl, n)) != nil {
					return nil
				}
			case kindDTMF:
				// Newer Asterisk sends keys over AudioSocket; 20.x doesn't,
				// so OnAMI catches them from manager events too.
				if len(p) == 1 && string(p) == d.UnlockKey {
					b.keyPressed(d.ID)
				}
			}
		}
	}
}

// OnAMI watches manager events for keys pressed on a phone that is talking
// to a doorbell (Asterisk 20's AudioSocket doesn't pass keys on). It needs
// the "dtmf" class in the AMI user's read permissions.
func (b *Bridge) OnAMI(m map[string]string) {
	if m["Event"] == "DialEnd" {
		b.dialEnd(m)
		return
	}
	if m["Event"] != "DTMFEnd" || m["Direction"] != "Received" || strings.HasPrefix(m["Channel"], "Local/") || len(m["Digit"]) != 1 {
		return
	}
	var id string
	b.Store.Read(func(st *store.State) {
		for _, d := range st.Doorbells {
			if d.UnlockKey == m["Digit"] && (m["ConnectedLineNum"] == d.Number || m["Exten"] == d.Number) {
				id = d.ID
			}
		}
	})
	if id != "" {
		b.keyPressed(id)
	}
}

// keyPressed opens the door if that doorbell has a live call. Repeats
// within a few seconds (the same key seen twice) are ignored.
func (b *Bridge) keyPressed(id string) {
	b.mu.Lock()
	b.init()
	buf := b.bufs[id]
	if buf == nil || b.active[id] == 0 || time.Since(b.unlocked[id]) < 4*time.Second {
		b.mu.Unlock()
		return
	}
	b.unlocked[id] = time.Now()
	b.mu.Unlock()
	d, ok := b.door(id)
	if !ok || d.UnlockEntity == "" {
		return
	}
	go b.unlock(context.Background(), d, buf)
}

func (b *Bridge) unlock(ctx context.Context, d store.Doorbell, buf *pcmBuf) {
	st := b.Store.Snapshot()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	err := ha.CallService(ctx, ha.BaseURL(st.Settings), st.Settings.HAToken, ha.UnlockService(d.UnlockEntity), d.UnlockEntity)
	if err != nil {
		b.Log.Warn("doorbell unlock", "doorbell", d.Name, "err", err)
		buf.overlay(tone(300, 600, 0.3))
		return
	}
	b.Log.Info("door opened from a phone", "doorbell", d.Name, "entity", d.UnlockEntity)
	b.mu.Lock()
	visit := b.visit[d.ID]
	b.mu.Unlock()
	b.Visits.update(visit, func(v *Visit) { v.Unlocked = true })
	buf.overlay(append(tone(880, 150, 0.3), append(tone(0, 80, 0), tone(1320, 200, 0.3)...)...))
}

// tone returns 20 ms frames of a sine wave (freq 0 = silence).
func tone(freq, ms int, vol float64) [][]int16 {
	n := ms / 20
	out := make([][]int16, n)
	for f := 0; f < n; f++ {
		fr := make([]int16, frameSamples)
		for i := range fr {
			t := float64(f*frameSamples+i) / 8000
			fr[i] = int16(vol * 32767 * math.Sin(2*math.Pi*float64(freq)*t))
		}
		out[f] = fr
	}
	return out
}

// pcmBuf smooths doorbell audio (which arrives in bursts over TCP) into a
// steady stream, keeping latency low by dropping audio if it piles up.
type pcmBuf struct {
	mu      sync.Mutex
	s       []int16
	started bool
	tones   [][]int16
}

const (
	prebuffer = 480  // 60 ms before playback starts
	maxBuffer = 2400 // 300 ms: beyond this, drop old audio
	keepAfter = 800  // …down to 100 ms
)

func (b *pcmBuf) push(x []int16) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.s = append(b.s, x...)
	if len(b.s) > maxBuffer {
		b.s = append(b.s[:0], b.s[len(b.s)-keepAfter:]...)
	}
}

func (b *pcmBuf) overlay(frames [][]int16) {
	b.mu.Lock()
	b.tones = append(b.tones, frames...)
	b.mu.Unlock()
}

func (b *pcmBuf) pop(n int) []int16 {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]int16, n)
	if !b.started && len(b.s) >= prebuffer {
		b.started = true
	}
	if b.started && len(b.s) >= n {
		copy(out, b.s[:n])
		b.s = b.s[n:]
	} else if b.started {
		b.started = false // ran dry: re-buffer
	}
	if len(b.tones) > 0 {
		t := b.tones[0]
		b.tones = b.tones[1:]
		for i := range out {
			if i < len(t) {
				out[i] = clamp(int(out[i])/2 + int(t[i]))
			}
		}
	}
	return out
}

func clamp(v int) int16 {
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return int16(v)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	s := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, err.Error())
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// Report is what a connection test found.
type Report struct {
	OK          bool   `json:"ok"`
	Error       string `json:"error,omitempty"`
	MicCodec    string `json:"mic_codec,omitempty"`  // what the doorbell microphone sends
	MicUsable   bool   `json:"mic_usable"`           // SipDeck can play it to phones
	TalkCodec   string `json:"talk_codec,omitempty"` // backchannel codec, if offered
	TalkUsable  bool   `json:"talk_usable"`          // phones can talk through the doorbell
	VideoCodec  string `json:"video_codec,omitempty"`
	Backchannel bool   `json:"backchannel"` // the doorbell accepted the ONVIF backchannel request
}

// Test connects to the doorbell and reports what it offers, without
// starting a call.
func Test(ctx context.Context, d store.Doorbell, haveFFmpeg bool) Report {
	desc := func(back bool) (*Media, error) {
		rc, err := dialRTSP(ctx, d.Host, d.RTSPPort, d.StreamPath, d.Username, d.Password, back)
		if err != nil {
			return nil, err
		}
		defer rc.close()
		return rc.describe()
	}
	r := Report{}
	m, err := desc(true)
	r.Backchannel = err == nil
	if errors.Is(err, errBackchannelRefused) {
		m, err = desc(false)
	}
	if err != nil {
		r.Error = errText(err)
		return r
	}
	r.OK = true
	if t := m.Mic; t != nil {
		r.MicCodec = fmt.Sprintf("%s/%d", t.Codec, t.Rate)
		r.MicUsable = (codecs[t.Codec].name != "" && t.Rate == 8000) || (t.Codec == "MPEG4-GENERIC" && haveFFmpeg)
	}
	if t := m.Back; t != nil {
		r.TalkCodec = fmt.Sprintf("%s/%d", t.Codec, t.Rate)
		_, ok := codecs[t.Codec]
		r.TalkUsable = ok && (t.Rate == 8000 || t.Rate == 16000)
	}
	if m.Video != nil {
		r.VideoCodec = m.Video.Codec
	}
	return r
}
