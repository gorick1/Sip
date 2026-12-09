// Package speech talks to text-to-speech and speech-to-text engines:
// Piper and Whisper over the Wyoming protocol (as run by the Home Assistant
// add-ons), plus optional cloud voices (OpenAI, ElevenLabs).
package speech

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

// Wyoming is a client for one Wyoming server (host:port).
type Wyoming struct {
	Addr    string
	Timeout time.Duration
}

const (
	maxHeader   = 64 << 10
	maxData     = 4 << 20
	maxPayload  = 4 << 20
	maxAudio    = 64 << 20 // total synthesized PCM (~30 min at 16 kHz)
	wyomingVers = "1.5.4"
)

type event struct {
	Type    string
	Data    map[string]any
	Payload []byte
}

func (w *Wyoming) dial(ctx context.Context) (net.Conn, error) {
	if w.Addr == "" {
		return nil, errors.New("not configured")
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "tcp", w.Addr)
	if err != nil {
		return nil, fmt.Errorf("cannot reach %s: %w", w.Addr, err)
	}
	t := w.Timeout
	if t == 0 {
		t = 2 * time.Minute
	}
	deadline := time.Now().Add(t)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	c.SetDeadline(deadline)
	return c, nil
}

func writeEvent(w io.Writer, typ string, data map[string]any, payload []byte) error {
	var db []byte
	if data != nil {
		var err error
		if db, err = json.Marshal(data); err != nil {
			return err
		}
	}
	hdr := map[string]any{"type": typ, "version": wyomingVers}
	if len(db) > 0 {
		hdr["data_length"] = len(db)
	}
	if len(payload) > 0 {
		hdr["payload_length"] = len(payload)
	}
	hb, err := json.Marshal(hdr)
	if err != nil {
		return err
	}
	buf := make([]byte, 0, len(hb)+1+len(db)+len(payload))
	buf = append(append(append(append(buf, hb...), '\n'), db...), payload...)
	_, err = w.Write(buf)
	return err
}

func readEvent(r *bufio.Reader) (*event, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		if errors.Is(err, bufio.ErrBufferFull) {
			return nil, errors.New("wyoming: header too large")
		}
		return nil, err
	}
	var hdr struct {
		Type          string         `json:"type"`
		Data          map[string]any `json:"data"`
		DataLength    int            `json:"data_length"`
		PayloadLength int            `json:"payload_length"`
	}
	if err := json.Unmarshal(line, &hdr); err != nil {
		return nil, fmt.Errorf("wyoming: bad header: %w", err)
	}
	if hdr.DataLength < 0 || hdr.DataLength > maxData || hdr.PayloadLength < 0 || hdr.PayloadLength > maxPayload {
		return nil, errors.New("wyoming: event too large")
	}
	ev := &event{Type: hdr.Type, Data: hdr.Data}
	if ev.Data == nil {
		ev.Data = map[string]any{}
	}
	if hdr.DataLength > 0 {
		b := make([]byte, hdr.DataLength)
		if _, err := io.ReadFull(r, b); err != nil {
			return nil, err
		}
		extra := map[string]any{}
		if err := json.Unmarshal(b, &extra); err != nil {
			return nil, fmt.Errorf("wyoming: bad data: %w", err)
		}
		for k, v := range extra {
			ev.Data[k] = v
		}
	}
	if hdr.PayloadLength > 0 {
		ev.Payload = make([]byte, hdr.PayloadLength)
		if _, err := io.ReadFull(r, ev.Payload); err != nil {
			return nil, err
		}
	}
	return ev, nil
}

func num(m map[string]any, k string, def int) int {
	if v, ok := m[k].(float64); ok && v > 0 && v < 1e6 {
		return int(v)
	}
	return def
}

// Voice describes one TTS voice a server offers.
type Voice struct {
	ID          string   `json:"id"`   // provider:name[#speaker]
	Name        string   `json:"name"` // human label
	Language    string   `json:"language"`
	Provider    string   `json:"provider"`
	Speakers    []string `json:"speakers,omitempty"`
	Description string   `json:"description,omitempty"`
}

// Describe returns the server's info event data.
func (w *Wyoming) Describe(ctx context.Context) (map[string]any, error) {
	c, err := w.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if err := writeEvent(c, "describe", nil, nil); err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(c, maxHeader)
	for i := 0; i < 20; i++ {
		ev, err := readEvent(r)
		if err != nil {
			return nil, err
		}
		if ev.Type == "info" {
			return ev.Data, nil
		}
	}
	return nil, errors.New("wyoming: no info event")
}

// PiperVoices lists TTS voices, optionally filtered by language prefix ("en").
func (w *Wyoming) PiperVoices(ctx context.Context, lang string) ([]Voice, error) {
	info, err := w.Describe(ctx)
	if err != nil {
		return nil, err
	}
	var out []Voice
	progs, _ := info["tts"].([]any)
	for _, p := range progs {
		pm, _ := p.(map[string]any)
		voices, _ := pm["voices"].([]any)
		for _, v := range voices {
			vm, _ := v.(map[string]any)
			name, _ := vm["name"].(string)
			if !reVoiceName.MatchString(name) {
				continue
			}
			langs, _ := vm["languages"].([]any)
			l := ""
			if len(langs) > 0 {
				l, _ = langs[0].(string)
			}
			if lang != "" && len(l) >= 2 && l[:2] != lang[:2] {
				continue
			}
			desc, _ := vm["description"].(string)
			voice := Voice{ID: "piper:" + name, Name: name, Language: l, Provider: "piper", Description: clean(desc, 80)}
			sp, _ := vm["speakers"].([]any)
			for i, s := range sp {
				if i >= 64 {
					break
				}
				sm, _ := s.(map[string]any)
				if n, _ := sm["name"].(string); reVoiceName.MatchString(n) {
					voice.Speakers = append(voice.Speakers, n)
				}
			}
			out = append(out, voice)
			if len(out) >= 500 {
				return out, nil
			}
		}
	}
	return out, nil
}

