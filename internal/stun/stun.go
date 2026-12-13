// Package stun asks a STUN server which internet address this house's
// traffic comes from, so SipDeck can tell phone companies where to send a
// call's sound (RFC 5389, a single Binding request over UDP, IPv4 only).
package stun

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

const magicCookie = 0x2112A442

// Servers are tried in order. Telnyx's own comes first: it is the company
// most SipDeck lines use, so no other outside party learns about the house.
var Servers = []string{"stun.telnyx.com:3478", "stun.l.google.com:19302"}

// PublicAddr returns the first public IPv4 address any server reports.
func PublicAddr(ctx context.Context, servers []string) (netip.Addr, error) {
	var errs []error
	for _, s := range servers {
		a, err := ask(ctx, s)
		if err == nil {
			return a, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", s, err))
	}
	return netip.Addr{}, errors.Join(errs...)
}

func ask(ctx context.Context, server string) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "udp4", server)
	if err != nil {
		return netip.Addr{}, err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	req := make([]byte, 20)
	binary.BigEndian.PutUint16(req[0:], 0x0001) // Binding request
	binary.BigEndian.PutUint32(req[4:], magicCookie)
	if _, err := rand.Read(req[8:20]); err != nil {
		return netip.Addr{}, err
	}
	buf := make([]byte, 1500)
	for try := 0; try < 2; try++ { // UDP: send twice if the first is lost
		if _, err := c.Write(req); err != nil {
			return netip.Addr{}, err
		}
		_ = c.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
		n, err := c.Read(buf)
		if err != nil {
			if ctx.Err() != nil {
				return netip.Addr{}, ctx.Err()
			}
			continue
		}
		return Parse(buf[:n], req[8:20])
	}
	return netip.Addr{}, errors.New("no answer")
}

// Parse reads the mapped address out of a Binding success response whose
// transaction ID is txid. The address must be public: a private or odd one
// means a broken or hostile answer.
func Parse(b, txid []byte) (netip.Addr, error) {
	if len(b) < 20 || binary.BigEndian.Uint16(b[0:]) != 0x0101 || binary.BigEndian.Uint32(b[4:]) != magicCookie {
		return netip.Addr{}, errors.New("not a STUN success answer")
	}
	if string(b[8:20]) != string(txid) {
		return netip.Addr{}, errors.New("answer to a different question")
	}
	size := int(binary.BigEndian.Uint16(b[2:]))
	if 20+size > len(b) {
		return netip.Addr{}, errors.New("short answer")
	}
	attrs := b[20 : 20+size]
	var found netip.Addr
	for len(attrs) >= 4 {
		t, l := binary.BigEndian.Uint16(attrs[0:]), int(binary.BigEndian.Uint16(attrs[2:]))
		if 4+l > len(attrs) {
			break
		}
		v := attrs[4 : 4+l]
		if (t == 0x0020 || t == 0x0001) && l >= 8 && v[1] == 0x01 { // XOR-MAPPED / MAPPED, IPv4
			var ip [4]byte
			copy(ip[:], v[4:8])
			if t == 0x0020 {
				binary.BigEndian.PutUint32(ip[:], binary.BigEndian.Uint32(ip[:])^magicCookie)
			}
			a := netip.AddrFrom4(ip)
			if t == 0x0020 || !found.IsValid() {
				found = a
			}
		}
		attrs = attrs[4+(l+3)&^3:]
	}
	if !found.IsValid() {
		return netip.Addr{}, errors.New("answer has no address")
	}
	if !Public(found) {
		return netip.Addr{}, fmt.Errorf("answer gave a non-public address %s", found)
	}
	return found, nil
}

// Public reports whether a is a usable internet address.
func Public(a netip.Addr) bool {
	return a.Is4() && a.IsGlobalUnicast() && !a.IsPrivate() &&
		!netip.MustParsePrefix("100.64.0.0/10").Contains(a) // carrier NAT: not reachable either
}
