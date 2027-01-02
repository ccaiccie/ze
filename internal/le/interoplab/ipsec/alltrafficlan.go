// Design: docs/architecture/testing/interop.md -- all-traffic-of-a-lan, F-1 against strongSwan
// Related: helpers.go -- establish, verifyESPDirectionsToward, requireLosslessPingFrom, espBothDirections
// Related: spddiscard.go -- requireESPStill
// Related: vtispd.go -- xfrmStat
// Related: checkers.go -- scenarioCheckers names the checker

package ipsec

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ze-software/ze/internal/core/textbuf"
)

const (
	allTrafficLANScenario = "all-traffic-of-a-lan"

	lanPeer = "lan"
	lanHost = 9
	lanIP   = "172.28.0.9"

	allLANPrefix       = "10.2.0.0/24"
	allLANZeAddr       = "10.2.0.1"
	allLANHostAddr     = "10.2.0.10"
	allLANPeerHostAddr = "10.2.0.20"
	allLANFarAddr      = "198.51.100.5"
	allLANInternetAddr = "203.0.113.5"
	allLANForgedSrc    = "198.51.100.99"

	allLANEchoes           = 3
	xfrmStatInTmplMismatch = "XfrmInTmplMismatch"
)

// checkAllTrafficOfALAN proves AC-1 of spec-ipsec-tunnel-for-every-address-drops-the-lan:
// F-1 (`local prefix 10.2.0.0/24`, `remote prefix 0.0.0.0/0`, `icmp-error-check false`,
// and `policy lan-stays-here action bypass order 1999`) carries all IPv4 LAN traffic
// over the tunnel while keeping LAN-to-Ze communication in the clear and dropping
// forged clear WAN packets whose source is behind the tunnel.
//
//  1. Establish the IKE SA and Child SA (10.2.0.0/24 <-> 0.0.0.0/0) on both peers.
//  2. Configure Ze's LAN IP (10.2.0.1), the separate LAN host container (10.2.0.10),
//     and strongSwan's far-end (198.51.100.5) and Internet (203.0.113.5) targets.
//  3. LAN host (10.2.0.10) -> host behind tunnel (198.51.100.5) and -> Internet
//     (203.0.113.5): lossless echo replies back to the LAN host, all four simplex ESP
//     SAs advance.
//  4. LAN host (10.2.0.10) <-> Ze's LAN IP (10.2.0.1) in both directions: lossless
//     echoes via `lan-stays-here` in the clear, all four ESP SA counters unchanged.
//  5. Forged clear packets from the WAN with source 198.51.100.99 toward both Ze's
//     LAN IP (10.2.0.1, IN) and a LAN host (10.2.0.20, FWD): 100% packet loss,
//     Ze's XfrmInTmplMismatch rises by at least the packets sent, ESP untouched.
func checkAllTrafficOfALAN(ctx context.Context, lab *scenarioLab) error {
	fail := func(assertion int, cause error) error {
		var tb textbuf.Buffer
		tb.Str("scenario ").Str(allTrafficLANScenario).Str(" assertion ").Str(strconv.Itoa(assertion)).Str(": ").Err(cause)
		return errors.New(tb.String())
	}

	if err := establish(ctx, lab); err != nil {
		return fail(1, err)
	}
	for _, peer := range []string{zePeer, swanPeer} {
		if _, err := lab.waitXFRM(ctx, peer); err != nil {
			return fail(1, err)
		}
	}
	if err := lab.waitZeSelectors(ctx, allLANPrefix, "0.0.0.0/0"); err != nil {
		return fail(1, err)
	}
	if err := lab.allTrafficLANNetworks(ctx); err != nil {
		return fail(2, err)
	}

	for _, probe := range []pingProbe{
		{peer: lanPeer, target: allLANFarAddr, source: allLANHostAddr},
		{peer: lanPeer, target: allLANInternetAddr, source: allLANHostAddr},
	} {
		msg := "LAN host to " + probe.target + " did not cross the tunnel and return"
		if err := lab.verifyESPDirectionsToward(ctx, msg, probe, espBothDirections); err != nil {
			return fail(3, err)
		}
	}

	if err := lab.requireClearLANRoundTrips(ctx); err != nil {
		return fail(4, err)
	}
	if err := lab.requireForgedClearDropped(ctx); err != nil {
		return fail(5, err)
	}
	return nil
}

