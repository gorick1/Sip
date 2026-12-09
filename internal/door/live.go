package door

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Pictures and video for the phones.
//
// Ring pictures: each ring gets a one-time address for a snapshot. The
// doorbell call carries it in a Call-Info header (purpose=wallpaper) and
// colour-screen Yealinks fetch it while they ring; the request waits for
// the snapshot, which is still being taken when the INVITE goes out.
//
// Live video: an MJPEG stream (what Yealink's Door Phone feature and every
// browser can show) made from the doorbell's H.264 stream by ffmpeg.

// ringPic is the picture for one ring.
type ringPic struct {
	ready   chan struct{} // closed when jpg is set (or the snapshot failed)
	jpg     []byte
	expires time.Time
}

var (
	reToken   = regexp.MustCompile(`^[a-f0-9]{32}$`)
	rePicBase = regexp.MustCompile(`^http://[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?$`)
)

// newRingPic makes the one-time picture address for a ring ("" when the
// PBX address isn't known).
func (b *Bridge) newRingPic(ringSeconds int) (string, *ringPic) {
	if b.PicBase == nil || b.FFmpeg == "" {
		return "", nil
	}
	base := b.PicBase()
	if !rePicBase.MatchString(base) {
		return "", nil // e.g. an IPv6 address: ring without a picture
	}
	tok := randHex(16)
	rp := &ringPic{ready: make(chan struct{}), expires: time.Now().Add(time.Duration(ringSeconds+60) * time.Second)}
	b.mu.Lock()
	b.init()
	now := time.Now()
	for k, p := range b.pics {
		if now.After(p.expires) {
			delete(b.pics, k)
		}
	}
	b.pics[tok] = rp
	b.mu.Unlock()
	return base + "/door/pic/" + tok + ".jpg", rp
}

// RingPicture serves a ring's picture, waiting up to 8 s for it.
func (b *Bridge) RingPicture(ctx context.Context, token string) ([]byte, bool) {
	if !reToken.MatchString(token) {
		return nil, false
	}
	b.mu.Lock()
	b.init()
	rp := b.pics[token]
	b.mu.Unlock()
	if rp == nil || time.Now().After(rp.expires) {
		return nil, false
	}
	select {
	case <-rp.ready:
	case <-ctx.Done():
		return nil, false
	case <-time.After(8 * time.Second):
		return nil, false
	}
	return rp.jpg, rp.jpg != nil
}

// doorByVideoKey finds the doorbell a phone's video address belongs to.
func (b *Bridge) doorByVideoKey(key string) (store.Doorbell, bool) {
	var d store.Doorbell
	ok := false
	if !reToken.MatchString(key) {
		return d, false
	}
	b.Store.Read(func(st *store.State) {
		for _, x := range st.Doorbells {
			if subtle.ConstantTimeCompare([]byte(key), []byte(x.VideoKey())) == 1 {
				d, ok = x, true
			}
		}
	})
	return d, ok
}

// ServeVideoByKey streams a doorbell to a phone (GET /door/video/<key>.mjpg
// on the provisioning server). False means no such doorbell.
func (b *Bridge) ServeVideoByKey(w http.ResponseWriter, r *http.Request, key string) bool {
	d, ok := b.doorByVideoKey(key)
	if !ok {
		return false
	}
	b.ServeVideo(w, r, d)
	return true
}

// Viewers allowed per doorbell at once (each one is an RTSP session on the
// doorbell, which only takes a few).
const maxViewers = 3

