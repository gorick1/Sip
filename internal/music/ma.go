package music

// Music Assistant's WebSocket API: list playlists, search tracks and drive a
// player's queue. Calls are rare (a page load, a call going on hold), so each
// Session is its own short-lived connection.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// API is a Music Assistant server: its base URL (http://host:8095) and a
// long-lived token, which MA needs from version 2.7 on.
type API struct {
	URL   string
	Token string
}

// Playlist is one of MA's library playlists.
type Playlist struct {
	Name     string `json:"name"`
	URI      string `json:"uri"`
	Provider string `json:"provider"`
}

// Track is a search result.
type Track struct {
	Name     string  `json:"name"`
	URI      string  `json:"uri"`
	Artist   string  `json:"artist"`
	Duration float64 `json:"duration"`
}

// MAPlayer is a player MA knows about.
type MAPlayer struct {
	ID        string `json:"player_id"`
	Name      string `json:"name"`
	Available bool   `json:"available"`
	State     string `json:"state"`
	// From 2.11 on, MA gives each player an id of its own and lists the
	// Squeezebox id (the MAC) as one of the protocols it is made up of.
	Protocols []struct {
		ID string `json:"protocol_id"`
	} `json:"protocols"`
	LegacyIDs []string `json:"legacy_ids"`
	Device    struct {
		Identifiers map[string]string `json:"identifiers"`
	} `json:"device_info"`
}

// Is reports whether this is the player SipDeck connected as mac.
func (p *MAPlayer) Is(mac string) bool {
	if strings.EqualFold(p.ID, mac) || strings.EqualFold(p.Device.Identifiers["mac_address"], mac) {
		return true
	}
	for _, x := range p.Protocols {
		if strings.EqualFold(x.ID, mac) {
			return true
		}
	}
	for _, x := range p.LegacyIDs {
		if strings.EqualFold(x, mac) {
			return true
		}
	}
	return false
}

// FindPlayer returns the id MA uses for the player SipDeck connected as mac,
// or "" if it isn't there. An exact id wins.
func FindPlayer(ps []MAPlayer, mac string) string {
	for _, p := range ps {
		if p.ID == mac {
			return p.ID
		}
	}
	for i := range ps {
		if ps[i].Is(mac) {
			return ps[i].ID
		}
	}
	return ""
}

// Info is what MA says about itself when a session opens.
type Info struct {
	Version string `json:"server_version"`
	Schema  int    `json:"schema_version"`
	ID      string `json:"server_id"`
}

// Session is one open API connection.
type Session struct {
	ws   *wsConn
	next int
	Info Info
}

// wsURL turns the base URL a person typed into MA's socket address.
func wsURL(base string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		return "", errors.New("Music Assistant's address isn't set")
	}
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", errors.New("Music Assistant's address doesn't look like a URL")
	}
	switch u.Scheme {
	case "http", "ws":
		u.Scheme = "http"
	case "https", "wss":
		u.Scheme = "https"
	default:
		return "", errors.New("Music Assistant's address must start with http:// or https://")
	}
	if u.Port() == "" && u.Scheme == "http" {
		u.Host = u.Hostname() + ":8095"
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/ws") {
		u.Path += "/ws"
	}
	u.RawQuery, u.Fragment = "", ""
	return u.String(), nil
}

// Open connects and signs in.
func (a API) Open(ctx context.Context) (*Session, error) {
	raw, err := wsURL(a.URL)
	if err != nil {
		return nil, err
	}
	ws, err := wsDial(ctx, raw)
	if err != nil {
		return nil, err
	}
	s := &Session{ws: ws}
	stop := context.AfterFunc(ctx, ws.close)
	defer stop()
	msg, err := ws.read()
	if err != nil {
		ws.close()
		return nil, fmt.Errorf("Music Assistant didn't say hello: %s", shortErr(err))
	}
	if err := json.Unmarshal(msg, &s.Info); err != nil || s.Info.Version == "" {
		ws.close()
		return nil, errors.New("that address answers, but isn't Music Assistant")
	}
	if a.Token != "" {
		if _, err := s.call(ctx, "auth", map[string]any{"token": a.Token}); err != nil {
			ws.close()
			if errors.Is(err, errMA) {
				return nil, errors.New("Music Assistant didn't accept the token")
			}
			return nil, err
		}
	}
	return s, nil
}

// Close ends the session.
func (s *Session) Close() { s.ws.close() }

var errMA = errors.New("music assistant error")

// maError is an error MA returned for a command.
type maError struct {
	Code    int
	Details string
}

func (e *maError) Error() string {
	if e.Code == 20 || e.Code == 21 {
		return "Music Assistant needs a valid token"
	}
	if e.Details != "" {
		return "Music Assistant: " + e.Details
	}
	return "Music Assistant refused (error " + strconv.Itoa(e.Code) + ")"
}

func (e *maError) Is(t error) bool { return t == errMA }

