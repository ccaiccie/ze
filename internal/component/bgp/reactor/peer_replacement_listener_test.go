// Design: docs/architecture/behavior/peer-lifecycle.md -- a connection on a dedicated custom-port listener during peer replacement
// Related: peer_replacement.go -- replacementForListenerInInstanceLocked, awaitPeerReplacementBy
// Related: peer_replacement_test.go -- replacementTestConn, removalProbe, requireHolds, requireRejected

package reactor

import (
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const listenerReplacementPeer = "198.51.100.1"

func newListenerReplacementConn(t *testing.T, listenerAddr string, port int, remote string) *replacementTestConn {
	t.Helper()
	near, far := net.Pipe()
	t.Cleanup(func() { _ = far.Close() })
	return &replacementTestConn{
		Conn:   near,
		local:  netip.MustParseAddrPort(net.JoinHostPort(listenerAddr, strconv.Itoa(port))),
		remote: netip.MustParseAddrPort(remote),
	}
}

func routeListenerTestConn(r *Reactor, conn net.Conn, listenerAddr netip.Addr, port int) <-chan struct{} {
	routed := make(chan struct{})
	go func() {
		defer close(routed)
		r.handleListenerConnection(conn, listenerAddr, port)
	}()
	return routed
}

func waitingInboundFor(r *Reactor, addr string) uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	replacement := r.replacementForLocked(netip.MustParseAddr(addr))
	if replacement == nil {
		return 0
	}
	return replacement.newest
}

func requireListenerHeldOrClosed(t *testing.T, r *Reactor, conn *replacementTestConn, addr string) {
	t.Helper()
	require.Eventually(t, func() bool {
		if conn.closed.Load() {
			return true
		}
		return waitingInboundFor(r, addr) != 0
	}, replacementTestWait, time.Millisecond, "the connection was neither held nor closed")
}

func soleClaimantTestPeer(addr string, listenPort uint16, md5Key string) *PeerSettings {
	ps := NewPeerSettings(netip.MustParseAddr(addr), 65000, 65001, 0xC00002FE)
	ps.Name = "chaos-peer-" + addr
	ps.LocalAddress = netip.MustParseAddr("127.0.0.1")
	ps.LocalPort = listenPort
	ps.Connection = ConnectionPassive
	ps.MD5Key = md5Key
	return ps
}

func reconcileReplacedPeer(t *testing.T, settings, next []*PeerSettings, probe func(r *Reactor)) *Reactor {
	t.Helper()
	r := New(&Config{})
	endIdleTimesAtCleanup(t, r)
	for _, s := range settings {
		require.NoError(t, r.AddPeer(s))
	}
	ran := false
	setRemovalProbe(r, func() {
		ran = true
		probe(r)
	})
	adapter := &reactorAPIAdapter{r: r}
	require.NoError(t, adapter.reconcilePeersJournaled(next, Globals{}, dynamicGroupsNotRead, "test", &testJournal{}))
	require.True(t, ran, "nothing ran between the removal and the addition, so this test proves nothing")
	return r
}

// TestInboundDuringSoleClaimantReplacementReachesTheNewPeer checks that a
// connection from a different source IP arriving on a non-default dedicated
// listening socket waits when that socket's sole passive claimant is being
// replaced, and reaches the new peer after replacement finishes.
//
// VALIDATES: serveListenerConnectionInInstance and replacementForListenerInInstanceLocked
// wait for the sole claimant replacement even when remote source IP != peer address.
// PREVENTS: a simulated or proxied neighbor dialing a peer's dedicated custom port
// during startup rebuild from being refused with Cease / Connection Rejected.
func TestInboundDuringSoleClaimantReplacementReachesTheNewPeer(t *testing.T) {
	const customPort = 4880
	initial := soleClaimantTestPeer(listenerReplacementPeer, customPort, "")
	updated := soleClaimantTestPeer(listenerReplacementPeer, customPort, "")
	updated.ReceiveHoldTime = 30 * time.Second

	conn := newListenerReplacementConn(t, "127.0.0.1", customPort, "127.0.0.1:50000")
	var routed <-chan struct{}
	r := reconcileReplacedPeer(t, []*PeerSettings{initial}, []*PeerSettings{updated}, func(r *Reactor) {
		routed = routeListenerTestConn(r, conn, netip.MustParseAddr("127.0.0.1"), customPort)
		requireListenerHeldOrClosed(t, r, conn, listenerReplacementPeer)
	})

	requireRouted(t, routed)
	requireHolds(t, peerAt(t, r, listenerReplacementPeer), conn)
}

