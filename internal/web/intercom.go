package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/gen"
	"github.com/gorick1/Sip/internal/ha"
	"github.com/gorick1/Sip/internal/pictures"
	"github.com/gorick1/Sip/internal/store"
)

// intercomRoutes: page groups, Home Assistant buttons, phone pictures and
// the phone-settings catalogue.
func (s *Server) intercomRoutes() {
	a := s.authed
	crud[store.PageGroup](s, "pagegroups", func(st *store.State) *[]store.PageGroup { return &st.PageGroups }, crudOpts[store.PageGroup]{
		dirty: true,
		prepare: func(st *store.State, g *store.PageGroup, old *store.PageGroup) error {
			g.Number, g.Name = strings.TrimSpace(g.Number), strings.TrimSpace(g.Name)
			if g.Members == nil {
				g.Members = []string{}
			}
			return nil
		},
	})
	s.mux.HandleFunc("POST /api/pagegroups/{id}/page", a(s.handlePageNow))

	crud[store.HAAction](s, "haactions", func(st *store.State) *[]store.HAAction { return &st.HAActions }, crudOpts[store.HAAction]{
		dirty: true,
		prepare: func(st *store.State, act *store.HAAction, old *store.HAAction) error {
			act.Name = strings.TrimSpace(act.Name)
			act.Code = strings.TrimSpace(act.Code)
			act.Service = strings.TrimSpace(act.Service)
			act.EntityID = strings.ReplaceAll(strings.TrimSpace(act.EntityID), " ", "")
			// Accept a pasted webhook URL as well as a bare id.
			act.WebhookID = strings.TrimSpace(act.WebhookID)
			if i := strings.Index(act.WebhookID, "/api/webhook/"); i >= 0 {
				act.WebhookID = act.WebhookID[i+len("/api/webhook/"):]
			}
			act.WebhookID, _, _ = strings.Cut(act.WebhookID, "?")
			if act.Code == "" {
				act.Code = nextHACode(st)
			}
			if act.WebhookID == "" {
				if old != nil {
					act.WebhookID = old.WebhookID
				} else {
					act.WebhookID = "sipdeck_" + strings.ToLower(store.RandomString(16))
				}
			}
			act.LastFired, act.LastError = nil, ""
			if old != nil {
				act.LastFired, act.LastError = old.LastFired, old.LastError
			}
			return nil
		},
		onDelete: func(st *store.State, id string) {},
	})
	s.mux.HandleFunc("GET /api/haactions/{id}/automation", a(s.handleHAAutomation))
	s.mux.HandleFunc("POST /api/haactions/{id}/test", a(s.handleHATest))
	s.mux.HandleFunc("POST /api/haactions/{id}/push", a(s.handleHAPush))
	s.mux.HandleFunc("POST /api/ha/check", a(s.handleHACheck))
	s.mux.HandleFunc("GET /api/ha/entities", a(s.handleHAEntities))
	s.mux.HandleFunc("GET /api/ha/webhooks", a(s.handleHAWebhooks))

	s.mux.HandleFunc("GET /api/phone-settings", a(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		// Ringtones made in SipDeck join the phone's own ring tones.
		var extra [][2]string
		s.Store.Read(func(st *store.State) {
			for _, m := range st.Media {
				if m.Category == "ringtone" {
					extra = append(extra, [2]string{m.ID, "♪ " + m.Name})
				}
			}
		})
		defs := make([]store.SettingDef, len(store.SettingDefs))
		copy(defs, store.SettingDefs)
		for i := range defs {
			if defs[i].Key == "ringtone" && len(extra) > 0 {
				defs[i].Options = append(append([][2]string(nil), defs[i].Options...), extra...)
			}
		}
		jsonOut(w, http.StatusOK, defs)
	}))

	s.mux.HandleFunc("GET /api/pictures", a(s.handlePictureList))
	s.mux.HandleFunc("POST /api/pictures", a(s.handlePictureUpload))
	s.mux.HandleFunc("GET /api/pictures/{id}/image", a(s.handlePictureImage))
	s.mux.HandleFunc("PUT /api/pictures/{id}", a(s.handlePictureRename))
	s.mux.HandleFunc("DELETE /api/pictures/{id}", a(s.handlePictureDelete))
}

