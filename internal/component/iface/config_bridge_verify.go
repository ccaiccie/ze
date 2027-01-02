// Design: docs/features/interfaces.md -- Bridge member L2 verification rules
// Related: config.go -- parseIfaceConfigWithOptions calls verifyBridges
// Related: tunnel.go -- TunnelKind.isBridgeable defines L2-capable tunnel kinds

package iface

import (
	"slices"
	"strconv"
	"strings"

	"github.com/ze-software/ze/internal/core/opererr"
)

const bridgeCLIPathPrefix = "interface bridge "

// verifyBridges rejects non-L2 interfaces (L3 tunnels, WireGuard, XFRM,
// PPPoE client) and self-membership on bridge entries at config parse/verify
// time before any backend touches the dataplane.
func verifyBridges(cfg *ifaceConfig) error {
	if cfg == nil {
		return nil
	}
	if len(cfg.Bridge) == 0 {
		return nil
	}

	nonL2 := collectNonL2BridgeCandidates(cfg)

	bridges := make([]*bridgeEntry, len(cfg.Bridge))
	for i := range cfg.Bridge {
		bridges[i] = &cfg.Bridge[i]
	}
	slices.SortFunc(bridges, func(a, b *bridgeEntry) int {
		return strings.Compare(a.Name, b.Name)
	})

	for _, br := range bridges {
		bridgePath := bridgeCLIPathPrefix + br.Name
		for _, member := range br.Members {
			if member == br.Name {
				return opererr.New(
					bridgePath+" member "+member+" cannot enslave the bridge to itself",
					"a bridge cannot be a member of itself",
					"delete "+bridgePath+" member "+member,
				)
			}
			if kindDesc := nonL2MemberKind(member, nonL2); kindDesc != "" {
				return opererr.New(
					bridgePath+" member "+member+" cannot join a bridge ("+kindDesc+" is L3-only)",
					"a bridge forwards Ethernet (L2) frames only; only L2 interfaces (ethernet, bond, dummy, veth, gretap, ip6gretap, vxlan, or VLAN units) can be bridge members",
					"delete "+bridgePath+" member "+member,
				)
			}
		}
	}
	return nil
}

func collectNonL2BridgeCandidates(cfg *ifaceConfig) map[string]string {
	total := len(cfg.Tunnel) + len(cfg.Wireguard) + len(cfg.XFRM) + len(cfg.PPPoEClient)
	nonL2 := make(map[string]string, total)
	for i := range cfg.Tunnel {
		t := &cfg.Tunnel[i]
		if !t.Spec.Kind.isBridgeable() && t.Spec.Kind != TunnelKindVxlan {
			nonL2[t.Name] = t.Spec.Kind.String() + " tunnel"
		}
	}
	for i := range cfg.Wireguard {
		nonL2[cfg.Wireguard[i].Name] = "wireguard interface"
	}
	for i := range cfg.XFRM {
		nonL2[cfg.XFRM[i].Name] = "xfrm interface"
	}
	for i := range cfg.PPPoEClient {
		nonL2[cfg.PPPoEClient[i].Name] = "pppoe-client interface"
	}
	return nonL2
}

func nonL2MemberKind(member string, nonL2 map[string]string) string {
	if kindDesc, bad := nonL2[member]; bad {
		return kindDesc
	}
	if parent, suffix, ok := strings.Cut(member, "."); ok {
		if vid, err := strconv.Atoi(suffix); err == nil && vid > 0 {
			if kindDesc, bad := nonL2[parent]; bad {
				return kindDesc
			}
		}
	}
	return ""
}
