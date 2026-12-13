package voicemail

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/mail"
	"github.com/gorick1/Sip/internal/store"
)

// Mailer e-mails new voicemail to the mailbox's address, with the
// transcript in the message and the recording attached.
//
// It remembers which messages it has handled in StateFile. On the very first
// run every message already in the spool is marked as handled, so turning
// e-mail on never sends a backlog.
type Mailer struct {
	Store      *store.Store
	Spool      string
	StateFile  string
	Log        *slog.Logger
	TZ         *time.Location
	Transcript func(msgID string) string // stored transcript, "" if none yet
	Transcribe func() bool               // whether transcripts are being made
	Send       func(ctx context.Context, cfg store.MailSettings, m mail.Message) error
	Now        func() time.Time

	// How long to wait for a transcript before sending without one.
	TranscriptWait time.Duration

	mu      sync.Mutex
	loaded  bool
	handled map[string]handled
	status  MailStatus
}

type handled struct {
	At       time.Time `json:"at"`
	Done     bool      `json:"done"` // nothing more to do: sent, skipped or given up
	Sent     bool      `json:"sent"`
	Attempts int       `json:"attempts,omitempty"`
	Next     time.Time `json:"next,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// MailStatus is shown on the settings page.
type MailStatus struct {
	LastSent    *time.Time `json:"last_sent,omitempty"`
	LastTo      string     `json:"last_to,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
	LastErrorAt *time.Time `json:"last_error_at,omitempty"`
	Waiting     int        `json:"waiting"`
}

const (
	giveUpAfter = 24 * time.Hour
	keepFor     = 45 * 24 * time.Hour
	tooOld      = 24 * time.Hour
)

func (ml *Mailer) now() time.Time {
	if ml.Now != nil {
		return ml.Now()
	}
	return time.Now()
}

func (ml *Mailer) tz() *time.Location {
	if ml.TZ != nil {
		return ml.TZ
	}
	return time.Local
}

// key identifies a message across folder moves (INBOX → Old renames msgNNNN).
func key(m Message) string {
	if m.MsgID != "" {
		return m.MsgID
	}
	return m.Mailbox + "@" + strconv.FormatInt(m.Time.Unix(), 10)
}

func (ml *Mailer) load() {
	if ml.loaded {
		return
	}
	ml.loaded = true
	ml.handled = map[string]handled{}
	b, err := os.ReadFile(ml.StateFile)
	if err == nil {
		if json.Unmarshal(b, &ml.handled) != nil {
			ml.handled = map[string]handled{}
		}
		return
	}
	// First run: everything already there counts as handled.
	now := ml.now()
	entries, _ := os.ReadDir(ml.Spool)
	for _, e := range entries {
		for _, m := range List(ml.Spool, e.Name()) {
			ml.handled[key(m)] = handled{At: now, Done: true}
		}
	}
	ml.save()
}

func (ml *Mailer) save() {
	now := ml.now()
	for k, h := range ml.handled {
		if now.Sub(h.At) > keepFor {
			delete(ml.handled, k)
		}
	}
	b, _ := json.Marshal(ml.handled)
	if err := store.WriteFileAtomic(ml.StateFile, b, 0o600); err != nil && ml.Log != nil {
		ml.Log.Error("saving voicemail e-mail state", "err", err)
	}
}

// Status returns the latest result.
func (ml *Mailer) Status() MailStatus {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	return ml.status
}

func (ml *Mailer) Run(ctx context.Context) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	ml.Scan(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			ml.Scan(ctx)
		}
	}
}

type box struct {
	number, name, email string
}

// mailBoxes is every box with an address. A shared box goes to its own
// address only, never to the people who use it; with no address it isn't
// e-mailed at all.
func mailBoxes(st *store.State) []box {
	var out []box
	for _, x := range st.Boxes() {
		if x.Email != "" {
			out = append(out, box{x.Number, x.Name, x.Email})
		}
	}
	return out
}