// TestInboundDuringSoleClaimantReplacementRefusedWhenKeyed checks that a
// connection from another source IP on a dedicated custom port is refused
// immediately when the leaving sole claimant had a TCP-MD5 password.
//
// VALIDATES: passwordCoversSource gate on replacementForListenerInInstanceLocked.
// PREVENTS: holding an unverified connection from another address while a keyed
// peer is replaced.
func TestInboundDuringSoleClaimantReplacementRefusedWhenKeyed(t *testing.T) {
	const customPort = 4881
	initial := soleClaimantTestPeer(listenerReplacementPeer, customPort, "secret")
	updated := soleClaimantTestPeer(listenerReplacementPeer, customPort, "secret")
	updated.ReceiveHoldTime = 30 * time.Second

	conn := newListenerReplacementConn(t, "127.0.0.1", customPort, "127.0.0.1:50000")
	var routed <-chan struct{}
	reconcileReplacedPeer(t, []*PeerSettings{initial}, []*PeerSettings{updated}, func(r *Reactor) {
		routed = routeListenerTestConn(r, conn, netip.MustParseAddr("127.0.0.1"), customPort)
		requireRouted(t, routed)
	})

	requireRejected(t, conn)
}

// TestInboundDuringSoleClaimantReplacementRefusedWhenSharedOrDefaultPort checks
// that a connection from an unrelated source IP is refused immediately during
// replacement when the socket is shared with another peer or is the default BGP
// port (179).
//
// VALIDATES: shared-socket and DefaultBGPPort exclusions in replacementForListenerInInstanceLocked.
// PREVENTS: attributing an unrelated connection on port 179 or a multi-peer
// socket to one peer undergoing replacement.
func TestInboundDuringSoleClaimantReplacementRefusedWhenSharedOrDefaultPort(t *testing.T) {
	cases := []struct {
		name  string
		port  int
		peers func() (initial []*PeerSettings, updated []*PeerSettings)
	}{
		{
			name: "shared custom port with active sibling",
			port: 4882,
			peers: func() ([]*PeerSettings, []*PeerSettings) {
				p1 := soleClaimantTestPeer(listenerReplacementPeer, 4882, "")
				p2 := soleClaimantTestPeer("198.51.100.2", 4882, "")
				u1 := soleClaimantTestPeer(listenerReplacementPeer, 4882, "")
				u1.ReceiveHoldTime = 30 * time.Second
				return []*PeerSettings{p1, p2}, []*PeerSettings{u1, p2}
			},
		},
		{
			name: "shared custom port with two peers both replaced",
			port: 4883,
			peers: func() ([]*PeerSettings, []*PeerSettings) {
				p1 := soleClaimantTestPeer(listenerReplacementPeer, 4883, "")
				p2 := soleClaimantTestPeer("198.51.100.2", 4883, "")
				u1 := soleClaimantTestPeer(listenerReplacementPeer, 4883, "")
				u1.ReceiveHoldTime = 30 * time.Second
				u2 := soleClaimantTestPeer("198.51.100.2", 4883, "")
				u2.ReceiveHoldTime = 30 * time.Second
				return []*PeerSettings{p1, p2}, []*PeerSettings{u1, u2}
			},
		},
		{
			name: "default BGP port 179",
			port: DefaultBGPPort,
			peers: func() ([]*PeerSettings, []*PeerSettings) {
				p1 := soleClaimantTestPeer(listenerReplacementPeer, DefaultBGPPort, "")
				u1 := soleClaimantTestPeer(listenerReplacementPeer, DefaultBGPPort, "")
				u1.ReceiveHoldTime = 30 * time.Second
				return []*PeerSettings{p1}, []*PeerSettings{u1}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			initial, updated := tc.peers()
			conn := newListenerReplacementConn(t, "127.0.0.1", tc.port, "127.0.0.1:50000")
			var routed <-chan struct{}
			reconcileReplacedPeer(t, initial, updated, func(r *Reactor) {
				routed = routeListenerTestConn(r, conn, netip.MustParseAddr("127.0.0.1"), tc.port)
				requireRouted(t, routed)
			})

			requireRejected(t, conn)
		})
	}
}
