// Design: docs/architecture/testing/interop.md -- a new ze beside the VPP of the one that was killed
// Overview: vppevidencememoryreturn.go -- the checks whose answers these functions judge
// Related: vppevidencememoryjudge.go -- the judges of the other checks of this lab
//
// A verdict is the empty string, or what is wrong.
package testdeployment

import (
	"errors"
	"strconv"
	"strings"

	"github.com/ze-software/ze/internal/core/textbuf"
	"github.com/ze-software/ze/internal/le/test/deployment/ipsecguest"
)

const (
	// spdLookupGroup is how many outbound IPv4 entries VPP v26.06 reads at a time
	// (docs/architecture/ike/ipsec-8-ikev2-child-xfrm.md, "Facts").
	spdLookupGroup = 4

	// The first and the last address of ipsecTunnelLanSubnet, as VPP prints the range.
	ipsecTunnelLanFirst = ipsecguest.LANFirst
	ipsecTunnelLanLast  = ipsecguest.LANLast
)

var spdConflictCodes = ipsecguest.SPDConflictCodes

func spdConflictFault(doctor string) string { return ipsecguest.SPDConflictFault(doctor) }

func noSPDConflictFault(doctor string) string { return ipsecguest.NoSPDConflictFault(doctor) }

func tunnelBackFault(old ipsecTunnelShowSA, raw []byte) (ipsecTunnelShowSA, string) {
	return ipsecguest.TunnelBackFault(old, raw)
}

func oneSPDFault(all string) string { return ipsecguest.OneSPDFault(all) }

func tunnelSAsOnlyFault(summary string, tunnel *ipsecTunnelShowSA) string {
	return ipsecguest.TunnelSAsOnlyFault(summary, tunnel)
}

// returnWireFault judges the cable from before the new ze started until its tunnel was
// judged. Both tunnels owe packets only when tunnelBack says that the tunnel came back.
// Cleartext is a fault in either case.
func returnWireFault(wire *wireTraffic, tunnelBack bool) string {
	floor := 0
	if tunnelBack {
		floor = memoryDirectionFloor
	}
	return wireEncryptedFault(wire, floor)
}

// sharedGroupPosition answers the place of the tunnel entry in the outbound list of VPP.
// It is an error when no entry of the same group of four stands before it with the same
// local addresses, because nothing could then make VPP pass over the tunnel entry. Only
// the tunnel entry and those of memoryOperatorEntries have these local addresses, and they
// have the same remote ones.
func sharedGroupPosition(entries []vppSPDEntry) (int, error) {
	local := tbDetail("local addr range ", ipsecTunnelLanFirst, " - ", ipsecTunnelLanLast, " ")
	tunnel := -1
	for i, entry := range entries {
		if !strings.Contains(entry.head, ipsecTunnelActionProtStr) {
			continue
		}
		if tunnel >= 0 {
			return 0, errors.New("VPP holds two outbound tunnel entries")
		}
		tunnel = i
	}
	if tunnel < 0 {
		return 0, errors.New("VPP holds no outbound tunnel entry")
	}
	if !strings.HasPrefix(entries[tunnel].local, local) {
		return 0, errors.New(tbDetail("the outbound tunnel entry does not have the addresses of the LAN: ", entries[tunnel].local))
	}
	for i := tunnel - tunnel%spdLookupGroup; i < tunnel; i++ {
		if strings.HasPrefix(entries[i].local, local) {
			return tunnel, nil
		}
	}
	return 0, errors.New(tbDetail("the outbound tunnel entry is at place ", strconv.Itoa(tunnel),
		" of the list, and no entry of its group of four stands before it with the same addresses"))
}

// skippedEntryFault judges a ping of memoryBurst packets whose tunnel entry stands behind
// an entry for another protocol.
func skippedEntryFault(wire *wireTraffic, received int) string {
	const cause = "VPP passes over an IPsec entry: the tunnel entry stands in one group of four with an earlier entry " +
		"of the same addresses and another protocol, and VPP does not try it. "
	var tb textbuf.Buffer
	if leaked := wire.ClearOut + wire.ClearIn; leaked > 0 {
		return tb.Str(cause).Int(int64(leaked)).Str(" packets of a protected network were on the cable in the clear").String()
	}
	if wire.ESPOut < memoryBurst {
		return tb.Str(cause).Str("Of ").Int(memoryBurst).Str(" packets for the tunnel, ").Int(int64(wire.ESPOut)).Str(" left encrypted").String()
	}
	// VPP encrypted each packet, so this fault has another cause.
	if received != memoryBurst {
		return tb.Int(int64(received)).Str(" of ").Int(memoryBurst).Str(" packets were answered, and VPP encrypted each of them").String()
	}
	return ""
}
