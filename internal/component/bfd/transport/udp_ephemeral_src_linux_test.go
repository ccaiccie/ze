//go:build linux

package transport

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/ze-software/ze/internal/component/bfd/api"
)

func TestUDPSendEphemeralSourcePortWireLinux(t *testing.T) {
	probe, probePort := newSourceProbe(t)
	u := sourceSender(t, probePort, api.SingleHop)

	sendAndReadPort := func(sessionID uint32) uint16 {
		t.Helper()
		out := Outbound{
			To:        netip.MustParseAddr("127.0.0.1"),
			Mode:      api.SingleHop,
			SessionID: sessionID,
			Bytes:     make([]byte, 24),
		}
		if err := u.Send(out); err != nil {
			t.Fatalf("Send(session %d): %v", sessionID, err)
		}
		if err := probe.conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatalf("SetReadDeadline: %v", err)
		}
		buf := make([]byte, 64)
		_, from, err := probe.conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			t.Fatalf("probe read: %v", err)
		}
		p := from.Port()
		if p < udpSrcPortMin || p > udpSrcPortMax {
			t.Fatalf("wire source port %d outside [%d, %d]", p, udpSrcPortMin, udpSrcPortMax)
		}
		return p
	}

	p1a := sendAndReadPort(11)
	p1b := sendAndReadPort(11)
	if p1a != p1b {
		t.Fatalf("session 11 changed source port %d -> %d", p1a, p1b)
	}
	p2 := sendAndReadPort(22)
	if p2 == p1a {
		t.Fatalf("sessions 11 and 22 shared source port %d", p2)
	}
}

var _ = net.IPv4zero
