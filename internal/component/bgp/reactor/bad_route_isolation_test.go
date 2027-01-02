// Design: docs/architecture/bgp/README.md -- forward worker, selected output, and receive validation isolation.
// Design: docs/architecture/update-building.md -- batch error isolation and selected route receipts.
// Design: docs/architecture/forward-congestion-pool.md -- forward worker batch ordering and hold.
package reactor

import (
	"bytes"
	"context"
	"encoding/hex"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ze-software/ze/internal/component/bgp/fsm"
	"github.com/ze-software/ze/internal/component/bgp/message"
	bgptypes "github.com/ze-software/ze/internal/component/bgp/types"
	"github.com/ze-software/ze/internal/component/bgp/wireu"
	"github.com/ze-software/ze/internal/component/plugin"
	routepolicy "github.com/ze-software/ze/internal/component/policy"
	"github.com/ze-software/ze/internal/core/badpacket"
	"github.com/ze-software/ze/internal/core/bgp/attribute"
	"github.com/ze-software/ze/internal/core/bgp/capability"
	"github.com/ze-software/ze/internal/core/bgp/msgtype"
	"github.com/ze-software/ze/internal/core/bgp/nlri/nlrisplit"
	"github.com/ze-software/ze/internal/core/bgp/nlri/nlritype"
	"github.com/ze-software/ze/internal/core/family"
	"github.com/ze-software/ze/internal/core/report"
	"github.com/ze-software/ze/pkg/plugin/rpc"
)

const (
	isolationSiblingPrefixStr  = "10.0.1.0/24"
	isolationSelectedPrefixStr = "198.18.7.0/24"
	isolationSiblingNextHopStr = "192.0.2.2"
	isolationSelectedSrcFirst  = "192.0.2.78"
	isolationSelectedSrcSecond = "192.0.2.79"
	isolationModeControl       = "control"
	isolationModeBad           = "bad"
	isolationMsgSiblingWire    = "10.0.1.0/24 must be announced on the destination socket"
	isolationMsgSelectedWire   = "198.18.7.0/24 must be announced on the socket"
)

type badRouteIsolationCase struct {
	name          string
	fam           family.Family
	nextHop       []byte
	goodHex       string
	badHex        string
	noWithdrawBad bool
}

var badRouteIsolationCases = []badRouteIsolationCase{
	{
		name:    "evpn-type5-prefixlen33",
		fam:     family.Family{AFI: family.AFIL2VPN, SAFI: family.SAFIEVPN},
		nextHop: []byte{192, 0, 2, 1},
		goodHex: "0522" + "0000fc0000000008" + "0000000000000000000000000000" + "18" + "0a010200" + "00000000" + "000641",
		badHex:  "0522" + "0000fc0000000008" + "0000000000000000000000000000" + "21" + "0a010200" + "00000000" + "000641",
	},
	{
		name:    "vpn-short-suffix",
		fam:     family.Family{AFI: family.AFIIPv4, SAFI: family.SAFIVPN},
		nextHop: []byte{0, 0, 0, 0, 0, 0, 0, 0, 192, 0, 2, 1},
		goodHex: "70" + "000641" + "0000fc0000000008" + "0a0102",
		badHex:  "50" + "000641" + "0000fc00000000",
	},
	{
		name:          "vpn-no-bos",
		fam:           family.Family{AFI: family.AFIIPv4, SAFI: family.SAFIVPN},
		nextHop:       []byte{0, 0, 0, 0, 0, 0, 0, 0, 192, 0, 2, 1},
		goodHex:       "70" + "000641" + "0000fc0000000008" + "0a0102",
		badHex:        "70" + "000640" + "0000fc0000000008" + "0a0102",
		noWithdrawBad: true,
	},
	{
		name:    "vpls-len16",
		fam:     family.Family{AFI: family.AFIL2VPN, SAFI: family.SAFIVPLS},
		nextHop: []byte{192, 0, 2, 1},
		goodHex: "0011" + "0000fc0000000008" + "0001" + "0001" + "0008" + "000641",
		badHex:  "0010" + "0000fc0000000008" + "0001" + "0001" + "0008" + "0006",
	},
}

func decodeBadRouteHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

func badRouteAnnounceBody(fam family.Family, nextHop, nlriBytes []byte, asns ...uint32) []byte {
	value := make([]byte, 0, 5+len(nextHop)+len(nlriBytes))
	value = append(value, byte(uint16(fam.AFI)>>8), byte(uint16(fam.AFI)), byte(fam.SAFI), byte(len(nextHop)))
	value = append(value, nextHop...)
	value = append(value, 0x00)
	value = append(value, nlriBytes...)

	attrs := []byte{0x40, 0x01, 0x01, 0x00} // ORIGIN = IGP
	if len(asns) == 0 {
		attrs = append(attrs, 0x40, 0x02, 0x00) // AS_PATH (empty)
	} else {
		asLen := 2 + 4*len(asns)
		attrs = append(attrs, 0x40, 0x02, byte(asLen), byte(attribute.ASSequence), byte(len(asns)))
		for _, asn := range asns {
			attrs = append(attrs, byte(asn>>24), byte(asn>>16), byte(asn>>8), byte(asn))
		}
	}
	attrs = append(attrs, 0x80, byte(attribute.AttrMPReachNLRI), byte(len(value)))
	attrs = append(attrs, value...)
	return makeUpdateBody(nil, attrs, nil)
}

func badRouteWithdrawBody(fam family.Family, nlriBytes []byte) []byte {
	return makeUpdateBody(nil, mpUnreachAttrs(fam, nlriBytes), nil)
}

func ipv4UnicastAnnounceBody(nlri []byte, nextHop netip.Addr, asns ...uint32) []byte {
	attrs := []byte{0x40, 0x01, 0x01, 0x00} // ORIGIN = IGP
	if len(asns) == 0 {
		attrs = append(attrs, 0x40, 0x02, 0x00) // AS_PATH (empty)
	} else {
		asLen := 2 + 4*len(asns)
		attrs = append(attrs, 0x40, 0x02, byte(asLen), byte(attribute.ASSequence), byte(len(asns)))
		for _, asn := range asns {
			attrs = append(attrs, byte(asn>>24), byte(asn>>16), byte(asn>>8), byte(asn))
		}
	}
	nh := nextHop.As4()
	attrs = append(attrs, 0x40, 0x03, 0x04, nh[0], nh[1], nh[2], nh[3])
	return makeUpdateBody(nil, attrs, nlri)
}

func hasPrefixOnWire(t *testing.T, wireBytes []byte, withdrawn bool, target netip.Prefix) bool {
	t.Helper()
	for _, body := range updateBodies(t, wireBytes) {
		if slices.Contains(updatePrefixes(t, body, withdrawn), target) {
			return true
		}
	}
	return false
}

func newSecondForwardSourcePeer(t *testing.T, template *Peer) *Peer {
	t.Helper()
	ctx := template.sendCtx.Load()
	source := makeForwardSourcePeer(t, ctx, template.sendCtxID)
	settings := *source.Settings()
	settings.Address = netip.MustParseAddr("10.0.0.99")
	source.settings = &settings
	source.addrString = settings.Address.String()
	source.refreshForwardFacts()
	return source
}

