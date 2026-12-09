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
		"-f", "h264", "-i", "pipe:0", "-frames:v", "1", "-q:v", "4", "-f", "mjpeg", "pipe:1")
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

// readKeyframe collects one IDR access unit as Annex B, with SPS/PPS.
func readKeyframe(rc *rtspConn, t *Track) ([]byte, error) {
	var params [][]byte
	for _, ps := range strings.Split(t.Fmtp["sprop-parameter-sets"], ",") {
		if b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(ps)); err == nil && len(b) > 0 {
			params = append(params, b)
		}
	}
	var au bytes.Buffer
	var fu []byte
	gotIDR := false
	add := func(nal []byte) {
		if len(nal) == 0 {
			return
		}
		switch nal[0] & 0x1f {
		case 7, 8:
			params = append(params, nal)
		case 5:
			gotIDR = true
		}
		if gotIDR || nal[0]&0x1f == 5 {
			au.Write(startCode)
			au.Write(nal)
		}
	}
	for packets := 0; packets < 3000; packets++ {
		ch, p, err := rc.readPacket()
		if err != nil {
			return nil, err
		}
		if ch != 0 {
			continue
		}
		_, pl, ok := rtpPayload(p)
		if !ok || len(pl) < 2 {
			continue
		}
		marker := p[1]&0x80 != 0
		switch typ := pl[0] & 0x1f; {
		case typ >= 1 && typ <= 23:
			add(pl)
		case typ == 24: // STAP-A
			for b := pl[1:]; len(b) > 2; {
				n := int(b[0])<<8 | int(b[1])
				if n == 0 || 2+n > len(b) {
					break
				}
				add(b[2 : 2+n])
				b = b[2+n:]
			}
		case typ == 28: // FU-A
			start, end := pl[1]&0x80 != 0, pl[1]&0x40 != 0
			if start {
				fu = []byte{pl[0]&0xe0 | pl[1]&0x1f}
			}
			if fu != nil {
				fu = append(fu, pl[2:]...)
				if len(fu) > 4<<20 {
					return nil, errors.New("doorbell frame too big")
				}
			}
			if end && fu != nil {
				add(fu)
				fu = nil
			}
		}
		if gotIDR && marker {
			var out bytes.Buffer
			for _, ps := range params {
				out.Write(startCode)
				out.Write(ps)
			}
			out.Write(au.Bytes())
			return out.Bytes(), nil
		}
	}
	return nil, errors.New("no keyframe from the doorbell")
}
