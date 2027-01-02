// Design: docs/architecture/testing/interop.md -- a restart of ze beside a VPP in its systemd unit
// Detail: judge.go -- what the capture of such a restart has to show
// Related: parse.go -- shared parsers and fault predicates for the IPsec guest tunnel
package ipsecguest

import (
	"slices"

	"github.com/ze-software/ze/internal/core/textbuf"
)

const (
	// LANNamespace, WireNamespace, and PeerNamespace are the three namespaces of the tunnel lab.
	LANNamespace  = "ipsec-lan"
	WireNamespace = "ipsec-wire"
	PeerNamespace = "ipsec-peer"

	WireIf     = "ipsec-wire0"
	WireBridge = "ipsec-br"
	LANHostIf  = "ipsec-lan0"
	WANHostIf  = "ipsec-wan0"
	DstHostIf  = "ipsec-dst0"
	LANVPPIf   = "tap51"
	WANVPPIf   = "tap52"

	LANSubnet  = "10.151.1.0/24"
	LANVPPAddr = "10.151.1.1"
	LANHostIP  = "10.151.1.2"
	PeerSubnet = "10.151.2.0/24"
	PeerDstIP  = "10.151.2.2"
	GWAddr     = "192.0.2.1"
	PeerAddr   = "192.0.2.2"

	// ControlIP and ControlSubnet sit outside the IPsec selectors so control pings cross in the clear.
	ControlIP     = "10.151.9.2"
	ControlSubnet = "10.151.9.0/24"

	WGPort      = "51820"
	WGLanHostIP = "10.152.1.2"

	GWPeerName      = "branch-1"
	RemotePeerName  = "vpp-gw"
	PSK             = "vpp-tunnel-evidence-psk" //nolint:gosec // G101: synthetic test fixture PSK for an isolated guest tunnel (secret-scan: allow)
	PingWaitSeconds = "2"
	Burst           = 5

	LANFirst = "10.151.1.0"
	LANLast  = "10.151.1.255"

	ManagedRunDir    = "/run/ze-vpp"
	ManagedAPISock   = ManagedRunDir + "/api.sock"
	ManagedStatsSock = ManagedRunDir + "/stats.sock"

	// GuestTunnelPeerNamespace is the network namespace of strongSwan.
	GuestTunnelPeerNamespace = PeerNamespace
	// GuestTunnelWANPort is the Linux end of the WAN port of VPP. VPP makes it as it starts.
	GuestTunnelWANPort = WANHostIf
	// GuestTunnelShowCommand is the command of ze whose answer Learn and Back read.
	GuestTunnelShowCommand = "show vpn ipsec | json"
	// GuestTunnelDoctorCommand, GuestTunnelSPDCommand and GuestTunnelSACommand give the three
	// answers of StateFault, the first one by ze and the others by VPP.
	GuestTunnelDoctorCommand = "show doctor | json"
	GuestTunnelSPDCommand    = "show ipsec all"
	GuestTunnelSACommand     = "show ipsec sa"

	// guestPeerBlockPriority is the last place among the outbound policies of the peer.
	guestPeerBlockPriority = "4294967295"

	ipNetns  = "netns"
	ipLink   = "link"
	ipAddr   = "addr"
	ipName   = "name"
	ipSet    = "set"
	ipAdd    = "add"
	ipType   = "type"
	ipDev    = "dev"
	ipPeer   = "peer"
	ipMaster = "master"

	fwWaitIPExec    = "exec"
	fwWaitIPRoute   = "route"
	fwWaitIPReplace = "replace"
	fwWaitIPVia     = "via"
	fwWaitIPVeth    = "veth"

	pingProgram    = "ping"
	tcpdumpProgram = "tcpdump"
)

// StaticRoute is one main-table static route rendered into a VPP evidence config.
type StaticRoute struct {
	Prefix   string
	NextHops []string
}

// Ping names the source, destination, and netns for an ICMP echo probe.
type Ping struct {
	Name        string
	Netns       string
	Source      string
	Destination string
}

// Argv builds the ip netns exec ping command for count packets spaced by gap seconds.
func (p Ping) Argv(count int, gap string, options ...string) []string {
	argv := append([]string{"ip", ipNetns, fwWaitIPExec, p.Netns, pingProgram, "-n"}, options...)
	return append(argv, "-c", intString(count), "-i", gap,
		"-W", PingWaitSeconds, "-I", p.Source, p.Destination)
}

func intString(n int) string {
	var tb textbuf.Buffer
	return tb.Int(int64(n)).String()
}

