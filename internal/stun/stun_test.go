package stun

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func answer(txid []byte, typ uint16, ip [4]byte) []byte {
	v := make([]byte, 8)
	v[1] = 0x01
	binary.BigEndian.PutUint16(v[2:], 5060^0x2112)
	if typ == 0x0020 {
		binary.BigEndian.PutUint32(v[4:], binary.BigEndian.Uint32(ip[:])^magicCookie)
	} else {
		copy(v[4:], ip[:])
	}
	b := make([]byte, 20, 32)
	binary.BigEndian.PutUint16(b[0:], 0x0101)
	binary.BigEndian.PutUint16(b[2:], 12)
	binary.BigEndian.PutUint32(b[4:], magicCookie)
	copy(b[8:], txid)
	attr := make([]byte, 4)
	binary.BigEndian.PutUint16(attr[0:], typ)
	binary.BigEndian.PutUint16(attr[2:], 8)
	return append(append(b, attr...), v...)
}

func TestParse(t *testing.T) {
	tx := []byte("abcdefghijkl")
	a, err := Parse(answer(tx, 0x0020, [4]byte{73, 14, 2, 200}), tx)
	if err != nil || a != netip.MustParseAddr("73.14.2.200") {
		t.Fatalf("XOR-MAPPED: got %v %v", a, err)
	}
	a, err = Parse(answer(tx, 0x0001, [4]byte{73, 14, 2, 201}), tx)
	if err != nil || a != netip.MustParseAddr("73.14.2.201") {
		t.Fatalf("MAPPED: got %v %v", a, err)
	}
	if _, err := Parse(answer(tx, 0x0020, [4]byte{192, 168, 1, 5}), tx); err == nil {
		t.Fatal("a private address was accepted")
	}
	if _, err := Parse(answer(tx, 0x0020, [4]byte{100, 70, 1, 5}), tx); err == nil {
		t.Fatal("a carrier-NAT address was accepted")
	}
	if _, err := Parse(answer([]byte("zzzzzzzzzzzz"), 0x0020, [4]byte{73, 14, 2, 200}), tx); err == nil {
		t.Fatal("an answer to another question was accepted")
	}
	if _, err := Parse([]byte{1, 1, 0, 0}, tx); err == nil {
		t.Fatal("a short packet was accepted")
	}
}
