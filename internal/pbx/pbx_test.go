package pbx

import "testing"

func TestTransportsChanged(t *testing.T) {
	base := "; x\n\n[sipdeck-udp]\ntype=transport\nprotocol=udp\nbind=0.0.0.0:5060\n\n[100]\ntype=endpoint\ncallerid=A\n"
	if transportsChanged(base, base+"\n") {
		t.Fatal("identical transports flagged")
	}
	if transportsChanged(base, base[:len(base)-2]+"B\n") {
		t.Fatal("endpoint change flagged as transport change")
	}
	if !transportsChanged(base, "; x\n\n[sipdeck-udp]\ntype=transport\nprotocol=udp\nbind=0.0.0.0:5070\n") {
		t.Fatal("port change not detected")
	}
	if transportsChanged(base, base+"\n[sipdeck-tls]\ntype=transport\nprotocol=tls\n") {
		t.Fatal("added transport should only need a reload")
	}
	if !transportsChanged(base+"\n[sipdeck-tls]\ntype=transport\nprotocol=tls\n", base) {
		t.Fatal("removed transport not detected")
	}
}
