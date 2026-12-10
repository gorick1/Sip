package music

import (
	"context"
	"net"
	"sync"
	"time"
)

// pageSink plays a player's audio through a page group: Start pages the
// phones, Asterisk connects back over AudioSocket, and Stop hangs up.
type pageSink struct {
	m     *Manager
	group string
	name  string

	mu   sync.Mutex
	sess *pageSess
}

type pageSess struct {
	uuid   string
	frames chan []byte
	done   chan struct{}
	once   sync.Once
	mu     sync.Mutex
	conn   net.Conn
}

func (s *pageSess) close() {
	s.once.Do(func() {
		close(s.done)
		s.mu.Lock()
		if s.conn != nil {
			writeFrame(s.conn, kindHangup, nil)
			s.conn.Close()
		}
		s.mu.Unlock()
	})
}

func (p *pageSink) Start(ctx context.Context) error {
	p.Stop()
	s := &pageSess{uuid: newUUID(), frames: make(chan []byte, 100), done: make(chan struct{})}
	p.mu.Lock()
	p.sess = s
	p.mu.Unlock()
	p.m.addPending(s.uuid, s)
	octx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.m.PBX.OriginateMusic(octx, p.group, s.uuid, p.m.AudioAddr); err != nil {
		p.m.dropPending(s.uuid)
		return err
	}
	// Forget the page if the phones never answer.
	go func() {
		select {
		case <-s.done:
		case <-time.After(40 * time.Second):
			p.m.dropPending(s.uuid)
		}
	}()
	return nil
}

func (p *pageSink) Write(f []byte) error {
	p.mu.Lock()
	s := p.sess
	p.mu.Unlock()
	if s == nil {
		return nil
	}
	b := append([]byte(nil), f...)
	select {
	case s.frames <- b:
	default:
		// Nobody's listening yet: keep only the newest two seconds.
		select {
		case <-s.frames:
		default:
		}
		select {
		case s.frames <- b:
		default:
		}
	}
	return nil
}

func (p *pageSink) Stop() {
	p.mu.Lock()
	s := p.sess
	p.sess = nil
	p.mu.Unlock()
	if s != nil {
		p.m.dropPending(s.uuid)
		s.close()
	}
}

// serve sends the page its audio once Asterisk connects.
func (s *pageSess) serve(conn net.Conn) {
	s.mu.Lock()
	select {
	case <-s.done:
		s.mu.Unlock()
		writeFrame(conn, kindHangup, nil)
		conn.Close()
		return
	default:
	}
	s.conn = conn
	s.mu.Unlock()
	// Audio that piled up while the phones answered would arrive in a
	// burst: skip to the last 200 ms of it.
	for len(s.frames) > 10 {
		<-s.frames
	}
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for {
			k, _, err := readFrame(conn)
			if err != nil || k == kindHangup {
				return
			}
		}
	}()
	for {
		select {
		case <-s.done:
			return
		case <-gone:
			conn.Close()
			return
		case f := <-s.frames:
			conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if writeFrame(conn, kindAudio, f) != nil {
				conn.Close()
				return
			}
		}
	}
}
