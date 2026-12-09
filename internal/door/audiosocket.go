package door

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Asterisk AudioSocket framing: 1-byte kind, 2-byte big-endian length,
// payload. Audio is 16-bit little-endian signed linear PCM at 8 kHz.
const (
	kindHangup = 0x00
	kindUUID   = 0x01
	kindDTMF   = 0x03
	kindAudio  = 0x10
	kindError  = 0xff

	frameSamples = 160 // 20 ms at 8 kHz
	frameBytes   = frameSamples * 2
	maxFrame     = 4096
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

// uuidString formats AudioSocket's 16-byte binary UUID the way Asterisk
// was given it (8-4-4-4-12 lowercase hex).
func uuidString(b []byte) (string, error) {
	if len(b) != 16 {
		return "", errors.New("bad uuid")
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func pcmToSamples(p []byte) []int16 {
	s := make([]int16, len(p)/2)
	for i := range s {
		s[i] = int16(binary.LittleEndian.Uint16(p[2*i:]))
	}
	return s
}

func samplesToPCM(s []int16) []byte {
	p := make([]byte, len(s)*2)
	for i, v := range s {
		binary.LittleEndian.PutUint16(p[2*i:], uint16(v))
	}
	return p
}
