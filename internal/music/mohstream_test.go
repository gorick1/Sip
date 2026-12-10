package music

import (
	"bytes"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

type pipeOut struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	closed bool
}

func (p *pipeOut) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, errors.New("broken pipe")
	}
	return p.buf.Write(b)
}

func TestMOHStream(t *testing.T) {
	if MOHStream("127.0.0.1:1", "../etc", &pipeOut{}) == nil {
		t.Error("bad class accepted")
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		b := make([]byte, 17)
		c.Read(b)
		got <- string(b)
		c.Write(bytes.Repeat([]byte{7}, 640))
		time.Sleep(100 * time.Millisecond)
		c.Close() // SipDeck went away: silence follows
	}()
	out := &pipeOut{}
	done := make(chan error, 1)
	go func() { done <- MOHStream(ln.Addr().String(), "0123456789abcdef", out) }()
	if s := <-got; s != "0123456789abcdef\n" {
		t.Errorf("sent %q", s)
	}
	time.Sleep(400 * time.Millisecond)
	out.mu.Lock()
	b := out.buf.Bytes()
	if len(b) < 640+320*5 || b[0] != 7 || b[639] != 7 || b[len(b)-1] != 0 {
		t.Errorf("output %d bytes", len(b))
	}
	out.closed = true // Asterisk stopped the class
	out.mu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(2 * time.Second):
		t.Error("didn't exit when Asterisk closed the pipe")
	}
}
