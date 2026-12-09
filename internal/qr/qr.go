// Package qr encodes short text (a setup URL) as a QR code: byte mode,
// error correction level M, versions 1-9. Small and dependency-free.
package qr

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
)

type version struct {
	ecPerBlock int
	groups     [][2]int // {blocks, data codewords per block}
	align      []int
}

// Level M tables (ISO/IEC 18004).
var versions = []version{
	{},
	{10, [][2]int{{1, 16}}, nil},
	{16, [][2]int{{1, 28}}, []int{6, 18}},
	{26, [][2]int{{1, 44}}, []int{6, 22}},
	{18, [][2]int{{2, 32}}, []int{6, 26}},
	{24, [][2]int{{2, 43}}, []int{6, 30}},
	{16, [][2]int{{4, 27}}, []int{6, 34}},
	{18, [][2]int{{4, 31}}, []int{6, 22, 38}},
	{22, [][2]int{{2, 38}, {2, 39}}, []int{6, 24, 42}},
	{22, [][2]int{{3, 36}, {2, 37}}, []int{6, 26, 46}},
}

func (v version) dataCodewords() int {
	n := 0
	for _, g := range v.groups {
		n += g[0] * g[1]
	}
	return n
}

// Code is a QR symbol; Modules[y][x] is true for dark.
type Code struct {
	Size    int
	Modules [][]bool
	fn      [][]bool
}

// Encode builds the smallest symbol that holds data.
func Encode(data []byte) (*Code, error) {
	ver := 0
	for v := 1; v < len(versions); v++ {
		// 4 bits mode + 8 bits count + data
		if 12+8*len(data) <= versions[v].dataCodewords()*8 {
			ver = v
			break
		}
	}
	if ver == 0 {
		return nil, errors.New("qr: data too long")
	}
	vi := versions[ver]

	// Bit stream.
	var bits []bool
	put := func(val, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, (val>>i)&1 == 1)
		}
	}
	put(0b0100, 4)
	put(len(data), 8)
	for _, b := range data {
		put(int(b), 8)
	}
	capBits := vi.dataCodewords() * 8
	for i := 0; i < 4 && len(bits) < capBits; i++ {
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	cw := make([]byte, 0, vi.dataCodewords())
	for i := 0; i < len(bits); i += 8 {
		var b byte
		for j := 0; j < 8; j++ {
			if bits[i+j] {
				b |= 1 << (7 - j)
			}
		}
		cw = append(cw, b)
	}
	for pad := 0; len(cw) < vi.dataCodewords(); pad++ {
		if pad%2 == 0 {
			cw = append(cw, 0xEC)
		} else {
			cw = append(cw, 0x11)
		}
	}

	// Split into blocks, add Reed-Solomon, interleave.
	var blocks, ecs [][]byte
	off := 0
	gen := rsGenerator(vi.ecPerBlock)
	for _, g := range vi.groups {
		for i := 0; i < g[0]; i++ {
			blk := cw[off : off+g[1]]
			off += g[1]
			blocks = append(blocks, blk)
			ecs = append(ecs, rsRemainder(blk, gen))
		}
	}
	var final []byte
	maxLen := 0
	for _, b := range blocks {
		maxLen = max(maxLen, len(b))
	}
	for i := 0; i < maxLen; i++ {
		for _, b := range blocks {
			if i < len(b) {
				final = append(final, b[i])
			}
		}
	}
	for i := 0; i < vi.ecPerBlock; i++ {
		for _, e := range ecs {
			final = append(final, e[i])
		}
	}

	size := 17 + 4*ver
	c := &Code{Size: size}
	c.Modules = make([][]bool, size)
	c.fn = make([][]bool, size)
	for i := range c.Modules {
		c.Modules[i] = make([]bool, size)
		c.fn[i] = make([]bool, size)
	}
	c.drawFunction(ver)
	c.drawData(final)

	best, bestPenalty := 0, -1
	for m := 0; m < 8; m++ {
		c.applyMask(m)
		c.drawFormat(m)
		p := c.penalty()
		if bestPenalty < 0 || p < bestPenalty {
			best, bestPenalty = m, p
		}
		c.applyMask(m) // undo (XOR)
	}
	c.applyMask(best)
	c.drawFormat(best)
	return c, nil
}

func (c *Code) set(x, y int, dark bool) {
	c.Modules[y][x] = dark
	c.fn[y][x] = true
}