// call sends a command and returns its result, joining partial results
// (MA sends long lists in pieces) and skipping events.
func (s *Session) call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	stop := context.AfterFunc(ctx, s.ws.close)
	defer stop()
	s.next++
	id := strconv.Itoa(s.next)
	if args == nil {
		args = map[string]any{}
	}
	if err := s.ws.writeJSON(map[string]any{"message_id": id, "command": cmd, "args": args}); err != nil {
		return nil, fmt.Errorf("lost Music Assistant: %s", shortErr(err))
	}
	var parts []json.RawMessage
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		msg, err := s.ws.read()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("lost Music Assistant: %s", shortErr(err))
		}
		var r struct {
			ID      json.RawMessage `json:"message_id"`
			Result  json.RawMessage `json:"result"`
			Partial bool            `json:"partial"`
			Code    *int            `json:"error_code"`
			Details string          `json:"details"`
		}
		if json.Unmarshal(msg, &r) != nil || len(r.ID) == 0 {
			continue // an event
		}
		var got string
		if json.Unmarshal(r.ID, &got) != nil {
			got = string(r.ID) // a numeric id
		}
		if got != id {
			continue
		}
		if r.Code != nil {
			return nil, &maError{Code: *r.Code, Details: r.Details}
		}
		if r.Partial {
			parts = append(parts, r.Result)
			continue
		}
		if len(parts) == 0 {
			return r.Result, nil
		}
		parts = append(parts, r.Result)
		return joinLists(parts), nil
	}
	return nil, errors.New("Music Assistant didn't answer in time")
}

// joinLists concatenates partial results that are JSON arrays.
func joinLists(parts []json.RawMessage) json.RawMessage {
	all := []json.RawMessage{}
	for _, p := range parts {
		var l []json.RawMessage
		if json.Unmarshal(p, &l) == nil {
			all = append(all, l...)
		}
	}
	b, _ := json.Marshal(all)
	return b
}

// Playlists lists library playlists, optionally filtered by name.
func (s *Session) Playlists(ctx context.Context, search string) ([]Playlist, error) {
	args := map[string]any{"limit": 500}
	if search != "" {
		args["search"] = search
	}
	raw, err := s.call(ctx, "music/playlists/library_items", args)
	if err != nil {
		return nil, err
	}
	var out []Playlist
	if err := json.Unmarshal(raw, &out); err != nil {
		// Older servers wrap paged lists.
		var paged struct {
			Items []Playlist `json:"items"`
		}
		if json.Unmarshal(raw, &paged) != nil {
			return nil, errors.New("Music Assistant sent playlists SipDeck couldn't read")
		}
		out = paged.Items
	}
	if out == nil {
		out = []Playlist{}
	}
	return out, nil
}

// SearchTracks finds tracks by name or artist.
func (s *Session) SearchTracks(ctx context.Context, q string, limit int) ([]Track, error) {
	raw, err := s.call(ctx, "music/search", map[string]any{"search_query": q, "media_types": []string{"track"}, "limit": limit})
	if err != nil {
		return nil, err
	}
	var res struct {
		Tracks []struct {
			Name     string  `json:"name"`
			URI      string  `json:"uri"`
			Duration float64 `json:"duration"`
			Artists  []struct {
				Name string `json:"name"`
			} `json:"artists"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, errors.New("Music Assistant sent results SipDeck couldn't read")
	}
	out := []Track{}
	for _, t := range res.Tracks {
		var names []string
		for _, a := range t.Artists {
			names = append(names, a.Name)
		}
		out = append(out, Track{Name: t.Name, URI: t.URI, Duration: t.Duration, Artist: strings.Join(names, ", ")})
	}
	return out, nil
}

// Players lists the players MA knows.
func (s *Session) Players(ctx context.Context) ([]MAPlayer, error) {
	raw, err := s.call(ctx, "players/all", nil)
	if err != nil {
		return nil, err
	}
	var out []MAPlayer
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, errors.New("Music Assistant sent players SipDeck couldn't read")
	}
	return out, nil
}

// WaitPlayer waits until MA lists the player SipDeck connected as mac, which
// takes a moment after it first connects over Slimproto, and returns the id
// MA uses for it (and for its queue).
func (s *Session) WaitPlayer(ctx context.Context, mac string, wait time.Duration) (string, error) {
	end := time.Now().Add(wait)
	for {
		ps, err := s.Players(ctx)
		if err != nil {
			return "", err
		}
		if id := FindPlayer(ps, mac); id != "" {
			return id, nil
		}
		if time.Now().After(end) {
			return "", errors.New("Music Assistant hasn't picked up SipDeck's player yet; check the Slimproto provider is on")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// PlayOptions say how a queue should play.
type PlayOptions struct {
	Shuffle bool
	Repeat  bool
}

// Play replaces a player's queue with a playlist, track or other media URI.
func (s *Session) Play(ctx context.Context, playerID, uri string, o PlayOptions) error {
	if _, err := s.call(ctx, "player_queues/shuffle", map[string]any{"queue_id": playerID, "shuffle_enabled": o.Shuffle}); err != nil {
		return err
	}
	mode := "off"
	if o.Repeat {
		mode = "all"
	}
	if _, err := s.call(ctx, "player_queues/repeat", map[string]any{"queue_id": playerID, "repeat_mode": mode}); err != nil {
		return err
	}
	_, err := s.call(ctx, "player_queues/play_media", map[string]any{"queue_id": playerID, "media": uri, "option": "replace"})
	return err
}

// Seek jumps within the playing track, in seconds.
func (s *Session) Seek(ctx context.Context, playerID string, pos int) error {
	_, err := s.call(ctx, "player_queues/seek", map[string]any{"queue_id": playerID, "position": pos})
	return err
}

// Queue sends a simple queue command: play, pause or stop.
func (s *Session) Queue(ctx context.Context, playerID, cmd string) error {
	switch cmd {
	case "play", "pause", "stop", "next":
	default:
		return errors.New("unknown queue command")
	}
	_, err := s.call(ctx, "player_queues/"+cmd, map[string]any{"queue_id": playerID})
	return err
}

func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 {
		s = s[i+2:]
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}
