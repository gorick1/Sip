package ha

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
	"testing"
	"time"
)

// fakeHA speaks just enough of Home Assistant's WebSocket API.
func fakeHA(t *testing.T, token string, script func(send func(any), recv func() map[string]any)) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/websocket" {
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
		rw.Flush()
		send := func(v any) {
			b, _ := json.Marshal(v)
			h := []byte{0x81}
			if len(b) < 126 {
				h = append(h, byte(len(b)))
			} else {
				h = append(h, 126, byte(len(b)>>8), byte(len(b)))
			}
			rw.Write(append(h, b...))
			rw.Flush()
		}
		recv := func() map[string]any {
			return readClientFrame(t, rw.Reader)
		}
		send(map[string]string{"type": "auth_required"})
		auth := recv()
		if auth["access_token"] != token {
			send(map[string]string{"type": "auth_invalid"})
			return
		}
		send(map[string]string{"type": "auth_ok"})
		script(send, recv)
	}))
}

func readClientFrame(t *testing.T, br *bufio.Reader) map[string]any {
	var h [2]byte
	if _, err := io.ReadFull(br, h[:]); err != nil {
		return nil
	}
	if h[1]&0x80 == 0 {
		t.Error("client frame not masked")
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

func TestWatchOn(t *testing.T) {
	const ent = "binary_sensor.front_door_visitor"
	srv := fakeHA(t, "tok-abcdefghijklmnopqrstuvwxyz", func(send func(any), recv func() map[string]any) {
		sub := recv()
		ids, _ := sub["entity_ids"].([]any)
		if sub["type"] != "subscribe_entities" || len(ids) != 1 || ids[0] != ent {
			t.Errorf("subscription %v", sub)
			return
		}
		send(map[string]any{"id": 1, "type": "result", "success": true})
		// initial state is "on" (stale press): must not ring
		send(map[string]any{"id": 1, "type": "event", "event": map[string]any{"a": map[string]any{ent: map[string]any{"s": "on"}}}})
		ch := func(s string) {
			send(map[string]any{"id": 1, "type": "event", "event": map[string]any{"c": map[string]any{ent: map[string]any{"+": map[string]any{"s": s}}}}})
		}
		ch("off")
		ch("on")                                                                                                                                          // press 1
		send(map[string]any{"id": 1, "type": "event", "event": map[string]any{"c": map[string]any{ent: map[string]any{"+": map[string]any{"lc": 1.5}}}}}) // attribute-only change
		ch("on")                                                                                                                                          // still on: no new press
		ch("off")
		ch("on") // press 2
		time.Sleep(200 * time.Millisecond)
	})
	defer srv.Close()
	var presses []string
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := WatchOn(ctx, srv.URL, "tok-abcdefghijklmnopqrstuvwxyz", []string{ent}, func(e string) { presses = append(presses, e) })
	if err == nil {
		t.Fatal("expected an error when the server closes")
	}
	if len(presses) != 2 {
		t.Fatalf("presses %v", presses)
	}

	bad := fakeHA(t, "right-token-abcdefghijklmnop", func(func(any), func() map[string]any) {})
	defer bad.Close()
	if err := WatchOn(ctx, bad.URL, "wrong-token-abcdefghijklmnop", []string{ent}, func(string) {}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("bad token: %v", err)
	}
}
