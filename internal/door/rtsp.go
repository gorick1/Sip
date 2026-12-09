package door

import (
	"bufio"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A small RTSP client: enough to pull a doorbell's audio and to send audio
// back to its speaker through the ONVIF backchannel (RTSP over TCP,
// interleaved). Everything the doorbell sends is size-limited.

const backchannelTag = "www.onvif.org/ver20/backchannel"

const (
	maxLine    = 8 << 10
	maxHeaders = 64
	maxBody    = 64 << 10
)

// Track is one media section of the doorbell's SDP.
type Track struct {
	Kind        string // audio or video
	Control     string // absolute URL used for SETUP
	Codec       string // e.g. PCMU, PCMA, MPEG4-GENERIC, H264
	PT          int
	Rate        int
	Fmtp        map[string]string
	Backchannel bool // the doorbell receives on this track (its speaker)
}

// Media is what the doorbell offers.
type Media struct {
	Mic   *Track // the doorbell's microphone
	Back  *Track // the backchannel to its speaker, if offered
	Video *Track
}

type rtspConn struct {
	conn    net.Conn
	br      *bufio.Reader
	base    string // rtsp://host:port/path, no credentials
	user    string
	pass    string
	require bool // send the ONVIF backchannel Require header

	mu      sync.Mutex // serialises writes
	cseq    int
	session string
	authHdr func(method, uri string) string
}

func dialRTSP(ctx context.Context, host string, port int, path, user, pass string, backchannel bool) (*rtspConn, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	d := net.Dialer{Timeout: 5 * time.Second}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("can't reach the doorbell at %s: %w", addr, err)
	}
	u := url.URL{Scheme: "rtsp", Host: addr, Path: "/" + strings.TrimPrefix(path, "/")}
	if i := strings.IndexByte(path, '?'); i >= 0 {
		u.Path = "/" + strings.TrimPrefix(path[:i], "/")
		u.RawQuery = path[i+1:]
	}
	return &rtspConn{conn: nc, br: bufio.NewReaderSize(nc, 64<<10), base: u.String(), user: user, pass: pass, require: backchannel}, nil
}

type rtspResp struct {
	status int
	reason string
	hdr    map[string]string // lower-case keys
	body   []byte
}

func (c *rtspConn) send(method, uri string, extra map[string]string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cseq++
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s RTSP/1.0\r\nCSeq: %d\r\nUser-Agent: SipDeck\r\n", method, uri, c.cseq)
	if c.require {
		b.WriteString("Require: " + backchannelTag + "\r\n")
	}
	if c.session != "" {
		b.WriteString("Session: " + c.session + "\r\n")
	}
	if c.authHdr != nil {
		b.WriteString("Authorization: " + c.authHdr(method, uri) + "\r\n")
	}
	for k, v := range extra {
		b.WriteString(k + ": " + v + "\r\n")
	}
	b.WriteString("\r\n")
	c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := io.WriteString(c.conn, b.String())
	return err
}

func (c *rtspConn) readLine() (string, error) {
	var line []byte
	for {
		chunk, isPrefix, err := c.br.ReadLine()
		if err != nil {
			return "", err
		}
		line = append(line, chunk...)
		if len(line) > maxLine {
			return "", errors.New("doorbell sent an over-long line")
		}
		if !isPrefix {
			return string(line), nil
		}
	}
}