func setupIsolationForwardBatch(t *testing.T, fam family.Family) (dst *Peer, conn *recordingConn, firstSource, secondSource *Peer, key fwdKey) {
	t.Helper()
	family.RegisterTestFamilies()
	dst, conn, firstSource = ownershipWriterPeer(t)
	dst.negotiated.Load().families[fam] = true
	dst.session.negotiated = forwardFixtureNegotiation(dst)
	secondSource = newSecondForwardSourcePeer(t, firstSource)
	key = fwdKey{peerAddr: dst.Settings().PeerKey()}
	return dst, conn, firstSource, secondSource, key
}

// TestForwardWorkerDeliversTheRouteAfterABadOne verifies P-1: an unkeyable route
// queued ahead of a healthy route in fwdBatchHandler never drops the sibling route.
//
// VALIDATES: AC-4 and AC-12 -- a bad EVPN, VPN, or VPLS route failing in
// fwdBatchHandler does not prevent a trailing IPv4 route from another source from
// leaving on the destination socket.
// PREVENTS: fwdBatchHandler aborting the whole batch on an item-scoped key failure.
func TestForwardWorkerDeliversTheRouteAfterABadOne(t *testing.T) {
	targetPrefix := netip.MustParsePrefix(isolationSiblingPrefixStr)
	secondBody := ipv4UnicastAnnounceBody([]byte{24, 10, 0, 1}, netip.MustParseAddr(isolationSiblingNextHopStr))

	for _, tc := range badRouteIsolationCases {
		for _, isBad := range []bool{false, true} {
			mode := isolationModeControl
			routeHex := tc.goodHex
			if isBad {
				mode = isolationModeBad
				routeHex = tc.badHex
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				dst, conn, firstSource, secondSource, key := setupIsolationForwardBatch(t, tc.fam)
				routeBytes := decodeBadRouteHex(t, routeHex)
				firstBody := badRouteAnnounceBody(tc.fam, tc.nextHop, routeBytes)

				firstItem := deliveryTestForwardItem(dst, dst.session, firstSource)
				firstItem.rawBodies = [][]byte{firstBody}
				firstItem.sourceMessageID = 1001

				secondItem := deliveryTestForwardItem(dst, dst.session, secondSource)
				secondItem.rawBodies = [][]byte{secondBody}
				secondItem.sourceMessageID = 1002

				fwdBatchHandler(key, []fwdItem{firstItem, secondItem})

				// Primary assertion FIRST: red before Phase 4 when isBad is true.
				require.True(t, hasPrefixOnWire(t, conn.written(), false, targetPrefix), isolationMsgSiblingWire)
				if isBad {
					assert.False(t, bytes.Contains(conn.written(), routeBytes),
						"bad route octets must not leave on the destination socket")
				} else {
					assert.True(t, bytes.Contains(conn.written(), routeBytes),
						"control route octets must leave on the destination socket")
				}
			})
		}
	}
}

// TestForwardWorkerDeliversTheWithdrawalAfterABadRoute verifies P-2: an unkeyable
// route queued ahead of a withdrawal in fwdBatchHandler never drops the withdrawal.
//
// VALIDATES: AC-4 and AC-12 -- a bad EVPN, VPN, or VPLS route failing in
// fwdBatchHandler does not block a trailing withdrawal for 10.0.1.0/24.
// PREVENTS: a destination retaining a dead route after a peer withdraws it behind a bad item.
func TestForwardWorkerDeliversTheWithdrawalAfterABadRoute(t *testing.T) {
	targetPrefix := netip.MustParsePrefix(isolationSiblingPrefixStr)
	announceBody := ipv4UnicastAnnounceBody([]byte{24, 10, 0, 1}, netip.MustParseAddr(isolationSiblingNextHopStr))
	withdrawBody := makeUpdateBody([]byte{24, 10, 0, 1}, nil, nil)

	for _, tc := range badRouteIsolationCases {
		for _, isBad := range []bool{false, true} {
			mode := isolationModeControl
			routeHex := tc.goodHex
			if isBad {
				mode = isolationModeBad
				routeHex = tc.badHex
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				dst, conn, firstSource, secondSource, key := setupIsolationForwardBatch(t, tc.fam)

				setupItem := deliveryTestForwardItem(dst, dst.session, secondSource)
				setupItem.rawBodies = [][]byte{announceBody}
				setupItem.sourceMessageID = 1000
				fwdBatchHandler(key, []fwdItem{setupItem})
				require.True(t, hasPrefixOnWire(t, conn.written(), false, targetPrefix),
					"setup must announce 10.0.1.0/24 on the socket")
				conn.reset()

				routeBytes := decodeBadRouteHex(t, routeHex)
				firstItem := deliveryTestForwardItem(dst, dst.session, firstSource)
				firstItem.rawBodies = [][]byte{badRouteAnnounceBody(tc.fam, tc.nextHop, routeBytes)}
				firstItem.sourceMessageID = 1001

				secondItem := deliveryTestForwardItem(dst, dst.session, secondSource)
				secondItem.rawBodies = [][]byte{withdrawBody}
				secondItem.sourceMessageID = 1002

				fwdBatchHandler(key, []fwdItem{firstItem, secondItem})

				// Primary assertion FIRST: red before Phase 4 when isBad is true.
				require.True(t, hasPrefixOnWire(t, conn.written(), true, targetPrefix),
					"10.0.1.0/24 withdrawal must be written on the destination socket")
			})
		}
	}
}

// TestForwardWorkerKeepsTheDestinationWhenTheSourceOfABadRouteEnds verifies P-3:
// when the source of a queued bad route leaves Established, writeEndedWithdrawals
// must not tear down the destination session or drop trailing routes.
//
// VALIDATES: AC-6 and AC-12 -- destination session stays Established and delivers
// trailing 10.0.1.0/24 even when an ended source's queued item is unkeyable.
// PREVENTS: writeEndedWithdrawals retiring the destination session on errPrefixKey.
func TestForwardWorkerKeepsTheDestinationWhenTheSourceOfABadRouteEnds(t *testing.T) {
	targetPrefix := netip.MustParsePrefix(isolationSiblingPrefixStr)
	secondBody := ipv4UnicastAnnounceBody([]byte{24, 10, 0, 1}, netip.MustParseAddr(isolationSiblingNextHopStr))

	for _, tc := range badRouteIsolationCases {
		for _, isBad := range []bool{false, true} {
			mode := isolationModeControl
			routeHex := tc.goodHex
			if isBad {
				mode = isolationModeBad
				routeHex = tc.badHex
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				dst, conn, firstSource, secondSource, key := setupIsolationForwardBatch(t, tc.fam)
				routeBytes := decodeBadRouteHex(t, routeHex)

				firstItem := deliveryTestForwardItem(dst, dst.session, firstSource)
				firstItem.rawBodies = [][]byte{badRouteAnnounceBody(tc.fam, tc.nextHop, routeBytes)}
				firstItem.sourceMessageID = 1001

				secondItem := deliveryTestForwardItem(dst, dst.session, secondSource)
				secondItem.rawBodies = [][]byte{secondBody}
				secondItem.sourceMessageID = 1002

				firstSource.setState(PeerStateConnecting)
				fwdBatchHandler(key, []fwdItem{firstItem, secondItem})

				// Primary assertion FIRST: red before Phase 4 when isBad is true.
				require.False(t, dst.session.writerRetired.Load(),
					"destination writer must not retire when ended source item is unkeyable")
				require.True(t, hasPrefixOnWire(t, conn.written(), false, targetPrefix), isolationMsgSiblingWire)
			})
		}
	}
}

