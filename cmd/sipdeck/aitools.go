package main

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"time"

	"github.com/gorick1/Sip/internal/aitools"
	"github.com/gorick1/Sip/internal/gen"
	"github.com/gorick1/Sip/internal/media"
	"github.com/gorick1/Sip/internal/pbx"
	"github.com/gorick1/Sip/internal/speech"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/texting"
	"github.com/gorick1/Sip/internal/web"
)

// spokenRinger makes a spoken message with the voice studio's text-to-speech
// and plays it once in a room (an extension) or a page group. The sound file
// is temporary: it is removed after the call has had time to play it.
func spokenRinger(st *store.Store, p *pbx.PBX, conv *media.Converter, soundsDir string) func(ctx context.Context, target, message string) error {
	return func(ctx context.Context, target, message string) error {
		var sp store.Speech
		var number string
		var isGroup bool
		st.Read(func(s *store.State) {
			sp = s.Speech
			for _, g := range s.PageGroups {
				if g.ID == target {
					isGroup = true
				}
			}
			for _, e := range s.Extensions {
				if e.ID == target {
					number = e.Number
				}
			}
		})
		if !isGroup && number == "" {
			return errors.New("not a room")
		}
		cfg := web.SpeechConfig(sp)
		if sp.DefaultVoice == "" {
			return aitools.ErrNoSpeech
		}
		text, err := speech.CleanText(message)
		if err != nil {
			return err
		}
		audio, err := speech.Synthesize(ctx, cfg, sp.DefaultVoice, text, "")
		if err != nil {
			return aitools.ErrNoSpeech
		}
		id := store.NewID()
		secs, _, err := conv.Import(ctx, id, "speech.wav", bytes.NewReader(audio))
		if err != nil {
			return err
		}
		path := gen.MediaPath(soundsDir, id)
		if isGroup {
			err = p.PageAnnounce(ctx, target, path, secs)
		} else {
			err = p.AnnounceExtension(ctx, number, path)
		}
		// The call reads the file when it is answered, which can be well after
		// it starts ringing: keep it for the ring time plus the message.
		time.AfterFunc(time.Duration(secs+60)*time.Second, func() { conv.Remove(id) })
		return err
	}
}

// recentTexts is the newest texts across every conversation, newest first.
func recentTexts(m *texting.Messages, limit int) []texting.Message {
	var all []texting.Message
	convs := m.Conversations()
	if len(convs) > limit {
		convs = convs[:limit]
	}
	for _, c := range convs {
		th := m.Thread(c.Conv)
		if len(th) > limit {
			th = th[len(th)-limit:]
		}
		all = append(all, th...)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].At.After(all[j].At) })
	if len(all) > limit {
		all = all[:limit]
	}
	return all
}
