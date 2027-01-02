package iface

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ze-software/ze/internal/core/opererr"
)

type tunnelTestSpec struct {
	name           string
	kind           string
	localIP        string
	localInterface string
	remoteIP       string
	key            string
	disable        bool
}

func greUniquenessConfig(backend string, tunnels ...tunnelTestSpec) string {
	var b strings.Builder
	b.WriteString(`{"interface":{"backend":"`)
	b.WriteString(backend)
	b.WriteString(`","tunnel":{`)
	for i, tc := range tunnels {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		b.WriteString(tc.name)
		b.WriteString(`":{"name":"`)
		b.WriteString(tc.name)
		b.WriteByte('"')
		if tc.disable {
			b.WriteString(`,"disable":""`)
		}
		b.WriteString(`,"encapsulation":{"`)
		b.WriteString(tc.kind)
		b.WriteString(`":{`)
		var leaves []string
		if tc.localIP != "" {
			leaves = append(leaves, `"local":{"ip":"`+tc.localIP+`"}`)
		} else if tc.localInterface != "" {
			leaves = append(leaves, `"local":{"interface":"`+tc.localInterface+`"}`)
		}
		leaves = append(leaves, `"remote":{"ip":"`+tc.remoteIP+`"}`)
		if tc.key != "" {
			leaves = append(leaves, `"key":"`+tc.key+`"`)
		}
		b.WriteString(strings.Join(leaves, ","))
		b.WriteString(`}}}`)
	}
	b.WriteString(`}}}`)
	return b.String()
}

// TestTunnelVerifyRefusesDuplicateGRETunnels checks that enabled GRE-family
// tunnels sharing the same (kind, local, remote, key) tuple are rejected with
// an operator error across both kernel and VPP backends.
//
// VALIDATES: duplicate GRE, keyed GRE, IPv6 canonicalized endpoints, and
// unspecified local addresses fail verification on both backends.
// PREVENTS: committing conflicting GRE tunnels that fail or collide at apply.
func TestTunnelVerifyRefusesDuplicateGRETunnels(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend string
		kind    string
		tunnels []tunnelTestSpec
	}{
		{
			name:    "duplicate_gre_kernel",
			backend: "kernel",
			kind:    "gre",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
				{name: "tun1", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
			},
		},
		{
			name:    "duplicate_keyed_gre_kernel",
			backend: "kernel",
			kind:    "gre",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1", key: "42"},
				{name: "tun1", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1", key: "42"},
			},
		},
		{
			name:    "ip6gre_canonical_collision",
			backend: "kernel",
			kind:    "ip6gre",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "ip6gre", localIP: "2001:db8::0001", remoteIP: "2001:db8:2::000a"},
				{name: "tun1", kind: "ip6gre", localIP: "2001:db8::1", remoteIP: "2001:db8:2::a"},
			},
		},
		{
			name:    "unspecified_v4_local_collision",
			backend: "kernel",
			kind:    "gre",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gre", localIP: "0.0.0.0", remoteIP: "198.51.100.1"},
				{name: "tun1", kind: "gre", localIP: "0.0.0.0", remoteIP: "198.51.100.1"},
			},
		},
		{
			name:    "unspecified_v6_local_collision",
			backend: "kernel",
			kind:    "ip6gre",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "ip6gre", localIP: "::", remoteIP: "2001:db8:2::1"},
				{name: "tun1", kind: "ip6gre", localIP: "0:0::0", remoteIP: "2001:db8:2::1"},
			},
		},
		{
			name:    "duplicate_gretap_kernel",
			backend: "kernel",
			kind:    "gretap",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gretap", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
				{name: "tun1", kind: "gretap", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
			},
		},
		{
			name:    "duplicate_ip6gretap_kernel",
			backend: "kernel",
			kind:    "ip6gretap",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "ip6gretap", localIP: "2001:db8::0001", remoteIP: "2001:db8:2::000a"},
				{name: "tun1", kind: "ip6gretap", localIP: "2001:db8::1", remoteIP: "2001:db8:2::a"},
			},
		},
		{
			name:    "duplicate_local_interface_kernel",
			backend: "kernel",
			kind:    "gre",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gre", localInterface: "uplink", remoteIP: "198.51.100.1"},
				{name: "tun1", kind: "gre", localInterface: "uplink", remoteIP: "198.51.100.1"},
			},
		},
		{
			name:    "duplicate_gre_vpp",
			backend: "vpp",
			kind:    "gre",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
				{name: "tun1", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
			},
		},
		{
			name:    "duplicate_gretap_vpp",
			backend: "vpp",
			kind:    "gretap",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gretap", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
				{name: "tun1", kind: "gretap", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyIfaceConfig(gateSection(greUniquenessConfig(tc.backend, tc.tunnels...)))
			require.Error(t, err)
			var oe *opererr.Error
			require.True(t, errors.As(err, &oe), "refusal is not an operator error: %v", err)
			assert.Contains(t, oe.Problem(), "interface tunnel tun1 encapsulation "+tc.kind)
			assert.Contains(t, oe.Problem(), "interface tunnel tun0")
			if tc.backend == "vpp" {
				assert.Contains(t, oe.Why(), "VPP identifies GRE and GRETAP tunnels")
				assert.Equal(t, "delete interface tunnel tun1", oe.Fix())
				return
			}
			assert.Contains(t, oe.Why(), "Linux identifies GRE and GRETAP tunnels")
			assert.Equal(t, "set interface tunnel tun1 encapsulation "+tc.kind+" key <key>", oe.Fix())
		})
	}
}

// TestTunnelVerifyAcceptsDistinctGRETunnels verifies that tunnels differing by
// encapsulation kind, key presence vs key 0, key value, local interface, or
// disabled state pass commit verification.
//
// VALIDATES: distinct tuples and disabled duplicates are accepted cleanly.
// PREVENTS: false-positive rejections on valid multi-tunnel configurations.
func TestTunnelVerifyAcceptsDistinctGRETunnels(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend string
		tunnels []tunnelTestSpec
	}{
		{
			name:    "gre_and_gretap_same_endpoints",
			backend: "kernel",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
				{name: "tun1", kind: "gretap", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
			},
		},
		{
			name:    "unkeyed_and_key_zero_distinct",
			backend: "kernel",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
				{name: "tun1", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1", key: "0"},
			},
		},
		{
			name:    "distinct_keys",
			backend: "kernel",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1", key: "10"},
				{name: "tun1", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1", key: "20"},
			},
		},
		{
			name:    "different_local_interface",
			backend: "kernel",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gre", localInterface: "uplink", remoteIP: "198.51.100.1"},
				{name: "tun1", kind: "gre", localInterface: "backup", remoteIP: "198.51.100.1"},
			},
		},
		{
			name:    "disabled_duplicate_ignored",
			backend: "kernel",
			tunnels: []tunnelTestSpec{
				{name: "tun0", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1"},
				{name: "tun1", kind: "gre", localIP: "192.0.2.1", remoteIP: "198.51.100.1", disable: true},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, verifyIfaceConfig(gateSection(greUniquenessConfig(tc.backend, tc.tunnels...))))
		})
	}
}
