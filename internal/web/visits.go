package web

import (
	"net/http"
	"strconv"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
)

// Doorbell visit log: who rang, a snapshot, who answered, and what was said.
func (s *Server) visitRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/visits", a(s.handleVisits))
	s.mux.HandleFunc("DELETE /api/visits", a(s.handleVisitsClear))
	s.mux.HandleFunc("GET /api/visits/{id}", a(s.handleVisit))
	s.mux.HandleFunc("DELETE /api/visits/{id}", a(s.handleVisitDelete))
	s.mux.HandleFunc("GET /api/visits/{id}/snapshot", a(s.handleVisitSnapshot))
}

func (s *Server) visitsOn(w http.ResponseWriter) bool {
	if s.Door == nil || s.Door.Visits == nil {
		jsonErr(w, http.StatusServiceUnavailable, "the visit log isn't running")
		return false
	}
	return true
}

func (s *Server) handleVisits(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.visitsOn(w) {
		return
	}
	door := r.URL.Query().Get("door")
	if door != "" && !store.ValidID(door) {
		jsonErr(w, http.StatusBadRequest, "bad doorbell id")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	jsonOut(w, http.StatusOK, s.Door.Visits.List(door, limit))
}

func (s *Server) handleVisit(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.visitsOn(w) {
		return
	}
	v, ok := s.Door.Visits.Get(r.PathValue("id"))
	if !ok {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	jsonOut(w, http.StatusOK, v)
}

func (s *Server) handleVisitDelete(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.visitsOn(w) {
		return
	}
	if !s.Door.Visits.Delete(r.PathValue("id")) {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	s.Log.Info("doorbell visit deleted", "user", sess.Username)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleVisitsClear(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.visitsOn(w) {
		return
	}
	n := s.Door.Visits.Clear()
	s.Log.Info("doorbell visit log cleared", "user", sess.Username, "visits", n)
	jsonOut(w, http.StatusOK, map[string]int{"deleted": n})
}

func (s *Server) handleVisitSnapshot(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.visitsOn(w) {
		return
	}
	img, err := s.Door.Visits.SnapshotFile(r.PathValue("id"))
	if err != nil {
		jsonErr(w, http.StatusNotFound, "no snapshot")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(img)
}
