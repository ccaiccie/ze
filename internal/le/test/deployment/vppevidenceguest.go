// Design: docs/architecture/testing/interop.md -- a restart of ze beside a VPP in its systemd unit
// Detail: vppevidenceguestjudge.go -- what the capture of such a restart has to show
// Related: ipsecguest/tunnel.go -- shared implementation kept in leaf package ipsecguest
package testdeployment

import "github.com/ze-software/ze/internal/le/test/deployment/ipsecguest"

const (
	GuestTunnelPeerNamespace = ipsecguest.GuestTunnelPeerNamespace
	GuestTunnelWANPort       = ipsecguest.GuestTunnelWANPort
	GuestTunnelShowCommand   = ipsecguest.GuestTunnelShowCommand
	GuestTunnelDoctorCommand = ipsecguest.GuestTunnelDoctorCommand
	GuestTunnelSPDCommand    = ipsecguest.GuestTunnelSPDCommand
	GuestTunnelSACommand     = ipsecguest.GuestTunnelSACommand
)

// GuestTunnel re-exports ipsecguest.GuestTunnel for testdeployment callers.
type GuestTunnel = ipsecguest.GuestTunnel