// readMessage reads one RTSP message whose first line is already read.
func (c *rtspConn) readMessage(first string) (*rtspResp, error) {
	r := &rtspResp{hdr: map[string]string{}}
	if strings.HasPrefix(first, "RTSP/") {
		parts := strings.SplitN(first, " ", 3)
		if len(parts) < 2 {
			return nil, errors.New("doorbell sent a bad status line")
		}
		r.status, _ = strconv.Atoi(parts[1])
		if len(parts) == 3 {
			r.reason = parts[2]
		}
	}
	for i := 0; ; i++ {
		if i > maxHeaders {
			return nil, errors.New("doorbell sent too many headers")
		}
		l, err := c.readLine()
		if err != nil {
			return nil, err
		}
		if l == "" {
			break
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if k == "www-authenticate" && r.hdr[k] != "" {
			// prefer Digest when offered alongside Basic
			if strings.HasPrefix(strings.ToLower(r.hdr[k]), "digest") {
				continue
			}
		}
		r.hdr[k] = v
	}
	if n, _ := strconv.Atoi(r.hdr["content-length"]); n > 0 {
		if n > maxBody {
			return nil, errors.New("doorbell sent an over-long body")
		}
		r.body = make([]byte, n)
		if _, err := io.ReadFull(c.br, r.body); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// do sends a request and waits for its response, answering a 401 once.
func (c *rtspConn) do(method, uri string, extra map[string]string) (*rtspResp, error) {
	for attempt := 0; attempt < 2; attempt++ {
		if err := c.send(method, uri, extra); err != nil {
			return nil, err
		}
		c.conn.SetReadDeadline(time.Now().Add(8 * time.Second))
		var r *rtspResp
		for {
			first, err := c.readLine()
			if err != nil {
				return nil, fmt.Errorf("doorbell didn't answer %s: %w", method, err)
			}
			if first == "" {
				continue
			}
			if r, err = c.readMessage(first); err != nil {
				return nil, err
			}
			if r.status != 0 { // skip any request the server sends us
				break
			}
		}
		if r.status == 401 && attempt == 0 && c.user != "" {
			if err := c.setAuth(r.hdr["www-authenticate"]); err != nil {
				return nil, err
			}
			continue
		}
		if r.status == 401 {
			return nil, errors.New("the doorbell refused the username or password")
		}
		if r.status == 551 || r.status == 405 && c.require {
			return r, errBackchannelRefused
		}
		if r.status != 200 {
			return r, fmt.Errorf("doorbell answered %s: %d %s", method, r.status, r.reason)
		}
		if s := r.hdr["session"]; s != "" {
			c.session, _, _ = strings.Cut(s, ";")
		}
		return r, nil
	}
	return nil, errors.New("authentication failed")
}

var errBackchannelRefused = errors.New("the doorbell doesn't offer two-way audio over RTSP")

func (c *rtspConn) setAuth(h string) error {
	scheme, params, _ := strings.Cut(h, " ")
	switch strings.ToLower(scheme) {
	case "basic":
		tok := base64.StdEncoding.EncodeToString([]byte(c.user + ":" + c.pass))
		c.authHdr = func(string, string) string { return "Basic " + tok }
		return nil
	case "digest":
		p := parseAuthParams(params)
		realm, nonce, opaque := p["realm"], p["nonce"], p["opaque"]
		qop := ""
		for _, q := range strings.Split(p["qop"], ",") {
			if strings.TrimSpace(q) == "auth" {
				qop = "auth"
			}
		}
		if nonce == "" {
			return errors.New("doorbell sent a digest challenge without a nonce")
		}
		if alg := strings.ToUpper(p["algorithm"]); alg != "" && alg != "MD5" {
			return fmt.Errorf("doorbell wants unsupported digest algorithm %s", alg)
		}
		nc := 0
		c.authHdr = func(method, uri string) string {
			ha1 := md5hex(c.user + ":" + realm + ":" + c.pass)
			ha2 := md5hex(method + ":" + uri)
			v := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s"`, c.user, realm, nonce, uri)
			if qop != "" {
				nc++
				cn := randHex(8)
				ncs := fmt.Sprintf("%08x", nc)
				v += fmt.Sprintf(`, response="%s", qop=auth, nc=%s, cnonce="%s"`, md5hex(ha1+":"+nonce+":"+ncs+":"+cn+":auth:"+ha2), ncs, cn)
			} else {
				v += fmt.Sprintf(`, response="%s"`, md5hex(ha1+":"+nonce+":"+ha2))
			}
			if opaque != "" {
				v += fmt.Sprintf(`, opaque="%s"`, opaque)
			}
			return v
		}
		return nil
	}
	return fmt.Errorf("doorbell wants unsupported authentication %q", scheme)
}

func parseAuthParams(s string) map[string]string {
	out := map[string]string{}
	for s != "" {
		s = strings.TrimLeft(s, " ,")
		k, rest, ok := strings.Cut(s, "=")
		if !ok {
			break
		}
		k = strings.ToLower(strings.TrimSpace(k))
		var v string
		if strings.HasPrefix(rest, `"`) {
			end := strings.IndexByte(rest[1:], '"')
			if end < 0 {
				v, s = rest[1:], ""
			} else {
				v, s = rest[1:1+end], rest[2+end:]
			}
		} else {
			v, s, _ = strings.Cut(rest, ",")
		}
		out[k] = strings.TrimSpace(v)
	}
	return out
}

func md5hex(s string) string { h := md5.Sum([]byte(s)); return hex.EncodeToString(h[:]) }

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// describe asks what the doorbell offers.
func (c *rtspConn) describe() (*Media, error) {
	r, err := c.do("DESCRIBE", c.base, map[string]string{"Accept": "application/sdp"})
	if errors.Is(err, errBackchannelRefused) {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	base := c.base
	if cb := r.hdr["content-base"]; strings.HasPrefix(cb, "rtsp://") {
		base = cb
	}
	return parseSDP(string(r.body), base), nil
}

func parseSDP(sdp, base string) *Media {
	m := &Media{}
	var tracks []*Track
	var cur *Track
	for _, l := range strings.Split(sdp, "\n") {
		l = strings.TrimRight(l, "\r")
		switch {
		case strings.HasPrefix(l, "m="):
			f := strings.Fields(l[2:])
			cur = &Track{Fmtp: map[string]string{}}
			if len(f) >= 4 {
				cur.Kind = f[0]
				cur.PT, _ = strconv.Atoi(f[3])
				if name, ok := staticPT[cur.PT]; ok {
					cur.Codec, cur.Rate = name, 8000
				}
			}
			tracks = append(tracks, cur)
		case cur == nil:
		case strings.HasPrefix(l, "a=rtpmap:"):
			pt, enc, _ := strings.Cut(l[9:], " ")
			if n, _ := strconv.Atoi(pt); n == cur.PT {
				parts := strings.Split(enc, "/")
				cur.Codec = strings.ToUpper(parts[0])
				if len(parts) > 1 {
					cur.Rate, _ = strconv.Atoi(parts[1])
				}
			}
		case strings.HasPrefix(l, "a=fmtp:"):
			_, params, _ := strings.Cut(l[7:], " ")
			for _, kv := range strings.Split(params, ";") {
				k, v, _ := strings.Cut(strings.TrimSpace(kv), "=")
				cur.Fmtp[strings.ToLower(k)] = v
			}
		case strings.HasPrefix(l, "a=control:"):
			cur.Control = resolveControl(base, strings.TrimSpace(l[10:]))
		case l == "a=sendonly":
			cur.Backchannel = true
		}
	}
	for _, t := range tracks {
		if t.Control == "" {
			t.Control = base
		}
		switch {
		case t.Kind == "audio" && t.Backchannel && m.Back == nil:
			m.Back = t
		case t.Kind == "audio" && !t.Backchannel && m.Mic == nil:
			m.Mic = t
		case t.Kind == "video" && m.Video == nil:
			m.Video = t
		}
	}
	return m
}

func resolveControl(base, ctl string) string {
	if strings.HasPrefix(ctl, "rtsp://") || strings.HasPrefix(ctl, "rtsps://") {
		// Never let the doorbell redirect us to a different host.
		if u, err := url.Parse(ctl); err == nil {
			if b, err2 := url.Parse(base); err2 == nil && u.Host == b.Host {
				return ctl
			}
		}
		return base
	}
	if ctl == "*" || ctl == "" {
		return base
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(ctl, "/")
}

func (c *rtspConn) setup(t *Track, ch int) error {
	_, err := c.do("SETUP", t.Control, map[string]string{"Transport": fmt.Sprintf("RTP/AVP/TCP;unicast;interleaved=%d-%d", ch, ch+1)})
	return err
}

func (c *rtspConn) play() error {
	_, err := c.do("PLAY", c.base, map[string]string{"Range": "npt=0.000-"})
	return err
}

// keepalive is fire-and-forget once PLAY has started: the reply is skipped
// by readPacket.
func (c *rtspConn) keepalive() error { return c.send("OPTIONS", c.base, nil) }

// readPacket returns the next interleaved packet, skipping RTSP messages.
func (c *rtspConn) readPacket() (int, []byte, error) {
	for {
		c.conn.SetReadDeadline(time.Now().Add(15 * time.Second))
		b, err := c.br.ReadByte()
		if err != nil {
			return 0, nil, err
		}
		if b == '$' {
			var h [3]byte
			if _, err := io.ReadFull(c.br, h[:]); err != nil {
				return 0, nil, err
			}
			p := make([]byte, binary.BigEndian.Uint16(h[1:]))
			if _, err := io.ReadFull(c.br, p); err != nil {
				return 0, nil, err
			}
			return int(h[0]), p, nil
		}
		if b == '\r' || b == '\n' {
			continue
		}
		c.br.UnreadByte()
		first, err := c.readLine()
		if err != nil {
			return 0, nil, err
		}
		if _, err := c.readMessage(first); err != nil {
			return 0, nil, err
		}
	}
}

func (c *rtspConn) writePacket(ch int, p []byte) error {
	if len(p) > 0xffff {
		return errors.New("packet too big")
	}
	b := make([]byte, 4+len(p))
	b[0], b[1] = '$', byte(ch)
	binary.BigEndian.PutUint16(b[2:], uint16(len(p)))
	copy(b[4:], p)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, err := c.conn.Write(b)
	return err
}

func (c *rtspConn) close() {
	if c.session != "" {
		c.send("TEARDOWN", c.base, nil)
	}
	c.conn.Close()
}

// rtpPayload strips the RTP header; it returns the payload type too.
func rtpPayload(p []byte) (int, []byte, bool) {
	if len(p) < 12 || p[0]>>6 != 2 {
		return 0, nil, false
	}
	off := 12 + int(p[0]&0x0f)*4
	if p[0]&0x10 != 0 { // header extension
		if len(p) < off+4 {
			return 0, nil, false
		}
		off += 4 + int(binary.BigEndian.Uint16(p[off+2:]))*4
	}
	end := len(p)
	if p[0]&0x20 != 0 && end > 0 { // padding
		end -= int(p[end-1])
	}
	if off > end {
		return 0, nil, false
	}
	return int(p[1] & 0x7f), p[off:end], true
}

// rtpSender builds RTP packets for the backchannel.
type rtpSender struct {
	pt   byte
	seq  uint16
	ts   uint32
	ssrc uint32
}

func newRTPSender(pt int) *rtpSender {
	var b [8]byte
	rand.Read(b[:])
	return &rtpSender{pt: byte(pt), seq: binary.BigEndian.Uint16(b[0:]), ts: binary.BigEndian.Uint32(b[2:]), ssrc: binary.BigEndian.Uint32(b[4:])}
}

func (s *rtpSender) packet(payload []byte, samples int) []byte {
	p := make([]byte, 12+len(payload))
	p[0] = 0x80
	p[1] = s.pt
	binary.BigEndian.PutUint16(p[2:], s.seq)
	binary.BigEndian.PutUint32(p[4:], s.ts)
	binary.BigEndian.PutUint32(p[8:], s.ssrc)
	copy(p[12:], payload)
	s.seq++
	s.ts += uint32(samples)
	return p
}
