package web

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/media"
	"github.com/gorick1/Sip/internal/speech"
	"github.com/gorick1/Sip/internal/store"
)

// SpeechConfig builds the engine config from stored settings.
func SpeechConfig(sp store.Speech) speech.Config {
	c := speech.Config{Language: sp.Language, OpenAIKey: sp.OpenAIKey, ElevenLabsKey: sp.ElevenLabsKey}
	if sp.PiperHost != "" {
		c.PiperAddr = net.JoinHostPort(sp.PiperHost, strconv.Itoa(sp.PiperPort))
	}
	if sp.WhisperHost != "" {
		c.WhisperAddr = net.JoinHostPort(sp.WhisperHost, strconv.Itoa(sp.WhisperPort))
	}
	return c
}

// Generated-but-unsaved prompts live here until saved or expired.
type ttsPreview struct {
	created            time.Time
	text, voice, style string
	seconds            float64
}

type previewStore struct {
	mu   sync.Mutex
	m    map[string]*ttsPreview
	conv *media.Converter
}

func (s *Server) previews() *previewStore {
	s.prevOnce.Do(func() {
		dir := filepath.Join(s.Cfg.DataDir, "tmp", "tts")
		os.RemoveAll(dir)
		s.prev = &previewStore{m: map[string]*ttsPreview{},
			conv: &media.Converter{FFmpeg: s.Cfg.FFmpegPath, SoundsDir: dir, TmpDir: filepath.Join(s.Cfg.DataDir, "tmp")}}
		go func() {
			for range time.Tick(5 * time.Minute) {
				s.prev.mu.Lock()
				for id, p := range s.prev.m {
					if time.Since(p.created) > 30*time.Minute {
						s.prev.conv.Remove(id)
						delete(s.prev.m, id)
					}
				}
				s.prev.mu.Unlock()
			}
		}()
	})
	return s.prev
}

func (s *Server) speechRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/speech", a(s.handleSpeechGet))
	s.mux.HandleFunc("PUT /api/speech", a(s.handleSpeechPut))
	s.mux.HandleFunc("GET /api/speech/voices", a(s.handleVoices))
	s.mux.HandleFunc("POST /api/speech/test", a(s.handleSpeechTest))
	s.mux.HandleFunc("POST /api/tts/preview", a(s.handleTTSPreview))
	s.mux.HandleFunc("GET /api/tts/preview/{id}", a(s.handleTTSAudio))
	s.mux.HandleFunc("POST /api/tts/save", a(s.handleTTSSave))
}

func (s *Server) handleSpeechGet(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var sp store.Speech
	s.Store.Read(func(st *store.State) { sp = st.Speech })
	if sp.OpenAIKey != "" {
		sp.OpenAIKey = Mask
	}
	if sp.ElevenLabsKey != "" {
		sp.ElevenLabsKey = Mask
	}
	jsonOut(w, http.StatusOK, sp)
}