func makeSelectedBadRoute(t *testing.T, f *selectedWriterFixture, tc badRouteIsolationCase, rev uint64) rpc.SelectedRoute {
	t.Helper()
	route := f.route(t, rev, isolationSelectedSrcFirst, 0, false)
	badBytes := decodeBadRouteHex(t, tc.badHex)
	famStr := tc.fam.String()
	route.Family = famStr
	route.KeyNLRI = badBytes
	route.Route.Family = famStr
	route.Route.NLRI = badBytes
	return route
}

func makeSelectedControlRoute(t *testing.T, f *selectedWriterFixture, rev uint64) rpc.SelectedRoute {
	t.Helper()
	route := f.route(t, rev, isolationSelectedSrcFirst, 0, false)
	key := []byte{24, 198, 18, 8}
	route.KeyNLRI = key
	route.Route.NLRI = key
	return route
}

// TestSelectRoutesDeliversTheRouteAfterABadOne verifies P-4: a permanently
// failing first route in SelectRoutes settles without aborting sibling routes.
//
// VALIDATES: AC-9 and AC-12 -- SelectRoutes writes 198.18.7.0/24 even when an
// unkeyable route precedes it in the same batch.
// PREVENTS: SelectRoutes returning a whole-batch error and dropping later routes.
func TestSelectRoutesDeliversTheRouteAfterABadOne(t *testing.T) {
	family.RegisterTestFamilies()
	siblingPrefix := netip.MustParsePrefix(isolationSelectedPrefixStr)

	t.Run(isolationModeControl, func(t *testing.T) {
		f := newSelectedWriterFixture(t, false)
		first := makeSelectedControlRoute(t, f, 1)
		second := f.route(t, 1, isolationSelectedSrcSecond, 0, false)

		f.mu.Lock()
		f.cut = 1
		f.current[string(first.KeyNLRI)] = 1
		f.current[string(second.KeyNLRI)] = 1
		f.mu.Unlock()

		batch, err := plugin.NewSelectedBatch(rpc.SelectRoutesInput{
			Destination:        f.peer.addrString,
			DestinationSession: f.peer.session.initialReplay.Load(),
			Routes:             []rpc.SelectedRoute{first, second},
		})
		require.NoError(t, err)

		output, callErr := f.api.SelectRoutes(t.Context(), batch, f.owner)
		require.True(t, hasPrefixOnWire(t, f.conn.written(), false, siblingPrefix), isolationMsgSelectedWire)
		require.NoError(t, callErr)
		require.Len(t, output.Results, 2)
		assert.Equal(t, rpc.SelectedWritten, output.Results[1].Outcome)
	})

	for _, tc := range badRouteIsolationCases {
		t.Run(isolationModeBad+"/"+tc.name, func(t *testing.T) {
			f := newSelectedWriterFixture(t, false)
			first := makeSelectedBadRoute(t, f, tc, 1)
			second := f.route(t, 1, isolationSelectedSrcSecond, 0, false)

			f.mu.Lock()
			f.cut = 1
			f.current[string(first.KeyNLRI)] = 1
			f.current[string(second.KeyNLRI)] = 1
			f.mu.Unlock()

			batch, err := plugin.NewSelectedBatch(rpc.SelectRoutesInput{
				Destination:        f.peer.addrString,
				DestinationSession: f.peer.session.initialReplay.Load(),
				Routes:             []rpc.SelectedRoute{first, second},
			})
			require.NoError(t, err)

			output, callErr := f.api.SelectRoutes(t.Context(), batch, f.owner)
			// Primary assertion FIRST: red before Phase 4.
			require.True(t, hasPrefixOnWire(t, f.conn.written(), false, siblingPrefix), isolationMsgSelectedWire)
			require.NoError(t, callErr)
			require.Len(t, output.Results, 2)
			assert.Equal(t, rpc.SelectedWritten, output.Results[1].Outcome)
		})
	}
}

// TestSelectRoutesDeliversTheWithdrawalAfterABadRoute verifies P-5: a permanently
// failing first route in SelectRoutes settles without aborting a sibling withdrawal.
//
// VALIDATES: AC-9 and AC-12 -- SelectRoutes withdraws 198.18.7.0/24 even when an
// unkeyable route precedes it in the same batch.
// PREVENTS: SelectRoutes aborting a batch withdrawal behind a failing route.
func TestSelectRoutesDeliversTheWithdrawalAfterABadRoute(t *testing.T) {
	family.RegisterTestFamilies()
	siblingPrefix := netip.MustParsePrefix(isolationSelectedPrefixStr)

	run := func(t *testing.T, makeFirst func(f *selectedWriterFixture) rpc.SelectedRoute) {
		f := newSelectedWriterFixture(t, false)
		setupRoute := f.route(t, 1, isolationSelectedSrcSecond, 0, false)
		setupOut, err := f.send(t, t.Context(), setupRoute)
		require.NoError(t, err)
		require.Len(t, setupOut.Results, 1)
		require.Equal(t, rpc.SelectedWritten, setupOut.Results[0].Outcome)
		require.True(t, hasPrefixOnWire(t, f.conn.written(), false, siblingPrefix), isolationMsgSelectedWire)
		f.conn.reset()

		first := makeFirst(f)
		absent := rpc.SelectedRoute{
			Family:   setupRoute.Family,
			KeyNLRI:  setupRoute.KeyNLRI,
			Revision: 2,
			Kind:     rpc.SelectedRouteAbsent,
		}

		f.mu.Lock()
		f.cut = 2
		f.current[string(first.KeyNLRI)] = 2
		delete(f.current, string(absent.KeyNLRI))
		f.mu.Unlock()

		batch, err := plugin.NewSelectedBatch(rpc.SelectRoutesInput{
			Destination:        f.peer.addrString,
			DestinationSession: f.peer.session.initialReplay.Load(),
			Routes:             []rpc.SelectedRoute{first, absent},
		})
		require.NoError(t, err)

		output, callErr := f.api.SelectRoutes(t.Context(), batch, f.owner)
		// Primary assertion FIRST: red before Phase 4 when first is bad.
		require.True(t, hasPrefixOnWire(t, f.conn.written(), true, siblingPrefix),
			"198.18.7.0/24 withdrawal must be written on the socket")
		require.NoError(t, callErr)
		require.Len(t, output.Results, 2)
		assert.Equal(t, rpc.SelectedAbsent, output.Results[1].Outcome)
	}

	t.Run(isolationModeControl, func(t *testing.T) {
		run(t, func(f *selectedWriterFixture) rpc.SelectedRoute {
			return makeSelectedControlRoute(t, f, 2)
		})
	})

	for _, tc := range badRouteIsolationCases {
		t.Run(isolationModeBad+"/"+tc.name, func(t *testing.T) {
			run(t, func(f *selectedWriterFixture) rpc.SelectedRoute {
				return makeSelectedBadRoute(t, f, tc, 2)
			})
		})
	}
}