// GuestTunnel is the tunnel between the packaged ze and strongSwan in one guest, and the SAs
// it had when it was last read. NOT safe for concurrent use.
type GuestTunnel struct {
	established ShowSA
}

// GatewayConfig renders ze's VPP gateway config reading portsFile on startup.
func (t *GuestTunnel) GatewayConfig(portsFile string) string {
	var tb textbuf.Buffer
	tb.Str(ManagedVPPBlockWithPorts(portsFile, "", "vpp { }"))
	tb.Str(InterfacesConfig(
		EntryConfig("ethernet", LANVPPIf, UnitConfig("", LANVPPAddr+"/24")),
		EntryConfig("ethernet", WANVPPIf, UnitConfig("", GWAddr+"/24")),
	))
	RenderStaticFIBRoutes(&tb, []StaticRoute{
		{Prefix: PeerSubnet, NextHops: []string{PeerAddr}},
		{Prefix: ControlSubnet, NextHops: []string{PeerAddr}},
	})
	return tb.Byte('\n').Str(GWVPNConfig()).String()
}

// PortsCLI is what VPP runs as it starts.
func (t *GuestTunnel) PortsCLI() string { return PortsCLI() }

// SwanctlConfig renders the peer's strongSwan /etc/swanctl/conf.d connection config.
func (t *GuestTunnel) SwanctlConfig() string {
	return joined(`connections {
    `, RemotePeerName, ` {
        version = 2
        local_addrs = `, PeerAddr, `
        remote_addrs = `, GWAddr, `
        mobike = no
        unique = replace
        proposals = aes256gcm16-sha256-modp2048
        local {
            auth = psk
            id = `, PeerAddr, `
        }
        remote {
            auth = psk
            id = `, GWAddr, `
        }
        children {
            lan {
                local_ts = `, PeerSubnet, `
                remote_ts = `, LANSubnet, `
                esp_proposals = aes256gcm16
                mode = tunnel
                start_action = none
            }
        }
    }
}
secrets {
    ike-vpp-gw {
        secret = "`, PSK, `"
    }
}
`)
}

// StrongSwanConfig returns /etc/strongswan.d settings disabling bypass-lan and route installation.
func (t *GuestTunnel) StrongSwanConfig() string {
	const settings = ` {
    install_routes = no
    plugins {
        bypass-lan {
            load = no
        }
    }
}
`
	return joined("charon", settings, "charon-systemd", settings)
}

// FarLinks makes the namespaces, the cable from the bridge to the peer, and the addresses of
// the peer. They need nothing of VPP.
func (t *GuestTunnel) FarLinks() [][]string {
	return append(BaseFarLinks(),
		[]string{"ip", "-n", PeerNamespace, ipAddr, ipAdd, ControlIP + "/32", ipDev, DstHostIf})
}

// PeerBlock drops what the peer would send to the LAN outside the tunnel, so every clear packet
// of a protected network originates from VPP.
func (t *GuestTunnel) PeerBlock() []string {
	return []string{"ip", "-n", PeerNamespace, "xfrm", "policy", ipAdd,
		"src", PeerSubnet, "dst", LANSubnet, "dir", "out",
		"priority", guestPeerBlockPriority, "action", "block"}
}

// CableLinks plugs in the two ports of VPP, once VPP made them.
func (t *GuestTunnel) CableLinks() [][]string { return CableLinks() }

// TunnelPing pings count packets from the LAN host through the tunnel.
func (t *GuestTunnel) TunnelPing(count int, gap string) []string {
	p := Ping{"IPsec from the LAN", LANNamespace, LANHostIP, PeerDstIP}
	return p.Argv(count, gap)
}

// ControlPing pings count packets from the LAN host outside the tunnel.
func (t *GuestTunnel) ControlPing(count int, gap string) []string {
	p := Ping{"the control", LANNamespace, LANHostIP, ControlIP}
	return p.Argv(count, gap)
}

// Capture listens on the cable between VPP and the peer, and writes file.
func (t *GuestTunnel) Capture(file string) []string {
	return []string{"ip", ipNetns, fwWaitIPExec, WireNamespace, tcpdumpProgram, "--immediate-mode",
		"-i", WANHostIf, "-n", "-U", "-Z", "root", "-w", file}
}

// ReadCapture prints file with nanosecond timestamps as WireFault expects.
func (t *GuestTunnel) ReadCapture(file string) []string {
	return []string{tcpdumpProgram, "-n", "-tt", "-r", file}
}

// Learn reads the SAs of a tunnel that is up from GuestTunnelShowCommand output.
func (t *GuestTunnel) Learn(answer string) string {
	t.established = ShowSA{}
	return t.Back(answer)
}

