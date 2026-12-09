package speech

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

func TestWAVRoundTrip(t *testing.T) {
	pcm := []byte{1, 2, 3, 4, 5, 6}
	got, rate, err := PCMFromWAV(WAV(pcm, 16000, 2, 1))
	if err != nil || rate != 16000 || !bytes.Equal(got, pcm) {
		t.Fatalf("got %v %d %v", got, rate, err)
	}
	if _, _, err := PCMFromWAV(WAV(pcm, 16000, 2, 2)); err == nil {
		t.Fatal("stereo accepted")
	}
	if _, _, err := PCMFromWAV([]byte("RIFF....WAVEjunk")); err == nil {
		t.Fatal("junk accepted")
	}
	// Truncated data chunk must not panic.
	w := WAV(pcm, 8000, 2, 1)
	if _, _, err := PCMFromWAV(w[:len(w)-3]); err != nil {
		t.Fatal(err)
	}
}

func TestCleanText(t *testing.T) {
	if s, err := CleanText("  Good\nmorning\x07 "); err != nil || s != "Good morning" {
		t.Fatalf("%q %v", s, err)
	}
	for _, bad := range []string{"", "   ", "\xff", strings.Repeat("a", MaxText+1)} {
		if _, err := CleanText(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestVoiceID(t *testing.T) {
	for _, ok := range []string{"piper:en_US-lessac-high", "openai:nova", "piper:en_US-libritts-high#p123"} {
		if !VoiceIDRe.MatchString(ok) {
			t.Errorf("rejected %s", ok)
		}
	}
	for _, bad := range []string{"nova", "http://x", "piper:../etc", "openai:a b", "x:y"} {
		if VoiceIDRe.MatchString(bad) {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestReadEventLimits(t *testing.T) {
	r := bufio.NewReaderSize(strings.NewReader(`{"type":"x","payload_length":999999999}`+"\n"), maxHeader)
	if _, err := readEvent(r); err == nil {
		t.Fatal("huge payload accepted")
	}
	r = bufio.NewReaderSize(strings.NewReader(strings.Repeat("a", maxHeader+10)+"\n"), maxHeader)
	if _, err := readEvent(r); err == nil {
		t.Fatal("huge header accepted")
	}
}

// fakeServer answers one Wyoming connection per handler call.
func fakeServer(t *testing.T, handle func(r *bufio.Reader, c net.Conn)) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				handle(bufio.NewReaderSize(c, maxHeader), c)
			}()
		}
	}()
	return l.Addr().String()
}

func TestSynthesizeAndTranscribe(t *testing.T) {
	addr := fakeServer(t, func(r *bufio.Reader, c net.Conn) {
		ev, err := readEvent(r)
		if err != nil {
			return
		}
		switch ev.Type {
		case "synthesize":
			v, _ := ev.Data["voice"].(map[string]any)
			if ev.Data["text"] != "hello" || v["name"] != "en_US-test" {
				writeEvent(c, "error", map[string]any{"text": "bad request"}, nil)
				return
			}
			f := map[string]any{"rate": 22050, "width": 2, "channels": 1}
			writeEvent(c, "audio-start", f, nil)
			writeEvent(c, "audio-chunk", f, []byte{1, 0, 2, 0})
			writeEvent(c, "audio-chunk", f, []byte{3, 0})
			writeEvent(c, "audio-stop", nil, nil)
		case "transcribe":
			n := 0
			for {
				ev, err := readEvent(r)
				if err != nil {
					return
				}
				n += len(ev.Payload)
				if ev.Type == "audio-stop" {
					break
				}
			}
			if n != 64000 {
				writeEvent(c, "error", map[string]any{"text": "wrong length"}, nil)
				return
			}
			writeEvent(c, "transcript", map[string]any{"text": " Call me back.\x00"}, nil)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w := &Wyoming{Addr: addr}
	wav, err := w.Synthesize(ctx, "hello", "en_US-test", "")
	if err != nil {
		t.Fatal(err)
	}
	pcm, rate, err := PCMFromWAV(wav)
	if err != nil || rate != 22050 || len(pcm) != 6 {
		t.Fatalf("%d %d %v", len(pcm), rate, err)
	}
	if _, err := w.Synthesize(ctx, "other", "en_US-test", ""); err == nil || !strings.Contains(err.Error(), "bad request") {
		t.Fatalf("want server error, got %v", err)
	}
	txt, err := w.Transcribe(ctx, make([]byte, 64000), 16000, "en")
	if err != nil || txt != "Call me back." {
		t.Fatalf("%q %v", txt, err)
	}
}

func TestSynthesizeDispatch(t *testing.T) {
	ctx := context.Background()
	if _, err := Synthesize(ctx, Config{}, "piper:x", "hi", ""); err == nil {
		t.Fatal("unconfigured piper accepted")
	}
	if _, err := Synthesize(ctx, Config{}, "openai:nova", "hi", ""); err == nil {
		t.Fatal("openai without key accepted")
	}
	if _, err := Synthesize(ctx, Config{PiperAddr: "127.0.0.1:1"}, "bogus", "hi", ""); err == nil {
		t.Fatal("bad voice id accepted")
	}
}