// TestSessionRefusesARouteThatHasNoKey verifies P-6: ingress RFC 7606 validation
// must reject every unkeyable route (announce and withdraw, preserving RFC 8277
// Section 2.4 withdrawals) with session reset.
//
// VALIDATES: AC-1, AC-2, and AC-12 -- enforceRFC7606 returns an error with
// RFC7606ActionSessionReset on every unkeyable route while accepting controls.
// PREVENTS: unkeyable routes entering the RIB or forward workers from the wire.
func TestSessionRefusesARouteThatHasNoKey(t *testing.T) {
	family.RegisterTestFamilies()
	registerEVPNRecognizer(t)
	s := nlriTypeTestSession()

	for _, tc := range badRouteIsolationCases {
		goodBytes := decodeBadRouteHex(t, tc.goodHex)
		badBytes := decodeBadRouteHex(t, tc.badHex)

		for _, withdraw := range []bool{false, true} {
			dir := "announce"
			if withdraw {
				dir = "withdraw"
			}
			t.Run(tc.name+"/control/"+dir, func(t *testing.T) {
				var body []byte
				if withdraw {
					body = badRouteWithdrawBody(tc.fam, goodBytes)
				} else {
					body = badRouteAnnounceBody(tc.fam, tc.nextHop, goodBytes)
				}
				_, action, err := s.enforceRFC7606(wireu.NewWireUpdate(body, 0))
				require.NoError(t, err)
				assert.Equal(t, message.RFC7606ActionNone, action)
			})

			if withdraw && tc.noWithdrawBad {
				continue
			}
			t.Run(tc.name+"/bad/"+dir, func(t *testing.T) {
				var body []byte
				if withdraw {
					body = badRouteWithdrawBody(tc.fam, badBytes)
				} else {
					body = badRouteAnnounceBody(tc.fam, tc.nextHop, badBytes)
				}
				_, action, err := s.enforceRFC7606(wireu.NewWireUpdate(body, 0))
				// Primary assertion FIRST: red until Phase 5.
				require.Error(t, err)
				assert.Equal(t, message.RFC7606ActionSessionReset, action)
			})
		}
	}
}

func startBadRouteLoopbackRouter(t *testing.T) (*Reactor, []*lowLivePeer) {
	t.Helper()
	r := New(&Config{ListenAddr: "127.0.0.1:0"})
	peersCfg := []struct {
		addr string
		asn  uint32
	}{
		{"192.0.2.1", 65001},                // paris
		{isolationSiblingNextHopStr, 65002}, // lyon
		{"192.0.2.3", 65003},                // nantes
	}
	settings := make([]*PeerSettings, 0, len(peersCfg))
	for _, cfg := range peersCfg {
		s := lowLiveSettings(cfg.addr, 65000, cfg.asn)
		s.RSClient = true
		s.RSFastPath = true
		s.ImportPolicy = mustPolicy(t, nil, routepolicy.FinalAccept)
		s.ExportPolicy = mustPolicy(t, nil, routepolicy.FinalAccept)
		s.Capabilities = []capability.Capability{
			&capability.ASN4{ASN: 65000},
			&capability.Multiprotocol{AFI: capability.AFIIPv4, SAFI: capability.SAFIUnicast},
			&capability.Multiprotocol{AFI: capability.AFIL2VPN, SAFI: capability.SAFIEVPN},
		}
		lowLiveAttachProcess(t, s, "bgp-rib", "update state refresh")
		lowLiveAttachProcess(t, s, "bgp-rs", "update-received state open-received")
		lowLiveAttachProcess(t, s, "bgp-adj-rib-in", "update-received state")
		require.NoError(t, r.AddPeer(s))
		settings = append(settings, s)
	}
	srv := flowForwardPluginServer(t, r)
	r.SetPluginServer(srv)
	require.NoError(t, r.StartWithContext(t.Context()))
	t.Cleanup(func() { stopAndWait(t, r) })
	startBorrowedPeers(t, r, srv)

	peers := make([]*lowLivePeer, 0, len(settings))
	for i, s := range settings {
		peer := r.peers[s.PeerKey()]
		lowEventually(t, func() bool {
			return peer.currentSession() != nil && peer.SessionState() == fsm.StateActive
		}, "loopback peer active")

		server, remote := net.Pipe()
		capture := &lowLivePeer{peer: peer, remote: remote, stopped: make(chan struct{})}
		capture.startCapture(t)
		t.Cleanup(func() {
			_ = remote.Close()
			_ = server.Close()
			<-capture.stopped
		})
		require.NoError(t, peer.acceptConnection(server))

		params := []byte{
			2, 6, 65, 4, 0, 0, byte(s.PeerAS >> 8), byte(s.PeerAS),
			2, 6, 1, 4, 0, 1, 0, 1,
			2, 6, 1, 4, 0, 25, 0, 70,
		}
		open := &message.Open{
			Version:        4,
			MyAS:           uint16(s.PeerAS),
			HoldTime:       90,
			BGPIdentifier:  0x0a000001 + uint32(i),
			OptionalParams: params,
		}
		capture.send(t, message.PackTo(open, nil))
		lowEventually(t, func() bool { return peer.SessionState() == fsm.StateOpenConfirm }, "loopback OPEN accepted")
		capture.send(t, message.PackTo(message.NewKeepalive(), nil))
		lowEventually(t, func() bool {
			return peer.State() == PeerStateEstablished && !peer.pendingSync()
		}, "loopback initial sync")
		peers = append(peers, capture)
	}
	return r, peers
}

func peerCapturedPrefix(peer *lowLivePeer, withdrawn bool, target netip.Prefix) bool {
	peer.mu.Lock()
	defer peer.mu.Unlock()
	for _, frame := range peer.frames {
		if len(frame) < message.HeaderLen || frame[18] != 2 {
			continue
		}
		body := frame[message.HeaderLen:]
		withdrawnLen := int(body[0])<<8 | int(body[1])
		if 2+withdrawnLen+2 > len(body) {
			continue
		}
		var section []byte
		if withdrawn {
			section = body[2 : 2+withdrawnLen]
		} else {
			attrLen := int(body[2+withdrawnLen])<<8 | int(body[2+withdrawnLen+1])
			start := 2 + withdrawnLen + 2 + attrLen
			if start > len(body) {
				continue
			}
			section = body[start:]
		}
		for off := 0; off < len(section); {
			bits := int(section[off])
			octets := (bits + 7) / 8
			if off+1+octets > len(section) {
				break
			}
			var addr [4]byte
			copy(addr[:], section[off+1:off+1+octets])
			if netip.PrefixFrom(netip.AddrFrom4(addr), bits) == target {
				return true
			}
			off += 1 + octets
		}
	}
	return false
}

func peerCapturedOctets(peer *lowLivePeer, needle []byte) bool {
	peer.mu.Lock()
	defer peer.mu.Unlock()
	for _, frame := range peer.frames {
		if len(frame) >= message.HeaderLen && frame[18] == 2 && bytes.Contains(frame[message.HeaderLen:], needle) {
			return true
		}
	}
	return false
}

func peerCapturedNotification(peer *lowLivePeer, code, subcode uint8) bool {
	peer.mu.Lock()
	defer peer.mu.Unlock()
	for _, frame := range peer.frames {
		if len(frame) >= message.HeaderLen+2 &&
			frame[18] == byte(msgtype.TypeNOTIFICATION) &&
			frame[19] == code &&
			frame[20] == subcode {
			return true
		}
	}
	return false
}

