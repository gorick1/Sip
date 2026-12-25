// Package matest is a fake Music Assistant for tests: its WebSocket API
// (the commands SipDeck uses) and its Slimproto server, which plays a
// tone to whichever player is asked to play. Each URI gets its own pitch.
package matest

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

type Playlist struct {
	Name string `json:"name"`
	URI  string `json:"uri"`
}

type Track struct {
	Name   string `json:"name"`
	URI    string `json:"uri"`
	Artist string `json:"artist"`
}

// Player is a Slimproto client that connected.
type Player struct {
	ID     string   `json:"player_id"`
	Name   string   `json:"name"`
	State  string   `json:"state"` // idle|playing|paused
	Queue  string   `json:"queue"` // current media uri
	Events []string `json:"events"`
}

type player struct {
	Player
	conn net.Conn
	wmu  sync.Mutex
}

// Server is the fake. Set Token (empty = no auth) and the library first.
type Server struct {
	Token     string
	Playlists []Playlist
	Tracks    []Track

	URL      string // http://127.0.0.1:port
	SlimAddr string

	mu       sync.Mutex
	players  map[string]*player
	commands []string
	httpLn   net.Listener
	slimLn   net.Listener
}

// Start listens on two addresses (":0" ports are fine).
func (s *Server) Start(httpAddr, slimAddr string) error {
	s.players = map[string]*player{}
	var err error
	if s.httpLn, err = net.Listen("tcp", httpAddr); err != nil {
		return err
	}
	if s.slimLn, err = net.Listen("tcp", slimAddr); err != nil {
		s.httpLn.Close()
		return err
	}
	s.URL = "http://" + s.httpLn.Addr().String()
	s.SlimAddr = s.slimLn.Addr().String()
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", s.ws)
	mux.HandleFunc("/audio", s.audio)
	mux.HandleFunc("/state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"players": s.Players(), "commands": s.Commands()})
	})
	// POST /queue?player=<name>&cmd=pause: someone using Music Assistant.
	mux.HandleFunc("POST /queue", func(w http.ResponseWriter, r *http.Request) {
		for _, p := range s.Players() {
			if p.Name == r.FormValue("player") {
				if _, e := s.command("player_queues/"+r.FormValue("cmd"), map[string]any{"queue_id": PlayerID(p.ID)}); e != "" {
					http.Error(w, e, http.StatusBadRequest)
				}
				return
			}
		}
		http.Error(w, "no such player", http.StatusNotFound)
	})
	go http.Serve(s.httpLn, mux)
	go s.acceptSlim()
	return nil
}

func (s *Server) Close() {
	s.httpLn.Close()
	s.slimLn.Close()
	s.mu.Lock()
	for _, p := range s.players {
		p.conn.Close()
	}
	s.mu.Unlock()
}

// PlayerID is the id the fake, like Music Assistant 2.11, gives the player
// that connected with this MAC. Commands sent to the MAC are refused.
func PlayerID(mac string) string { return "pl" + strings.ReplaceAll(mac, ":", "") }

// Players returns a snapshot of the connected players.
func (s *Server) Players() []Player {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Player{}
	for _, p := range s.players {
		out = append(out, Player{ID: p.ID, Name: p.Name, State: p.State, Queue: p.Queue, Events: append([]string(nil), p.Events...)})
	}
	return out
}

// Commands lists the API commands received ("cmd queue_id media").
func (s *Server) Commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

// ---- Slimproto ----

func (s *Server) acceptSlim() {
	for {
		c, err := s.slimLn.Accept()
		if err != nil {
			return
		}
		go s.slimConn(c)
	}
}

