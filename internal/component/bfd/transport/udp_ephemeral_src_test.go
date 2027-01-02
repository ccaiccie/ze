package transport

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/ze-software/ze/internal/component/bfd/api"
)

func TestUDPEphemeralSourcePortPerSession(t *testing.T) {
	probe, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenUDP probe: %v", err)
	}
	defer func() { _ = probe.Close() }()
	probeAddr, ok := probe.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("probe.LocalAddr() is %T, want *net.UDPAddr", probe.LocalAddr())
	}

	u := &UDP{
		Bind: netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), 0),
		Mode: api.SingleHop,
	}
	if err := u.Start(); err != nil {
		t.Fatalf("u.Start: %v", err)
	}
	defer func() {
		if err := u.Stop(); err != nil {
			t.Errorf("u.Stop: %v", err)
		}
	}()

	c1a, err := u.txConnFor(101)
	if err != nil {
		t.Fatalf("txConnFor(101) first: %v", err)
	}
	c1b, err := u.txConnFor(101)
	if err != nil {
		t.Fatalf("txConnFor(101) second: %v", err)
	}
	if c1a != c1b {
		t.Fatal("txConnFor(101) did not reuse the same TX socket")
	}

	a1, ok := c1a.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("c1a.LocalAddr() is %T, want *net.UDPAddr", c1a.LocalAddr())
	}
	p1 := uint16(a1.Port) //nolint:gosec // bound UDP port fits uint16
	if p1 < udpSrcPortMin || p1 > udpSrcPortMax {
		t.Fatalf("session 101 port %d outside [%d, %d]", p1, udpSrcPortMin, udpSrcPortMax)
	}

	if _, err := c1a.WriteToUDP([]byte("bfd-test"), probeAddr); err != nil {
		t.Fatalf("WriteToUDP: %v", err)
	}
	if err := probe.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	buf := make([]byte, 32)
	_, from, err := probe.ReadFromUDPAddrPort(buf)
	if err != nil {
		t.Fatalf("ReadFromUDPAddrPort: %v", err)
	}
	if from.Port() != p1 {
		t.Fatalf("wire source port = %d, want %d", from.Port(), p1)
	}

	c2, err := u.txConnFor(202)
	if err != nil {
		t.Fatalf("txConnFor(202): %v", err)
	}
	a2, ok := c2.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("c2.LocalAddr() is %T, want *net.UDPAddr", c2.LocalAddr())
	}
	p2 := uint16(a2.Port) //nolint:gosec // bound UDP port fits uint16
	if p2 < udpSrcPortMin || p2 > udpSrcPortMax {
		t.Fatalf("session 202 port %d outside [%d, %d]", p2, udpSrcPortMin, udpSrcPortMax)
	}
	if p2 == p1 {
		t.Fatalf("distinct sessions 101 and 202 shared source port %d", p2)
	}

	u.CloseSession(101)
	globalTxPorts.mu.Lock()
	_, stillUsed := globalTxPorts.used[p1]
	globalTxPorts.mu.Unlock()
	if stillUsed {
		t.Fatalf("port %d still marked used after CloseSession", p1)
	}
}