// TestBGPBadRouteSocketToSocketProof verifies end-to-end TCP loopback behavior
// across paris, lyon, and nantes: the control EVPN Type 5 route propagates
// alongside lyon's routes, while the malformed EVPN Type 5 route is rejected at
// ingress with NOTIFICATION 3/9 + session reset + badpacket capture without
// entering nantes's overflow or delaying lyon's trailing announcement/withdrawal.
//
// VALIDATES: AC-1, AC-4, AC-7, and AC-12 -- ingress rejection isolates paris
// while nantes stays Established and receives both lyon routes cleanly.
// PREVENTS: malformed EVPN routes entering overflow/RIB or dropping sibling traffic.
func TestBGPBadRouteSocketToSocketProof(t *testing.T) {
	evpnCase := badRouteIsolationCases[0]
	setupPrefix := netip.MustParsePrefix(isolationSiblingPrefixStr)
	routePrefix := netip.MustParsePrefix("10.0.2.0/24")

	for _, isBad := range []bool{false, true} {
		mode := isolationModeControl
		evpnHex := evpnCase.goodHex
		if isBad {
			mode = isolationModeBad
			evpnHex = evpnCase.badHex
		}
		t.Run(mode, func(t *testing.T) {
			_, peers := startBadRouteLoopbackRouter(t)
			paris, lyon, nantes := peers[0], peers[1], peers[2]

			// Step 1: lyon announces 10.0.1.0/24 so nantes holds it before the hold.
			lyon.send(t, flowForwardFrame(ipv4UnicastAnnounceBody([]byte{24, 10, 0, 1}, lyon.peer.Settings().Address, lyon.peer.Settings().PeerAS)))
			lowEventually(t, func() bool {
				return peerCapturedPrefix(nantes, false, setupPrefix)
			}, "nantes initial 10.0.1.0/24 announcement")

			// Step 2: hold nantes's forward worker via forwardOrderHold(false).
			nantesSession := nantes.peer.establishedSession.Load()
			require.NotNil(t, nantesSession)
			nantesSession.sendingInitialRoutes.Store(1)
			require.True(t, nantes.peer.forwardOrderHold(false))
			released := false
			release := func() {
				if released {
					return
				}
				released = true
				nantesSession.sendingInitialRoutes.Store(0)
				nantes.peer.wakeForwardOverflow()
			}
			t.Cleanup(release)

			evpnBytes := decodeBadRouteHex(t, evpnHex)
			if isBad {
				beforeCount := badpacket.Count()
				paris.send(t, flowForwardFrame(badRouteAnnounceBody(evpnCase.fam, evpnCase.nextHop, evpnBytes, paris.peer.Settings().PeerAS)))
				lowEventually(t, func() bool {
					return peerCapturedNotification(paris, uint8(message.NotifyUpdateMessage), message.NotifyUpdateOptionalAttr)
				}, "paris receives NOTIFICATION 3/9 for malformed EVPN")
				lowEventually(t, func() bool {
					select {
					case <-paris.stopped:
						return true
					default:
						return false
					}
				}, "paris TCP connection closes on session reset")
				lowEventually(t, func() bool {
					return paris.peer.State() != PeerStateEstablished
				}, "paris leaves Established after session reset")

				afterCount := badpacket.Count()
				require.Greater(t, afterCount, beforeCount, "badpacket ring must record paris session reset")
				var matched *badpacket.PacketRecord
				for _, rec := range badpacket.Snapshot(int(min(afterCount-beforeCount, uint64(badpacket.MaxRecords))), "bgp") {
					if rec.Peer == paris.peer.Settings().Address.String() && rec.RouteHex == evpnCase.badHex {
						copyRec := rec
						matched = &copyRec
						break
					}
				}
				require.NotNil(t, matched, "badpacket Snapshot must hold paris malformed EVPN record")
				assert.Equal(t, evpnCase.fam.String(), matched.Family)
				assert.Equal(t, "session-reset", matched.Action)

				pending := nantes.peer.fwdOverflowPending.Load()
				require.True(t, pending == nil || pending.Load() == 0,
					"paris bad route rejected at ingress must not enter nantes overflow")

				// Step 4: lyon announces 10.0.2.0/24 and withdraws 10.0.1.0/24 behind the hold.
				lyon.send(t, flowForwardFrame(ipv4UnicastAnnounceBody([]byte{24, 10, 0, 2}, lyon.peer.Settings().Address, lyon.peer.Settings().PeerAS)))
				lyon.send(t, flowForwardFrame(makeUpdateBody([]byte{24, 10, 0, 1}, nil, nil)))
				lowEventually(t, func() bool {
					p := nantes.peer.fwdOverflowPending.Load()
					return p != nil && p.Load() >= 2
				}, "lyon announcement and withdrawal parked in nantes overflow")

				release()
				lowEventually(t, func() bool {
					return peerCapturedPrefix(nantes, false, routePrefix)
				}, "nantes received lyon 10.0.2.0/24 announcement")
				lowEventually(t, func() bool {
					return peerCapturedPrefix(nantes, true, setupPrefix)
				}, "nantes received lyon 10.0.1.0/24 withdrawal")
				assert.Equal(t, PeerStateEstablished, nantes.peer.State())
				assert.False(t, peerCapturedOctets(nantes, evpnBytes), "nantes must never receive paris malformed EVPN route")
				return
			}

			// Step 3 (control): paris sends valid EVPN Type 5 over TCP; wait for it to park in overflow.
			paris.send(t, flowForwardFrame(badRouteAnnounceBody(evpnCase.fam, evpnCase.nextHop, evpnBytes, paris.peer.Settings().PeerAS)))
			lowEventually(t, func() bool {
				pending := nantes.peer.fwdOverflowPending.Load()
				return pending != nil && pending.Load() >= 1
			}, "paris EVPN item parked in nantes overflow")

			// Step 4: lyon announces 10.0.2.0/24 and withdraws 10.0.1.0/24 over TCP.
			lyon.send(t, flowForwardFrame(ipv4UnicastAnnounceBody([]byte{24, 10, 0, 2}, lyon.peer.Settings().Address, lyon.peer.Settings().PeerAS)))
			lyon.send(t, flowForwardFrame(makeUpdateBody([]byte{24, 10, 0, 1}, nil, nil)))
			lowEventually(t, func() bool {
				pending := nantes.peer.fwdOverflowPending.Load()
				return pending != nil && pending.Load() >= 3
			}, "lyon announcement and withdrawal parked behind paris in nantes overflow")

			// Step 5: release nantes's hold so all three items enter one fwdBatchHandler batch.
			release()

			lowEventually(t, func() bool {
				return peerCapturedPrefix(nantes, false, routePrefix)
			}, "nantes received lyon 10.0.2.0/24 announcement")
			lowEventually(t, func() bool {
				return peerCapturedPrefix(nantes, true, setupPrefix)
			}, "nantes received lyon 10.0.1.0/24 withdrawal")
			lowEventually(t, func() bool {
				return peerCapturedOctets(nantes, evpnBytes)
			}, "nantes received paris control EVPN Type 5 route")
		})
	}
}