// nextHACode picks the first free *901, *902, …
func nextHACode(st *store.State) string {
	used := map[string]bool{}
	for _, f := range st.FeatureCodes {
		used[f.Code] = true
	}
	for _, x := range st.HAActions {
		used[x.Code] = true
	}
	for n := 901; n < 99999; n++ {
		c := "*" + strconv.Itoa(n)
		if !used[c] {
			return c
		}
	}
	return ""
}

func (s *Server) handlePageNow(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var req struct {
		Media string `json:"media"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	var ok, applied bool
	var m store.Media
	s.Store.Read(func(st *store.State) {
		for _, g := range st.PageGroups {
			ok = ok || g.ID == id
		}
		for _, x := range st.Media {
			if x.ID == req.Media {
				m, applied = x, true
			}
		}
	})
	if !ok {
		jsonErr(w, http.StatusNotFound, "page group not found")
		return
	}
	if !applied {
		jsonErr(w, http.StatusUnprocessableEntity, "choose a recording to play")
		return
	}
	ctx, cancel := withTimeout(r, 10*time.Second)
	defer cancel()
	if err := s.PBX.PageAnnounce(ctx, id, gen.MediaPath(s.Cfg.SoundsDir, m.ID), m.Seconds); err != nil {
		jsonErr(w, http.StatusBadGateway, "could not start the page (is Asterisk running, and were changes applied?)")
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) haAction(id string) (store.HAAction, store.Settings, bool) {
	var act store.HAAction
	var set store.Settings
	found := false
	s.Store.Read(func(st *store.State) {
		set = st.Settings
		for _, x := range st.HAActions {
			if x.ID == id {
				act, found = x, true
			}
		}
	})
	return act, set, found
}

func (s *Server) handleHAAutomation(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	act, set, ok := s.haAction(r.PathValue("id"))
	if !ok {
		jsonErr(w, http.StatusNotFound, "button not found")
		return
	}
	base := ha.BaseURL(set)
	url := ""
	if base != "" {
		url = ha.WebhookURL(base, act.WebhookID)
	}
	jsonOut(w, http.StatusOK, map[string]any{"yaml": ha.YAML(act), "webhook_url": url, "can_push": base != "" && set.HAToken != ""})
}

func (s *Server) handleHATest(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if s.HA == nil {
		jsonErr(w, http.StatusServiceUnavailable, "Home Assistant support is not running")
		return
	}
	ctx, cancel := withTimeout(r, 10*time.Second)
	defer cancel()
	if err := s.HA.Press(ctx, r.PathValue("id"), ""); err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleHAPush(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	act, set, ok := s.haAction(r.PathValue("id"))
	if !ok {
		jsonErr(w, http.StatusNotFound, "button not found")
		return
	}
	ctx, cancel := withTimeout(r, 15*time.Second)
	defer cancel()
	if err := ha.PushAutomation(ctx, ha.BaseURL(set), set.HAToken, act); err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	jsonOut(w, http.StatusOK, map[string]string{"automation_id": ha.AutomationID(act)})
}

func (s *Server) handleHACheck(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var set store.Settings
	s.Store.Read(func(st *store.State) { set = st.Settings })
	ctx, cancel := withTimeout(r, 10*time.Second)
	defer cancel()
	if err := ha.Check(ctx, ha.BaseURL(set), set.HAToken); err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleHAEntities(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var set store.Settings
	s.Store.Read(func(st *store.State) { set = st.Settings })
	ctx, cancel := withTimeout(r, 15*time.Second)
	defer cancel()
	list, err := ha.Entities(ctx, ha.BaseURL(set), set.HAToken)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	jsonOut(w, http.StatusOK, list)
}

// handleHAWebhooks lists webhook automations already in Home Assistant.
func (s *Server) handleHAWebhooks(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var set store.Settings
	s.Store.Read(func(st *store.State) { set = st.Settings })
	ctx, cancel := withTimeout(r, 30*time.Second)
	defer cancel()
	list, err := ha.WebhookAutomations(ctx, ha.BaseURL(set), set.HAToken)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	jsonOut(w, http.StatusOK, orEmpty(list))
}

// ---------------- pictures ----------------

func (s *Server) handlePictureList(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var out []store.Picture
	s.Store.Read(func(st *store.State) { out = append([]store.Picture{}, st.Pictures...) })
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handlePictureUpload(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if s.Pictures == nil {
		jsonErr(w, http.StatusServiceUnavailable, "pictures are not available")
		return
	}
	select {
	case s.uploadSem <- struct{}{}:
		defer func() { <-s.uploadSem }()
	default:
		jsonErr(w, http.StatusTooManyRequests, "another upload is being processed; try again shortly")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 21<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "expected a multipart file upload")
		return
	}
	part, err := mr.NextPart()
	for err == nil && part.FormName() != "file" {
		part.Close()
		part, err = mr.NextPart()
	}
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "no picture in the upload")
		return
	}
	defer part.Close()
	id := store.NewID()
	pw, ph, size, err := s.Pictures.Save(id, part)
	if err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	name := cleanPictureName(part.FileName())
	pic := store.Picture{ID: id, Name: name, Width: pw, Height: ph, Bytes: size, CreatedAt: time.Now()}
	if err := s.Store.Update(false, func(st *store.State) error { st.Pictures = append(st.Pictures, pic); return nil }); err != nil {
		s.Pictures.Delete(id)
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusCreated, pic)
}

func cleanPictureName(n string) string {
	if i := strings.LastIndexAny(n, `/\`); i >= 0 {
		n = n[i+1:]
	}
	n = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(n, ".jpg"), ".jpeg"), ".png")
	out := make([]rune, 0, len(n))
	for _, c := range n {
		if c >= 0x20 && c < 0x7f {
			out = append(out, c)
		}
	}
	n = strings.TrimSpace(string(out))
	if len(n) > 60 {
		n = n[:60]
	}
	if n == "" {
		n = "Picture"
	}
	return n
}

func (s *Server) pictureExists(id string) bool {
	ok := false
	s.Store.Read(func(st *store.State) {
		for _, p := range st.Pictures {
			ok = ok || p.ID == id
		}
	})
	return ok
}

// handlePictureImage serves a picture; ?w=&h= crops it to a phone screen.
func (s *Server) handlePictureImage(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	if !store.ValidID(id) || !s.pictureExists(id) || s.Pictures == nil {
		http.NotFound(w, r)
		return
	}
	var b []byte
	var err error
	pw, _ := strconv.Atoi(r.URL.Query().Get("w"))
	ph, _ := strconv.Atoi(r.URL.Query().Get("h"))
	if pw > 0 && ph > 0 {
		b, err = s.Pictures.Render(id, pw, ph)
	} else {
		b, err = s.Pictures.Original(id)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Write(b)
}

func (s *Server) handlePictureRename(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Pictures {
			if st.Pictures[i].ID == id {
				st.Pictures[i].Name = cleanPictureName(req.Name)
				return nil
			}
		}
		return errNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePictureDelete(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	err := s.Store.Update(false, func(st *store.State) error {
		found := false
		out := st.Pictures[:0:0]
		for _, p := range st.Pictures {
			if p.ID == id {
				found = true
				continue
			}
			out = append(out, p)
		}
		if !found {
			return errNotFound
		}
		st.Pictures = out
		for i := range st.Phones {
			if st.Phones[i].Wallpaper == id {
				st.Phones[i].Wallpaper = ""
			}
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	if s.Pictures != nil {
		s.Pictures.Delete(id)
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// ScreenSizes lets the UI preview a picture the way each phone will show it.
func screenSize(p store.Phone) string {
	w, h, ok := pictures.ScreenSize(p.Vendor, p.Model)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%dx%d", w, h)
}
