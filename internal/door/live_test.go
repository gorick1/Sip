package door

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

func TestSplitJPEG(t *testing.T) {
	f1 := []byte{0xff, 0xd8, 1, 2, 0xff, 0x00, 3, 0xff, 0xd9}
	f2 := []byte{0xff, 0xd8, 9, 9, 9, 0xff, 0xd9}
	in := append(append(append([]byte{7, 7}, f1...), f2...), 0xff, 0xd8, 5) // junk, two frames, a cut-off one
	var got [][]byte
	if err := splitJPEG(bufio.NewReader(bytes.NewReader(in)), func(b []byte) error { got = append(got, b); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !bytes.Equal(got[0], f1) || !bytes.Equal(got[1], f2) {
		t.Fatalf("frames %x", got)
	}
}

func rtp(marker bool, pl ...byte) []byte {
	p := []byte{0x80, 96, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1}
	if marker {
		p[1] |= 0x80
	}
	return append(p, pl...)
}

func TestH264Depack(t *testing.T) {
	sps, pps := []byte{0x67, 1, 2}, []byte{0x68, 3}
	d := newH264Depack(&Track{Fmtp: map[string]string{"sprop-parameter-sets": base64.StdEncoding.EncodeToString(sps) + "," + base64.StdEncoding.EncodeToString(pps)}})
	// a P frame first: delivered, not a keyframe
	au, key, _ := d.push(rtp(true, 0x41, 0xaa))
	if key || !bytes.Equal(au, []byte{0, 0, 0, 1, 0x41, 0xaa}) {
		t.Fatalf("P frame %x %v", au, key)
	}
	// newer SPS in a STAP-A, then an IDR split over three FU-A packets
	newSPS := []byte{0x67, 9, 9}
	d.push(rtp(false, 0x78, 0, 3, newSPS[0], newSPS[1], newSPS[2]))
	d.push(rtp(false, 0x7c, 0x85, 1, 2))
	d.push(rtp(false, 0x7c, 0x05, 3))
	au, key, _ = d.push(rtp(true, 0x7c, 0x45, 4))
	want := []byte{0, 0, 0, 1, 0x67, 9, 9, 0, 0, 0, 1, 0x68, 3, 0, 0, 0, 1, 0x65, 1, 2, 3, 4}
	if !key || !bytes.Equal(au, want) {
		t.Fatalf("IDR %x %v", au, key)
	}
}

func TestRingPicture(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	b := &Bridge{Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), FFmpeg: "ffmpeg"}
	if u, _ := b.newRingPic(30); u != "" {
		t.Fatal("picture without a PBX address")
	}
	base := "http://[fd00::1]:8088"
	b.PicBase = func() string { return base }
	if u, _ := b.newRingPic(30); u != "" {
		t.Fatal("IPv6 base should ring without a picture")
	}
	base = "http://pbx.lan:8088"
	u, rp := b.newRingPic(30)
	tok := strings.TrimSuffix(strings.TrimPrefix(u, "http://pbx.lan:8088/door/pic/"), ".jpg")
	if !reToken.MatchString(tok) {
		t.Fatalf("url %q", u)
	}
	// the phone asks before the snapshot is ready: it waits
	done := make(chan []byte)
	go func() { j, _ := b.RingPicture(context.Background(), tok); done <- j }()
	time.Sleep(50 * time.Millisecond)
	rp.jpg = []byte{0xff, 0xd8, 0xff, 0xd9}
	close(rp.ready)
	if j := <-done; len(j) != 4 {
		t.Fatalf("picture %x", j)
	}
	if _, ok := b.RingPicture(context.Background(), strings.Repeat("0", 32)); ok {
		t.Fatal("unknown token served")
	}
	if _, ok := b.RingPicture(context.Background(), "../"+tok); ok {
		t.Fatal("bad token served")
	}
	// a failed snapshot: no picture, no hang
	_, rp2 := b.newRingPic(30)
	close(rp2.ready)
	for k, v := range b.pics {
		if v == rp2 {
			if _, ok := b.RingPicture(context.Background(), k); ok {
				t.Fatal("failed snapshot served")
			}
		}
	}
	// expired
	rp.expires = time.Now().Add(-time.Second)
	if _, ok := b.RingPicture(context.Background(), tok); ok {
		t.Fatal("expired picture served")
	}
}

func TestVideoKey(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	d := store.Doorbell{ID: "0123456789abcdef", Name: "Front Door", Number: "199", Host: "192.0.2.5", RTSPPort: 554, Username: "admin",
		StreamPath: "h264Preview_01_sub", RingSeconds: 30, UnlockKey: "#", HookKey: strings.Repeat("k", 32),
		Ring: store.Dest{Type: "extension", Target: "fedcba9876543210"}}
	if err := st.Update(false, func(s *store.State) error {
		s.Extensions = []store.Extension{{ID: "fedcba9876543210", Number: "101", Name: "Kitchen", Secret: "Secret101abcdefgh", Codecs: []string{"ulaw"}, MaxContacts: 1}}
		s.Doorbells = []store.Doorbell{d}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b := &Bridge{Store: st}
	k := d.VideoKey()
	if len(k) != 32 || k == d.HookKey {
		t.Fatalf("key %q", k)
	}
	if got, ok := b.doorByVideoKey(k); !ok || got.ID != d.ID {
		t.Fatal("video key lookup")
	}
	if _, ok := b.doorByVideoKey(d.HookKey); ok {
		t.Fatal("webhook key opened the video")
	}
	d.HookKey = strings.Repeat("n", 32)
	if d.VideoKey() == k {
		t.Fatal("new webhook address should change the video key")
	}
}
