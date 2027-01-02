package iface

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ze-software/ze/internal/core/opererr"
)

func assertBridgeOperErr(t *testing.T, err error, wantSubstrings ...string) {
	t.Helper()
	require.Error(t, err)
	oe, ok := errors.AsType[*opererr.Error](err)
	require.True(t, ok, "expected *opererr.Error, got %T: %v", err, err)
	assert.NotEmpty(t, oe.Problem())
	assert.NotEmpty(t, oe.Why())
	assert.NotEmpty(t, oe.Fix())
	full := err.Error()
	for _, want := range wantSubstrings {
		assert.Contains(t, full, want)
	}
}

// TestVerifyBridgesRefusesNonL2Members checks that L3-only interfaces (L3
// tunnel kinds, wireguard, xfrm, pppoe-client) and self-membership are refused
// at config verify time on both kernel and vpp backends before any dataplane
// change runs.
//
// VALIDATES: bridge member verification rejects L3-only kinds and self-membership.
// PREVENTS: committing an L3 tunnel or L3 interface as a bridge member (or
// switching a bridged gretap tunnel to L3 gre) and failing mid-apply.
func TestVerifyBridgesRefusesNonL2Members(t *testing.T) {
	l3Tunnels := []struct {
		kind  string
		local string
		rem   string
	}{
		{"gre", "192.0.2.1", "198.51.100.1"},
		{"ip6gre", "2001:db8::1", "2001:db8::2"},
		{"ipip", "192.0.2.1", "198.51.100.1"},
		{"sit", "192.0.2.1", "198.51.100.1"},
		{"ip6tnl", "2001:db8::1", "2001:db8::2"},
		{"ipip6", "2001:db8::1", "2001:db8::2"},
	}

	for _, backend := range []string{"kernel", "vpp"} {
		for _, tc := range l3Tunnels {
			t.Run(backend+"/tunnel-"+tc.kind, func(t *testing.T) {
				cfgJSON := `{"interface":{"backend":"` + backend + `","tunnel":{"tun0":{"name":"tun0","encapsulation":{"` +
					tc.kind + `":{"local":{"ip":"` + tc.local + `"},"remote":{"ip":"` + tc.rem + `"}}}}},"bridge":{"br0":{"member":["tun0"]}}}}`
				err := verifyIfaceConfig(gateSection(cfgJSON))
				assertBridgeOperErr(t, err, "interface bridge br0 member tun0", tc.kind+" tunnel", "delete interface bridge br0 member tun0")
			})
		}

		t.Run(backend+"/wireguard", func(t *testing.T) {
			cfgJSON := `{"interface":{"backend":"` + backend + `","wireguard":{"wg0":{"private-key":"` +
				`AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}},"bridge":{"br0":{"member":["wg0"]}}}}`
			err := verifyIfaceConfig(gateSection(cfgJSON))
			assertBridgeOperErr(t, err, "interface bridge br0 member wg0", "wireguard interface", "delete interface bridge br0 member wg0")
		})

		t.Run(backend+"/xfrm", func(t *testing.T) {
			cfgJSON := `{"interface":{"backend":"` + backend + `","xfrm":{"xfrm0":{"if-id":"10"}},"bridge":{"br0":{"member":["xfrm0"]}}}}`
			err := verifyIfaceConfig(gateSection(cfgJSON))
			assertBridgeOperErr(t, err, "interface bridge br0 member xfrm0", "xfrm interface", "delete interface bridge br0 member xfrm0")
		})

		t.Run(backend+"/pppoe-client", func(t *testing.T) {
			cfgJSON := `{"interface":{"backend":"` + backend + `","ethernet":{"eth0":{}},"pppoe-client":{"pppoe0":{"source-interface":"eth0","authentication":{"username":"user","password":"pass"}}},"bridge":{"br0":{"member":["pppoe0"]}}}}`
			err := verifyIfaceConfig(gateSection(cfgJSON))
			assertBridgeOperErr(t, err, "interface bridge br0 member pppoe0", "pppoe-client interface", "delete interface bridge br0 member pppoe0")
		})

		t.Run(backend+"/self", func(t *testing.T) {
			cfgJSON := `{"interface":{"backend":"` + backend + `","bridge":{"br0":{"member":["br0"]}}}}`
			err := verifyIfaceConfig(gateSection(cfgJSON))
			assertBridgeOperErr(t, err, "interface bridge br0 member br0", "delete interface bridge br0 member br0")
		})
	}
}

// TestVerifyBridgesAcceptsL2Members verifies that all L2-capable interface
// kinds and VLAN units are accepted as bridge members, and switching a bridged
// gretap tunnel to L3 gre fails verify.
func TestVerifyBridgesAcceptsL2Members(t *testing.T) {
	t.Run("l2-members-kernel", func(t *testing.T) {
		cfgJSON := `{"interface":{"backend":"kernel",` +
			`"ethernet":{"eth0":{"unit":{"100":{"vlan-id":"100"}}}},` +
			`"dummy":{"dum0":{}},` +
			`"veth":{"veth0":{"peer":"veth1"}},` +
			`"bond":{"bond0":{"member":["eth1"]}},` +
			`"tunnel":{` +
			`"gre0":{"name":"gre0","encapsulation":{"gretap":{"local":{"ip":"192.0.2.1"},"remote":{"ip":"198.51.100.1"}}}},` +
			`"gre6":{"name":"gre6","encapsulation":{"ip6gretap":{"local":{"ip":"2001:db8::1"},"remote":{"ip":"2001:db8::2"}}}},` +
			`"vx0":{"name":"vx0","encapsulation":{"vxlan":{"local":{"ip":"192.0.2.1"},"remote":{"ip":"198.51.100.1"},"vni":"100"}}}` +
			`},` +
			`"bridge":{"br0":{"member":["eth0.100","dum0","veth0","bond0","gre0","gre6","vx0"]}}}}`
		require.NoError(t, verifyIfaceConfig(gateSection(cfgJSON)))
	})

	t.Run("switch-bridged-gretap-to-gre-rejected", func(t *testing.T) {
		gretapJSON := `{"interface":{"backend":"vpp","tunnel":{"t0":{"name":"t0","encapsulation":{"gretap":{"local":{"ip":"192.0.2.1"},"remote":{"ip":"198.51.100.1"}}}}},"bridge":{"br0":{"member":["t0"]}}}}`
		require.NoError(t, verifyIfaceConfig(gateSection(gretapJSON)))

		greJSON := `{"interface":{"backend":"vpp","tunnel":{"t0":{"name":"t0","encapsulation":{"gre":{"local":{"ip":"192.0.2.1"},"remote":{"ip":"198.51.100.1"}}}}},"bridge":{"br0":{"member":["t0"]}}}}`
		err := verifyIfaceConfig(gateSection(greJSON))
		assertBridgeOperErr(t, err, "interface bridge br0 member t0", "gre tunnel")
	})
}