// Back reads the SAs of a tunnel that came back, failing if either SPI matches the previous SAs.
func (t *GuestTunnel) Back(answer string) string {
	now, fault := TunnelBackFault(t.established, []byte(answer))
	if fault == "" {
		t.established = now
	}
	return fault
}

// BurstFault judges the output of a ping of count packets.
func (t *GuestTunnel) BurstFault(output string, count int) string {
	received, err := ParsePingReceivedCount(output)
	if err != nil {
		return err.Error()
	}
	if received != count {
		var tb textbuf.Buffer
		return tb.Int(int64(received)).Str(" of ").Int(int64(count)).Str(" packets through the tunnel were answered").String()
	}
	return ""
}

// StateFault judges what ze and VPP hold once the tunnel is back.
func (t *GuestTunnel) StateFault(doctor, spd, sas string) string {
	return FirstFault(NoSPDConflictFault(doctor), OneSPDFault(spd), TunnelSAsOnlyFault(sas, &t.established))
}

// PortsCLI renders the VPP startup CLI creating the tap51 LAN and tap52 WAN ports.
func PortsCLI() string {
	return joined("create tap id 51 host-if-name ", LANHostIf, "\n",
		"create tap id 52 host-if-name ", WANHostIf, "\n")
}

// BaseFarLinks creates the three namespaces, the bridge-to-peer veth, and peer addresses.
func BaseFarLinks() [][]string {
	return slices.Concat([][]string{
		{"ip", ipNetns, ipAdd, LANNamespace},
		{"ip", ipNetns, ipAdd, PeerNamespace},
		{"ip", ipNetns, ipAdd, WireNamespace},
		{"ip", ipLink, ipAdd, WireIf, ipNetns, WireNamespace, ipType, fwWaitIPVeth,
			ipPeer, ipName, WANHostIf, ipNetns, PeerNamespace},
		{"ip", "-n", WireNamespace, ipLink, ipAdd, WireBridge, ipType, "bridge"},
		{"ip", "-n", WireNamespace, ipLink, ipSet, WireIf, ipMaster, WireBridge},
		{"ip", "-n", WireNamespace, ipLink, ipSet, WireIf, "up"},
		{"ip", "-n", WireNamespace, ipLink, ipSet, WireBridge, "up"},
	}, PeerLinks())
}

// CableLinks attaches VPP's tap51 and tap52 host ports to the LAN and wire namespaces.
func CableLinks() [][]string {
	return slices.Concat([][]string{
		{"ip", ipLink, ipSet, WANHostIf, ipNetns, WireNamespace},
		{"ip", "-n", WireNamespace, ipLink, ipSet, WANHostIf, ipMaster, WireBridge},
		{"ip", "-n", WireNamespace, ipLink, ipSet, WANHostIf, "up"},
	}, LANLinks())
}

// LANLinks moves tap51 into LANNamespace and assigns its address and default route.
func LANLinks() [][]string {
	return [][]string{
		{"ip", ipLink, ipSet, LANHostIf, ipNetns, LANNamespace},
		{"ip", "-n", LANNamespace, ipLink, ipSet, "lo", "up"},
		{"ip", "-n", LANNamespace, ipAddr, fwWaitIPReplace, LANHostIP + "/24", ipDev, LANHostIf},
		{"ip", "-n", LANNamespace, ipLink, ipSet, LANHostIf, "up"},
		{"ip", "-n", LANNamespace, fwWaitIPRoute, fwWaitIPReplace, "0.0.0.0/0", fwWaitIPVia, LANVPPAddr, ipDev, LANHostIf},
	}
}

// PeerLinks configures PeerNamespace once WANHostIf is present in it.
func PeerLinks() [][]string {
	return [][]string{
		{"ip", "-n", PeerNamespace, ipLink, ipSet, "lo", "up"},
		{"ip", "-n", PeerNamespace, ipAddr, fwWaitIPReplace, PeerAddr + "/24", ipDev, WANHostIf},
		{"ip", "-n", PeerNamespace, ipLink, ipSet, WANHostIf, "up"},
		{"ip", "-n", PeerNamespace, ipLink, ipAdd, DstHostIf, ipType, "dummy"},
		{"ip", "-n", PeerNamespace, ipAddr, fwWaitIPReplace, PeerDstIP + "/24", ipDev, DstHostIf},
		{"ip", "-n", PeerNamespace, ipLink, ipSet, DstHostIf, "up"},
		{"ip", "-n", PeerNamespace, fwWaitIPRoute, fwWaitIPReplace, LANSubnet, fwWaitIPVia, GWAddr, ipDev, WANHostIf},
	}
}

