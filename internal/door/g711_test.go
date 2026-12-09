package door

import "testing"

func TestG711RoundTrip(t *testing.T) {
	for _, c := range codecs {
		for _, s := range []int16{0, 100, -100, 1000, -1000, 8000, -8000, 32000, -32000} {
			got := c.decode(c.encode(s))
			d := int(got) - int(s)
			if d < 0 {
				d = -d
			}
			lim := int(s) / 16
			if lim < 0 {
				lim = -lim
			}
			if lim < 20 {
				lim = 20
			}
			if d > lim {
				t.Errorf("%s: %d -> %d", c.name, s, got)
			}
		}
	}
	// Reference values from ITU-T G.711.
	if ulawEncode(0) != 0xff || alawEncode(0) != 0xd5 {
		t.Errorf("silence: ulaw %#x alaw %#x", ulawEncode(0), alawEncode(0))
	}
	if ulawDecode(0x00) != -32124 || ulawDecode(0x80) != 32124 {
		t.Errorf("ulaw extremes %d %d", ulawDecode(0x00), ulawDecode(0x80))
	}
	if alawDecode(0xd5) != 8 || alawDecode(0x2a) != -32256 {
		t.Errorf("alaw %d %d", alawDecode(0xd5), alawDecode(0x2a))
	}
}
