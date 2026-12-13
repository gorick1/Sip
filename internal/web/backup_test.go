package web

import (
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/backup"
	"github.com/gorick1/Sip/internal/store"
)

// Restoring a backup must not close the window that lets 911 call back.
func TestRestoreKeepsEmergencyWindow(t *testing.T) {
	s, h := newTestServer(t)
	s.Backups, s.Versions = &backup.Scheduler{}, &backup.Versions{Dir: t.TempDir()}
	s.Cfg.DataDir, s.Cfg.SoundsDir, s.Cfg.VoicemailDir = t.TempDir(), t.TempDir(), t.TempDir()
	b := login(t, h, "admin", "correct horse battery")
	old := s.Store.Snapshot()
	until := time.Now().Add(2 * time.Hour).UTC()
	if err := s.Store.Update(false, func(st *store.State) error { st.EmergencyUntil = &until; return nil }); err != nil {
		t.Fatal(err)
	}
	tok := restores.put(&stagedRestore{st: &backup.Staged{Dir: t.TempDir(), State: old}, user: "admin", expires: time.Now().Add(time.Minute)})
	if rec, _ := b.do("POST", "/api/backups/restore/"+tok, map[string]bool{"accounts": false, "apply": false}); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if u := s.Store.Snapshot().EmergencyUntil; u == nil || !u.Equal(until) {
		t.Fatalf("window after restore: %v", u)
	}
}