func (l *scenarioLab) allTrafficLANNetworks(ctx context.Context) error {
	steps := []struct {
		peer    string
		command []string
	}{
		{zePeer, []string{"sh", "-c", "echo 1 > /proc/sys/net/ipv4/ip_forward"}},
		{zePeer, []string{"ip", ipObjectAddress, ipWordReplace, allLANZeAddr + "/32", ipArgDev, "lo"}},
		{zePeer, []string{"ip", ipWordRoute, ipWordReplace, allLANPrefix, ipWordVia, lanIP, ipArgDev, containerInterface, ipWordSrc, allLANZeAddr}},
		{zePeer, []string{"ip", ipWordRoute, ipWordReplace, "198.51.100.0/24", ipWordVia, swanIP, ipArgDev, containerInterface}},
		{zePeer, []string{"ip", ipWordRoute, ipWordReplace, "203.0.113.0/24", ipWordVia, swanIP, ipArgDev, containerInterface}},

		{swanPeer, []string{"ip", ipObjectAddress, ipWordReplace, allLANFarAddr + "/32", ipArgDev, "lo"}},
		{swanPeer, []string{"ip", ipObjectAddress, ipWordReplace, allLANInternetAddr + "/32", ipArgDev, "lo"}},
		{swanPeer, []string{"ip", ipWordRoute, ipWordReplace, allLANPrefix, ipArgDev, containerInterface}},

		{lanPeer, []string{"ip", ipObjectAddress, ipWordReplace, allLANHostAddr + "/32", ipArgDev, "lo"}},
		{lanPeer, []string{"ip", ipObjectAddress, ipWordReplace, allLANForgedSrc + "/32", ipArgDev, "lo"}},
		{lanPeer, []string{"ip", ipWordRoute, ipWordReplace, allLANZeAddr + "/32", ipWordVia, zeIP, ipArgDev, containerInterface, ipWordSrc, allLANHostAddr}},
		{lanPeer, []string{"ip", ipWordRoute, ipWordReplace, allLANPeerHostAddr + "/32", ipWordVia, zeIP, ipArgDev, containerInterface}},
		{lanPeer, []string{"ip", ipWordRoute, ipWordReplace, allLANFarAddr + "/32", ipWordVia, zeIP, ipArgDev, containerInterface, ipWordSrc, allLANHostAddr}},
		{lanPeer, []string{"ip", ipWordRoute, ipWordReplace, allLANInternetAddr + "/32", ipWordVia, zeIP, ipArgDev, containerInterface, ipWordSrc, allLANHostAddr}},
	}
	for _, step := range steps {
		if output, err := l.exec(ctx, step.peer, step.command...); err != nil {
			return fmt.Errorf("%s: %s: %w: %s", step.peer, strings.Join(step.command, " "), err, output)
		}
	}
	return nil
}

func (l *scenarioLab) requireClearLANRoundTrips(ctx context.Context) error {
	before, err := l.espCounters(ctx, espBothDirections)
	if err != nil {
		return err
	}
	for _, probe := range []pingProbe{
		{peer: lanPeer, target: allLANZeAddr, source: allLANHostAddr},
		{peer: zePeer, target: allLANHostAddr, source: allLANZeAddr},
	} {
		if err := l.requireLosslessPingFrom(ctx, probe, allLANEchoes); err != nil {
			return fmt.Errorf("clear LAN traffic via lan-stays-here failed (%s -> %s): %w", probe.source, probe.target, err)
		}
	}
	after, err := l.espCounters(ctx, espBothDirections)
	if err != nil {
		return err
	}
	for _, want := range espBothDirections {
		if err := requireESPStill(before[want.peer], after[want.peer], want); err != nil {
			return fmt.Errorf("clear LAN traffic entered ESP tunnel: %w", err)
		}
	}
	return nil
}

func (l *scenarioLab) requireForgedClearDropped(ctx context.Context) error {
	mismatchBefore, err := l.xfrmStat(ctx, xfrmStatInTmplMismatch)
	if err != nil {
		return err
	}
	before, err := l.espCounters(ctx, espBothDirections)
	if err != nil {
		return err
	}
	targets := []string{allLANZeAddr, allLANPeerHostAddr}
	for _, target := range targets {
		probe := pingProbe{peer: lanPeer, target: target, source: allLANForgedSrc}
		output := l.execQuiet(ctx, probe.peer, pingCommand(probe, allLANEchoes)...)
		loss, err := pingLoss(output)
		if err != nil {
			return fmt.Errorf("forged clear ping %s -> %s %w", probe.source, probe.target, err)
		}
		if loss != 100 {
			return fmt.Errorf("forged clear ping %s -> %s lost %g%%, want 100%% dropped: %s",
				probe.source, probe.target, loss, output)
		}
	}
	mismatchAfter, err := l.xfrmStat(ctx, xfrmStatInTmplMismatch)
	if err != nil {
		return err
	}
	sent := uint64(allLANEchoes * len(targets))
	if mismatchAfter < mismatchBefore+sent {
		return fmt.Errorf("ze's %s rose from %d to %d for %d forged clear probes, want >= %d",
			xfrmStatInTmplMismatch, mismatchBefore, mismatchAfter, sent, mismatchBefore+sent)
	}
	after, err := l.espCounters(ctx, espBothDirections)
	if err != nil {
		return err
	}
	for _, want := range espBothDirections {
		if err := requireESPStill(before[want.peer], after[want.peer], want); err != nil {
			return fmt.Errorf("forged clear traffic moved ESP counters: %w", err)
		}
	}
	return nil
}