// Scan sends whatever is due. It is safe to call at any time.
func (ml *Mailer) Scan(ctx context.Context) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.load()
	var cfg store.MailSettings
	var boxes []box
	ml.Store.Read(func(st *store.State) {
		cfg = st.Mail
		boxes = mailBoxes(st)
	})
	now := ml.now()
	changed := false
	waiting := 0
	for _, b := range boxes {
		msgs := List(ml.Spool, b.number)
		sort.Slice(msgs, func(i, j int) bool { return msgs[i].Time.Before(msgs[j].Time) })
		for _, m := range msgs {
			k := key(m)
			h, seen := ml.handled[k]
			if seen && h.Done {
				continue
			}
			if !cfg.Enabled {
				// Messages left while e-mail is off are never sent later.
				ml.handled[k] = handled{At: now, Done: true}
				changed = true
				continue
			}
			if !seen && !m.Time.IsZero() && now.Sub(m.Time) > tooOld {
				ml.handled[k] = handled{At: now, Done: true, Error: "older than a day; not sent"}
				changed = true
				continue
			}
			if seen && now.Before(h.Next) {
				waiting++
				continue
			}
			m.Transcript = ""
			if m.MsgID != "" && ml.Transcript != nil {
				m.Transcript = ml.Transcript(m.MsgID)
			}
			wait := ml.TranscriptWait
			if wait == 0 {
				wait = 3 * time.Minute
			}
			if m.Transcript == "" && ml.Transcribe != nil && ml.Transcribe() && m.MsgID != "" &&
				m.Duration <= 600 && now.Sub(m.Time) < wait {
				waiting++
				continue
			}
			if ctx.Err() != nil {
				return
			}
			err := ml.Send(ctx, cfg, ml.compose(cfg, b, m))
			if !seen {
				h = handled{At: now}
			}
			h.Attempts++
			changed = true
			if err == nil {
				h.Done, h.Sent, h.Error, h.Next = true, true, "", time.Time{}
				t := now
				ml.status.LastSent, ml.status.LastTo = &t, b.email
				if ml.Log != nil {
					ml.Log.Info("voicemail e-mailed", "mailbox", b.number)
				}
			} else {
				h.Error = err.Error()
				t := now
				ml.status.LastError, ml.status.LastErrorAt = h.Error, &t
				if now.Sub(h.At) > giveUpAfter {
					h.Done, h.Next = true, time.Time{} // give up
					if ml.Log != nil {
						ml.Log.Error("voicemail e-mail given up", "mailbox", b.number, "err", err)
					}
				} else {
					backoff := time.Duration(1<<min(h.Attempts, 6)) * time.Minute // 2m … 64m
					h.Next = now.Add(backoff)
					waiting++
					if ml.Log != nil {
						ml.Log.Warn("voicemail e-mail failed; will retry", "mailbox", b.number, "err", err, "retry_in", backoff)
					}
				}
			}
			ml.handled[k] = h
		}
	}
	ml.status.Waiting = waiting
	if changed {
		ml.save()
	}
}

func fmtDuration(sec int) string {
	if sec < 60 {
		return fmt.Sprintf("%d s", sec)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

func (ml *Mailer) compose(cfg store.MailSettings, b box, m Message) mail.Message {
	caller := m.CallerID
	if caller == "" {
		caller = "Unknown caller"
	}
	var t strings.Builder
	fmt.Fprintf(&t, "New voicemail for %s (%s)\n\n", b.name, b.number)
	fmt.Fprintf(&t, "From:     %s\n", caller)
	if !m.Time.IsZero() {
		fmt.Fprintf(&t, "Received: %s\n", m.Time.In(ml.tz()).Format("Mon 2 Jan 2006, 15:04"))
	}
	fmt.Fprintf(&t, "Length:   %s\n", fmtDuration(m.Duration))
	if m.Folder == "Urgent" {
		t.WriteString("Marked urgent by the caller.\n")
	}
	t.WriteString("\n")
	if m.Transcript != "" {
		t.WriteString("Transcript (automatic, may contain mistakes):\n\n")
		t.WriteString(m.Transcript)
		t.WriteString("\n\n")
	}
	msg := mail.Message{To: []string{b.email}, Subject: "Voicemail from " + caller + " (" + fmtDuration(m.Duration) + ")"}
	if cfg.Attach {
		p := filepath.Join(ml.Spool, m.Mailbox, m.Folder, m.ID+".wav")
		fi, err := os.Stat(p)
		switch {
		case err != nil:
			t.WriteString("The recording couldn't be attached.\n")
		case fi.Size() > int64(cfg.MaxAttachMB)<<20:
			t.WriteString("The recording is too large to attach; listen to it on your phone.\n")
		default:
			if data, err := os.ReadFile(p); err == nil {
				name := fmt.Sprintf("voicemail-%s-%s.wav", b.number, m.Time.In(ml.tz()).Format("20060102-1504"))
				msg.Attachments = append(msg.Attachments, mail.Attachment{Name: name, ContentType: "audio/wav", Data: data})
			}
		}
	}
	t.WriteString("— SipDeck\n")
	msg.Text = t.String()
	return msg
}