// ManagedVPPBlockWithPorts renders the managed vpp and fib blocks for the gateway config.
func ManagedVPPBlockWithPorts(portsCLI, lcp, fib string) string {
	return joined(`vpp {
    enabled true;
    api-socket `, ManagedAPISock, `;
    stats { segment-size 16M; socket-path `, ManagedStatsSock, `; }
    cpu { poll-sleep 1ms; }
    memory { main-heap 128M; buffers 8192; hugepage-size default; }
    plugins { dpdk false; wireguard true; }
    startup-cli-file `, portsCLI, `;
`, lcp, "}\nfib {\n    ", fib, "\n}\n")
}

// InterfacesConfig wraps interface entries under backend vpp.
func InterfacesConfig(entries ...string) string {
	return joined("interface {\n    backend vpp;\n", joined(entries...), "}\n")
}

// EntryConfig renders one interface config block.
func EntryConfig(kind, name string, body ...string) string {
	return joined("    ", kind, " ", name, " {\n", joined(body...), "    }\n")
}

// UnitConfig renders an interface unit block with addresses.
func UnitConfig(id string, addresses ...string) string {
	var tb textbuf.Buffer
	if id == "" {
		tb.Str("        unit default {\n")
	} else {
		tb.Str("        unit v").Str(id).Str(" {\n            vlan-id ").Str(id).Str(";\n")
	}
	for _, address := range addresses {
		family := "ipv4"
		if hasColon(address) {
			family = "ipv6"
		}
		tb.Str("            ").Str(family).Str(" { address [ ").Str(address).Str(" ]; }\n")
	}
	return tb.Str("        }\n").String()
}

func hasColon(s string) bool {
	for i := range len(s) {
		if s[i] == ':' {
			return true
		}
	}
	return false
}

// RenderStaticFIBRoutes appends main-table static routes to tb.
func RenderStaticFIBRoutes(tb *textbuf.Buffer, routes []StaticRoute) {
	if len(routes) == 0 {
		return
	}
	tb.Str("\nstatic {\n    table default {\n")
	for _, route := range routes {
		tb.Str("        route ").Str(route.Prefix).Str(" {\n            next {\n")
		for _, hop := range route.NextHops {
			tb.Str("                hop ").Str(hop).Str(" { }\n")
		}
		tb.Str("            }\n        }\n")
	}
	tb.Str("    }\n}\n")
}

// GWVPNConfig renders the gateway vpn block for the default site-to-site peer.
func GWVPNConfig() string {
	return GWVPNConfigWith(GWPeerConfig())
}

// GWVPNConfigWith renders the gateway vpn block with custom inner blocks.
func GWVPNConfigWith(blocks string) string {
	var tb textbuf.Buffer
	tb.Str(`vpn {
    ipsec {
        backend vpp;
        interface `).Str(WANVPPIf).Str(`;
        unmatched bypass;
        application-override allow;
        ike-group IKE-VPP {
            key-exchange ikev2;
            lifetime 28800;
            proposal 1 {
                encryption aes256gcm;
                hash sha256;
                dh-group 14;
            }
        }
        esp-group ESP-VPP {
            lifetime 3600;
            pfs disable;
            proposal 1 {
                encryption aes256gcm;
            }
        }
`).Str(blocks).Str(`    }
}
`)
	return tb.String()
}

// GWPeerConfig renders the site-to-site peer block for GWPeerName.
func GWPeerConfig() string {
	var tb textbuf.Buffer
	tb.Str(`        site-to-site {
            peer `).Str(GWPeerName).Str(` {
                ike-group IKE-VPP;
                esp-group ESP-VPP;
                connection-type initiate;
                local-address `).Str(GWAddr).Str(`;
                remote-address `).Str(PeerAddr).Str(`;
                icmp-error-check false;
                authentication {
                    mode pre-shared-secret;
                    local-id `).Quoted(GWAddr).Str(`;
                    remote-id `).Quoted(PeerAddr).Str(`;
                    pre-shared-secret `).Quoted(PSK).Str(`;
                }
                traffic-selector 1 {
                    local {
                        prefix `).Str(LANSubnet).Str(`;
                    }
                    remote {
                        prefix `).Str(PeerSubnet).Str(`;
                    }
                }
            }
        }
`)
	return tb.String()
}

func joined(parts ...string) string {
	var tb textbuf.Buffer
	for _, part := range parts {
		tb.Str(part)
	}
	return tb.String()
}
