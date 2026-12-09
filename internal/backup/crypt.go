// Package backup makes and restores encrypted SipDeck backups and keeps the
// configuration version history.
package backup

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"

	"golang.org/x/crypto/scrypt"
)

// File layout: magic (8) | salt (16) | chunks. The key is scrypt(passphrase,
// salt). The plaintext is cut into 64 KiB chunks, each sealed with AES-256-GCM
// under a nonce of an 11-byte counter and a final-chunk flag (the STREAM
// construction), so chunks cannot be reordered, dropped or truncated.
var magic = []byte("SDBACKv1")

const (
	chunkSize = 64 << 10
	saltSize  = 16
	MinPass   = 10
)

var (
	ErrNotBackup  = errors.New("this isn't a SipDeck backup file")
	ErrPassphrase = errors.New("wrong passphrase, or the file is damaged")
)

func deriveKey(pass string, salt []byte) (cipher.AEAD, error) {
	key, err := scrypt.Key([]byte(pass), salt, 1<<15, 8, 1, 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func nonce(n uint64, last bool) []byte {
	var b [12]byte
	binary.BigEndian.PutUint64(b[3:11], n)
	if last {
		b[11] = 1
	}
	return b[:]
}

type encWriter struct {
	w    io.Writer
	aead cipher.AEAD
	buf  []byte
	n    uint64
	done bool
}

// Encrypt returns a writer that encrypts to w. Close must be called to
// write the final chunk; it does not close w.
func Encrypt(w io.Writer, pass string) (io.WriteCloser, error) {
	if len(pass) < MinPass {
		return nil, errors.New("passphrase too short")
	}
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	aead, err := deriveKey(pass, salt)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(append(append([]byte{}, magic...), salt...)); err != nil {
		return nil, err
	}
	return &encWriter{w: w, aead: aead, buf: make([]byte, 0, chunkSize+1)}, nil
}

func (e *encWriter) Write(p []byte) (int, error) {
	if e.done {
		return 0, errors.New("write after close")
	}
	total := len(p)
	for len(p) > 0 {
		// A chunk is only sealed as non-final once more data follows it.
		if len(e.buf) == chunkSize {
			if err := e.flush(false); err != nil {
				return 0, err
			}
		}
		k := copy(e.buf[len(e.buf):chunkSize], p)
		e.buf = e.buf[:len(e.buf)+k]
		p = p[k:]
	}
	return total, nil
}

func (e *encWriter) flush(last bool) error {
	ct := e.aead.Seal(nil, nonce(e.n, last), e.buf, nil)
	e.n++
	e.buf = e.buf[:0]
	_, err := e.w.Write(ct)
	return err
}

func (e *encWriter) Close() error {
	if e.done {
		return nil
	}
	e.done = true
	return e.flush(true)
}

type decReader struct {
	r    *bufio.Reader
	aead cipher.AEAD
	n    uint64
	out  []byte
	ct   []byte
	eof  bool
}

// Decrypt checks the header and returns a reader of the plaintext. Any
// tampering or a wrong passphrase surfaces as ErrPassphrase from Read.
func Decrypt(r io.Reader, pass string) (io.Reader, error) {
	br := bufio.NewReaderSize(r, chunkSize+64)
	hdr := make([]byte, len(magic)+saltSize)
	if _, err := io.ReadFull(br, hdr); err != nil {
		return nil, ErrNotBackup
	}
	if string(hdr[:len(magic)]) != string(magic) {
		return nil, ErrNotBackup
	}
	aead, err := deriveKey(pass, hdr[len(magic):])
	if err != nil {
		return nil, err
	}
	return &decReader{r: br, aead: aead, ct: make([]byte, chunkSize+16)}, nil
}

func (d *decReader) Read(p []byte) (int, error) {
	for len(d.out) == 0 {
		if d.eof {
			return 0, io.EOF
		}
		n, err := io.ReadFull(d.r, d.ct)
		last := false
		switch {
		case err == io.ErrUnexpectedEOF || err == io.EOF:
			last = true
		case err != nil:
			return 0, err
		default:
			if _, perr := d.r.Peek(1); perr == io.EOF {
				last = true
			}
		}
		if n < 16 {
			return 0, ErrPassphrase
		}
		pt, oerr := d.aead.Open(d.ct[:0:0], nonce(d.n, last), d.ct[:n], nil)
		if oerr != nil {
			return 0, ErrPassphrase
		}
		d.n++
		d.out = pt
		d.eof = last
	}
	k := copy(p, d.out)
	d.out = d.out[k:]
	return k, nil
}
