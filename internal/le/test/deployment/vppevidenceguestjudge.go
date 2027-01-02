// Design: docs/architecture/testing/interop.md -- a restart of ze beside a VPP in its systemd unit
// Overview: vppevidenceguest.go -- the tunnel in the guest
// Related: ipsecguest/judge.go -- shared judge implementation kept in leaf package ipsecguest
package testdeployment

import "github.com/ze-software/ze/internal/le/test/deployment/ipsecguest"

// GuestRestart re-exports ipsecguest.GuestRestart for testdeployment callers.
type GuestRestart = ipsecguest.GuestRestart

// ParseGuestRestart forwards to ipsecguest.ParseGuestRestart.
var ParseGuestRestart = ipsecguest.ParseGuestRestart

var controlPacket = ipsecguest.ControlPacket
