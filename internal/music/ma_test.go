package music

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeMA speaks Music Assistant's WebSocket API: server_info first, then
// answers each command from handle (an error code < 0 means none).
type fakeMA struct {
	*httptest.Server
	mu   sync.Mutex
	cmds []map[string]any
}

func newFakeMA(t *testing.T, token string, handle func(cmd string, args map[string]any) (any, int)) *fakeMA {
	f := &fakeMA{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws" {
			http.NotFound(w, r)
			return
		}
		key := r.Header.Get("Sec-WebSocket-Key")
		sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		hj, _ := w.(http.Hijacker)
		c, rw, _ := hj.Hijack()
		defer c.Close()
		rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
			base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n")
		send := func(v any) {
			b, _ := json.Marshal(v)
			h := []byte{0x81}
			switch {
			case len(b) < 126:
				h = append(h, byte(len(b)))
			case len(b) < 65536:
				h = append(h, 126, byte(len(b)>>8), byte(len(b)))
			default:
				h = append(h, 127, 0, 0, 0, 0, byte(len(b)>>24), byte(len(b)>>16), byte(len(b)>>8), byte(len(b)))
			}
			rw.Write(append(h, b...))
			rw.Flush()
		}
		send(map[string]any{"server_id": "abc", "server_version": "2.7.0", "schema_version": 28})
		authed := token == ""
		for {
			m := readWSFrame(rw.Reader)
			if m == nil {
				return
			}
			f.mu.Lock()
			f.cmds = append(f.cmds, m)
			f.mu.Unlock()
			id := m["message_id"]
			cmd, _ := m["command"].(string)
			args, _ := m["args"].(map[string]any)
			if cmd == "auth" {
				if args["token"] != token {
					send(map[string]any{"message_id": id, "error_code": 20, "details": "Invalid token"})
					return
				}
				authed = true
				send(map[string]any{"message_id": id, "result": map[string]any{"authenticated": true}})
				continue
			}
			if !authed {
				send(map[string]any{"message_id": id, "error_code": 20, "details": "Authentication required"})
				continue
			}
			// An unrelated event first, as MA sends them whenever.
			send(map[string]any{"event": "player_updated", "object_id": "x", "data": map[string]any{}})
			res, code := handle(cmd, args)
			if code >= 0 {
				send(map[string]any{"message_id": id, "error_code": code, "details": "nope"})
				continue
			}
			if l, ok := res.([]any); ok && len(l) > 2 {
				// long lists come in pieces
				send(map[string]any{"message_id": id, "result": l[:2], "partial": true})
				send(map[string]any{"message_id": id, "result": l[2:]})
				continue
			}
			send(map[string]any{"message_id": id, "result": res})
		}
	}))
	return f
}

func (f *fakeMA) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.cmds {
		out = append(out, c["command"].(string))
	}
	return out
}

func readWSFrame(br *bufio.Reader) map[string]any {
	var h [2]byte
	if _, err := io.ReadFull(br, h[:]); err != nil {
		return nil
	}
	n := int(h[1] & 0x7f)
	if n == 126 {
		var e [2]byte
		io.ReadFull(br, e[:])
		n = int(binary.BigEndian.Uint16(e[:]))
	}
	var m [4]byte
	io.ReadFull(br, m[:])
	p := make([]byte, n)
	io.ReadFull(br, p)
	for i := range p {
		p[i] ^= m[i%4]
	}
	var v map[string]any
	json.Unmarshal(p, &v)
	return v
}

