package music

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Asterisk AudioSocket framing (as in internal/door): 1-byte kind, 2-byte
// big-endian length, payload. Audio is 16-bit LE signed linear at 8 kHz.
const (
	kindHangup = 0x00
	kindUUID   = 0x01
	kindAudio  = 0x10
	maxFrame   = 4096
)

func readFrame(r io.Reader) (byte, []byte, error) {
	var h [3]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	n := int(binary.BigEndian.Uint16(h[1:]))
	if n > maxFrame {
		return 0, nil, fmt.Errorf("audiosocket frame too big (%d)", n)
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return 0, nil, err
	}
	return h[0], p, nil
}

func writeFrame(w io.Writer, kind byte, p []byte) error {
	if len(p) > 0xffff {
		return errors.New("audiosocket frame too big")
	}
	b := make([]byte, 3+len(p))
	b[0] = kind
	binary.BigEndian.PutUint16(b[1:], uint16(len(p)))
	copy(b[3:], p)
	_, err := w.Write(b)
	return err
}

func uuidString(b []byte) (string, error) {
	if len(b) != 16 {
		return "", errors.New("bad uuid")
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func newUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	s, _ := uuidString(b)
	return s
}