func (s *Server) slimConn(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	var p *player
	for {
		var h [8]byte
		if _, err := io.ReadFull(br, h[:]); err != nil {
			break
		}
		n := binary.BigEndian.Uint32(h[4:])
		if n > 1<<16 {
			break
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(br, b); err != nil {
			break
		}
		op := string(h[:4])
		switch op {
		case "HELO":
			if len(b) < 36 {
				return
			}
			m := b[2:8]
			p = &player{Player: Player{ID: fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", m[0], m[1], m[2], m[3], m[4], m[5]), State: "idle"}, conn: c}
			if i := strings.Index(string(b[36:]), "ModelName="); i >= 0 {
				p.Name = strings.SplitN(string(b[36+i+10:]), ",", 2)[0]
			}
			s.mu.Lock()
			if old := s.players[p.ID]; old != nil {
				old.conn.Close()
			}
			s.players[p.ID] = p
			s.mu.Unlock()
			s.frame(p, "setd", []byte{0})
			s.frame(p, "aude", []byte{1, 1})
			// Volume 20, where Music Assistant starts new players: 77/65536
			// (aioslimproto's -74 dB curve).
			g := []byte{0, 0, 0, 77}
			s.frame(p, "audg", append(append([]byte{0, 0, 0, 12, 0, 0, 0, 12, 1, 255}, g...), g...))
		case "SETD":
			if p != nil && len(b) > 1 && b[0] == 0 {
				s.mu.Lock()
				p.Name = strings.TrimRight(string(b[1:]), "\x00")
				s.mu.Unlock()
			}
		case "STAT":
			if p != nil && len(b) >= 4 {
				s.mu.Lock()
				p.Events = append(p.Events, string(b[:4]))
				if len(p.Events) > 200 {
					p.Events = p.Events[100:]
				}
				s.mu.Unlock()
			}
		case "RESP":
			if p != nil {
				s.frame(p, "codc", []byte("p1511"))
				s.frame(p, "cont", []byte{0})
			}
		}
	}
	s.mu.Lock()
	if p != nil && s.players[p.ID] == p {
		delete(s.players, p.ID)
	}
	s.mu.Unlock()
}

func (s *Server) frame(p *player, cmd string, data []byte) {
	b := binary.BigEndian.AppendUint16(nil, uint16(len(data)+4))
	p.wmu.Lock()
	p.conn.Write(append(append(b, cmd...), data...))
	p.wmu.Unlock()
}

func (s *Server) strm(p *player, cmd byte, uri string, offset int) {
	host, port, _ := net.SplitHostPort(s.httpLn.Addr().String())
	pn, _ := strconv.Atoi(port)
	b := []byte{cmd, '3', 'p', '1', '5', '1', '1', 200, '0', 0, '0', 0x20, 20, 0}
	b = binary.BigEndian.AppendUint32(b, 0)
	b = binary.BigEndian.AppendUint16(b, uint16(pn))
	ip := net.ParseIP(host).To4()
	if ip == nil {
		ip = net.IPv4zero.To4() // listening everywhere: the player uses the server's address
	}
	b = append(b, ip...)
	if cmd == 's' {
		req := "GET /audio?uri=" + urlEscape(uri) + "&offset=" + strconv.Itoa(offset) + " HTTP/1.0\r\nHost: " + s.httpLn.Addr().String() + "\r\n\r\n"
		b = append(b, req...)
	}
	s.frame(p, "strm", b)
}

func urlEscape(v string) string {
	var sb strings.Builder
	for _, c := range []byte(v) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' {
			sb.WriteByte(c)
		} else {
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	return sb.String()
}

// Pitch is the tone frequency the fake plays for a URI.
func Pitch(uri string) float64 {
	h := fnv.New32a()
	h.Write([]byte(uri))
	return 300 + float64(h.Sum32()%500)
}

// audio is raw 8 kHz 16-bit mono PCM: a tone, a minute long; the offset
// (seconds) only changes its loudness so a seek can be seen in the audio.
func (s *Server) audio(w http.ResponseWriter, r *http.Request) {
	uri := r.URL.Query().Get("uri")
	off, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	f := Pitch(uri)
	amp := 8000.0
	if off > 0 {
		amp = 16000
	}
	w.Header().Set("Content-Type", "audio/pcm")
	const rate = 8000
	buf := make([]byte, 2*rate/10)
	for i := 0; i < 600; i++ { // 60 s in 100 ms pieces
		for j := 0; j < rate/10; j++ {
			n := i*rate/10 + j
			v := int16(amp * math.Sin(2*math.Pi*f*float64(n)/rate))
			binary.LittleEndian.PutUint16(buf[2*j:], uint16(v))
		}
		if _, err := w.Write(buf); err != nil {
			return
		}
	}
}

// ---- the WebSocket API ----

func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(w, "websocket only", http.StatusBadRequest)
		return
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	hj, _ := w.(http.Hijacker)
	c, rw, err := hj.Hijack()
	if err != nil {
		return
	}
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
	send(map[string]any{"server_id": "fake", "server_version": "2.7.1", "schema_version": 28})
	authed := s.Token == ""
	for {
		m := readWS(rw.Reader)
		if m == nil {
			return
		}
		id := m["message_id"]
		cmd, _ := m["command"].(string)
		args, _ := m["args"].(map[string]any)
		if cmd == "auth" {
			if args["token"] != s.Token {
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
		res, errMsg := s.command(cmd, args)
		if errMsg != "" {
			send(map[string]any{"message_id": id, "error_code": 999, "details": errMsg})
			continue
		}
		send(map[string]any{"message_id": id, "result": res})
	}
}

func (s *Server) command(cmd string, args map[string]any) (any, string) {
	qid, _ := args["queue_id"].(string)
	media, _ := args["media"].(string)
	s.mu.Lock()
	s.commands = append(s.commands, strings.TrimSpace(cmd+" "+qid+" "+media))
	var p *player
	for mac, x := range s.players {
		if PlayerID(mac) == qid {
			p = x
		}
	}
	s.mu.Unlock()
	switch cmd {
	case "music/playlists/library_items":
		q, _ := args["search"].(string)
		out := []Playlist{}
		for _, pl := range s.Playlists {
			if q == "" || strings.Contains(strings.ToLower(pl.Name), strings.ToLower(q)) {
				out = append(out, pl)
			}
		}
		return out, ""
	case "music/search":
		q, _ := args["search_query"].(string)
		var out []any
		for _, t := range s.Tracks {
			if strings.Contains(strings.ToLower(t.Name+" "+t.Artist), strings.ToLower(q)) {
				out = append(out, map[string]any{"name": t.Name, "uri": t.URI, "duration": 60, "artists": []any{map[string]any{"name": t.Artist}}})
			}
		}
		return map[string]any{"tracks": out}, ""
	case "players/all":
		out := []any{}
		for _, p := range s.Players() {
			out = append(out, map[string]any{"player_id": PlayerID(p.ID), "name": p.Name, "available": true, "state": p.State,
				"protocols": []any{map[string]any{"protocol_id": p.ID, "domain": "squeezelite"}}})
		}
		return out, ""
	}
	if !strings.HasPrefix(cmd, "player_queues/") {
		return nil, "unknown command " + cmd
	}
	if p == nil {
		return nil, "no such player " + qid
	}
	switch strings.TrimPrefix(cmd, "player_queues/") {
	case "shuffle", "repeat":
	case "play_media":
		s.mu.Lock()
		p.Queue, p.State = media, "playing"
		s.mu.Unlock()
		s.strm(p, 'q', "", 0)
		s.strm(p, 's', media, 0)
	case "seek":
		pos, _ := args["position"].(float64)
		s.mu.Lock()
		uri := p.Queue
		s.mu.Unlock()
		s.strm(p, 'q', "", 0)
		s.strm(p, 's', uri, int(pos))
	case "pause":
		s.mu.Lock()
		p.State = "paused"
		s.mu.Unlock()
		s.strm(p, 'p', "", 0)
	case "play":
		s.mu.Lock()
		p.State = "playing"
		s.mu.Unlock()
		s.strm(p, 'u', "", 0)
	case "stop":
		s.mu.Lock()
		p.State = "idle"
		s.mu.Unlock()
		s.strm(p, 'q', "", 0)
	default:
		return nil, "unsupported " + cmd
	}
	return nil, ""
}

func readWS(br *bufio.Reader) map[string]any {
	var h [2]byte
	if _, err := io.ReadFull(br, h[:]); err != nil {
		return nil
	}
	if h[0]&0x0f == 0x8 {
		return nil
	}
	n := int(h[1] & 0x7f)
	switch n {
	case 126:
		var e [2]byte
		io.ReadFull(br, e[:])
		n = int(binary.BigEndian.Uint16(e[:]))
	case 127:
		var e [8]byte
		io.ReadFull(br, e[:])
		n = int(binary.BigEndian.Uint64(e[:]))
	}
	if n > 1<<20 {
		return nil
	}
	var m [4]byte
	if h[1]&0x80 != 0 {
		io.ReadFull(br, m[:])
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(br, p); err != nil {
		return nil
	}
	for i := range p {
		p[i] ^= m[i%4]
	}
	var v map[string]any
	if json.Unmarshal(p, &v) != nil {
		return map[string]any{}
	}
	return v
}
