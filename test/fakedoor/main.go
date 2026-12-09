// Command fakedoor is a fake ONVIF doorbell for testing the doorbell bridge
// against real Asterisk: digest auth (admin / door-pass!123), a PCMU mic that
// streams a 1 kHz tone, and a PCMU backchannel whose audio is analysed and
// printed at TEARDOWN.  go run ./test/fakedoor -l 127.0.0.3:8554
package main

import (
	"bufio"
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/speech"
)

const tag = "www.onvif.org/ver20/backchannel"

func md5hex(s string) string { h := md5.Sum([]byte(s)); return hex.EncodeToString(h[:]) }

func ulawEncode(s int16) byte {
	v := int(s)
	sign := 0
	if v < 0 {
		v, sign = -v, 0x80
	}
	if v > 32635 {
		v = 32635
	}
	v += 0x84
	exp := 7
	for mask := 0x4000; v&mask == 0 && exp > 0; mask >>= 1 {
		exp--
	}
	return ^byte(sign | exp<<4 | (v>>(exp+3))&0x0f)
}
func ulawDecode(u byte) int16 {
	u = ^u
	exp := int(u>>4) & 7
	v := ((int(u&0x0f) << 3) + 0x84) << exp
	v -= 0x84
	if u&0x80 != 0 {
		return int16(-v)
	}
	return int16(v)
}

// voice is what the microphone says (-say); nil = a 1 kHz tone.
var voice []int16

func main() {
	addr := flag.String("l", "127.0.0.3:8554", "listen")
	say := flag.String("say", "", "8 kHz mono WAV the microphone plays 1 s after PLAY (default: a 1 kHz tone)")
	flag.Parse()
	if *say != "" {
		b, err := os.ReadFile(*say)
		if err != nil {
			log.Fatal(err)
		}
		pcm, rate, err := speech.PCMFromWAV(b)
		if err != nil || rate != 8000 {
			log.Fatalf("%s: need an 8 kHz mono WAV (%v)", *say, err)
		}
		for i := 0; i+1 < len(pcm); i += 2 {
			voice = append(voice, int16(binary.LittleEndian.Uint16(pcm[i:])))
		}
	}
	makeVideo()
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		panic(err)
	}
	fmt.Println("fake doorbell on", *addr)
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go serve(c)
	}
}

func authOK(method, h string) bool {
	if !strings.HasPrefix(h, "Digest ") {
		return false
	}
	p := map[string]string{}
	for _, kv := range strings.Split(h[7:], ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(kv), "=")
		p[k] = strings.Trim(v, `"`)
	}
	ha1 := md5hex("admin:IPC:door-pass!123")
	return p["response"] == md5hex(ha1+":n0nce:"+md5hex(method+":"+p["uri"]))
}

func serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	var wmu sync.Mutex
	write := func(s string) { wmu.Lock(); io.WriteString(c, s); wmu.Unlock() }
	var got []byte
	var mu sync.Mutex
	chans := map[string]byte{} // trackID -> interleaved channel the client chose
	stop := make(chan struct{})
	defer close(stop)
	report := func(why string) {
		mu.Lock()
		defer mu.Unlock()
		if len(got) < 800 {
			fmt.Printf("SPEAKER %s: %d samples\n", why, len(got))
			return
		}
		cross, energy := 0, 0.0
		prev := ulawDecode(got[0])
		for _, u := range got {
			s := ulawDecode(u)
			energy += math.Abs(float64(s))
			if (s >= 0) != (prev >= 0) {
				cross++
			}
			prev = s
		}
		fmt.Printf("SPEAKER %s: %d samples (%.1fs), avg level %.0f, ~%.0f Hz\n", why, len(got), float64(len(got))/8000, energy/float64(len(got)), float64(cross)/2/(float64(len(got))/8000))
	}
	for {
		b, err := br.Peek(1)
		if err != nil {
			report("connection closed")
			return
		}
		if b[0] == '$' {
			var h [4]byte
			io.ReadFull(br, h[:])
			p := make([]byte, binary.BigEndian.Uint16(h[2:]))
			io.ReadFull(br, p)
			if bc, ok := chans["2"]; ok && h[1] == bc && len(p) > 12 {
				mu.Lock()
				got = append(got, p[12:]...)
				mu.Unlock()
			}
			continue
		}
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		method, uri := f[0], f[1]
		hdr := map[string]string{}
		for {
			l, _ := br.ReadString('\n')
			l = strings.TrimSpace(l)
			if l == "" {
				break
			}
			k, v, _ := strings.Cut(l, ":")
			hdr[strings.ToLower(k)] = strings.TrimSpace(v)
		}
		cseq := hdr["cseq"]
		fmt.Println("RTSP", method, uri, "require="+hdr["require"])
		switch {
		case method == "TEARDOWN":
			report("teardown")
			return
		case method == "OPTIONS":
			write("RTSP/1.0 200 OK\r\nCSeq: " + cseq + "\r\n\r\n")
		case !authOK(method, hdr["authorization"]):
			write("RTSP/1.0 401 Unauthorized\r\nCSeq: " + cseq + "\r\nWWW-Authenticate: Digest realm=\"IPC\", nonce=\"n0nce\"\r\n\r\n")
		case method == "DESCRIBE":
			sdp := "v=0\r\no=- 1 1 IN IP4 0.0.0.0\r\ns=door\r\nt=0 0\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=control:trackID=0\r\n" +
				"m=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=control:trackID=1\r\na=recvonly\r\n"
			if hdr["require"] == tag {
				sdp += "m=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=control:trackID=2\r\na=sendonly\r\n"
			}
			write(fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nContent-Base: %s/\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s", cseq, uri, len(sdp), sdp))
		case method == "SETUP":
			if i := strings.LastIndex(uri, "trackID="); i >= 0 {
				var ch int
				if j := strings.Index(hdr["transport"], "interleaved="); j >= 0 {
					fmt.Sscanf(hdr["transport"][j+12:], "%d", &ch)
				}
				chans[uri[i+8:]] = byte(ch)
			}
			write("RTSP/1.0 200 OK\r\nCSeq: " + cseq + "\r\nSession: 77;timeout=60\r\nTransport: " + hdr["transport"] + "\r\n\r\n")
		case method == "PLAY":
			write("RTSP/1.0 200 OK\r\nCSeq: " + cseq + "\r\n\r\n")
			if vch, ok := chans["0"]; ok && len(video) > 0 {
				go sendVideo(c, &wmu, vch, stop)
			}
			mch, micOn := chans["1"]
			if !micOn {
				continue
			}
			go func() {
				seq, ts := uint16(0), uint32(0)
				t := time.NewTicker(20 * time.Millisecond)
				defer t.Stop()
				for i := 0; ; i++ {
					select {
					case <-stop:
						return
					case <-t.C:
					}
					pkt := make([]byte, 12+160)
					pkt[0], pkt[1] = 0x80, 0
					binary.BigEndian.PutUint16(pkt[2:], seq)
					binary.BigEndian.PutUint32(pkt[4:], ts)
					binary.BigEndian.PutUint32(pkt[8:], 0x1234)
					for j := 0; j < 160; j++ {
						v := int16(10000 * math.Sin(2*math.Pi*1000*float64(int(ts)+j)/8000))
						if voice != nil {
							v = 0
							if k := int(ts) + j - 8000; k >= 0 && k < len(voice) {
								v = voice[k]
							}
						}
						pkt[12+j] = ulawEncode(v)
					}
					seq++
					ts += 160
					fr := append([]byte{'$', mch, 0, byte(len(pkt))}, pkt...)
					wmu.Lock()
					_, err := c.Write(fr)
					wmu.Unlock()
					if err != nil {
						return
					}
				}
			}()
		default:
			write("RTSP/1.0 405 Method Not Allowed\r\nCSeq: " + cseq + "\r\n\r\n")
		}
	}
}