func (c *Code) drawFunction(ver int) {
	n := c.Size
	for i := 0; i < n; i++ {
		c.set(6, i, i%2 == 0)
		c.set(i, 6, i%2 == 0)
	}
	finder := func(cx, cy int) {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := cx+dx, cy+dy
				if x < 0 || y < 0 || x >= n || y >= n {
					continue
				}
				d := max(abs(dx), abs(dy))
				c.set(x, y, d != 2 && d != 4)
			}
		}
	}
	finder(3, 3)
	finder(n-4, 3)
	finder(3, n-4)
	al := versions[ver].align
	for i, ay := range al {
		for j, ax := range al {
			if (i == 0 && j == 0) || (i == 0 && j == len(al)-1) || (i == len(al)-1 && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					c.set(ax+dx, ay+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	c.drawFormat(0) // reserve the format areas
	if ver >= 7 {
		rem := ver
		for i := 0; i < 12; i++ {
			rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
		}
		bits := ver<<12 | rem
		for i := 0; i < 18; i++ {
			dark := (bits>>i)&1 == 1
			a, b := n-11+i%3, i/3
			c.set(a, b, dark)
			c.set(b, a, dark)
		}
	}
}

func (c *Code) drawFormat(mask int) {
	data := 0<<3 | mask // level M = 00
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return (bits>>i)&1 == 1 }
	n := c.Size
	for i := 0; i <= 5; i++ {
		c.set(8, i, bit(i))
	}
	c.set(8, 7, bit(6))
	c.set(8, 8, bit(7))
	c.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		c.set(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		c.set(n-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		c.set(8, n-15+i, bit(i))
	}
	c.set(8, n-8, true) // dark module
}

func (c *Code) drawData(data []byte) {
	n := c.Size
	i := 0
	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < n; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				upward := (right+1)&2 == 0
				y := vert
				if upward {
					y = n - 1 - vert
				}
				if !c.fn[y][x] && i < len(data)*8 {
					c.Modules[y][x] = (data[i>>3]>>(7-uint(i&7)))&1 == 1
					i++
				}
			}
		}
	}
}

func (c *Code) applyMask(m int) {
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.fn[y][x] {
				continue
			}
			var inv bool
			switch m {
			case 0:
				inv = (x+y)%2 == 0
			case 1:
				inv = y%2 == 0
			case 2:
				inv = x%3 == 0
			case 3:
				inv = (x+y)%3 == 0
			case 4:
				inv = (x/3+y/2)%2 == 0
			case 5:
				inv = x*y%2+x*y%3 == 0
			case 6:
				inv = (x*y%2+x*y%3)%2 == 0
			case 7:
				inv = ((x+y)%2+x*y%3)%2 == 0
			}
			if inv {
				c.Modules[y][x] = !c.Modules[y][x]
			}
		}
	}
}

// penalty implements the four scoring rules used to pick a mask.
func (c *Code) penalty() int {
	n := c.Size
	m := c.Modules
	p := 0
	get := func(x, y int, row bool) bool {
		if row {
			return m[y][x]
		}
		return m[x][y]
	}
	for _, row := range []bool{true, false} {
		for y := 0; y < n; y++ {
			run := 1
			for x := 1; x < n; x++ {
				if get(x, y, row) == get(x-1, y, row) {
					run++
					if run == 5 {
						p += 3
					} else if run > 5 {
						p++
					}
				} else {
					run = 1
				}
			}
			// 1:1:3:1:1 finder-like patterns with 4 light modules on a side.
			for x := 0; x+10 < n; x++ {
				pat := []bool{true, false, true, true, true, false, true}
				ok := true
				for k, want := range pat {
					if get(x+k, y, row) != want {
						ok = false
						break
					}
				}
				if !ok {
					continue
				}
				lightAfter := x+11 <= n
				for k := 7; k < 11 && lightAfter; k++ {
					if get(x+k, y, row) {
						lightAfter = false
					}
				}
				lightBefore := x >= 4
				for k := 1; k <= 4 && lightBefore; k++ {
					if get(x-k, y, row) {
						lightBefore = false
					}
				}
				if lightAfter || lightBefore {
					p += 40
				}
			}
		}
	}
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if m[y][x] {
				dark++
			}
			if x+1 < n && y+1 < n && m[y][x] == m[y][x+1] && m[y][x] == m[y+1][x] && m[y][x] == m[y+1][x+1] {
				p += 3
			}
		}
	}
	k := abs(dark*20-n*n*10) / (n * n)
	p += k * 10
	return p
}

// PNG renders the symbol with scale pixels per module and a 4-module quiet zone.
func (c *Code) PNG(scale int) ([]byte, error) {
	if scale < 1 || scale > 20 {
		scale = 8
	}
	border := 4
	w := (c.Size + 2*border) * scale
	img := image.NewPaletted(image.Rect(0, 0, w, w), color.Palette{color.White, color.Black})
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if !c.Modules[y][x] {
				continue
			}
			for dy := 0; dy < scale; dy++ {
				for dx := 0; dx < scale; dx++ {
					img.SetColorIndex((x+border)*scale+dx, (y+border)*scale+dy, 1)
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ---- Reed-Solomon over GF(256), polynomial 0x11D ----

func gfMul(a, b byte) byte {
	var r byte
	for b > 0 {
		if b&1 == 1 {
			r ^= a
		}
		hi := a & 0x80
		a <<= 1
		if hi != 0 {
			a ^= 0x1D
		}
		b >>= 1
	}
	return r
}

// rsGenerator returns the coefficients (highest first, leading 1 dropped).
func rsGenerator(degree int) []byte {
	res := make([]byte, degree)
	res[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := 0; j < degree; j++ {
			res[j] = gfMul(res[j], root)
			if j+1 < degree {
				res[j] ^= res[j+1]
			}
		}
		root = gfMul(root, 2)
	}
	return res
}

func rsRemainder(data, gen []byte) []byte {
	res := make([]byte, len(gen))
	for _, b := range data {
		factor := b ^ res[0]
		copy(res, res[1:])
		res[len(res)-1] = 0
		for i := range res {
			res[i] ^= gfMul(gen[i], factor)
		}
	}
	return res
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