func (s *Server) handleSpeechPut(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var in store.Speech
	if !readJSON(w, r, &in) {
		return
	}
	err := s.Store.Update(false, func(st *store.State) error {
		if in.OpenAIKey == Mask {
			in.OpenAIKey = st.Speech.OpenAIKey
		}
		if in.ElevenLabsKey == Mask {
			in.ElevenLabsKey = st.Speech.ElevenLabsKey
		}
		st.Speech = in
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.handleSpeechGet(w, r, nil)
}

func (s *Server) speechCfg() speech.Config {
	var sp store.Speech
	s.Store.Read(func(st *store.State) { sp = st.Speech })
	return SpeechConfig(sp)
}

func (s *Server) handleVoices(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	ctx, cancel := withTimeout(r, 15*time.Second)
	defer cancel()
	voices, errs := speech.AllVoices(ctx, s.speechCfg())
	var def string
	s.Store.Read(func(st *store.State) { def = st.Speech.DefaultVoice })
	if voices == nil {
		voices = []speech.Voice{}
	}
	jsonOut(w, http.StatusOK, map[string]any{"voices": voices, "errors": errs, "default": def})
}

func (s *Server) handleSpeechTest(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	ctx, cancel := withTimeout(r, 10*time.Second)
	defer cancel()
	cfg := s.speechCfg()
	res := map[string]string{}
	check := func(name, addr string) {
		if addr == "" {
			res[name] = "not set"
			return
		}
		if _, err := (&speech.Wyoming{Addr: addr, Timeout: 8 * time.Second}).Describe(ctx); err != nil {
			res[name] = err.Error()
		} else {
			res[name] = "ok"
		}
	}
	check("piper", cfg.PiperAddr)
	check("whisper", cfg.WhisperAddr)
	jsonOut(w, http.StatusOK, res)
}

func (s *Server) handleTTSPreview(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var req struct {
		Text  string `json:"text"`
		Voice string `json:"voice"`
		Style string `json:"style"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	text, err := speech.CleanText(req.Text)
	if err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if req.Voice == "" {
		s.Store.Read(func(st *store.State) { req.Voice = st.Speech.DefaultVoice })
	}
	if req.Voice == "" || !speech.VoiceIDRe.MatchString(req.Voice) {
		jsonErr(w, http.StatusUnprocessableEntity, "choose a voice")
		return
	}
	if len([]rune(req.Style)) > 500 {
		jsonErr(w, http.StatusUnprocessableEntity, "style directions are too long")
		return
	}
	select {
	case s.uploadSem <- struct{}{}:
		defer func() { <-s.uploadSem }()
	case <-time.After(20 * time.Second):
		jsonErr(w, http.StatusTooManyRequests, "busy generating other audio; try again")
		return
	}
	ctx, cancel := withTimeout(r, 2*time.Minute)
	defer cancel()
	audio, err := speech.Synthesize(ctx, s.speechCfg(), req.Voice, text, req.Style)
	if err != nil {
		var pe *speech.ProviderError
		if errors.As(err, &pe) {
			jsonErr(w, http.StatusBadGateway, pe.Msg)
			return
		}
		s.fail(w, err)
		return
	}
	ps := s.previews()
	id := store.NewID()
	secs, _, err := ps.conv.Import(ctx, id, "speech.wav", bytes.NewReader(audio))
	if err != nil {
		s.fail(w, err)
		return
	}
	ps.mu.Lock()
	ps.m[id] = &ttsPreview{created: time.Now(), text: text, voice: req.Voice, style: req.Style, seconds: secs}
	if len(ps.m) > 50 { // bound memory/disk: drop the oldest
		var oldest string
		for k, p := range ps.m {
			if oldest == "" || p.created.Before(ps.m[oldest].created) {
				oldest = k
			}
		}
		ps.conv.Remove(oldest)
		delete(ps.m, oldest)
	}
	ps.mu.Unlock()
	jsonOut(w, http.StatusOK, map[string]any{"id": id, "seconds": secs})
}

func (s *Server) handleTTSAudio(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	ps := s.previews()
	ps.mu.Lock()
	_, ok := ps.m[id]
	ps.mu.Unlock()
	if !ok || !store.ValidID(id) {
		jsonErr(w, http.StatusNotFound, "preview expired; generate it again")
		return
	}
	// The 16 kHz version: what HD (G.722) phones will play.
	serveWav(w, r, filepath.Join(ps.conv.SoundsDir, id+".wav16"))
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func (s *Server) handleTTSSave(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var req struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Category string `json:"category"`
		Replace  string `json:"replace"` // existing media id to overwrite (keeps references)
	}
	if !readJSON(w, r, &req) {
		return
	}
	ps := s.previews()
	ps.mu.Lock()
	p, ok := ps.m[req.ID]
	ps.mu.Unlock()
	if !ok {
		jsonErr(w, http.StatusNotFound, "preview expired; generate it again")
		return
	}
	if req.Category == "" {
		req.Category = "prompt"
	}
	target := req.Replace
	if target == "" {
		target = store.NewID()
	} else {
		found := false
		s.Store.Read(func(st *store.State) {
			for _, m := range st.Media {
				found = found || m.ID == target
			}
		})
		if !store.ValidID(target) || !found {
			jsonErr(w, http.StatusNotFound, "no such sound file")
			return
		}
	}
	name := media.CleanName(req.Name)
	if req.Name == "" {
		name = media.CleanName(truncate(p.text, 60))
	}
	// Copy the converted files into place first, then record them.
	if err := os.MkdirAll(s.Cfg.SoundsDir, 0o750); err != nil {
		s.fail(w, err)
		return
	}
	for _, ext := range []string{".wav", ".wav16"} {
		if err := copyFile(filepath.Join(ps.conv.SoundsDir, req.ID+ext), filepath.Join(s.Cfg.SoundsDir, target+ext)); err != nil {
			s.fail(w, err)
			return
		}
	}
	fi, _ := os.Stat(filepath.Join(s.Cfg.SoundsDir, target+".wav"))
	var size int64
	if fi != nil {
		size = fi.Size()
	}
	var out store.Media
	err := s.Store.Update(false, func(st *store.State) error {
		if req.Replace != "" {
			for i := range st.Media {
				if st.Media[i].ID == target {
					m := &st.Media[i]
					m.Seconds, m.Bytes, m.Text, m.Voice, m.Style = p.seconds, size, p.text, p.voice, p.style
					if req.Name != "" {
						m.Name = name
					}
					out = *m
					return nil
				}
			}
			return errNotFound
		}
		out = store.Media{ID: target, Name: name, Category: req.Category, Seconds: p.seconds, Bytes: size,
			CreatedAt: time.Now(), Text: p.text, Voice: p.voice, Style: p.style}
		st.Media = append(st.Media, out)
		return nil
	})
	if err != nil {
		if req.Replace == "" {
			s.Media.Remove(target)
		}
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, out)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
