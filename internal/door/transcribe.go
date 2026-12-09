package door

import (
	"context"
	"math"
	"strings"
	"sync"
	"time"
)

// Transcribing a doorbell call: each side's audio (8 kHz) goes through a
// phrase detector that cuts it at pauses; each phrase is sent to the
// Whisper server while the call goes on, so lines appear within seconds.

// Phrase detector settings, in 20 ms frames.
const (
	vadFrame    = 160 // samples per frame at 8 kHz
	vadPreroll  = 10  // frames kept from before speech starts
	vadStart    = 3   // voiced frames (of the last 5) that start a phrase
	vadEndQuiet = 35  // quiet frames that end a phrase (700 ms)
	vadMaxLen   = 15 * 50
	vadMinVoice = 12 // voiced frames a phrase needs (240 ms)
)

// phraser cuts one direction of a call into phrases. It is used by one
// goroutine at a time.
type phraser struct {
	who string
	out func(who string, at float64, pcm []int16)
	// clock is the time since the call started. Asterisk sends nothing
	// while a phone is silent, so samples alone undercount; a gap counts
	// as quiet. nil = count samples only.
	clock func() time.Duration
	part  []int16   // samples not yet a whole frame
	n     int       // frames seen
	floor float64   // background noise level
	pre   [][]int16 // recent frames before speech
	hist  []bool    // voiced flags of the last 5 frames
	cur   [][]int16 // the phrase being collected
	start int       // frame number the phrase starts at
	quiet int
	voice int
}

func newPhraser(who string, out func(string, float64, []int16)) *phraser {
	return &phraser{who: who, out: out, floor: 150}
}

func rms(f []int16) float64 {
	var s float64
	for _, v := range f {
		s += float64(v) * float64(v)
	}
	return math.Sqrt(s / float64(len(f)))
}

func (p *phraser) push(smp []int16) {
	if p.clock != nil {
		// Late packets (jitter) just move the count on; a real gap ends
		// the phrase without trimming its tail, which wasn't quiet.
		if gap := int(p.clock()/(20*time.Millisecond)) - p.n - (len(p.part)+len(smp))/vadFrame; gap > 0 {
			if gap >= vadEndQuiet {
				p.quiet = 0
				p.flush()
				p.pre, p.hist = nil, nil
			}
			p.n += gap
		}
	}
	p.part = append(p.part, smp...)
	for len(p.part) >= vadFrame {
		f := make([]int16, vadFrame)
		copy(f, p.part)
		p.part = p.part[vadFrame:]
		p.frame(f)
	}
}

func (p *phraser) frame(f []int16) {
	p.n++
	level := rms(f)
	voiced := level > math.Max(350, p.floor*2.5)
	if p.cur == nil {
		if !voiced {
			p.floor = 0.97*p.floor + 0.03*level
		}
		p.hist = append(p.hist, voiced)
		if len(p.hist) > 5 {
			p.hist = p.hist[1:]
		}
		p.pre = append(p.pre, f)
		if len(p.pre) > vadPreroll {
			p.pre = p.pre[1:]
		}
		c := 0
		for _, v := range p.hist {
			if v {
				c++
			}
		}
		if c >= vadStart {
			p.cur = append([][]int16(nil), p.pre...)
			p.start = p.n - len(p.pre)
			p.pre, p.hist, p.quiet, p.voice = nil, nil, 0, c
		}
		return
	}
	p.cur = append(p.cur, f)
	if voiced {
		p.voice++
		p.quiet = 0
	} else {
		p.quiet++
	}
	if p.quiet >= vadEndQuiet || len(p.cur) >= vadMaxLen {
		p.flush()
	}
}

