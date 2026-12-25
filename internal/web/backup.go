package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/backup"
	"github.com/gorick1/Sip/internal/store"
)

// Configuration versions (one per Apply, with diff and rollback) and
// encrypted backups (download, nightly, restore).
func (s *Server) backupRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/versions", a(s.handleVersions))
	s.mux.HandleFunc("GET /api/versions/{id}", a(s.handleVersion))
	s.mux.HandleFunc("POST /api/versions/{id}/restore", a(s.handleVersionRestore))
	s.mux.HandleFunc("GET /api/backups", a(s.handleBackups))
	s.mux.HandleFunc("PUT /api/backups/settings", a(s.handleBackupSettings))
	s.mux.HandleFunc("PUT /api/backups/passphrase", a(s.handleBackupPassphrase))
	s.mux.HandleFunc("POST /api/backups/run", a(s.handleBackupRun))
	s.mux.HandleFunc("GET /api/backups/files/{name}", a(s.handleBackupFile))
	s.mux.HandleFunc("POST /api/backups/download", a(s.handleBackupDownload))
	s.mux.HandleFunc("POST /api/backups/restore", a(s.handleRestoreUpload))
	s.mux.HandleFunc("POST /api/backups/restore/{token}", a(s.handleRestoreConfirm))
	s.mux.HandleFunc("DELETE /api/backups/restore/{token}", a(s.handleRestoreCancel))
}

func (s *Server) backupsOn(w http.ResponseWriter) bool {
	if s.Backups == nil || s.Versions == nil {
		jsonErr(w, http.StatusServiceUnavailable, "backups aren't running")
		return false
	}
	return true
}

// saveVersion records the applied configuration; failures are logged only.
func (s *Server) saveVersion(user, note string, from *time.Time) {
	if s.Versions == nil {
		return
	}
	if _, err := s.Versions.Save(s.Store.Snapshot(), user, note, from); err != nil {
		s.Log.Error("saving configuration version", "err", err)
	}
}