// TestForwardWorkerWithdrawsPreviousAndReportsSource verifies AC-5 and AC-8:
// an item-scoped failure in fwdBatchHandler withdraws previously advertised
// keyable routes owned by that failing source without touching routes owned by
// another source, emits no withdrawal for unkeyable routes never advertised,
// isolates writePolicyRemovals failures, increments forwardNotDelivered by exact
// route count, and rate-limits 1/s per-(source, destination) reporting while
// coalescing intermediate failures into the next window.
func TestForwardWorkerWithdrawsPreviousAndReportsSource(t *testing.T) {
	family.RegisterTestFamilies()
	parisPrefix := netip.MustParsePrefix("198.51.100.0/24")
	otherPrefix := netip.MustParsePrefix("10.0.2.0/24")
	siblingPrefix := netip.MustParsePrefix(isolationSiblingPrefixStr)

	t.Run("owed withdrawal, other source preserved, and 1/s coalesced accounting", func(t *testing.T) {
		dst, conn, paris, lyon, key := setupIsolationForwardBatch(t, family.IPv4Unicast)
		fakeClock := newTestClock()
		dst.SetClock(fakeClock)

		seedParis := deliveryTestForwardItem(dst, dst.session, paris)
		seedParis.rawBodies = [][]byte{ipv4UnicastAnnounceBody([]byte{24, 198, 51, 100}, paris.Settings().Address)}
		seedParis.sourceMessageID = 2001

		seedLyon := deliveryTestForwardItem(dst, dst.session, lyon)
		seedLyon.rawBodies = [][]byte{ipv4UnicastAnnounceBody([]byte{24, 10, 0, 2}, lyon.Settings().Address)}
		seedLyon.sourceMessageID = 2002

		fwdBatchHandler(key, []fwdItem{seedParis, seedLyon})
		require.True(t, hasPrefixOnWire(t, conn.written(), false, parisPrefix))
		require.True(t, hasPrefixOnWire(t, conn.written(), false, otherPrefix))
		conn.reset()

		// Build a keyable item whose oversized attributes fail writeRawUpdateBody before written=true.
		oversizedBody := makeUpdateBody(nil, append([]byte{0x40, 1, 1, 0, 0x40, 3, 4, 192, 0, 2, 1}, communitiesAttr(1050)...), []byte{24, 198, 51, 100})
		badKeyableItem := deliveryTestForwardItem(dst, dst.session, paris)
		badKeyableItem.rawBodies = [][]byte{oversizedBody}
		badKeyableItem.sourceMessageID = 2003

		// An unkeyable route never advertised produces no withdrawal.
		evpnCase := badRouteIsolationCases[0]
		dst.negotiated.Load().families[evpnCase.fam] = true
		dst.session.negotiated = forwardFixtureNegotiation(dst)
		badUnkeyable := decodeBadRouteHex(t, evpnCase.badHex)
		badUnkeyableItem := deliveryTestForwardItem(dst, dst.session, paris)
		badUnkeyableItem.rawBodies = [][]byte{badRouteAnnounceBody(evpnCase.fam, evpnCase.nextHop, badUnkeyable)}
		badUnkeyableItem.sourceMessageID = 2004

		siblingItem := deliveryTestForwardItem(dst, dst.session, lyon)
		siblingItem.rawBodies = [][]byte{ipv4UnicastAnnounceBody([]byte{24, 10, 0, 1}, lyon.Settings().Address)}
		siblingItem.sourceMessageID = 2005

		fwdBatchHandler(key, []fwdItem{badKeyableItem, badUnkeyableItem, siblingItem})

		written := conn.written()
		require.True(t, hasPrefixOnWire(t, written, true, parisPrefix), "previously advertised route from failing source must be withdrawn")
		require.False(t, hasPrefixOnWire(t, written, true, otherPrefix), "route owned by another source must not be withdrawn")
		require.True(t, hasPrefixOnWire(t, written, false, siblingPrefix), isolationMsgSiblingWire)
		assert.False(t, bytes.Contains(written, badUnkeyable), "unkeyable route must never leave or emit withdrawal bytes")

		// Another source's route stays installed in destination Adj-RIB-Out; failing source's was removed.
		require.Len(t, dst.adjOut.routes, 2)

		// Both failing items incremented forwardNotDelivered (1 + 1 = 2); the second failure within 1s was coalesced.
		dst.refusals.mu.Lock()
		totalNotDelivered := dst.refusals.data.counts[forwardNotDelivered]
		budget := dst.refusals.forwardSuppressed[paris.addrString]
		pendingCoalesced := uint64(0)
		if budget != nil {
			pendingCoalesced = budget.pending
		}
		dst.refusals.mu.Unlock()
		require.Equal(t, uint64(2), totalNotDelivered)
		require.Equal(t, uint64(1), pendingCoalesced)

		finding, found := refusalFinding(dst, codeDoctorBGPForwardSuppressed)
		require.True(t, found)
		assert.Contains(t, finding.Message, "not delivered: 2")
		assert.Contains(t, finding.Message, paris.addrString)

		subject := paris.addrString + " -> " + dst.addrString
		t.Cleanup(func() { report.ClearWarning(reportSourceBGP, codeDoctorBGPForwardSuppressed, subject) })
		var firstWarn *report.Issue
		for _, w := range report.Warnings() {
			if w.Code == codeDoctorBGPForwardSuppressed && w.Subject == subject {
				copyW := w
				firstWarn = &copyW
				break
			}
		}
		require.NotNil(t, firstWarn, "expected initial 1/s pair warning naming source -> destination")
		assert.Contains(t, firstWarn.Message, "1 route(s)")
		assert.Contains(t, firstWarn.Message, "ipv4/unicast")

		// Advancing clock by 1 second emits the coalesced intermediate route plus the third failure = 2 routes.
		fakeClock.Add(time.Second)
		conn.reset()
		badAgain := deliveryTestForwardItem(dst, dst.session, paris)
		badAgain.rawBodies = [][]byte{oversizedBody}
		badAgain.sourceMessageID = 2006
		fwdBatchHandler(key, []fwdItem{badAgain})

		var secondWarn *report.Issue
		for _, w := range report.Warnings() {
			if w.Code == codeDoctorBGPForwardSuppressed && w.Subject == subject {
				copyW := w
				secondWarn = &copyW
				break
			}
		}
		require.NotNil(t, secondWarn)
		assert.Contains(t, secondWarn.Message, "2 route(s)", "coalesced pending route plus new refusal must report 2 routes")
	})

	t.Run("writePolicyRemovals failure isolates siblings and reports source", func(t *testing.T) {
		dst, conn, paris, lyon, key := setupIsolationForwardBatch(t, family.IPv4Unicast)
		badRemovalItem := deliveryTestForwardItem(dst, dst.session, paris)
		badRemovalItem.policyRemovals = make([]fwdPolicyRemoval, policyRemovalBodiesMax+1)
		badRemovalItem.rawBodies = [][]byte{ipv4UnicastAnnounceBody([]byte{24, 198, 51, 100}, paris.Settings().Address)}
		badRemovalItem.sourceMessageID = 2101

		siblingItem := deliveryTestForwardItem(dst, dst.session, lyon)
		siblingItem.rawBodies = [][]byte{ipv4UnicastAnnounceBody([]byte{24, 10, 0, 1}, lyon.Settings().Address)}
		siblingItem.sourceMessageID = 2102

		fwdBatchHandler(key, []fwdItem{badRemovalItem, siblingItem})
		require.True(t, hasPrefixOnWire(t, conn.written(), false, siblingPrefix), isolationMsgSiblingWire)
		require.False(t, dst.session.writerRetired.Load())
		finding, found := refusalFinding(dst, codeDoctorBGPForwardSuppressed)
		require.True(t, found)
		assert.Contains(t, finding.Message, "not delivered: 1")
		assert.Contains(t, finding.Message, paris.addrString)
		report.ClearWarning(reportSourceBGP, codeDoctorBGPForwardSuppressed, paris.addrString+" -> "+dst.addrString)
	})
}

