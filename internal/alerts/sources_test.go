package alerts

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/calls"
	"github.com/gorick1/Sip/internal/store"
)

func TestMissedCallOnlyRealMisses(t *testing.T) {
	st := &store.State{}
	base := calls.Record{ID: "100.1", Direction: "in", From: "+15550142", Disposition: "missed"}
	with := func(f func(*calls.Record)) calls.Record { r := base; f(&r); return r }
	for name, r := range map[string]calls.Record{
		"answered":    with(func(r *calls.Record) { r.Answered, r.Disposition = true, "answered" }),
		"transferred": with(func(r *calls.Record) { r.Transferred = true }),
		"internal":    with(func(r *calls.Record) { r.Direction = "internal" }),
		"outgoing":    with(func(r *calls.Record) { r.Direction = "out" }),
		"voicemail":   with(func(r *calls.Record) { r.Disposition = "voicemail" }),
	} {
		if e, ok := MissedCall(r, st); ok {
			t.Errorf("%s gave an event: %+v", name, e)
		}
	}
	e, ok := MissedCall(base, st)
	if !ok || e.Kind != KindMissed || e.Title != "Missed call from (555) 014-2" && e.Title != "Missed call from +15550142" {
		t.Fatalf("missed call: ok=%v %+v", ok, e)
	}
	// Three ring-group legs of one call share a key.
	keys := map[string]bool{}
	for _, id := range []string{"100.1", "100.1-2", "100.1-3"} {
		r := base
		r.ID = id
		e, ok := MissedCall(r, st)
		if !ok {
			t.Fatal("leg gave no event")
		}
		keys[e.Key] = true
	}
	if len(keys) != 1 {
		t.Fatalf("legs gave %d keys: %v", len(keys), keys)
	}
}

func TestVoicemailOnce(t *testing.T) {
	dir := t.TempDir()
	spool := filepath.Join(dir, "spool")
	inbox := filepath.Join(spool, "101", "INBOX")
	if err := os.MkdirAll(inbox, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	// Voicemail e-mail is off: Mail.Enabled is false and nothing here uses it.
	st := &store.State{Extensions: []store.Extension{{ID: "a", Number: "101", Name: "A", Voicemail: true}}}
	var got []Event
	mk := func() *Voicemail {
		return &Voicemail{State: func() *store.State { return st }, Spool: spool, Once: &Once{File: filepath.Join(dir, "alerts-sent.json")},
			Now: func() time.Time { return now }, Raise: func(_ context.Context, e Event) { got = append(got, e) },
			Transcript: func(string) string { return "" }}
	}
	v := mk()
	v.Scan(context.Background()) // first run: nothing yet, the file is written
	msg := fmt.Sprintf("callerid=Mom\norigtime=%d\nduration=12\nmsg_id=%d-abc\n", now.Add(-time.Minute).Unix(), now.Unix())
	if err := os.WriteFile(filepath.Join(inbox, "msg0000.txt"), []byte(msg), 0o644); err != nil {
		t.Fatal(err)
	}
	v.Scan(context.Background())
	v.Scan(context.Background())
	mk().Scan(context.Background()) // after a restart
	if len(got) != 1 || got[0].Ext != "a" || got[0].Body != "No transcript yet." {
		t.Fatalf("events: %+v", got)
	}
	if fi, err := os.Stat(filepath.Join(dir, "alerts-sent.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("sent file: %v %v", fi, err)
	}
}

func TestCallsOnRecord(t *testing.T) {
	st := &store.State{}
	run := func(recs ...calls.Record) []Event {
		var mu sync.Mutex
		var got []Event
		c := &Calls{State: func() *store.State { return st }, Delay: 30 * time.Millisecond,
			Raise: func(_ context.Context, e Event) { mu.Lock(); got = append(got, e); mu.Unlock() }}
		for _, r := range recs {
			c.OnRecord(r)
		}
		time.Sleep(150 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		return got
	}
	miss := func(id string) calls.Record {
		return calls.Record{ID: id, Direction: "in", From: "+15550142", Disposition: "missed"}
	}
	menu := miss("7.1") // Asterisk answered it itself (menu, screener, AI): not a person
	menu.Answered = true
	picked := calls.Record{ID: "7.1-3", Direction: "in", From: "+15550142", Disposition: "answered", Answered: true, AnsweredBy: "102"}

	if got := run(miss("7.1"), miss("7.1-2"), picked); len(got) != 0 {
		t.Errorf("a ring-group call another phone answered alerted: %+v", got)
	}
	if got := run(miss("7.1"), miss("7.1-2"), miss("7.1-3")); len(got) != 1 {
		t.Errorf("three missed legs gave %d alerts", len(got))
	}
	if got := run(menu, miss("7.1-2")); len(got) != 1 {
		t.Errorf("a menu answer hid the real missed call: %d alerts", len(got))
	}
	if got := run(menu); len(got) != 0 {
		t.Errorf("a menu-only hang-up alerted: %+v", got)
	}
}
