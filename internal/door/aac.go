package door

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"sync"
)

// AAC support for doorbells whose RTSP audio is AAC (RFC 3640, AAC-hbr)
// rather than G.711: RTP payloads are turned into ADTS frames and decoded
// to 8 kHz PCM by ffmpeg through pipes (no doorbell credentials on its
// command line, one RTSP session to the doorbell).

type aacDepack struct {
	sizeLen, indexLen, deltaLen int
	adts                        [3]byte // bytes 2..3 template: profile, freq, channels
}

func newAACDepack(t *Track) (*aacDepack, error) {
	d := &aacDepack{sizeLen: 13, indexLen: 3, deltaLen: 3}
	if v, err := strconv.Atoi(t.Fmtp["sizelength"]); err == nil {
		d.sizeLen = v
	}
	if v, err := strconv.Atoi(t.Fmtp["indexlength"]); err == nil {
		d.indexLen = v
	}
	if v, err := strconv.Atoi(t.Fmtp["indexdeltalength"]); err == nil {
		d.deltaLen = v
	}
	if d.sizeLen <= 0 || d.sizeLen > 16 || d.indexLen < 0 || d.indexLen > 8 || d.deltaLen < 0 || d.deltaLen > 8 {
		return nil, errors.New("unsupported AAC packetisation")
	}
	cfg, err := hex.DecodeString(t.Fmtp["config"])
	if err != nil || len(cfg) < 2 {
		return nil, errors.New("doorbell AAC stream has no config")
	}
	obj := int(cfg[0] >> 3)
	freq := int(cfg[0]&7)<<1 | int(cfg[1]>>7)
	ch := int(cfg[1]>>3) & 0x0f
	if obj < 1 || obj > 4 || freq > 12 {
		return nil, errors.New("unsupported AAC profile")
	}
	d.adts[0] = byte((obj-1)<<6 | freq<<2 | ch>>2)
	d.adts[1] = byte((ch & 3) << 6)
	return d, nil
}

// frames splits one RTP payload into ADTS frames.
func (d *aacDepack) frames(p []byte) [][]byte {
	if len(p) < 2 {
		return nil
	}
	hdrBits := int(p[0])<<8 | int(p[1])
	hdrBytes := (hdrBits + 7) / 8
	if 2+hdrBytes > len(p) {
		return nil
	}
	br := bitReader{b: p[2 : 2+hdrBytes]}
	data := p[2+hdrBytes:]
	var out [][]byte
	for i := 0; br.pos+d.sizeLen <= hdrBits; i++ {
		size := br.read(d.sizeLen)
		if i == 0 {
			br.read(d.indexLen)
		} else {
			br.read(d.deltaLen)
		}
		if size <= 0 || size > len(data) {
			break
		}
		out = append(out, d.adtsFrame(data[:size]))
		data = data[size:]
	}
	return out
}

func (d *aacDepack) adtsFrame(au []byte) []byte {
	n := len(au) + 7
	f := make([]byte, n)
	f[0], f[1] = 0xff, 0xf1
	f[2] = d.adts[0]
	f[3] = d.adts[1] | byte(n>>11)&3
	f[4] = byte(n >> 3)
	f[5] = byte(n&7)<<5 | 0x1f
	f[6] = 0xfc
	copy(f[7:], au)
	return f
}

type bitReader struct {
	b   []byte
	pos int
}

func (r *bitReader) read(n int) int {
	v := 0
	for i := 0; i < n; i++ {
		byteI := r.pos / 8
		if byteI >= len(r.b) {
			return v
		}
		bit := (r.b[byteI] >> (7 - uint(r.pos%8))) & 1
		v = v<<1 | int(bit)
		r.pos++
	}
	return v
}

// aacDecoder runs ffmpeg: ADTS in, 8 kHz mono s16le out.
type aacDecoder struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	once  sync.Once
	depak *aacDepack
}

func startAACDecoder(ctx context.Context, ffmpeg string, t *Track, out func([]int16)) (*aacDecoder, error) {
	dp, err := newAACDepack(t)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-fflags", "nobuffer", "-flags", "low_delay", "-probesize", "32", "-analyzeduration", "0",
		"-f", "aac", "-i", "pipe:0", "-ac", "1", "-ar", "8000", "-f", "s16le", "pipe:1")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		buf := make([]byte, frameBytes)
		for {
			n, err := io.ReadFull(stdout, buf)
			if n >= 2 {
				out(pcmToSamples(buf[:n&^1]))
			}
			if err != nil {
				return
			}
		}
	}()
	return &aacDecoder{cmd: cmd, in: in, depak: dp}, nil
}

func (a *aacDecoder) feed(payload []byte) {
	for _, f := range a.depak.frames(payload) {
		if _, err := a.in.Write(f); err != nil {
			return
		}
	}
}

func (a *aacDecoder) close() {
	a.once.Do(func() {
		a.in.Close()
		if a.cmd.Process != nil {
			a.cmd.Process.Kill()
		}
		a.cmd.Wait()
	})
}
