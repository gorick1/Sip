package door

// G.711 µ-law and A-law, the codecs desk phones and the doorbell's audio
// backchannel use. Samples are 16-bit signed linear PCM at 8 kHz.

const ulawBias = 0x84

func ulawEncode(s int16) byte {
	v := int(s)
	sign := 0
	if v < 0 {
		v = -v
		sign = 0x80
	}
	if v > 32635 {
		v = 32635
	}
	v += ulawBias
	exp := 7
	for mask := 0x4000; v&mask == 0 && exp > 0; mask >>= 1 {
		exp--
	}
	mant := (v >> (exp + 3)) & 0x0f
	return ^byte(sign | exp<<4 | mant)
}

func ulawDecode(u byte) int16 {
	u = ^u
	sign := u & 0x80
	exp := int(u>>4) & 0x07
	mant := int(u & 0x0f)
	v := ((mant << 3) + ulawBias) << exp
	v -= ulawBias
	if sign != 0 {
		return int16(-v)
	}
	return int16(v)
}

func alawEncode(s int16) byte {
	v := int(s)
	sign := 0x80
	if v < 0 {
		v = -v - 1
		sign = 0
	}
	if v > 32767 {
		v = 32767
	}
	var out int
	if v < 256 {
		out = v >> 4
	} else {
		exp := 1
		for t := v >> 8; t > 1 && exp < 7; t >>= 1 {
			exp++
		}
		out = exp<<4 | (v>>(exp+3))&0x0f
	}
	return byte(out|sign) ^ 0x55
}

func alawDecode(a byte) int16 {
	a ^= 0x55
	sign := a & 0x80
	exp := int(a>>4) & 0x07
	mant := int(a & 0x0f)
	var v int
	if exp == 0 {
		v = mant<<4 + 8
	} else {
		v = (mant<<4 + 0x108) << (exp - 1)
	}
	if sign != 0 {
		return int16(v)
	}
	return int16(-v)
}

// codec converts between 8 kHz linear PCM and one G.711 flavour.
type codec struct {
	name   string // PCMU or PCMA
	encode func(int16) byte
	decode func(byte) int16
}

var codecs = map[string]codec{
	"PCMU": {"PCMU", ulawEncode, ulawDecode},
	"PCMA": {"PCMA", alawEncode, alawDecode},
}

// static payload types for G.711 when the SDP omits rtpmap
var staticPT = map[int]string{0: "PCMU", 8: "PCMA"}
