package door

import (
	"context"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

func TestPhraser(t *testing.T) {
	var got []float64
	var lens []int
	p := newPhraser("you", func(who string, at float64, pcm []int16) {
		got = append(got, at)
		lens = append(lens, len(pcm))
	})
	noise := func(sec float64, amp float64, hz float64) []int16 {
		n := int(sec * 8000)
		out := make([]int16, n)
		for i := range out {
			out[i] = int16(amp * math.Sin(2*math.Pi*hz*float64(i)/8000))
		}
		return out
	}
	// odd chunk sizes, like an AAC decoder hands out
	feed := func(x []int16) {
		for len(x) > 0 {
			n := 97
			if n > len(x) {
				n = len(x)
			}
			p.push(x[:n])
			x = x[n:]
		}
	}
	feed(noise(1, 80, 120))     // room noise
	feed(noise(1.2, 5000, 300)) // phrase 1 at 1.0 s
	feed(noise(1, 80, 120))
	feed(noise(0.1, 5000, 300)) // a click: too short to count
	feed(noise(1, 80, 120))
	feed(noise(0.6, 5000, 300)) // phrase 2 at 4.3 s, cut by the hang-up
	p.flush()
	if len(got) != 2 {
		t.Fatalf("phrases at %v", got)
	}
	if got[0] < 0.7 || got[0] > 1.0 || got[1] < 4.0 || got[1] > 4.3 {
		t.Fatalf("phrase times %v", got)
	}
	// phrase 1: 1.2 s of speech + up to 0.2 s each side
	if lens[0] < 1.2*8000 || lens[0] > 1.7*8000 {
		t.Fatalf("phrase 1 is %d samples", lens[0])
	}

	// A phone that stays silent sends nothing; after the gap the phrase
	// is timed by the clock, not by the samples received.
	var at []float64
	var clk time.Duration
	g := newPhraser("you", func(_ string, a float64, _ []int16) { at = append(at, a) })
	g.clock = func() time.Duration { return clk }
	// (the clock reads when each chunk finished arriving)
	clk = 8 * time.Second
	g.push(noise(1, 5000, 300)) // 7–8 s
	clk = 9500 * time.Millisecond
	g.push(noise(0.5, 80, 120)) // then nothing until 14 s: the phrase ends
	clk = 14500 * time.Millisecond
	g.push(noise(0.5, 5000, 300))
	g.flush()
	if len(at) != 2 || at[0] < 6.9 || at[0] > 7.1 || at[1] < 13.9 || at[1] > 14.1 {
		t.Fatalf("phrases at %v", at)
	}

	// A long monologue is cut every 15 s so lines keep coming.
	n := 0
	q := newPhraser("visitor", func(string, float64, []int16) { n++ })
	q.push(noise(32, 5000, 300))
	q.flush()
	if n != 3 {
		t.Fatalf("32 s of talk gave %d phrases", n)
	}
}

func TestAddLineOrderAndEcho(t *testing.T) {
	v := &Visit{}
	v.addLine(Line{At: 5, Who: "visitor", Text: "Hello?"})
	v.addLine(Line{At: 2, Who: "you", Text: "Who is it?"})
	// the doorbell mic hears the phone through its speaker
	v.addLine(Line{At: 2.3, Who: "visitor", Text: "who is it"})
	// …or the echo is transcribed first, then the phone's copy replaces it
	v.addLine(Line{At: 9.2, Who: "visitor", Text: "Leave it by the door please"})
	v.addLine(Line{At: 9, Who: "you", Text: "Leave it by the door, please."})
	var got []string
	for _, l := range v.Lines {
		got = append(got, l.Who+":"+l.Text)
	}
	want := "you:Who is it? visitor:Hello? you:Leave it by the door, please."
	if strings.Join(got, " ") != want {
		t.Fatalf("lines %q", strings.Join(got, " "))
	}
	// the same words much later are not an echo
	v.addLine(Line{At: 30, Who: "visitor", Text: "Who is it?"})
	if len(v.Lines) != 4 {
		t.Fatalf("lines %+v", v.Lines)
	}
}

func TestCleanTranscript(t *testing.T) {
	for in, want := range map[string]string{
		" Thanks for watching! ":         "",
		"you":                            "",
		"[Music]":                        "",
		"(door closes) Hello there.":     "Hello there.",
		"Hi, *knocks* is Sam home?":      "Hi, is Sam home?",
		"Thank you.":                     "Thank you.",
		"I'll   leave it\n at the side.": "I'll leave it at the side.",
	} {
		if got := cleanTranscript(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestVisitsStore(t *testing.T) {
	dir := t.TempDir()
	vs := &Visits{Dir: dir}
	old := vs.add(Visit{Door: "0123456789abcdef", DoorName: "Front", Kind: "ring", Time: time.Now().AddDate(0, 0, -40), RingSeconds: 30})
	now := time.Now().UTC()
	vs.update(old, func(v *Visit) { v.Ended = &now })
	id := vs.add(Visit{Door: "0123456789abcdef", DoorName: "Front", Kind: "ring", Time: time.Now(), RingSeconds: 30})
	if v, _ := vs.Get(id); v.Status != "ringing" || v.Lines == nil {
		t.Fatalf("status %q", v.Status)
	}
	vs.update(id, func(v *Visit) { v.Answered = &now })
	if v, _ := vs.Get(id); v.Status != "live" {
		t.Fatalf("status %q", v.Status)
	}
	vs.update(id, func(v *Visit) { v.Ended = &now; v.addLine(Line{At: 1, Who: "visitor", Text: "Hi"}) })
	vs.saveSnapshot(id, []byte("not a jpeg"))
	vs.saveSnapshot(id, []byte{0xff, 0xd8, 0xff, 0xd9})
	if b, err := vs.SnapshotFile(id); err != nil || len(b) != 4 {
		t.Fatalf("snapshot %v %v", b, err)
	}
	fi, err := os.Stat(filepath.Join(dir, id+".json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("visit file %v %v", fi, err)
	}

	// Reload: the 40-day-old visit is pruned, the other survives intact;
	// a visit cut off by a restart is closed.
	open := vs.add(Visit{Door: "0123456789abcdef", Kind: "ring", Time: time.Now(), RingSeconds: 30})
	os.WriteFile(filepath.Join(dir, "../evil.json"), []byte(`{"id":"0000000000000000"}`), 0o600)
	os.WriteFile(filepath.Join(dir, "1111111111111111.json"), []byte(`{"id":"2222222222222222"}`), 0o600)
	vs2 := &Visits{Dir: dir}
	l := vs2.List("", 0)
	if len(l) != 2 || l[1].ID != id || len(l[1].Lines) != 1 || !l[1].Snapshot || l[1].Status != "answered" {
		t.Fatalf("reloaded %+v", l)
	}
	if v, _ := vs2.Get(open); v.Ended == nil || v.Status != "missed" {
		t.Fatalf("interrupted visit %+v", v)
	}
	if _, err := os.Stat(filepath.Join(dir, old+".json")); !os.IsNotExist(err) {
		t.Fatal("old visit file kept")
	}
	if _, ok := vs2.Get("../" + id); ok {
		t.Fatal("bad id accepted")
	}
	if len(vs2.List("ffffffffffffffff", 0)) != 0 {
		t.Fatal("door filter")
	}
	if vs2.Clear() != 2 || len(vs2.List("", 0)) != 0 {
		t.Fatal("clear")
	}
	if _, err := os.Stat(filepath.Join(dir, id+".jpg")); !os.IsNotExist(err) {
		t.Fatal("snapshot kept after clear")
	}
}

func TestMissedAndAnsweredBy(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var done []Visit
	b := &Bridge{Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Visits: &Visits{Dir: t.TempDir()},
		OnVisit: func(v Visit) { done = append(done, v) }}
	b.init()
	door := "0123456789abcdef"
	id := b.Visits.add(Visit{Door: door, Kind: "ring", Time: time.Now(), RingSeconds: 30})
	b.visit[door] = id

	b.OnAMI(map[string]string{"Event": "DialEnd", "DialStatus": "ANSWER", "Channel": "Local/s@sipdeck-door-" + door + "-00000001;2",
		"DestCallerIDName": "Kitchen\x07", "DestCallerIDNum": "101"})
	b.OnAMI(map[string]string{"Event": "DialEnd", "DialStatus": "ANSWER", "Channel": "Local/s@sipdeck-door-" + door + "-00000001;2",
		"DestCallerIDName": "Hall", "DestCallerIDNum": "102"}) // first answer wins
	b.OnAMI(map[string]string{"Event": "DialEnd", "DialStatus": "ANSWER", "Channel": "PJSIP/101-0001", "DestCallerIDNum": "103"})
	if v, _ := b.Visits.Get(id); v.AnsweredBy != "Kitchen (101)" {
		t.Fatalf("answered by %q", v.AnsweredBy)
	}

	b.missed(door, id)
	if len(done) != 1 || done[0].Status != "missed" || b.visit[door] != "" {
		t.Fatalf("missed %+v", done)
	}
	b.missed(door, id) // only once
	if len(done) != 1 {
		t.Fatal("missed reported twice")
	}

	// A phone dialling the door makes a "call" visit with no transcript
	// when Whisper isn't set up.
	d := store.Doorbell{ID: door, Name: "Front", Transcribe: true}
	b.Transcriber = func() TranscribeFunc { return nil }
	v2, tx := b.answered(d, "")
	if tx != nil {
		t.Fatal("transcript without Whisper")
	}
	b.finish(d, v2, nil)
	time.Sleep(50 * time.Millisecond)
	if v, _ := b.Visits.Get(v2); v.Kind != "call" || v.Status != "answered" || !strings.Contains(v.Note, "Whisper") {
		t.Fatalf("call visit %+v", v)
	}
	_ = context.Background
}
