package door

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Snapshot grabs one picture from the doorbell's H.264 stream: SipDeck
// reads RTP itself until a keyframe arrives, then ffmpeg turns it into a
// JPEG through pipes (the doorbell password never reaches a command line).
func Snapshot(ctx context.Context, d store.Doorbell, ffmpeg string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	rc, err := dialRTSP(ctx, d.Host, d.RTSPPort, d.StreamPath, d.Username, d.Password, false)
	if err != nil {
		return nil, err
	}
	defer rc.close()
	go func() { <-ctx.Done(); rc.conn.Close() }()
	m, err := rc.describe()
	if err != nil {
		return nil, err
	}
	if m.Video == nil {
		return nil, errors.New("the doorbell stream has no video")
	}
	if m.Video.Codec != "H264" {
		return nil, errors.New("pictures need an H.264 stream (" + m.Video.Codec + " found); use the doorbell's sub stream")
	}
	if err := rc.setup(m.Video, 0); err != nil {
		return nil, err
	}
	if err := rc.play(); err != nil {
		return nil, err
	}
	au, err := readKeyframe(rc, m.Video)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "h264", "-i", "pipe:0", "-frames:v", "1", "-vf", "scale='min(800,iw)':-2", "-q:v", "4", "-f", "mjpeg", "pipe:1")
	cmd.Stdin = bytes.NewReader(au)
	var out bytes.Buffer
	cmd.Stdout = &limitWriter{w: &out, n: 4 << 20}
	if err := cmd.Run(); err != nil || out.Len() == 0 {
		return nil, errors.New("couldn't decode the doorbell picture")
	}
	return out.Bytes(), nil
}

type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if len(p) > l.n {
		return 0, errors.New("too big")
	}
	l.n -= len(p)
	return l.w.Write(p)
}

var startCode = []byte{0, 0, 0, 1}

// h264Depack turns RTP packets (RFC 6184: single NAL, STAP-A, FU-A) into
// Annex B access units.
type h264Depack struct {
	params [][]byte // SPS/PPS: from the SDP, then any seen in the stream
	au     bytes.Buffer
	fu     []byte
	idr    bool // the current access unit holds an IDR slice
}

func newH264Depack(t *Track) *h264Depack {
	d := &h264Depack{}
	for _, ps := range strings.Split(t.Fmtp["sprop-parameter-sets"], ",") {
		if b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(ps)); err == nil && len(b) > 0 {
			d.params = append(d.params, b)
		}
	}
	return d
}

func (d *h264Depack) add(nal []byte) {
	if len(nal) == 0 {
		return
	}
	switch nal[0] & 0x1f {
	case 7, 8:
		d.setParam(nal)
		return
	case 5:
		d.idr = true
	}
	if d.au.Len() < 4<<20 {
		d.au.Write(startCode)
		d.au.Write(nal)
	}
}

// setParam keeps the newest SPS and PPS.
func (d *h264Depack) setParam(nal []byte) {
	for i, p := range d.params {
		if len(p) > 0 && p[0]&0x1f == nal[0]&0x1f {
			d.params[i] = append([]byte(nil), nal...)
			return
		}
	}
	d.params = append(d.params, append([]byte(nil), nal...))
}

// push takes one RTP packet. At the end of a frame (RTP marker) it returns
// the access unit; keyframes come with SPS/PPS in front.
func (d *h264Depack) push(p []byte) (au []byte, key bool, err error) {
	_, pl, ok := rtpPayload(p)
	if !ok || len(pl) < 2 {
		return nil, false, nil
	}
	marker := p[1]&0x80 != 0
	switch typ := pl[0] & 0x1f; {
	case typ >= 1 && typ <= 23:
		d.add(pl)
	case typ == 24: // STAP-A
		for b := pl[1:]; len(b) > 2; {
			n := int(b[0])<<8 | int(b[1])
			if n == 0 || 2+n > len(b) {
				break
			}
			d.add(b[2 : 2+n])
			b = b[2+n:]
		}
	case typ == 28: // FU-A
		start, end := pl[1]&0x80 != 0, pl[1]&0x40 != 0
		if start {
			d.fu = []byte{pl[0]&0xe0 | pl[1]&0x1f}
		}
		if d.fu != nil {
			d.fu = append(d.fu, pl[2:]...)
			if len(d.fu) > 4<<20 {
				d.fu = nil
				return nil, false, errors.New("doorbell frame too big")
			}
		}
		if end && d.fu != nil {
			d.add(d.fu)
			d.fu = nil
		}
	}
	if !marker || d.au.Len() == 0 {
		return nil, false, nil
	}
	var out bytes.Buffer
	if d.idr {
		for _, ps := range d.params {
			out.Write(startCode)
			out.Write(ps)
		}
	}
	out.Write(d.au.Bytes())
	key = d.idr
	d.au.Reset()
	d.idr = false
	return out.Bytes(), key, nil
}

// readKeyframe collects one IDR access unit as Annex B, with SPS/PPS.
func readKeyframe(rc *rtspConn, t *Track) ([]byte, error) {
	d := newH264Depack(t)
	for packets := 0; packets < 3000; packets++ {
		ch, p, err := rc.readPacket()
		if err != nil {
			return nil, err
		}
		if ch != 0 {
			continue
		}
		au, key, err := d.push(p)
		if err != nil {
			return nil, err
		}
		if key {
			return au, nil
		}
	}
	return nil, errors.New("no keyframe from the doorbell")
}