func (s *Server) handleVersions(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.backupsOn(w) {
		return
	}
	jsonOut(w, http.StatusOK, s.Versions.List())
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.backupsOn(w) {
		return
	}
	ver, cfg, prev, err := s.Versions.Get(r.PathValue("id"))
	if err != nil {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	changes := []backup.Change{}
	if prev != nil {
		changes = backup.Diff(prev, cfg)
	}
	rollback := backup.Diff(s.Store.Snapshot(), cfg)
	if rollback == nil {
		rollback = []backup.Change{}
	}
	jsonOut(w, http.StatusOK, map[string]any{"version": ver, "changes": changes, "first": prev == nil, "rollback": rollback})
}

func (s *Server) handleVersionRestore(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.backupsOn(w) {
		return
	}
	var in struct {
		Apply bool `json:"apply"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	var ver backup.Version
	err := s.Store.Update(true, func(st *store.State) error {
		next, v, err := s.Versions.Rollback(r.PathValue("id"), st)
		if err != nil {
			return err
		}
		ver = v
		*st = *next
		return nil
	})
	if errors.Is(err, backup.ErrNoVersion) {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		if store.IsValidation(err) {
			jsonErr(w, http.StatusUnprocessableEntity, "That version can't be restored as it is: "+err.Error())
			return
		}
		s.fail(w, err)
		return
	}
	s.Log.Info("configuration rolled back", "user", sess.Username, "to", ver.ID)
	resp := map[string]any{"restored": ver}
	if in.Apply {
		ctx, cancel := withTimeout(r, 30*time.Second)
		defer cancel()
		res, err := s.PBX.Apply(ctx)
		if err != nil {
			resp["apply_error"] = "Restored, but applying failed: " + err.Error()
		} else {
			resp["applied"] = res
			t := ver.Time
			s.saveVersion(sess.Username, "rollback", &t)
		}
	}
	jsonOut(w, http.StatusOK, resp)
}

func (s *Server) handleBackups(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.backupsOn(w) {
		return
	}
	var cfg store.BackupSettings
	s.Store.Read(func(st *store.State) { cfg = st.Backup })
	jsonOut(w, http.StatusOK, map[string]any{"settings": cfg, "has_passphrase": s.Backups.HasPassphrase(), "last": s.Backups.Last(),
		"files": s.Backups.List(), "min_passphrase": backup.MinPass})
}

func (s *Server) handleBackupSettings(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.backupsOn(w) {
		return
	}
	var in store.BackupSettings
	if !readJSON(w, r, &in) {
		return
	}
	in.CopyDir = strings.TrimSpace(in.CopyDir)
	if in.CopyDir != "" {
		in.CopyDir = strings.TrimRight(in.CopyDir, "/")
	}
	if in.Enabled && !s.Backups.HasPassphrase() {
		jsonErr(w, http.StatusUnprocessableEntity, "Set a backup passphrase first.")
		return
	}
	if err := s.Store.Update(false, func(st *store.State) error { st.Backup = in; return nil }); err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("backup settings changed", "user", sess.Username, "enabled", in.Enabled, "copy_dir", in.CopyDir)
	jsonOut(w, http.StatusOK, in)
}

func (s *Server) handleBackupPassphrase(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.backupsOn(w) || !s.requireRecent(w, sess) {
		return
	}
	var in struct {
		Passphrase string `json:"passphrase"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := backup.CheckPassphrase(in.Passphrase); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err := s.Backups.SetPassphrase(in.Passphrase); err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("backup passphrase changed", "user", sess.Username)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleBackupRun(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.backupsOn(w) {
		return
	}
	res, err := s.Backups.RunNow(r.Context(), true)
	if errors.Is(err, backup.ErrBusy) {
		jsonErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, "Backup failed: "+err.Error())
		return
	}
	s.Log.Info("backup made from the web", "user", sess.Username, "file", res.File)
	jsonOut(w, http.StatusOK, res)
}

func (s *Server) handleBackupFile(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.backupsOn(w) {
		return
	}
	name := r.PathValue("name")
	f, err := s.Backups.Open(name)
	if err != nil {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	defer f.Close()
	fi, _ := f.Stat()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if fi != nil {
		w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	}
	io.Copy(w, f)
}

func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.backupsOn(w) || !s.requireRecent(w, sess) {
		return
	}
	var in struct {
		Passphrase string `json:"passphrase"`
		Voicemail  bool   `json:"voicemail"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := backup.CheckPassphrase(in.Passphrase); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	tz := s.Cfg.TimeZone
	if tz == nil {
		tz = time.Local
	}
	name := "sipdeck-" + time.Now().In(tz).Format("20060102-150405") + ".sdbackup"
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	host, _ := os.Hostname()
	if _, err := backup.Create(r.Context(), w, in.Passphrase, s.Store.Snapshot(), s.backupSources(), backup.Options{Voicemail: in.Voicemail, Host: host}); err != nil {
		// Headers are gone; the truncated file fails to decrypt, which is safe.
		s.Log.Error("backup download failed", "err", err)
		return
	}
	s.Log.Info("backup downloaded", "user", sess.Username, "voicemail", in.Voicemail)
}

func (s *Server) backupSources() backup.Sources {
	return backup.Sources{DataDir: s.Cfg.DataDir, SoundsDir: s.Cfg.SoundsDir, VoicemailDir: s.Cfg.VoicemailDir}
}

// Restores are two steps: upload (decrypt, check, preview), then confirm.
type stagedRestore struct {
	st      *backup.Staged
	user    string
	expires time.Time
}

type restoreStage struct {
	mu sync.Mutex
	m  map[string]*stagedRestore
}

var restores = &restoreStage{m: map[string]*stagedRestore{}}

func (rs *restoreStage) put(sr *stagedRestore) string {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	now := time.Now()
	for k, v := range rs.m {
		if now.After(v.expires) {
			v.st.Remove()
			delete(rs.m, k)
		}
	}
	// Only one restore waits at a time.
	for k, v := range rs.m {
		v.st.Remove()
		delete(rs.m, k)
	}
	tok := store.RandomString(32)
	rs.m[tok] = sr
	return tok
}

func (rs *restoreStage) take(tok, user string) *stagedRestore {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	sr := rs.m[tok]
	if sr == nil || sr.user != user || time.Now().After(sr.expires) {
		return nil
	}
	delete(rs.m, tok)
	return sr
}

const maxRestoreBytes = 16 << 30

func (s *Server) handleRestoreUpload(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.backupsOn(w) || !s.requireRecent(w, sess) {
		return
	}
	pass := r.Header.Get("X-Backup-Passphrase")
	if pass == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "Enter the backup's passphrase.")
		return
	}
	select {
	case s.uploadSem <- struct{}{}:
		defer func() { <-s.uploadSem }()
	default:
		jsonErr(w, http.StatusTooManyRequests, "another upload is being processed; try again shortly")
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxRestoreBytes)
	st, err := backup.Stage(body, pass, filepath.Join(s.Cfg.DataDir, "tmp"))
	if err != nil {
		var mbe *http.MaxBytesError
		switch {
		case errors.As(err, &mbe):
			jsonErr(w, http.StatusRequestEntityTooLarge, "the file is too large")
		case errors.Is(err, backup.ErrPassphrase), errors.Is(err, backup.ErrNotBackup):
			jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		default:
			jsonErr(w, http.StatusUnprocessableEntity, "Can't use this backup: "+err.Error())
		}
		return
	}
	cur := s.Store.Snapshot()
	tok := restores.put(&stagedRestore{st: st, user: sess.Username, expires: time.Now().Add(15 * time.Minute)})
	changes := backup.Diff(cur, st.State)
	if changes == nil {
		changes = []backup.Change{}
	}
	jsonOut(w, http.StatusOK, map[string]any{"token": tok, "manifest": st.Manifest, "current": backup.Counts(cur), "changes": changes,
		"tunnel_on": st.State.Tunnel != nil && st.State.Tunnel.Enabled})
}

func (s *Server) handleRestoreCancel(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if sr := restores.take(r.PathValue("token"), sess.Username); sr != nil {
		sr.st.Remove()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRestoreConfirm(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.backupsOn(w) || !s.requireRecent(w, sess) {
		return
	}
	var in struct {
		Accounts bool `json:"accounts"`
		Apply    bool `json:"apply"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	sr := restores.take(r.PathValue("token"), sess.Username)
	if sr == nil {
		jsonErr(w, http.StatusNotFound, "That upload has expired. Upload the backup again.")
		return
	}
	defer sr.st.Remove()
	// The texts are merged, not overwritten, so a damaged current file stops
	// the restore before anything changes.
	if s.Texting != nil {
		if d := s.Texting.Msgs.Damaged(); d != "" {
			jsonErr(w, http.StatusUnprocessableEntity, "The restore can't go ahead: "+d)
			return
		}
	}
	// Configuration first: if it doesn't validate here, nothing has changed.
	err := s.Store.Update(true, func(st *store.State) error {
		next := store.Snapshot(sr.st.State)
		backup.KeepTexting(next, st, false)    // an admin's "no more texts" or new cell stands
		backup.KeepToolTokens(next, st, false) // a token revoked now stays revoked
		if !in.Accounts {
			next.Users = st.Users
			next.SSO = st.SSO // accounts may depend on it
		}
		next.AppliedAt = st.AppliedAt
		next.EmergencyUntil = st.EmergencyUntil // 911 may still call back
		*st = *next
		return nil
	})
	if err != nil {
		if store.IsValidation(err) {
			jsonErr(w, http.StatusUnprocessableEntity, "The backup's configuration doesn't fit this SipDeck: "+err.Error())
			return
		}
		s.fail(w, err)
		return
	}
	n, ferr := sr.st.RestoreFiles(s.backupSources())
	if b, ok := sr.st.TextingFile(); ok && s.Texting != nil {
		if err := s.Texting.Msgs.MergeRestored(b); err != nil {
			s.Log.Warn("merging the restored texts failed", "err", err)
		}
	}
	if s.OnRestore != nil {
		s.OnRestore()
	}
	s.Log.Info("restored from backup", "user", sess.Username, "made", sr.st.Manifest.Created, "files", n, "accounts", in.Accounts)
	resp := map[string]any{"files": n, "manifest": sr.st.Manifest}
	if ferr != nil {
		resp["file_error"] = fmt.Sprintf("The configuration was restored, but some files weren't: %v", ferr)
	}
	if in.Apply {
		ctx, cancel := withTimeout(r, 30*time.Second)
		defer cancel()
		if res, err := s.PBX.Apply(ctx); err != nil {
			resp["apply_error"] = "Restored, but applying failed: " + err.Error()
		} else {
			resp["applied"] = res
			t := sr.st.Manifest.Created
			s.saveVersion(sess.Username, "restore", &t)
		}
	}
	jsonOut(w, http.StatusOK, resp)
}
