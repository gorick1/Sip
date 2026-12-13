package wakeup

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/agi"
	"github.com/gorick1/Sip/internal/store"
)

// callScript plays Asterisk for one delivered wake-up call: it answers each
// command with reply(cmd) and records what SipDeck asked for.
func callScript(t *testing.T, s *Service, id string, reply func(cmd string) string) []string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go agi.Serve(ctx, addr, slog.New(slog.DiscardHandler), func(ctx context.Context, a *agi.Session) error {
		defer close(done)
		return s.deliver(ctx, a, id)
	})
	var c net.Conn
	for i := 0; i < 50; i++ {
		if c, err = net.Dial("tcp", addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("agi_network: yes\nagi_network_script: wakeup\n\n"))
	r := bufio.NewReader(c)
	var cmds []string
	for {
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := r.ReadString('\n')
		if err != nil {
			break
		}
		cmd := strings.TrimSpace(line)
		cmds = append(cmds, cmd)
		c.Write([]byte(reply(cmd) + "\n"))
	}
	<-done
	return cmds
}

func wakeSetup(t *testing.T, intercom bool) (*Service, string) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ext := store.Extension{ID: store.NewID(), Number: "100", Name: "Bedroom", Secret: "Abcdefgh1234xyz", Codecs: []string{"ulaw"}, MaxContacts: 1}
	rec := store.Media{ID: store.NewID(), Name: "Pete", Category: "wakeup"}
	moh := store.MOHClass{ID: store.NewID(), Name: "Morning", Media: []string{rec.ID}}
	ch := store.Character{ID: store.NewID(), Name: "Pete", Simple: true, Wake: rec.ID, Intro: rec.ID, Music: moh.ID, MusicMinutes: 1}
	call := store.WakeupCall{ID: store.NewID(), ExtensionID: ext.ID, CharacterID: ch.ID, Time: "07:00", Repeat: "once", Status: "calling", At: time.Now()}
	if err := st.Update(false, func(s *store.State) error {
		s.Extensions = append(s.Extensions, ext)
		s.Media = append(s.Media, rec)
		s.MOHClasses = append(s.MOHClasses, moh)
		s.Wakeup.Intercom = intercom
		s.Wakeup.SnoozeMinutes = 9
		s.Wakeup.Characters = append(s.Wakeup.Characters, ch)
		s.WakeupCalls = append(s.WakeupCalls, call)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return New(st, nil, "/snd", time.UTC, slog.New(slog.DiscardHandler)), call.ID
}

func status(s *Service, id string) (st string, snoozes int) {
	s.Store.Read(func(x *store.State) {
		for _, c := range x.WakeupCalls {
			if c.ID == id {
				st, snoozes = c.Status, c.Snoozes
			}
		}
	})
	return
}

// The recording plays, then the character's music; 2 during the music snoozes.
func TestWakeMusicThenSnooze(t *testing.T) {
	s, id := wakeSetup(t, false)
	waits := 0
	cmds := callScript(t, s, id, func(cmd string) string {
		if strings.HasPrefix(cmd, "WAIT FOR DIGIT") {
			if waits++; waits == 2 {
				return "200 result=50" // "2"
			}
		}
		return "200 result=0"
	})
	all := strings.Join(cmds, "\n")
	for _, want := range []string{"ANSWER", "STREAM FILE /snd/", "SET MUSIC ON sipdeck-", "WAIT FOR DIGIT", "SET MUSIC OFF"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
	if st, n := status(s, id); st != "scheduled" || n != 1 {
		t.Fatalf("after 2 during music: %s, %d snoozes", st, n)
	}
}

// Hanging up an intercom call means you got up; a ringing one is a snooze.
func TestWakeHangUp(t *testing.T) {
	for _, intercom := range []bool{true, false} {
		s, id := wakeSetup(t, intercom)
		callScript(t, s, id, func(cmd string) string {
			if strings.HasPrefix(cmd, "STREAM FILE") {
				return "200 result=-1"
			}
			return "200 result=0"
		})
		st, _ := status(s, id)
		if want := map[bool]string{true: "done", false: "scheduled"}[intercom]; st != want {
			t.Errorf("intercom=%v: hung up gives %s, want %s", intercom, st, want)
		}
	}
}

func TestSimpleCharacterLines(t *testing.T) {
	c := store.Character{Simple: true, Intro: "a", AskTime: "b", Confirm: "c", Wake: "d", Snooze: "e", Goodbye: "f"}.Lines()
	if c.Intro != "" || c.AskTime != "" || c.Confirm != "" || c.Snooze != "" || c.Goodbye != "" || c.Wake != "d" {
		t.Fatalf("simple character kept its other lines: %+v", c)
	}
	if (store.Character{}).MusicFor() != 5 {
		t.Fatal("music should default to 5 minutes")
	}
}

// A caller walks the standard path: main menu 1, 0730, PM, the first
// character, speaker. The call is saved at Confirm and the later choices
// land on it.
func TestWalkStandardPath(t *testing.T) {
	s, _ := wakeSetup(t, false)
	var w store.Wakeup
	s.Store.Read(func(x *store.State) { w = x.Wakeup })
	start, steps := w.WakeFlow()
	if err := s.Store.Update(false, func(x *store.State) error { x.Wakeup.Start, x.Wakeup.Steps = start, steps; return nil }); err != nil {
		t.Fatalf("the standard path doesn't save: %v", err)
	}
	keys := []string{"1", "0730", "2", "1", "2"}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go agi.Serve(ctx, addr, slog.New(slog.DiscardHandler), func(ctx context.Context, a *agi.Session) error {
		err := s.walk(ctx, a, w, mustExt(s), start, steps)
		done <- err
		return err
	})
	var c net.Conn
	var err error
	for i := 0; i < 50; i++ {
		if c, err = net.Dial("tcp", addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("agi_network: yes\nagi_network_script: wakeup\n\n"))
	r := bufio.NewReader(c)
	var said []string
	for {
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := r.ReadString('\n')
		if err != nil {
			break
		}
		said = append(said, strings.TrimSpace(line))
		reply := "200 result=0"
		if strings.HasPrefix(line, "GET DATA") && len(keys) > 0 {
			reply, keys = "200 result="+keys[0], keys[1:]
		}
		c.Write([]byte(reply + "\n"))
	}
	if err := <-done; err != nil {
		t.Fatalf("walk: %v\n%s", err, strings.Join(said, "\n"))
	}
	var got []store.WakeupCall
	s.Store.Read(func(x *store.State) {
		for _, wc := range x.WakeupCalls {
			if wc.Source == "phone" {
				got = append(got, wc)
			}
		}
	})
	if len(got) != 1 || got[0].Time != "19:30" || got[0].CharacterID != w.Characters[0].ID || got[0].Delivery != "speaker" {
		t.Fatalf("saved %+v\n%s", got, strings.Join(said, "\n"))
	}
	if !strings.Contains(strings.Join(said, "\n"), "SAY DATETIME") {
		t.Error("the time wasn't read back at Confirm")
	}
}

func mustExt(s *Service) (id string) {
	s.Store.Read(func(x *store.State) { id = x.Extensions[0].ID })
	return
}
