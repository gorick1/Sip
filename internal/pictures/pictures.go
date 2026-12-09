// Package pictures stores phone wallpapers and renders them at each phone's
// screen size. Uploads are decoded and re-encoded (which strips metadata such
// as GPS location) and only JPEG and PNG are accepted.
package pictures

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png" // decoder
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gorick1/Sip/internal/store"
)

// MaxPixels bounds decoding so a tiny file can't claim a huge canvas.
const MaxPixels = 40_000_000

// MaxSide is the largest side kept for the stored original.
const MaxSide = 1600

type Store struct {
	Dir   string
	mu    sync.Mutex
	cache map[string][]byte
	order []string
}

func (s *Store) path(id string) (string, error) {
	if !store.ValidID(id) {
		return "", errors.New("bad picture id")
	}
	return filepath.Join(s.Dir, id+".jpg"), nil
}

// Save decodes an uploaded image, scales it to fit MaxSide and stores it.
func (s *Store) Save(id string, r io.Reader) (w, h int, size int64, err error) {
	p, err := s.path(id)
	if err != nil {
		return 0, 0, 0, err
	}
	data, err := io.ReadAll(io.LimitReader(r, 20<<20+1))
	if err != nil {
		return 0, 0, 0, err
	}
	if len(data) > 20<<20 {
		return 0, 0, 0, errors.New("picture is larger than 20 MB")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") {
		return 0, 0, 0, errors.New("use a JPEG or PNG picture")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > MaxPixels {
		return 0, 0, 0, errors.New("picture is too large")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, 0, 0, errors.New("could not read the picture")
	}
	b := img.Bounds()
	tw, th := b.Dx(), b.Dy()
	if tw > MaxSide || th > MaxSide {
		if tw >= th {
			tw, th = MaxSide, max(1, th*MaxSide/tw)
		} else {
			tw, th = max(1, tw*MaxSide/th), MaxSide
		}
	}
	out := scale(img, b, tw, th)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 90}); err != nil {
		return 0, 0, 0, err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return 0, 0, 0, err
	}
	if err := store.WriteFileAtomic(p, buf.Bytes(), 0o600); err != nil {
		return 0, 0, 0, err
	}
	s.forget(id)
	return tw, th, int64(buf.Len()), nil
}

// Delete removes a stored picture.
func (s *Store) Delete(id string) {
	if p, err := s.path(id); err == nil {
		os.Remove(p)
	}
	s.forget(id)
}

// Original returns the stored JPEG.
func (s *Store) Original(id string) ([]byte, error) {
	p, err := s.path(id)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

// Render returns the picture cropped to fill w×h, as JPEG.
func (s *Store) Render(id string, w, h int) ([]byte, error) {
	if w <= 0 || h <= 0 || w > 2048 || h > 2048 {
		return nil, errors.New("bad size")
	}
	key := fmt.Sprintf("%s-%dx%d", id, w, h)
	s.mu.Lock()
	if b, ok := s.cache[key]; ok {
		s.mu.Unlock()
		return b, nil
	}
	s.mu.Unlock()
	data, err := s.Original(id)
	if err != nil {
		return nil, err
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	out := scale(img, cover(img.Bounds(), w, h), w, h)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache == nil {
		s.cache = map[string][]byte{}
	}
	s.cache[key] = buf.Bytes()
	s.order = append(s.order, key)
	for len(s.order) > 48 {
		delete(s.cache, s.order[0])
		s.order = s.order[1:]
	}
	return buf.Bytes(), nil
}

func (s *Store) forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keep := s.order[:0]
	for _, k := range s.order {
		if strings.HasPrefix(k, id+"-") {
			delete(s.cache, k)
		} else {
			keep = append(keep, k)
		}
	}
	s.order = keep
}

// cover returns the centred part of b with the w:h aspect ratio.
func cover(b image.Rectangle, w, h int) image.Rectangle {
	sw, sh := b.Dx(), b.Dy()
	if sw*h > sh*w { // source is wider: crop the sides
		cw := sh * w / h
		x := b.Min.X + (sw-cw)/2
		return image.Rect(x, b.Min.Y, x+cw, b.Max.Y)
	}
	ch := sw * h / w
	y := b.Min.Y + (sh-ch)/2
	return image.Rect(b.Min.X, y, b.Max.X, y+ch)
}

// scale resamples the src rectangle to w×h: box-averaging when shrinking,
// nearest-pixel when enlarging (phone screens are small; that's enough).
func scale(img image.Image, src image.Rectangle, w, h int) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	sw, sh := src.Dx(), src.Dy()
	for y := 0; y < h; y++ {
		y0 := src.Min.Y + y*sh/h
		y1 := max(y0+1, src.Min.Y+(y+1)*sh/h)
		for x := 0; x < w; x++ {
			x0 := src.Min.X + x*sw/w
			x1 := max(x0+1, src.Min.X+(x+1)*sw/w)
			var r, g, b, n uint64
			// Sample at most 4×4 points per output pixel to bound the cost.
			sx := max(1, (x1-x0)/4)
			sy := max(1, (y1-y0)/4)
			for yy := y0; yy < y1; yy += sy {
				for xx := x0; xx < x1; xx += sx {
					cr, cg, cb, _ := img.At(xx, yy).RGBA()
					r, g, b, n = r+uint64(cr), g+uint64(cg), b+uint64(cb), n+1
				}
			}
			out.SetRGBA(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(b / n >> 8), 255})
		}
	}
	return out
}

// ScreenSize is the wallpaper size for a phone model; ok is false for phones
// without a colour screen.
func ScreenSize(vendor, model string) (w, h int, ok bool) {
	m := strings.ToUpper(strings.ReplaceAll(model, " ", ""))
	has := func(list ...string) bool {
		for _, x := range list {
			if strings.Contains(m, x) {
				return true
			}
		}
		return false
	}
	switch vendor {
	case "yealink":
		switch {
		case has("T19", "T21", "T23", "T27", "T30", "T31", "T33", "T43", "T53"):
			return 0, 0, false
		case has("T58", "VP59", "T77", "T87"):
			return 1024, 600, true
		case has("T48", "T57", "T56", "T88"):
			return 800, 480, true
		}
		return 480, 272, true
	case "grandstream":
		switch {
		case has("GXV33", "GXV34", "GXV35"):
			return 1280, 720, true
		case has("GRP2612", "GRP2613", "GRP2614", "GXP1"):
			return 320, 240, true
		}
		return 480, 272, true
	case "poly":
		switch {
		case has("CCX5", "CCX6", "CCX7"):
			return 1024, 600, true
		case has("VVX45", "VVX60", "E5", "CCX4"):
			return 480, 272, true
		}
		return 320, 240, true
	}
	return 0, 0, false
}