// TestSelectRoutesClassificationAndFastEOR verifies AC-9 and AC-10 on the
// reactor side: permanent failures settle as SelectedRefused (including
// SelectedRefusalKey on SelectedRouteAbsent), transient failures settle as
// SelectedRetry without blocking healthy siblings, and ended/canceled sessions
// still fail the SelectRoutes call.
func TestSelectRoutesClassificationAndFastEOR(t *testing.T) {
	family.RegisterTestFamilies()
	siblingPrefix := netip.MustParsePrefix(isolationSelectedPrefixStr)
	evpnBad := decodeBadRouteHex(t, badRouteIsolationCases[0].badHex)

	t.Run("permanent refusal variants and healthy sibling", func(t *testing.T) {
		f := newSelectedOriginFixture(t, false)
		badAbsent := rpc.SelectedRoute{
			Kind:     rpc.SelectedRouteAbsent,
			Family:   family.Family{AFI: family.AFIL2VPN, SAFI: family.SAFIEVPN}.String(),
			KeyNLRI:  evpnBad,
			Revision: 1,
		}
		badNextHopInput := selectedOriginBuildInput()
		badNextHopInput.native = []byte{24, 198, 18, 9}
		badNextHopInput.nextHop = bgptypes.NewNextHopExplicit(netip.MustParseAddr("2001:db8::1"))
		badNextHop, _ := f.issue(t, badNextHopInput, 2)

		badSizeInput := selectedOriginBuildInput()
		badSizeInput.native = []byte{24, 198, 18, 10}
		badSizeInput.attributes = append(badSizeInput.attributes, communitiesAttr(1050)...)
		badSize, _ := f.issue(t, badSizeInput, 3)

		badBuild := f.route(t, 4, isolationSelectedSrcFirst, 0, false)
		badBuild.KeyNLRI = []byte{24, 198, 18, 11}
		badBuild.Route.NLRI = badBuild.KeyNLRI
		badBuild.Route.Attr = []byte("zzzz")

		sibling, _ := f.issue(t, selectedOriginBuildInput(), 5)

		f.mu.Lock()
		f.cut = 5
		delete(f.current, string(badAbsent.KeyNLRI))
		f.current[string(badNextHop.KeyNLRI)] = 2
		f.current[string(badSize.KeyNLRI)] = 3
		f.current[string(badBuild.KeyNLRI)] = 4
		f.current[string(sibling.KeyNLRI)] = 5
		f.mu.Unlock()

		input := rpc.SelectRoutesInput{
			Destination:        f.peer.addrString,
			DestinationSession: f.peer.session.initialReplay.Load(),
			Routes:             []rpc.SelectedRoute{badAbsent, badNextHop, badSize, badBuild, sibling},
		}
		batch, err := plugin.NewSelectedBatch(input)
		require.NoError(t, err)
		output, callErr := f.api.SelectRoutes(t.Context(), batch, f.owner)
		require.NoError(t, callErr)
		require.NoError(t, output.Validate(input))
		require.Len(t, output.Results, 5)
		assert.Equal(t, rpc.SelectedRefused, output.Results[0].Outcome)
		assert.Equal(t, rpc.SelectedRefusalKey, output.Results[0].Refusal)
		assert.Equal(t, rpc.SelectedRefused, output.Results[1].Outcome)
		assert.Equal(t, rpc.SelectedRefusalNextHop, output.Results[1].Refusal)
		assert.Equal(t, rpc.SelectedRefused, output.Results[2].Outcome)
		assert.Equal(t, rpc.SelectedRefusalSize, output.Results[2].Refusal)
		assert.Equal(t, rpc.SelectedRefused, output.Results[3].Outcome)
		assert.Equal(t, rpc.SelectedRefusalBuild, output.Results[3].Refusal)
		assert.Equal(t, rpc.SelectedWritten, output.Results[4].Outcome)
		require.True(t, hasPrefixOnWire(t, f.conn.written(), false, siblingPrefix))
	})

	t.Run("transient failure yields SelectedRetry beside healthy sibling", func(t *testing.T) {
		f := newSelectedWriterFixture(t, false)
		transient := f.route(t, 1, isolationSelectedSrcFirst, 0, false)
		transient.KeyNLRI = []byte{24, 198, 18, 8}
		transient.Route.NLRI = transient.KeyNLRI
		// Force buildRelayUpdate to answer transient errRelayNoSource.
		sourceReceipts.mu.Lock()
		srcPeer := sourceReceipts.entries[transient.SourceReceipt].facts.source.info.peer
		sourceReceipts.mu.Unlock()
		srcPeer.state.Store(int32(PeerStateStopped))

		sibling := f.route(t, 2, isolationSelectedSrcSecond, 0, false)
		f.mu.Lock()
		f.cut = 2
		f.current[string(transient.KeyNLRI)] = 1
		f.current[string(sibling.KeyNLRI)] = 2
		f.mu.Unlock()

		input := rpc.SelectRoutesInput{
			Destination:        f.peer.addrString,
			DestinationSession: f.peer.session.initialReplay.Load(),
			Routes:             []rpc.SelectedRoute{transient, sibling},
		}
		batch, err := plugin.NewSelectedBatch(input)
		require.NoError(t, err)
		output, callErr := f.api.SelectRoutes(t.Context(), batch, f.owner)
		require.NoError(t, callErr)
		require.NoError(t, output.Validate(input))
		require.Len(t, output.Results, 2)
		assert.Equal(t, rpc.SelectedRetry, output.Results[0].Outcome)
		assert.Equal(t, uint64(1), output.Results[0].CurrentRevision)
		assert.Equal(t, rpc.SelectedWritten, output.Results[1].Outcome)
		require.True(t, hasPrefixOnWire(t, f.conn.written(), false, siblingPrefix))
	})

	t.Run("call-fatal on ended destination writer or canceled context", func(t *testing.T) {
		f := newSelectedWriterFixture(t, false)
		route := f.route(t, 1, isolationSelectedSrcSecond, 0, false)
		f.mu.Lock()
		f.cut = 1
		f.current[string(route.KeyNLRI)] = 1
		f.mu.Unlock()

		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		batch, err := plugin.NewSelectedBatch(rpc.SelectRoutesInput{
			Destination:        f.peer.addrString,
			DestinationSession: f.peer.session.initialReplay.Load(),
			Routes:             []rpc.SelectedRoute{route},
		})
		require.NoError(t, err)
		_, err = f.api.SelectRoutes(canceled, batch, f.owner)
		require.ErrorIs(t, err, context.Canceled)

		f.peer.session.writeMu.Lock()
		f.peer.session.retireWrite(errInjectedWrite)
		f.peer.session.writeMu.Unlock()
		_, err = f.api.SelectRoutes(t.Context(), batch, f.owner)
		require.ErrorIs(t, err, rpc.ErrSelectedSessionEnded)
	})
}

