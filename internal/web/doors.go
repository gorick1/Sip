package web

import (
	"crypto/rand"
	"encoding/base64"
	"net"
	"net/http"
	"os/exec"
	"strings"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/door"
	"github.com/gorick1/Sip/internal/store"
)

func newHookKey() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// doorRoutes: video doorbells bridged to the phones.
func (s *Server) doorRoutes() {
	a := s.authed
	crud[store.Doorbell](s, "doorbells", func(st *store.State) *[]store.Doorbell { return &st.Doorbells }, crudOpts[store.Doorbell]{
		dirty: true,
		prepare: func(st *store.State, d *store.Doorbell, old *store.Doorbell) error {
			d.Name = strings.TrimSpace(d.Name)
			d.Host = strings.TrimSpace(d.Host)
			d.StreamPath = strings.TrimPrefix(strings.TrimSpace(d.StreamPath), "/")
			if d.Password == Mask {
				d.Password = ""
				if old != nil {
					d.Password = old.Password
				}
			}
			if d.RTSPPort == 0 {
				d.RTSPPort = 554
			}
			if d.StreamPath == "" {
				d.StreamPath = "h264Preview_01_sub"
			}
			if d.RingSeconds == 0 {
				d.RingSeconds = 30
			}
			if d.UnlockKey == "" {
				d.UnlockKey = "#"
			}
			if d.Username == "" {
				d.Username = "admin"
			}
			if old == nil {
				d.HookKey = newHookKey()
				d.LastRing, d.LastError = nil, ""
			} else {
				d.HookKey, d.LastRing, d.LastError = old.HookKey, old.LastRing, old.LastError
			}
			return nil
		},
		present: func(d store.Doorbell) store.Doorbell {
			if d.Password != "" {
				d.Password = Mask
			}
			return d
		},
	})
	s.mux.HandleFunc("POST /api/doorbells/{id}/test", a(s.handleDoorTest))
	s.mux.HandleFunc("POST /api/doorbells/{id}/ring", a(s.handleDoorRing))
	s.mux.HandleFunc("GET /api/doorbells/{id}/snapshot", a(s.handleDoorSnapshot))
	s.mux.HandleFunc("GET /api/doorbells/{id}/live", a(s.handleDoorLive))
	s.mux.HandleFunc("GET /api/doorbells/{id}/hook", a(s.handleDoorHook))
	s.mux.HandleFunc("POST /api/doorbells/{id}/newkey", a(s.handleDoorNewKey))
}

func (s *Server) doorbell(id string) (store.Doorbell, bool) {
	var d store.Doorbell
	ok := false
	s.Store.Read(func(st *store.State) {
		for _, x := range st.Doorbells {
			if x.ID == id {
				d, ok = x, true
			}
		}
	})
	return d, ok
}

func (s *Server) handleDoorTest(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	d, ok := s.doorbell(r.PathValue("id"))
	if !ok {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	_, ffErr := exec.LookPath(s.Cfg.FFmpegPath)
	jsonOut(w, http.StatusOK, door.Test(r.Context(), d, ffErr == nil))
}

func (s *Server) handleDoorRing(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if s.Door == nil || s.PBX == nil {
		jsonErr(w, http.StatusServiceUnavailable, "Asterisk isn't connected")
		return
	}
	id := r.PathValue("id")
	if _, ok := s.doorbell(id); !ok {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	if err := s.Door.Ring(r.Context(), id, "Ring now button ("+sess.Username+")"); err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDoorLive streams the doorbell's camera as MJPEG (an <img> can show it).
func (s *Server) handleDoorLive(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	d, ok := s.doorbell(r.PathValue("id"))
	if !ok || s.Door == nil {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	s.Door.ServeVideo(w, r, d)
}

func (s *Server) handleDoorSnapshot(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	d, ok := s.doorbell(r.PathValue("id"))
	if !ok {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	img, err := door.Snapshot(r.Context(), d, s.Cfg.FFmpegPath)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(img)
}

// handleDoorHook gives the webhook URL and a ready-made Home Assistant
// rest_command for doorbells that aren't watched through a sensor.
func (s *Server) handleDoorHook(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	d, ok := s.doorbell(r.PathValue("id"))
	if !ok {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	host := s.pbxHost()
	_, port, _ := strings.Cut(s.Cfg.ProvListenAddr, ":")
	if host == "" || port == "" {
		jsonErr(w, http.StatusBadRequest, "set the PBX address in Settings first")
		return
	}
	u := "http://" + net.JoinHostPort(host, port) + "/hooks/door/" + d.HookKey
	slug := strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		if r >= 'A' && r <= 'Z' {
			return r + 32
		}
		return '_'
	}, d.Name), "_")
	if slug == "" {
		slug = "doorbell"
	}
	yaml := "rest_command:\n  sipdeck_" + slug + ":\n    url: \"" + u + "\"\n    method: post\n"
	jsonOut(w, http.StatusOK, map[string]string{"url": u, "rest_command": yaml, "service": "rest_command.sipdeck_" + slug})
}

func (s *Server) handleDoorNewKey(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	id := r.PathValue("id")
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Doorbells {
			if st.Doorbells[i].ID == id {
				st.Doorbells[i].HookKey = newHookKey()
				return nil
			}
		}
		return &store.ValidationError{Msg: "not found"}
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("doorbell webhook key changed", "user", sess.Username)
	s.handleDoorHook(w, r, sess)
}
