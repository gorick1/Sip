package audit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLog(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	l := &Log{Dir: dir, Now: func() time.Time { return now }}
	// An old month file is pruned on load.
	os.WriteFile(filepath.Join(dir, "audit-2025-10.jsonl"), []byte(`{"time":"2025-10-01T00:00:00Z","action":"old","kind":"change","ok":true}`+"\n"), 0o600)
	l.Add(Entry{User: "sam", IP: "192.168.1.5", Action: "Changed extension", Target: "101 · Kitchen\r\nInjected: x", OK: true})
	l.Add(Entry{User: "sam", Action: "Sign-in failed", Kind: "signin", Detail: strings.Repeat("x", 1000)})
	now = now.Add(time.Hour)
	l.Add(Entry{User: "alex", Action: "Applied changes to Asterisk", OK: true})
	if _, err := os.Stat(filepath.Join(dir, "audit-2025-10.jsonl")); err == nil {
		t.Fatal("old month not pruned")
	}
	fi, err := os.Stat(filepath.Join(dir, "audit-2026-12.jsonl"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal("log file not 0600")
	}
	es, total := l.Find(Query{})
	if total != 3 || es[0].User != "alex" || strings.ContainsAny(es[2].Target, "\r\n") || len(es[1].Detail) > 300 {
		t.Fatalf("%+v", es)
	}
	if _, n := l.Find(Query{User: "sam"}); n != 2 {
		t.Fatal("user filter")
	}
	if es, n := l.Find(Query{Failed: true}); n != 1 || es[0].Action != "Sign-in failed" {
		t.Fatal("failed filter")
	}
	if _, n := l.Find(Query{Kind: "signin"}); n != 1 {
		t.Fatal("kind filter")
	}
	if es, n := l.Find(Query{Text: "kitchen"}); n != 1 || es[0].Action != "Changed extension" {
		t.Fatal("text search")
	}
	if es, n := l.Find(Query{Limit: 1, Offset: 1}); n != 3 || len(es) != 1 || es[0].User != "sam" {
		t.Fatal("paging")
	}
	// Reloaded from disk.
	l2 := &Log{Dir: dir, Now: l.Now}
	if _, n := l2.Find(Query{}); n != 3 {
		t.Fatal("not reloaded")
	}
	if u := l2.Users(); strings.Join(u, ",") != "alex,sam" {
		t.Fatal(u)
	}
}
