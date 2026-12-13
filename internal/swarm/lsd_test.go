package swarm

import "testing"

func TestLSDPacketRoundTrip(t *testing.T) {
	const ih = "0123456789abcdef0123456789abcdef01234567"
	pkt := buildLSDPacket(6881, ih, "deadbeef01020304")
	port, gotIH, cookie, ok := parseLSDPacket(pkt)
	if !ok {
		t.Fatal("expected valid BEP-14 packet to parse")
	}
	if port != 6881 || gotIH != ih || cookie != "deadbeef01020304" {
		t.Fatalf("parsed (%d, %q, %q), want (6881, %q, deadbeef01020304)", port, gotIH, cookie, ih)
	}

	if _, _, _, ok := parseLSDPacket([]byte("GET / HTTP/1.1\r\n\r\n")); ok {
		t.Fatal("non-BT-SEARCH packet should be rejected")
	}
}