// Synthesize turns text into a WAV file using the Wyoming TTS server.
func (w *Wyoming) Synthesize(ctx context.Context, text, voice, speaker string) ([]byte, error) {
	c, err := w.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	data := map[string]any{"text": text}
	if voice != "" {
		v := map[string]any{"name": voice}
		if speaker != "" {
			v["speaker"] = speaker
		}
		data["voice"] = v
	}
	if err := writeEvent(c, "synthesize", data, nil); err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(c, maxHeader)
	rate, width, channels := 22050, 2, 1
	var pcm bytes.Buffer
	for {
		ev, err := readEvent(r)
		if err != nil {
			return nil, fmt.Errorf("voice server: %w", err)
		}
		switch ev.Type {
		case "audio-start", "audio-chunk":
			rate, width, channels = num(ev.Data, "rate", rate), num(ev.Data, "width", width), num(ev.Data, "channels", channels)
			if pcm.Len()+len(ev.Payload) > maxAudio {
				return nil, errors.New("voice server returned too much audio")
			}
			pcm.Write(ev.Payload)
		case "audio-stop":
			if pcm.Len() == 0 {
				return nil, errors.New("voice server returned no audio")
			}
			return WAV(pcm.Bytes(), rate, width, channels), nil
		case "error":
			msg, _ := ev.Data["text"].(string)
			return nil, fmt.Errorf("voice server: %s", clean(msg, 200))
		}
	}
}

// Transcribe sends 16-bit mono PCM to a Wyoming ASR server (Whisper).
func (w *Wyoming) Transcribe(ctx context.Context, pcm []byte, rate int, language string) (string, error) {
	c, err := w.dial(ctx)
	if err != nil {
		return "", err
	}
	defer c.Close()
	td := map[string]any{}
	if language != "" {
		td["language"] = language
	}
	if err := writeEvent(c, "transcribe", td, nil); err != nil {
		return "", err
	}
	fmtData := map[string]any{"rate": rate, "width": 2, "channels": 1}
	if err := writeEvent(c, "audio-start", fmtData, nil); err != nil {
		return "", err
	}
	chunk := rate * 2 // one second
	for i := 0; i < len(pcm); i += chunk {
		end := i + chunk
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := writeEvent(c, "audio-chunk", fmtData, pcm[i:end]); err != nil {
			return "", err
		}
	}
	if err := writeEvent(c, "audio-stop", nil, nil); err != nil {
		return "", err
	}
	r := bufio.NewReaderSize(c, maxHeader)
	for i := 0; i < 1000; i++ {
		ev, err := readEvent(r)
		if err != nil {
			return "", fmt.Errorf("transcription server: %w", err)
		}
		switch ev.Type {
		case "transcript":
			t, _ := ev.Data["text"].(string)
			return clean(t, 4000), nil
		case "error":
			msg, _ := ev.Data["text"].(string)
			return "", fmt.Errorf("transcription server: %s", clean(msg, 200))
		}
	}
	return "", errors.New("no transcript received")
}

// WAV wraps raw PCM in a RIFF header.
func WAV(pcm []byte, rate, width, channels int) []byte {
	var b bytes.Buffer
	b.Grow(44 + len(pcm))
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+len(pcm)))
	b.WriteString("WAVEfmt ")
	binary.Write(&b, binary.LittleEndian, uint32(16))
	binary.Write(&b, binary.LittleEndian, uint16(1))
	binary.Write(&b, binary.LittleEndian, uint16(channels))
	binary.Write(&b, binary.LittleEndian, uint32(rate))
	binary.Write(&b, binary.LittleEndian, uint32(rate*width*channels))
	binary.Write(&b, binary.LittleEndian, uint16(width*channels))
	binary.Write(&b, binary.LittleEndian, uint16(8*width))
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(len(pcm)))
	b.Write(pcm)
	return b.Bytes()
}

// PCMFromWAV extracts 16-bit mono PCM and the sample rate from a WAV file.
func PCMFromWAV(b []byte) ([]byte, int, error) {
	if len(b) < 44 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, 0, errors.New("not a WAV file")
	}
	rate, bits, ch := 0, 0, 0
	for i := 12; i+8 <= len(b); {
		id := string(b[i : i+4])
		size := int(binary.LittleEndian.Uint32(b[i+4 : i+8]))
		body := i + 8
		if size < 0 || body+size > len(b) {
			size = len(b) - body
		}
		switch id {
		case "fmt ":
			if size >= 16 {
				ch = int(binary.LittleEndian.Uint16(b[body+2:]))
				rate = int(binary.LittleEndian.Uint32(b[body+4:]))
				bits = int(binary.LittleEndian.Uint16(b[body+14:]))
			}
		case "data":
			if bits != 16 || ch != 1 || rate == 0 {
				return nil, 0, errors.New("WAV must be 16-bit mono PCM (got " + strconv.Itoa(bits) + "-bit, " + strconv.Itoa(ch) + " ch)")
			}
			return b[body : body+size], rate, nil
		}
		i = body + size + size%2
	}
	return nil, 0, errors.New("WAV has no data chunk")
}
