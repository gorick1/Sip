package web

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/update"
)

// Signed in-app updates. The service only checks, downloads, verifies and
// stages; the root helper (sipdeck-update.service) installs.
func (s *Server) updateRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/update", a(s.handleUpdate))
	s.mux.HandleFunc("POST /api/update/check", a(s.handleUpdateCheck))
	s.mux.HandleFunc("POST /api/update/download", a(s.handleUpdateDownload))
	s.mux.HandleFunc("POST /api/update/upload", a(s.handleUpdateUpload))
	s.mux.HandleFunc("POST /api/update/install", a(s.handleUpdateInstall))
	s.mux.HandleFunc("POST /api/update/rollback", a(s.handleUpdateRollback))
}

var updState struct {
	sync.Mutex
	latest  *update.Release
	checked time.Time
	err     string
	busy    bool
}

func (s *Server) updDir() string { return filepath.Join(s.Cfg.DataDir, "updates") }

func (s *Server) updSource() *update.Source {
	return &update.Source{API: s.Cfg.UpdateAPI, Repo: s.Cfg.UpdateRepo}
}

// updMode: "systemd" when the root helper is installed, else "manual".
func (s *Server) updMode() string {
	if m := s.Cfg.UpdateMode; m == "systemd" || m == "manual" {
		return m
	}
	if _, err := os.Stat("/etc/systemd/system/sipdeck-update.path"); err == nil {
		return "systemd"
	}
	return "manual"
}

func (s *Server) updateView() map[string]any {
	dir := s.updDir()
	out := map[string]any{
		"version":  s.Version,
		"platform": update.Platform(),
		"keys":     len(update.Keys()) > 0,
		"mode":     s.updMode(),
		"repo":     s.Cfg.UpdateRepo,
		"pending":  update.Pending(dir),
		"result":   update.LastResult(dir),
	}
	if m := update.StagedManifest(dir); m != nil && update.Newer(m.Version, s.Version) {
		out["staged"] = m
	}
	if exe, err := os.Executable(); err == nil {
		if b, err := os.ReadFile(exe + ".prev.version"); err == nil {
			out["previous"] = strings.TrimSpace(string(b))
		}
	}
	updState.Lock()
	if updState.latest != nil {
		out["latest"] = updState.latest.Manifest
		out["newer"] = update.Newer(updState.latest.Manifest.Version, s.Version)
	}
	if !updState.checked.IsZero() {
		out["checked"] = updState.checked
	}
	if updState.err != "" {
		out["check_error"] = updState.err
	}
	updState.Unlock()
	return out
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	jsonOut(w, http.StatusOK, s.updateView())
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	updState.Lock()
	if time.Since(updState.checked) < 10*time.Second {
		updState.Unlock()
		jsonOut(w, http.StatusOK, s.updateView())
		return
	}
	updState.checked = time.Now()
	updState.Unlock()
	ctx, cancel := withTimeout(r, 30*time.Second)
	defer cancel()
	rel, err := s.updSource().Latest(ctx, update.Keys())
	updState.Lock()
	if err != nil {
		updState.err = err.Error()
	} else {
		updState.latest, updState.err = rel, ""
	}
	updState.Unlock()
	if errors.Is(err, update.ErrNoKeys) {
		jsonErr(w, http.StatusConflict, err.Error())
		return
	}
	jsonOut(w, http.StatusOK, s.updateView())
}

func (s *Server) handleUpdateDownload(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	updState.Lock()
	rel, busy := updState.latest, updState.busy
	if rel != nil && !busy {
		updState.busy = true
	}
	updState.Unlock()
	if busy {
		jsonErr(w, http.StatusTooManyRequests, "a download is already running")
		return
	}
	if rel == nil {
		jsonErr(w, http.StatusConflict, "check for updates first")
		return
	}
	defer func() { updState.Lock(); updState.busy = false; updState.Unlock() }()
	if !update.Newer(rel.Manifest.Version, s.Version) {
		jsonErr(w, http.StatusConflict, update.ErrNotNewer.Error())
		return
	}
	ctx, cancel := withTimeout(r, 10*time.Minute)
	defer cancel()
	if err := s.updSource().Download(ctx, rel, s.updDir()); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.Log.Info("update downloaded and verified", "version", rel.Manifest.Version, "user", sess.Username)
	jsonOut(w, http.StatusOK, s.updateView())
}

func (s *Server) handleUpdateUpload(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	select {
	case s.uploadSem <- struct{}{}:
		defer func() { <-s.uploadSem }()
	default:
		jsonErr(w, http.StatusTooManyRequests, "another upload is being processed; try again shortly")
		return
	}
	body := http.MaxBytesReader(w, r.Body, 202<<20)
	m, err := update.StageBundle(s.updDir(), body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			jsonErr(w, http.StatusRequestEntityTooLarge, "the file is too large")
			return
		}
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if !update.Newer(m.Version, s.Version) {
		os.RemoveAll(filepath.Join(s.updDir(), "staged"))
		jsonErr(w, http.StatusConflict, "that file is version "+m.Version+", which isn't newer than "+s.Version)
		return
	}
	s.Log.Info("update uploaded and verified", "version", m.Version, "user", sess.Username)
	jsonOut(w, http.StatusOK, s.updateView())
}

func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	m := update.StagedManifest(s.updDir())
	if m == nil || !update.Newer(m.Version, s.Version) {
		jsonErr(w, http.StatusConflict, "no newer version is downloaded")
		return
	}
	if err := update.Request(s.updDir(), "install"); err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("update install requested", "version", m.Version, "user", sess.Username)
	jsonOut(w, http.StatusAccepted, s.updateView())
}

func (s *Server) handleUpdateRollback(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	v := s.updateView()
	if v["previous"] == nil {
		jsonErr(w, http.StatusConflict, "there is no previous version to go back to")
		return
	}
	if err := update.Request(s.updDir(), "rollback"); err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusAccepted, s.updateView())
}
