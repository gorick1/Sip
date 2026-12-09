package ha

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// CallService runs a Home Assistant service on one entity, e.g. lock.unlock
// on lock.front_door.
func CallService(ctx context.Context, base, token, service, entity string) error {
	domain, svc, ok := strings.Cut(service, ".")
	if !ok {
		return errors.New("bad service")
	}
	return call(ctx, base, token, http.MethodPost, "/api/services/"+domain+"/"+svc, map[string]string{"entity_id": entity}, nil)
}

// UnlockService is the service that "opens" an entity of each kind.
func UnlockService(entity string) string {
	domain, _, _ := strings.Cut(entity, ".")
	switch domain {
	case "lock":
		return "lock.unlock"
	case "button":
		return "button.press"
	case "script", "switch", "input_boolean":
		return domain + ".turn_on"
	}
	return ""
}

// WatchOn connects to Home Assistant's WebSocket API, subscribes to the
// given entities and calls on(entity) each time one turns "on" (a doorbell
// visitor sensor, for example). It returns when ctx ends or the connection
// fails; the caller reconnects.
func WatchOn(ctx context.Context, base, token string, entities []string, on func(string)) error {
	if base == "" || token == "" {
		return errors.New("Home Assistant address and access token are needed")
	}
	ws, err := wsDial(ctx, base+"/api/websocket")
	if err != nil {
		return err
	}
	defer ws.close()
	go func() { <-ctx.Done(); ws.close() }()

	var msg struct {
		Type  string `json:"type"`
		ID    int    `json:"id"`
		Event struct {
			A map[string]struct {
				S string `json:"s"`
			} `json:"a"`
			C map[string]struct {
				Plus struct {
					S string `json:"s"`
				} `json:"+"`
			} `json:"c"`
		} `json:"event"`
		Success *bool `json:"success"`
	}
	read := func() error {
		b, err := ws.read()
		if err != nil {
			return err
		}
		msg.Type, msg.Success = "", nil
		msg.Event.A, msg.Event.C = nil, nil
		return json.Unmarshal(b, &msg)
	}
	if err := read(); err != nil || msg.Type != "auth_required" {
		return fmt.Errorf("Home Assistant didn't start the WebSocket handshake: %v", err)
	}
	ws.writeJSON(map[string]string{"type": "auth", "access_token": token})
	if err := read(); err != nil {
		return err
	}
	if msg.Type != "auth_ok" {
		return errors.New("Home Assistant refused the access token")
	}
	ws.writeJSON(map[string]any{"id": 1, "type": "subscribe_entities", "entity_ids": entities})
	// Keep the connection provably alive: Home Assistant answers each ping
	// with a pong, so a silent, dead connection hits the read timeout.
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for id := 2; ; id++ {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if ws.writeJSON(map[string]any{"id": id, "type": "ping"}) != nil {
					return
				}
			}
		}
	}()
	state := map[string]string{}
	first := true
	for {
		if err := read(); err != nil {
			return err
		}
		if msg.Type == "result" && msg.Success != nil && !*msg.Success {
			return errors.New("Home Assistant refused the subscription")
		}
		if msg.Type != "event" {
			continue
		}
		for id, s := range msg.Event.A {
			state[id] = s.S
		}
		for id, ch := range msg.Event.C {
			if ch.Plus.S == "" {
				continue
			}
			was := state[id]
			state[id] = ch.Plus.S
			if ch.Plus.S == "on" && was != "on" && !first {
				on(id)
			}
		}
		first = false
	}
}

// ---- a minimal RFC 6455 client (text frames, no extensions) ----

type wsConn struct {
	c  net.Conn
	br *bufio.Reader
}

func wsDial(ctx context.Context, raw string) (*wsConn, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	host := u.Host
	if u.Port() == "" {
		port := "80"
		if u.Scheme == "https" {
			port = "443"
		}
		host = net.JoinHostPort(u.Hostname(), port)
	}
	d := &net.Dialer{Timeout: 6 * time.Second}
	var c net.Conn
	if u.Scheme == "https" {
		c, err = tls.DialWithDialer(d, "tcp", host, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
	} else {
		c, err = d.DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return nil, fmt.Errorf("could not reach Home Assistant: %s", shortErr(err))
	}
	kb := make([]byte, 16)
	rand.Read(kb)
	key := base64.StdEncoding.EncodeToString(kb)
	req := "GET " + u.EscapedPath() + " HTTP/1.1\r\nHost: " + u.Host + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\n\r\n"
	c.SetDeadline(time.Now().Add(8 * time.Second))
	if _, err := io.WriteString(c, req); err != nil {
		c.Close()
		return nil, err
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		c.Close()
		return nil, err
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		c.Close()
		return nil, fmt.Errorf("Home Assistant WebSocket upgrade failed (%d)", resp.StatusCode)
	}
	c.SetDeadline(time.Time{})
	return &wsConn{c: c, br: br}, nil
}

func (w *wsConn) close() { w.c.Close() }

func (w *wsConn) writeJSON(v any) error {
	b, _ := json.Marshal(v)
	return w.writeFrame(0x1, b)
}

func (w *wsConn) writeFrame(op byte, p []byte) error {
	h := []byte{0x80 | op}
	switch n := len(p); {
	case n < 126:
		h = append(h, 0x80|byte(n))
	case n < 65536:
		h = append(h, 0x80|126, byte(n>>8), byte(n))
	default:
		h = append(h, 0x80|127)
		h = binary.BigEndian.AppendUint64(h, uint64(n))
	}
	var mask [4]byte
	rand.Read(mask[:])
	h = append(h, mask[:]...)
	m := make([]byte, len(p))
	for i := range p {
		m[i] = p[i] ^ mask[i%4]
	}
	w.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := w.c.Write(append(h, m...))
	return err
}

const wsMaxMessage = 1 << 20

// read returns the next complete text message, answering pings. Home
// Assistant pings are rare, so a long read timeout with our own pings keeps
// a dead connection from hanging forever.
func (w *wsConn) read() ([]byte, error) {
	var msg []byte
	for {
		w.c.SetReadDeadline(time.Now().Add(90 * time.Second))
		var h [2]byte
		if _, err := io.ReadFull(w.br, h[:]); err != nil {
			return nil, err
		}
		fin, op := h[0]&0x80 != 0, h[0]&0x0f
		n := uint64(h[1] & 0x7f)
		switch n {
		case 126:
			var e [2]byte
			if _, err := io.ReadFull(w.br, e[:]); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(e[:]))
		case 127:
			var e [8]byte
			if _, err := io.ReadFull(w.br, e[:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(e[:])
		}
		if n > wsMaxMessage || uint64(len(msg))+n > wsMaxMessage {
			return nil, errors.New("Home Assistant sent an over-long message")
		}
		var mask []byte
		if h[1]&0x80 != 0 {
			mask = make([]byte, 4)
			if _, err := io.ReadFull(w.br, mask); err != nil {
				return nil, err
			}
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(w.br, p); err != nil {
			return nil, err
		}
		if mask != nil {
			for i := range p {
				p[i] ^= mask[i%4]
			}
		}
		switch op {
		case 0x8:
			return nil, errors.New("Home Assistant closed the connection")
		case 0x9:
			w.writeFrame(0xA, p)
			continue
		case 0xA:
			continue
		case 0x0, 0x1, 0x2:
			msg = append(msg, p...)
			if fin {
				return msg, nil
			}
		}
	}
}