// ServeVideo streams the doorbell as multipart MJPEG until the viewer goes
// away (at most 15 minutes).
func (b *Bridge) ServeVideo(w http.ResponseWriter, r *http.Request, d store.Doorbell) {
	if b.FFmpeg == "" {
		http.Error(w, "live video needs ffmpeg", http.StatusServiceUnavailable)
		return
	}
	b.mu.Lock()
	b.init()
	if b.viewers[d.ID] >= maxViewers {
		b.mu.Unlock()
		http.Error(w, "too many people are watching this doorbell", http.StatusServiceUnavailable)
		return
	}
	b.viewers[d.ID]++
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.viewers[d.ID]--
		b.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	rc := http.NewResponseController(w)
	started := false
	err := streamMJPEG(ctx, d, b.FFmpeg, func(jpg []byte) error {
		rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if !started {
			started = true
			w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=sipdeckframe")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(http.StatusOK)
		}
		if _, err := fmt.Fprintf(w, "--sipdeckframe\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(jpg)); err != nil {
			return err
		}
		if _, err := w.Write(jpg); err != nil {
			return err
		}
		if _, err := io.WriteString(w, "\r\n"); err != nil {
			return err
		}
		return rc.Flush()
	})
	if err != nil && !started {
		http.Error(w, errText(err), http.StatusBadGateway)
	}
}

// streamMJPEG pulls the doorbell's H.264 stream and hands out JPEG frames
// (about 8 a second, at most 800 pixels wide).
func streamMJPEG(ctx context.Context, d store.Doorbell, ffmpeg string, frame func([]byte) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rc, err := dialRTSP(ctx, d.Host, d.RTSPPort, d.StreamPath, d.Username, d.Password, false)
	if err != nil {
		return err
	}
	defer rc.close()
	go func() { <-ctx.Done(); rc.conn.Close() }()
	m, err := rc.describe()
	if err != nil {
		return err
	}
	if m.Video == nil {
		return errors.New("the doorbell stream has no video")
	}
	if m.Video.Codec != "H264" {
		return errors.New("live video needs an H.264 stream (" + m.Video.Codec + " found); use the doorbell's sub stream")
	}
	if err := rc.setup(m.Video, 0); err != nil {
		return err
	}
	if err := rc.play(); err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-fflags", "nobuffer", "-flags", "low_delay", "-probesize", "32", "-analyzeduration", "0", "-f", "h264", "-i", "pipe:0",
		"-an", "-vf", "fps=8,scale='min(800,iw)':-2", "-q:v", "6", "-f", "mjpeg", "pipe:1")
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ffmpeg: %w", err)
	}
	defer cmd.Wait()
	defer cancel()

	// doorbell -> ffmpeg, starting at a keyframe; keepalives on the side
	go func() {
		defer in.Close()
		dp := newH264Depack(m.Video)
		keepalive := time.NewTicker(20 * time.Second)
		defer keepalive.Stop()
		seenKey := false
		for {
			select {
			case <-keepalive.C:
				rc.keepalive()
			default:
			}
			ch, p, err := rc.readPacket()
			if err != nil {
				cancel()
				return
			}
			if ch != 0 {
				continue
			}
			au, key, err := dp.push(p)
			if err != nil || au == nil {
				continue
			}
			seenKey = seenKey || key
			if !seenKey {
				continue
			}
			if _, err := in.Write(au); err != nil {
				cancel()
				return
			}
		}
	}()

	got := false
	err = splitJPEG(bufio.NewReaderSize(out, 64<<10), func(jpg []byte) error {
		got = true
		return frame(jpg)
	})
	if !got && ctx.Err() == nil {
		return errors.New("no picture from the doorbell")
	}
	if !got {
		return errors.New("no picture from the doorbell in time")
	}
	return err
}

// splitJPEG cuts ffmpeg's MJPEG output (back-to-back JPEG files) into
// frames. JPEG data never contains FF D9 except at the end: a literal FF in
// the coded data is followed by 00.
func splitJPEG(r *bufio.Reader, frame func([]byte) error) error {
	var cur bytes.Buffer
	prev := byte(0)
	for {
		c, err := r.ReadByte()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if cur.Len() == 0 && c != 0xff {
			continue // wait for the next SOI
		}
		cur.WriteByte(c)
		if cur.Len() > 2<<20 {
			return errors.New("doorbell frame too big")
		}
		if prev == 0xff && c == 0xd9 && cur.Len() > 4 {
			b := cur.Bytes()
			if b[0] == 0xff && b[1] == 0xd8 {
				if err := frame(append([]byte(nil), b...)); err != nil {
					return err
				}
			}
			cur.Reset()
			prev = 0
			continue
		}
		prev = c
	}
}
