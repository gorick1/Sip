// Package voicemail reads Asterisk's voicemail spool and transcribes new
// messages with a Wyoming (Whisper) server.
package voicemail

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gorick1/Sip/internal/speech"
	"github.com/gorick1/Sip/internal/store"
)

var (
	reMsg   = regexp.MustCompile(`^msg[0-9]{4}$`)
	reMsgID = regexp.MustCompile(`^[0-9]{1,20}-[0-9a-fA-F]{1,16}$`)
	Folders = []string{"INBOX", "Old", "Urgent"}
)

type Message struct {
	Mailbox    string    `json:"mailbox"`
	Folder     string    `json:"folder"`
	ID         string    `json:"id"`
	MsgID      string    `json:"-"`
	CallerID   string    `json:"callerid"`
	Time       time.Time `json:"time"`
	Duration   int       `json:"duration"`
	Transcript string    `json:"transcript,omitempty"`
}

func cleanText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.TrimSpace(s)
}

// List reads the messages of one mailbox directory.
func List(spool, mailbox string) []Message {
	var out []Message
	if !store.ValidExtNum(mailbox) {
		return out
	}
	for _, folder := range Folders {
		dir := filepath.Join(spool, mailbox, folder)
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			name := strings.TrimSuffix(e.Name(), ".txt")
			if !strings.HasSuffix(e.Name(), ".txt") || !reMsg.MatchString(name) {
				continue
			}
			m := Message{Mailbox: mailbox, Folder: folder, ID: name}
			f, err := os.Open(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				k, v, _ := strings.Cut(sc.Text(), "=")
				switch k {
				case "callerid":
					m.CallerID = cleanText(v)
				case "origtime":
					if n, err := strconv.ParseInt(v, 10, 64); err == nil {
						m.Time = time.Unix(n, 0)
					}
				case "duration":
					m.Duration, _ = strconv.Atoi(v)
				case "msg_id":
					if reMsgID.MatchString(v) {
						m.MsgID = v
					}
				}
			}
			f.Close()
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out
}

// Transcriber transcribes new voicemail in the background.
type Transcriber struct {
	Store  *store.Store
	Spool  string // …/voicemail/sipdeck
	Dir    string // where transcripts are kept
	Log    *slog.Logger
	Config func() (speech.Config, bool) // returns config and whether enabled
	OnNew  func(m Message)              // called after a transcript is made
	mu     sync.Mutex
	failed map[string]time.Time
}

func (t *Transcriber) path(msgID string) string { return filepath.Join(t.Dir, msgID+".txt") }

// Transcript returns a stored transcript for a message, if any.
func (t *Transcriber) Transcript(msgID string) string {
	if !reMsgID.MatchString(msgID) {
		return ""
	}
	b, err := os.ReadFile(t.path(msgID))
	if err != nil {
		return ""
	}
	return string(b)
}

func (t *Transcriber) Run(ctx context.Context) {
	t.failed = map[string]time.Time{}
	os.MkdirAll(t.Dir, 0o700)
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			t.scan(ctx)
		}
	}
}

// boxNumbers is every box to transcribe: each one once, shared or not.
func boxNumbers(st *store.State) []string {
	var out []string
	for _, b := range st.Boxes() {
		out = append(out, b.Number)
	}
	return out
}

func (t *Transcriber) scan(ctx context.Context) {
	cfg, on := t.Config()
	if !on || cfg.WhisperAddr == "" {
		return
	}
	var boxes []string
	t.Store.Read(func(st *store.State) { boxes = boxNumbers(st) })
	done := 0
	for _, box := range boxes {
		for _, m := range List(t.Spool, box) {
			if done >= 5 || ctx.Err() != nil {
				return
			}
			if m.MsgID == "" || m.Duration > 600 || t.Transcript(m.MsgID) != "" {
				continue
			}
			t.mu.Lock()
			last, failedBefore := t.failed[m.MsgID]
			t.mu.Unlock()
			if failedBefore && time.Since(last) < 15*time.Minute {
				continue
			}
			done++
			text, err := t.transcribe(ctx, cfg, m)
			if err != nil {
				t.mu.Lock()
				t.failed[m.MsgID] = time.Now()
				t.mu.Unlock()
				t.Log.Warn("voicemail transcription failed", "mailbox", box, "err", err)
				continue
			}
			if text == "" {
				text = "(no speech detected)"
			}
			if err := store.WriteFileAtomic(t.path(m.MsgID), []byte(text), 0o600); err != nil {
				t.Log.Error("save transcript", "err", err)
				continue
			}
			m.Transcript = text
			if t.OnNew != nil {
				t.OnNew(m)
			}
		}
	}
}

func (t *Transcriber) transcribe(ctx context.Context, cfg speech.Config, m Message) (string, error) {
	b, err := os.ReadFile(filepath.Join(t.Spool, m.Mailbox, m.Folder, m.ID+".wav"))
	if err != nil {
		return "", err
	}
	pcm, rate, err := speech.PCMFromWAV(b)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	lang := cfg.Language
	if len(lang) > 2 {
		lang = lang[:2]
	}
	return (&speech.Wyoming{Addr: cfg.WhisperAddr, Timeout: 3 * time.Minute}).Transcribe(ctx, pcm, rate, lang)
}

// PostWebhook sends a JSON event to a Home Assistant webhook (no redirects).
func PostWebhook(url string, body map[string]any, log *slog.Logger) {
	if url == "" {
		return
	}
	b, _ := json.Marshal(body)
	c := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	go func() {
		resp, err := c.Post(url, "application/json", bytes.NewReader(b))
		if err != nil {
			log.Warn("home assistant webhook failed", "err", err)
			return
		}
		resp.Body.Close()
	}()
}