// TestNLRISplitStrictBoundsAndZeroAllocReceive verifies zero-allocation receive
// validation across conforming keyable families and verifies exact badpacket and
// Warn log diagnostics on P-6 session resets.
//
// VALIDATES: AC-1, AC-2, AC-3, AC-7, and A-3 -- typedNLRIEdit allocates 0 bytes
// per UPDATE after one warmup call on the session, and P-6 session resets
// emit Warn logs and badpacket records naming peer, family, reason, and route-hex.
// PREVENTS: receive-path allocation regressions or missing diagnostic fields.
func TestNLRISplitStrictBoundsAndZeroAllocReceive(t *testing.T) {
	family.RegisterTestFamilies()
	registerEVPNRecognizer(t)

	t.Run("zero allocations for conforming updates", func(t *testing.T) {
		s := nlriTypeTestSession()
		cases := []struct {
			name    string
			fam     family.Family
			nextHop []byte
			nlriHex string
		}{
			{
				name:    "l2vpn/evpn",
				fam:     family.Family{AFI: family.AFIL2VPN, SAFI: family.SAFIEVPN},
				nextHop: []byte{192, 0, 2, 1},
				nlriHex: badRouteIsolationCases[0].goodHex,
			},
			{
				name:    "ipv4/mpls-vpn",
				fam:     family.Family{AFI: family.AFIIPv4, SAFI: family.SAFIVPN},
				nextHop: []byte{0, 0, 0, 0, 0, 0, 0, 0, 192, 0, 2, 1},
				nlriHex: badRouteIsolationCases[1].goodHex,
			},
			{
				name:    "ipv4/labeled-unicast",
				fam:     family.Family{AFI: family.AFIIPv4, SAFI: family.SAFIMPLSLabel},
				nextHop: []byte{192, 0, 2, 1},
				nlriHex: "200006410a",
			},
			{
				name:    "l2vpn/vpls",
				fam:     family.Family{AFI: family.AFIL2VPN, SAFI: family.SAFIVPLS},
				nextHop: []byte{192, 0, 2, 1},
				nlriHex: badRouteIsolationCases[3].goodHex,
			},
			{
				name:    "ipv6/unicast",
				fam:     family.Family{AFI: family.AFIIPv6, SAFI: family.SAFIUnicast},
				nextHop: []byte{0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1},
				nlriHex: "4020010db800000000",
			},
		}

		// Warm up once so typedNLRIKeyVisit initializes on s.
		warmBytes := decodeBadRouteHex(t, cases[0].nlriHex)
		warmAttrs := badRouteAnnounceBody(cases[0].fam, cases[0].nextHop, warmBytes)
		warmPathAttrs := rfc8669PathAttrs(t, warmAttrs)
		warmLoc := message.MPNLRILocation{Present: true, AFI: uint16(cases[0].fam.AFI), SAFI: uint8(cases[0].fam.SAFI)}
		warmView := nlritype.NewUpdateAttrs(warmPathAttrs)
		_, ok := s.typedNLRIEdit(nil, uint8(attribute.AttrMPReachNLRI), warmLoc, warmPathAttrs, &warmView, nil, false)
		require.True(t, ok)

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				nlriBytes := decodeBadRouteHex(t, tc.nlriHex)
				keyFn := nlrisplit.RegisteredReceiveKey(tc.fam)
				split := nlrisplit.Get(tc.fam)
				if tc.fam == (family.Family{AFI: family.AFIIPv6, SAFI: family.SAFIUnicast}) {
					require.Nil(t, keyFn, "ipv6/unicast skips second receive walk per Risk R-5")
				} else {
					require.NotNil(t, keyFn)
					require.NotNil(t, split)
					keyAllocs := testing.AllocsPerRun(50, func() {
						bad, keyErr := s.validateNLRIKeys(keyFn, split, nlriBytes, false, false)
						if keyErr != nil || len(bad) != 0 {
							t.Fatalf("%s validateNLRIKeys: bad=%x err=%v", tc.name, bad, keyErr)
						}
					})
					require.Zero(t, keyAllocs, "%s validateNLRIKeys must allocate 0 bytes/op", tc.name)
				}

				if tc.fam == (family.Family{AFI: family.AFIL2VPN, SAFI: family.SAFIEVPN}) {
					// Pre-existing nlritype.RetainUpdate splits into [][]byte when an EVPN recognizer is registered.
					return
				}
				body := badRouteAnnounceBody(tc.fam, tc.nextHop, nlriBytes)
				pathAttrs := rfc8669PathAttrs(t, body)
				loc := message.MPNLRILocation{Present: true, AFI: uint16(tc.fam.AFI), SAFI: uint8(tc.fam.SAFI)}
				attrs := nlritype.NewUpdateAttrs(pathAttrs)
				allocs := testing.AllocsPerRun(50, func() {
					edits, ok := s.typedNLRIEdit(nil, uint8(attribute.AttrMPReachNLRI), loc, pathAttrs, &attrs, nil, false)
					if !ok || len(edits) != 0 {
						t.Fatalf("%s: ok=%v edits=%d, want true and 0", tc.name, ok, len(edits))
					}
				})
				require.Zero(t, allocs, "%s typedNLRIEdit must allocate 0 bytes/op", tc.name)
			})
		}
	})

	t.Run("P-6 diagnostics record family route-hex and warn log", func(t *testing.T) {
		s := nlriTypeTestSession()

		diagCases := append(slices.Clone(badRouteIsolationCases), badRouteIsolationCase{
			name:          "labeled4-prefixlen33",
			fam:           family.Family{AFI: family.AFIIPv4, SAFI: family.SAFIMPLSLabel},
			nextHop:       []byte{192, 0, 2, 1},
			goodHex:       "200006410a",
			badHex:        "390006410a00000100",
			noWithdrawBad: false,
		})

		for _, tc := range diagCases {
			badBytes := decodeBadRouteHex(t, tc.badHex)
			for _, withdraw := range []bool{false, true} {
				if withdraw && tc.noWithdrawBad {
					continue
				}
				dir := "announce"
				if withdraw {
					dir = "withdraw"
				}
				t.Run(tc.name+"/"+dir, func(t *testing.T) {
					buf := captureSessionLog(t, slog.LevelWarn)
					before := badpacket.Count()
					var body []byte
					if withdraw {
						body = badRouteWithdrawBody(tc.fam, badBytes)
					} else {
						body = badRouteAnnounceBody(tc.fam, tc.nextHop, badBytes)
					}
					_, action, err := s.enforceRFC7606(wireu.NewWireUpdate(body, 0))
					require.Error(t, err)
					assert.Equal(t, message.RFC7606ActionSessionReset, action)
					require.Equal(t, before+1, badpacket.Count())

					snaps := badpacket.Snapshot(1, "bgp")
					require.Len(t, snaps, 1)
					assert.Equal(t, tc.fam.String(), snaps[0].Family)
					assert.Equal(t, tc.badHex, snaps[0].RouteHex)
					assert.Equal(t, "session-reset", snaps[0].Action)
					assert.Equal(t, s.settings.Address.String(), snaps[0].Peer)

					logged := buf.String()
					assert.Contains(t, logged, "peer="+s.settings.Address.String())
					assert.Contains(t, logged, "family="+tc.fam.String())
					assert.Contains(t, logged, "reason=")
					assert.Contains(t, logged, "route-hex="+tc.badHex)
				})
			}
		}
	})
}