// video is a looping H.264 test pattern (640x360, 10 fps), one entry per
// frame as NAL units; empty when ffmpeg isn't installed.
var video [][][]byte

func makeVideo() {
	out, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=10",
		"-t", "4", "-c:v", "libx264", "-profile:v", "baseline", "-pix_fmt", "yuv420p", "-g", "10", "-bf", "0",
		"-x264-params", "repeat-headers=1", "-f", "h264", "-").Output()
	if err != nil {
		fmt.Println("no video (ffmpeg with libx264 needed):", err)
		return
	}
	var nals [][]byte
	for _, part := range bytes.Split(out, []byte{0, 0, 1}) {
		part = bytes.TrimRight(part, "\x00")
		if len(part) > 0 {
			nals = append(nals, part)
		}
	}
	var frame [][]byte
	for _, n := range nals {
		frame = append(frame, n)
		if t := n[0] & 0x1f; t == 1 || t == 5 { // a slice ends the frame (one slice per frame)
			video = append(video, frame)
			frame = nil
		}
	}
	fmt.Printf("video: %d frames of H.264\n", len(video))
}

// sendVideo streams the test pattern as RTP (RFC 6184, FU-A for big NALs).
func sendVideo(c net.Conn, wmu *sync.Mutex, ch byte, stop chan struct{}) {
	seq, ts := uint16(0), uint32(0)
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	send := func(pl []byte, marker bool) error {
		pkt := make([]byte, 12, 12+len(pl))
		pkt[0], pkt[1] = 0x80, 96
		if marker {
			pkt[1] |= 0x80
		}
		binary.BigEndian.PutUint16(pkt[2:], seq)
		binary.BigEndian.PutUint32(pkt[4:], ts)
		binary.BigEndian.PutUint32(pkt[8:], 0x5678)
		pkt = append(pkt, pl...)
		seq++
		fr := append([]byte{'$', ch, byte(len(pkt) >> 8), byte(len(pkt))}, pkt...)
		wmu.Lock()
		_, err := c.Write(fr)
		wmu.Unlock()
		return err
	}
	for i := 0; ; i++ {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		frame := video[i%len(video)]
		for k, n := range frame {
			last := k == len(frame)-1
			if len(n) <= 1400 {
				if send(n, last) != nil {
					return
				}
				continue
			}
			hdr := n[0]
			for off := 1; off < len(n); off += 1400 {
				end := off + 1400
				if end > len(n) {
					end = len(n)
				}
				fu := []byte{hdr&0xe0 | 28, hdr & 0x1f}
				if off == 1 {
					fu[1] |= 0x80
				}
				if end == len(n) {
					fu[1] |= 0x40
				}
				if send(append(fu, n[off:end]...), last && end == len(n)) != nil {
					return
				}
			}
		}
		ts += 9000
	}
}