// flush ends the phrase in progress (at a pause, or when the call ends).
func (p *phraser) flush() {
	if p.cur == nil {
		return
	}
	cur, voice, quiet := p.cur, p.voice, p.quiet
	p.cur, p.voice, p.quiet = nil, 0, 0
	if voice < vadMinVoice {
		return
	}
	// keep about 200 ms of the trailing quiet
	if quiet > 10 && quiet-10 < len(cur) {
		cur = cur[:len(cur)-(quiet-10)]
	}
	pcm := make([]int16, 0, len(cur)*vadFrame)
	for _, f := range cur {
		pcm = append(pcm, f...)
	}
	p.out(p.who, float64(p.start)*0.02, pcm)
}

// TranscribeFunc turns 16 kHz mono PCM into text.
type TranscribeFunc func(ctx context.Context, pcm []byte, rate int) (string, error)

// transcript runs the phrase detectors and the Whisper queue for one call.
type transcript struct {
	visitor, you *phraser
	jobs         chan phrase
	done         chan struct{}
	failOnce     sync.Once
}

type phrase struct {
	who string
	at  float64
	pcm []int16
}

// startTranscript begins transcribing into visit id. stop() flushes the
// last phrases and waits (a little) for the queue to empty.
func (b *Bridge) startTranscript(id string, tr TranscribeFunc) *transcript {
	t := &transcript{jobs: make(chan phrase, 32), done: make(chan struct{})}
	enqueue := func(who string, at float64, pcm []int16) {
		select {
		case t.jobs <- phrase{who, at, pcm}:
			b.Visits.update(id, func(v *Visit) { v.Pending++ })
		default:
			b.Visits.update(id, func(v *Visit) { v.Note = "Some speech was skipped: the transcriber couldn't keep up." })
		}
	}
	t.visitor = newPhraser("visitor", enqueue)
	t.you = newPhraser("you", enqueue)
	start := time.Now()
	t.visitor.clock = func() time.Duration { return time.Since(start) }
	t.you.clock = t.visitor.clock
	go func() {
		defer close(t.done)
		for j := range t.jobs {
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			text, err := tr(ctx, upsample(j.pcm), 16000)
			cancel()
			text = cleanTranscript(text)
			b.Visits.update(id, func(v *Visit) {
				v.Pending--
				if err != nil {
					t.failOnce.Do(func() { v.Note = "Transcription failed: " + errText(err) })
					return
				}
				if text != "" {
					v.addLine(Line{At: math.Round(j.at*10) / 10, Who: j.who, Text: text})
				}
			})
			if err != nil {
				b.Log.Warn("doorbell transcription", "err", err)
			}
		}
	}()
	return t
}

func (t *transcript) stop() {
	t.visitor.flush()
	t.you.flush()
	close(t.jobs)
	select {
	case <-t.done:
	case <-time.After(2 * time.Minute):
	}
}

// upsample doubles 8 kHz audio to 16 kHz (linear) as 16-bit little-endian.
func upsample(in []int16) []byte {
	out := make([]byte, 0, len(in)*4)
	for i, v := range in {
		next := v
		if i+1 < len(in) {
			next = in[i+1]
		}
		mid := int16((int32(v) + int32(next)) / 2)
		out = append(out, byte(v), byte(uint16(v)>>8), byte(mid), byte(uint16(mid)>>8))
	}
	return out
}

// Whisper invents these on noise or silence.
var hallucinations = map[string]bool{
	"you": true, "thanks for watching": true, "thank you for watching": true,
	"thank you for watching this video": true, "please subscribe": true,
	"subtitles by the amara org community": true, "the end": true, "bye bye": true,
}

func cleanTranscript(s string) string {
	s = strings.TrimSpace(s)
	// "[Music]", "(door closes)", "*knocking*"
	for _, pair := range [][2]string{{"[", "]"}, {"(", ")"}, {"*", "*"}} {
		for {
			i := strings.Index(s, pair[0])
			if i < 0 {
				break
			}
			j := strings.Index(s[i+1:], pair[1])
			if j < 0 {
				break
			}
			s = s[:i] + s[i+1+j+1:]
		}
	}
	s = strings.Join(strings.Fields(s), " ")
	if w := words(s); w == "" || hallucinations[w] {
		return ""
	}
	return s
}