func TestWSURL(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.20":              "http://192.168.1.20:8095/ws",
		"http://ma.lan:8095":        "http://ma.lan:8095/ws",
		"http://ma.lan:8095/":       "http://ma.lan:8095/ws",
		"https://ma.example.org":    "https://ma.example.org/ws",
		"ws://10.0.0.2:8095/ws":     "http://10.0.0.2:8095/ws",
		"http://ha.lan/ma/?x=1#top": "http://ha.lan:8095/ma/ws",
	} {
		got, err := wsURL(in)
		if err != nil || got != want {
			t.Errorf("wsURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "ftp://x", "http://"} {
		if _, err := wsURL(bad); err == nil {
			t.Errorf("wsURL(%q) should fail", bad)
		}
	}
}

func TestMASession(t *testing.T) {
	var lists []any
	for _, n := range []string{"Chill", "Jazz", "Hold Music", "Lobby"} {
		lists = append(lists, map[string]any{"name": n, "uri": "library://playlist/" + strings.ToLower(n), "provider": "library", "item_id": "1"})
	}
	players := []any{map[string]any{"player_id": "02:5d:00:00:00:01", "name": "SipDeck Hold", "available": true, "state": "idle"},
		map[string]any{"player_id": "plabc", "name": "Phones", "protocols": []any{map[string]any{"protocol_id": "spb_1"}, map[string]any{"protocol_id": "02:5d:00:00:00:02"}}},
		map[string]any{"player_id": "pldef", "name": "Old", "device_info": map[string]any{"identifiers": map[string]any{"mac_address": "02:5D:00:00:00:03"}}}}
	f := newFakeMA(t, "tok", func(cmd string, args map[string]any) (any, int) {
		switch cmd {
		case "music/playlists/library_items":
			if args["search"] == "jazz" {
				return []any{lists[1]}, -1
			}
			return lists, -1
		case "music/search":
			return map[string]any{"tracks": []any{map[string]any{"name": "So What", "uri": "spotify://track/1", "duration": 562,
				"artists": []any{map[string]any{"name": "Miles Davis"}, map[string]any{"name": "John Coltrane"}}}}}, -1
		case "players/all":
			return players, -1
		case "player_queues/shuffle", "player_queues/repeat", "player_queues/play_media", "player_queues/pause", "player_queues/seek":
			return nil, -1
		}
		return nil, 999
	})
	defer f.Close()
	ctx := context.Background()

	if _, err := (API{URL: f.URL, Token: "wrong"}).Open(ctx); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("bad token: %v", err)
	}
	if s, err := (API{URL: f.URL}).Open(ctx); err != nil {
		t.Fatal(err)
	} else if _, err := s.Playlists(ctx, ""); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("no token: %v", err)
	}

	s, err := API{URL: f.URL, Token: "tok"}.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Info.Version != "2.7.0" {
		t.Errorf("info %+v", s.Info)
	}
	pl, err := s.Playlists(ctx, "")
	if err != nil || len(pl) != 4 || pl[2].Name != "Hold Music" || pl[3].URI != "library://playlist/lobby" {
		t.Fatalf("playlists %v %v", pl, err)
	}
	pl, _ = s.Playlists(ctx, "jazz")
	if len(pl) != 1 || pl[0].Name != "Jazz" {
		t.Errorf("search playlists %v", pl)
	}
	tr, err := s.SearchTracks(ctx, "so what", 10)
	if err != nil || len(tr) != 1 || tr[0].Artist != "Miles Davis, John Coltrane" || tr[0].Duration != 562 {
		t.Errorf("tracks %v %v", tr, err)
	}
	// Older servers use the MAC as the id; 2.11 has ids of its own.
	for mac, want := range map[string]string{"02:5d:00:00:00:01": "02:5d:00:00:00:01", "02:5d:00:00:00:02": "plabc", "02:5d:00:00:00:03": "pldef"} {
		if id, err := s.WaitPlayer(ctx, mac, time.Second); err != nil || id != want {
			t.Errorf("player %s: %q %v, want %q", mac, id, err, want)
		}
	}
	if _, err := s.WaitPlayer(ctx, "02:5d:00:00:00:09", 600*time.Millisecond); err == nil {
		t.Error("missing player found")
	}
	if err := s.Play(ctx, "02:5d:00:00:00:01", "library://playlist/hold", PlayOptions{Shuffle: true, Repeat: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Queue(ctx, "02:5d:00:00:00:01", "pause"); err != nil {
		t.Error(err)
	}
	if err := s.Queue(ctx, "x", "rm -rf"); err == nil {
		t.Error("unknown command allowed")
	}
	if err := s.Queue(ctx, "x", "next"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("MA error not passed on: %v", err)
	}
	f.mu.Lock()
	var play map[string]any
	for _, c := range f.cmds {
		if c["command"] == "player_queues/play_media" {
			play, _ = c["args"].(map[string]any)
		}
		if c["command"] == "player_queues/shuffle" && c["args"].(map[string]any)["shuffle_enabled"] != true {
			t.Error("shuffle not on")
		}
		if c["command"] == "player_queues/repeat" && c["args"].(map[string]any)["repeat_mode"] != "all" {
			t.Error("repeat not all")
		}
	}
	f.mu.Unlock()
	if play["queue_id"] != "02:5d:00:00:00:01" || play["media"] != "library://playlist/hold" || play["option"] != "replace" {
		t.Errorf("play_media args %v", play)
	}
}

func TestMANotMA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }))
	defer srv.Close()
	if _, err := (API{URL: srv.URL}).Open(context.Background()); err == nil || !strings.Contains(err.Error(), "upgrade failed") {
		t.Errorf("got %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := (API{URL: "http://127.0.0.1:1"}).Open(ctx); err == nil || !strings.Contains(err.Error(), "reach Music Assistant") {
		t.Errorf("got %v", err)
	}
}
