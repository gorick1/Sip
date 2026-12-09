package qr

import (
	"bytes"
	"fmt"
	"testing"
)

// Thonky/ISO example: "01234567" at 1-M.
func TestReedSolomonVector(t *testing.T) {
	data := []byte{0x10, 0x20, 0x0C, 0x56, 0x61, 0x80, 0xEC, 0x11, 0xEC, 0x11, 0xEC, 0x11, 0xEC, 0x11, 0xEC, 0x11}
	want := []byte{0xA5, 0x24, 0xD4, 0xC1, 0xED, 0x36, 0xC7, 0x87, 0x2C, 0x55}
	if got := rsRemainder(data, rsGenerator(10)); !bytes.Equal(got, want) {
		t.Fatalf("got % X want % X", got, want)
	}
}

// Format information strings for level M, masks 0-7.
func TestFormatBits(t *testing.T) {
	want := []string{"101010000010010", "101000100100101", "101111001111100", "101101101001011",
		"100010111111001", "100000011001110", "100111110010111", "100101010100000"}
	for m, w := range want {
		c := &Code{Size: 21}
		c.Modules = make([][]bool, 21)
		c.fn = make([][]bool, 21)
		for i := range c.Modules {
			c.Modules[i] = make([]bool, 21)
			c.fn[i] = make([]bool, 21)
		}
		c.drawFormat(m)
		// Bits 14..0 read along the copy next to the bottom-left finder:
		// bit i (0-7) is at (n-1-i, 8); read MSB first from the left copy.
		got := ""
		for i := 14; i >= 0; i-- {
			var dark bool
			switch {
			case i <= 5:
				dark = c.Modules[i][8]
			case i == 6:
				dark = c.Modules[7][8]
			case i == 7:
				dark = c.Modules[8][8]
			case i == 8:
				dark = c.Modules[8][7]
			default:
				dark = c.Modules[8][14-i]
			}
			if dark {
				got += "1"
			} else {
				got += "0"
			}
		}
		if got != w {
			t.Errorf("mask %d: got %s want %s", m, got, w)
		}
	}
}

func TestVersion7Info(t *testing.T) {
	rem := 7
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	if got := fmt.Sprintf("%018b", 7<<12|rem); got != "000111110010010100" {
		t.Fatalf("got %s", got)
	}
}

// decode reads the data codewords back (no error correction): unmask,
// walk the zigzag, de-interleave. Catches placement and masking mistakes.
func decode(c *Code) ([]byte, error) {
	ver := (c.Size - 17) / 4
	n := c.Size
	// Format bits from the top-left copy.
	bits := 0
	pos := [][2]int{{8, 0}, {8, 1}, {8, 2}, {8, 3}, {8, 4}, {8, 5}, {8, 7}, {8, 8}, {7, 8}, {5, 8}, {4, 8}, {3, 8}, {2, 8}, {1, 8}, {0, 8}}
	for i, p := range pos {
		if c.Modules[p[1]][p[0]] {
			bits |= 1 << i
		}
	}
	bits ^= 0x5412
	mask := (bits >> 10) & 7
	if (bits>>13)&3 != 0 {
		return nil, fmt.Errorf("not level M")
	}
	cp := &Code{Size: n, Modules: make([][]bool, n), fn: c.fn}
	for y := range c.Modules {
		cp.Modules[y] = append([]bool(nil), c.Modules[y]...)
	}
	cp.applyMask(mask)
	var raw []byte
	var cur byte
	cnt := 0
	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < n; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = n - 1 - vert
				}
				if c.fn[y][x] {
					continue
				}
				cur <<= 1
				if cp.Modules[y][x] {
					cur |= 1
				}
				cnt++
				if cnt == 8 {
					raw = append(raw, cur)
					cur, cnt = 0, 0
				}
			}
		}
	}
	vi := versions[ver]
	var sizes []int
	for _, g := range vi.groups {
		for i := 0; i < g[0]; i++ {
			sizes = append(sizes, g[1])
		}
	}
	blocks := make([][]byte, len(sizes))
	k := 0
	for i := 0; ; i++ {
		any := false
		for b, s := range sizes {
			if i < s {
				blocks[b] = append(blocks[b], raw[k])
				k++
				any = true
			}
		}
		if !any {
			break
		}
	}
	var out []byte
	for _, b := range blocks {
		out = append(out, b...)
	}
	return out, nil
}

func TestRoundTrip(t *testing.T) {
	for _, s := range []string{"hi", "http://192.168.1.10:8088/m/abcdefghijklmnopqrstuvwxyzABCDEF",
		string(bytes.Repeat([]byte("x"), 170))} {
		c, err := Encode([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		cw, err := decode(c)
		if err != nil {
			t.Fatal(err)
		}
		if cw[0]>>4 != 0b0100 {
			t.Fatalf("mode %x", cw[0]>>4)
		}
		l := int(cw[0]&0xF)<<4 | int(cw[1]>>4)
		if l != len(s) {
			t.Fatalf("len %d want %d", l, len(s))
		}
		got := make([]byte, l)
		for i := 0; i < l; i++ {
			got[i] = cw[1+i]<<4 | cw[2+i]>>4
		}
		if string(got) != s {
			t.Fatalf("got %q", got)
		}
		if _, err := c.PNG(6); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Encode(bytes.Repeat([]byte("x"), 400)); err == nil {
		t.Fatal("too long should fail")
	}
}
