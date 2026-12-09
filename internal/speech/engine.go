package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Config is the speech configuration (stored in SipDeck's state).
type Config struct {
	PiperAddr     string // host:port of a Wyoming Piper server ("" = off)
	WhisperAddr   string // host:port of a Wyoming Whisper server ("" = off)
	Language      string // e.g. "en"
	OpenAIKey     string
	ElevenLabsKey string
}

var (
	reVoiceName = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,64}$`)
	// VoiceIDRe validates provider:voice[#speaker].
	VoiceIDRe = regexp.MustCompile(`^(piper|openai|elevenlabs):[A-Za-z0-9_.\-]{1,64}(#[A-Za-z0-9_.\-]{1,64})?$`)
)

// OpenAIVoices are the built-in voices of OpenAI's speech model.
var OpenAIVoices = []string{"alloy", "ash", "ballad", "coral", "echo", "fable", "nova", "onyx", "sage", "shimmer", "verse"}

// MaxText is the longest prompt accepted.
const MaxText = 1500

// CleanText validates prompt text: UTF-8, no control characters except
// newlines, 1..MaxText characters.
func CleanText(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", errors.New("text is not valid UTF-8")
	}
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("type something to say")
	}
	if utf8.RuneCountInString(s) > MaxText {
		return "", fmt.Errorf("text is too long (max %d characters)", MaxText)
	}
	return s, nil
}

func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if len(s) > max {
		s = s[:max]
	}
	return strings.TrimSpace(s)
}

// ProviderError is safe to show to the user.
type ProviderError struct{ Msg string }

func (e *ProviderError) Error() string { return e.Msg }

// Synthesize produces audio (WAV or MP3 bytes) for text in the given voice.
// style is a free-text delivery hint used by voices that support it.
func Synthesize(ctx context.Context, cfg Config, voiceID, text, style string) ([]byte, error) {
	if !VoiceIDRe.MatchString(voiceID) {
		return nil, &ProviderError{"choose a voice"}
	}
	provider, rest, _ := strings.Cut(voiceID, ":")
	name, speaker, _ := strings.Cut(rest, "#")
	switch provider {
	case "piper":
		if cfg.PiperAddr == "" {
			return nil, &ProviderError{"Piper is not set up: add your Home Assistant Piper address under Settings → Voice"}
		}
		b, err := (&Wyoming{Addr: cfg.PiperAddr}).Synthesize(ctx, text, name, speaker)
		if err != nil {
			return nil, &ProviderError{"Piper: " + err.Error()}
		}
		return b, nil
	case "openai":
		return openAI(ctx, cfg.OpenAIKey, name, text, style)
	case "elevenlabs":
		return elevenLabs(ctx, cfg.ElevenLabsKey, name, text)
	}
	return nil, &ProviderError{"unknown voice provider"}
}

var httpClient = &http.Client{
	Timeout: 90 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // never follow redirects with an API key attached
	},
}

func readLimited(r io.Reader, n int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, n+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > n {
		return nil, errors.New("response too large")
	}
	return b, nil
}

func apiError(service string, resp *http.Response) error {
	body, _ := readLimited(resp.Body, 4096)
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Detail struct {
			Message string `json:"message"`
		} `json:"detail"`
	}
	json.Unmarshal(body, &e)
	msg := e.Error.Message
	if msg == "" {
		msg = e.Detail.Message
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		msg = "the API key was rejected"
	}
	if msg == "" {
		msg = resp.Status
	}
	return &ProviderError{service + ": " + clean(msg, 200)}
}

func openAI(ctx context.Context, key, voice, text, style string) ([]byte, error) {
	if key == "" {
		return nil, &ProviderError{"OpenAI voices need an API key (Settings → Voice)"}
	}
	ok := false
	for _, v := range OpenAIVoices {
		ok = ok || v == voice
	}
	if !ok {
		return nil, &ProviderError{"unknown OpenAI voice"}
	}
	body := map[string]any{"model": "gpt-4o-mini-tts", "voice": voice, "input": text, "response_format": "wav"}
	if s := strings.TrimSpace(style); s != "" {
		body["instructions"] = clean(s, 500)
	}
	jb, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.openai.com/v1/audio/speech", bytes.NewReader(jb))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, &ProviderError{"OpenAI: could not connect"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apiError("OpenAI", resp)
	}
	return readLimited(resp.Body, 50<<20)
}

func elevenLabs(ctx context.Context, key, voice, text string) ([]byte, error) {
	if key == "" {
		return nil, &ProviderError{"ElevenLabs voices need an API key (Settings → Voice)"}
	}
	u := "https://api.elevenlabs.io/v1/text-to-speech/" + url.PathEscape(voice) + "?output_format=mp3_44100_128"
	jb, _ := json.Marshal(map[string]any{"text": text, "model_id": "eleven_multilingual_v2"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(jb))
	if err != nil {
		return nil, err
	}
	req.Header.Set("xi-api-key", key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "audio/mpeg")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, &ProviderError{"ElevenLabs: could not connect"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apiError("ElevenLabs", resp)
	}
	return readLimited(resp.Body, 50<<20)
}

// ElevenLabsVoices lists the voices available to an ElevenLabs account.
func ElevenLabsVoices(ctx context.Context, key string) ([]Voice, error) {
	if key == "" {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.elevenlabs.io/v1/voices", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("xi-api-key", key)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, &ProviderError{"ElevenLabs: could not connect"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apiError("ElevenLabs", resp)
	}
	b, err := readLimited(resp.Body, 5<<20)
	if err != nil {
		return nil, err
	}
	var data struct {
		Voices []struct {
			ID     string            `json:"voice_id"`
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
		} `json:"voices"`
	}
	if err := json.Unmarshal(b, &data); err != nil {
		return nil, err
	}
	var out []Voice
	for _, v := range data.Voices {
		if !reVoiceName.MatchString(v.ID) {
			continue
		}
		desc := strings.TrimSpace(v.Labels["gender"] + " " + v.Labels["accent"] + " " + v.Labels["description"])
		out = append(out, Voice{ID: "elevenlabs:" + v.ID, Name: clean(v.Name, 60), Provider: "elevenlabs", Description: clean(desc, 80)})
		if len(out) >= 300 {
			break
		}
	}
	return out, nil
}

// AllVoices gathers voices from every configured provider. Errors from one
// provider don't hide the others; they are returned per provider.
func AllVoices(ctx context.Context, cfg Config) ([]Voice, map[string]string) {
	var out []Voice
	errs := map[string]string{}
	if cfg.PiperAddr != "" {
		v, err := (&Wyoming{Addr: cfg.PiperAddr, Timeout: 10 * time.Second}).PiperVoices(ctx, cfg.Language)
		if err != nil {
			errs["piper"] = err.Error()
		}
		out = append(out, v...)
	}
	if cfg.OpenAIKey != "" {
		for _, n := range OpenAIVoices {
			out = append(out, Voice{ID: "openai:" + n, Name: strings.ToUpper(n[:1]) + n[1:], Provider: "openai", Description: "OpenAI · follows style directions"})
		}
	}
	if cfg.ElevenLabsKey != "" {
		v, err := ElevenLabsVoices(ctx, cfg.ElevenLabsKey)
		if err != nil {
			errs["elevenlabs"] = err.Error()
		}
		out = append(out, v...)
	}
	return out, errs
}
