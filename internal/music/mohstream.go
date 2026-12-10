package music

import (
	"errors"
	"io"
	"net"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// MOHStream is `sipdeck moh-stream <hub> <class>`, which Asterisk runs for
// a Music Assistant hold-music class: it copies the class's audio (8 kHz
// signed linear) from SipDeck to out, Asterisk's pipe. While SipDeck isn't
// there it sends silence, so Asterisk never restarts it. It returns when
// out is closed (Asterisk stopped the class).
func MOHStream(hub, class string, out io.Writer) error {
	if !store.ValidID(class) {
		return errors.New("bad class id")
	}
	silence := make([]byte, holdFrame)
	failed := false
	w := writerFunc(func(b []byte) (int, error) {
		n, err := out.Write(b)
		if err != nil {
			failed = true
		}
		return n, err
	})
	for {
		c, err := net.DialTimeout("tcp", hub, 2*time.Second)
		if err == nil {
			c.Write([]byte(class + "\n"))
			io.Copy(w, c)
			c.Close()
			if failed {
				return nil
			}
		}
		// A few seconds of silence, in real time, before trying again.
		next := time.Now()
		for i := 0; i < 150; i++ {
			if _, err := out.Write(silence); err != nil {
				return nil
			}
			next = next.Add(20 * time.Millisecond)
			time.Sleep(time.Until(next))
		}
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }
