// Design: docs/plugin-development/metrics.md -- DHCP, RA, and PPPoE subjects in the metrics
// Related: metric_dhcp.go, metric_ra.go, metric_pppoe.go -- declarations and reporters under test

package iface

import (
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ze-software/ze/internal/core/metrics"
	"github.com/ze-software/ze/internal/core/slogutil"
	"github.com/ze-software/ze/pkg/ze"
)

// unitState answers the active state at 1 for an interface/unit pair in a subject scrape.
func (l subjectLines) unitState(t *testing.T, about, ifaceName, unit string) string {
	t.Helper()
	unitPart := ""
	if unit != "" {
		unitPart = `,unit="` + unit + `"`
	}
	start := `ze_interface_state{about="` + about + `",interface="` + ifaceName + `",state="`
	found := false
	var holds []string
	for line, value := range l {
		rest, ok := strings.CutPrefix(line, start)
		if !ok {
			continue
		}
		word, rest2, hasQuote := strings.Cut(rest, `"`)
		if !hasQuote {
			continue
		}
		if rest2 != unitPart+"}" {
			continue
		}
		found = true
		if value == 1 {
			holds = append(holds, word)
		}
	}
	if !found {
		return noLines
	}
	require.Len(t, holds, 1, "%s %s/%s does not have one active state: %v", about, ifaceName, unit, l)
	return holds[0]
}

// VALIDATES: spec-metrics-one-form-1-interfaces AC-5 and AC-6 -- dhcp and dhcpv6 emit every
// state line and track waiting, present, missing, unreadable, not-configured, disabled, and
// prefix-only.
func TestDHCPStates(t *testing.T) {
	isolateMetricObjects(t)
	cfg := &ifaceConfig{
		Ethernet: []ifaceEntry{
			{
				Name: "wan0",
				Units: []unitEntry{
					{Label: "0", IPv4: &ipv4Settings{DHCP: &dhcpUnitConfig{Enabled: true}}, IPv6: &ipv6Settings{DHCPv6: &dhcpv6UnitConfig{Enabled: true}}},
					{Label: "1"},
				},
			},
			{
				Name: "wan1", Disable: true,
				Units: []unitEntry{
					{Label: "0", IPv4: &ipv4Settings{DHCP: &dhcpUnitConfig{Enabled: true}}, IPv6: &ipv6Settings{DHCPv6: &dhcpv6UnitConfig{Enabled: true}}},
				},
			},
		},
	}
	settleMetricObjects(cfg)
	lines := scrapeSubjects(t)
	assert.Equal(t, stateUnreadable, lines.unitState(t, aboutDHCP, "wan0", "0"))
	assert.Equal(t, stateNotConfigured, lines.unitState(t, aboutDHCP, "wan0", "1"))
	assert.Equal(t, stateDisabled, lines.unitState(t, aboutDHCP, "wan1", "0"))
	assert.Equal(t, stateUnreadable, lines.unitState(t, aboutDHCPv6, "wan0", "0"))
	assert.Equal(t, stateNotConfigured, lines.unitState(t, aboutDHCPv6, "wan0", "1"))
	assert.Equal(t, stateDisabled, lines.unitState(t, aboutDHCPv6, "wan1", "0"))

	ReportDHCPv4State("wan0", "0", DHCPMetricWaiting)
	assert.Equal(t, "waiting", scrapeSubjects(t).unitState(t, aboutDHCP, "wan0", "0"))
	ReportDHCPv4State("wan0", "0", DHCPMetricPresent)
	assert.Equal(t, statePresent, scrapeSubjects(t).unitState(t, aboutDHCP, "wan0", "0"))
	ReportDHCPv4State("wan0", "0", DHCPMetricMissing)
	assert.Equal(t, stateMissing, scrapeSubjects(t).unitState(t, aboutDHCP, "wan0", "0"))

	ReportDHCPv6State("wan0", "0", DHCPMetricWaiting)
	assert.Equal(t, "waiting", scrapeSubjects(t).unitState(t, aboutDHCPv6, "wan0", "0"))
	ReportDHCPv6State("wan0", "0", DHCPMetricPrefixOnly)
	assert.Equal(t, "prefix-only", scrapeSubjects(t).unitState(t, aboutDHCPv6, "wan0", "0"))
	ReportDHCPv6State("wan0", "0", DHCPMetricPresent)
	assert.Equal(t, statePresent, scrapeSubjects(t).unitState(t, aboutDHCPv6, "wan0", "0"))
	ReportDHCPv6State("wan0", "0", DHCPMetricMissing)
	assert.Equal(t, stateMissing, scrapeSubjects(t).unitState(t, aboutDHCPv6, "wan0", "0"))
}

// VALIDATES: spec-metrics-one-form-1-interfaces -- when a DHCP client or router-advertisement
// sender cannot start (factory fails, no factory in build, or no event bus), its subject
// state becomes missing rather than staying unreadable.
func TestDHCPClientThatCannotStartIsMissing(t *testing.T) {
	isolateMetricObjects(t)
	cfg := &ifaceConfig{
		Ethernet: []ifaceEntry{{
			Name: "wan0",
			Units: []unitEntry{{
				Label: "0",
				IPv4:  &ipv4Settings{DHCP: &dhcpUnitConfig{Enabled: true}},
				IPv6: &ipv6Settings{
					DHCPv6:              &dhcpv6UnitConfig{Enabled: true, PDRequested: true},
					RouterAdvertisement: &raUnitConfig{Enabled: true},
				},
			}},
		}},
	}
	log := slogutil.DiscardLogger()

	prevDHCP := dhcpClientFactory
	t.Cleanup(func() { dhcpClientFactory = prevDHCP })
	prevRA := raSenderFactory
	t.Cleanup(func() { raSenderFactory = prevRA })

	// 1. Factory fails on start.
	settleMetricObjects(cfg)
	SetDHCPClientFactory(func(string, string, ze.EventBus, bool, bool, string, string, bool, int, string, string, int, string, string) (DHCPStopper, error) {
		return nil, errors.New("start refused")
	})
	SetRASenderFactory(func(RASenderSpec) (RASender, error) {
		return nil, errors.New("ra bind refused")
	})
	reconcileDHCP(cfg, newRecordingEventBus(), map[dhcpUnitKey]dhcpEntry{}, log)
	reconcileRA(cfg, map[raUnitKey]raEntry{}, log)
	lines := scrapeSubjects(t)
	assert.Equal(t, stateMissing, lines.unitState(t, aboutDHCP, "wan0", "0"))
	assert.Equal(t, stateMissing, lines.unitState(t, aboutDHCPv6, "wan0", "0"))
	assert.Equal(t, stateMissing, lines.unitState(t, aboutDelegatedPrefix, "wan0", "0"))
	assert.Equal(t, stateMissing, lines.unitState(t, aboutRA, "wan0", "0"))

	// 2. Build without factories (nil).
	isolateMetricObjects(t)
	settleMetricObjects(cfg)
	dhcpClientFactory = nil
	raSenderFactory = nil
	reconcileDHCP(cfg, newRecordingEventBus(), map[dhcpUnitKey]dhcpEntry{}, log)
	reconcileRA(cfg, map[raUnitKey]raEntry{}, log)
	lines = scrapeSubjects(t)
	assert.Equal(t, stateMissing, lines.unitState(t, aboutDHCP, "wan0", "0"))
	assert.Equal(t, stateMissing, lines.unitState(t, aboutDHCPv6, "wan0", "0"))
	assert.Equal(t, stateMissing, lines.unitState(t, aboutDelegatedPrefix, "wan0", "0"))
	assert.Equal(t, stateMissing, lines.unitState(t, aboutRA, "wan0", "0"))

	// 3. No event bus (eb == nil paths).
	isolateMetricObjects(t)
	settleMetricObjects(cfg)
	markDHCPMissing(cfg)
	markRAMissing(cfg)
	lines = scrapeSubjects(t)
	assert.Equal(t, stateMissing, lines.unitState(t, aboutDHCP, "wan0", "0"))
	assert.Equal(t, stateMissing, lines.unitState(t, aboutDHCPv6, "wan0", "0"))
	assert.Equal(t, stateMissing, lines.unitState(t, aboutDelegatedPrefix, "wan0", "0"))
	assert.Equal(t, stateMissing, lines.unitState(t, aboutRA, "wan0", "0"))
}

// VALIDATES: spec-metrics-one-form-1-interfaces AC-13 and AC-26 -- ze_daemon_state{about="dhcp-auto"}
// reports not-configured, disabled, unreadable, missing, and present; when present, dhcp of
// the resolved configured interface stays on across reloads until selection changes or ends.
func TestDHCPAutoStates(t *testing.T) {
	isolateMetricObjects(t)
	stub, restore := withStubBackend(t, nil)
	stub.Backend = newEngineKernel(t)
	defer restore()

	prevDHCP := dhcpClientFactory
	t.Cleanup(func() { dhcpClientFactory = prevDHCP })
	SetDHCPClientFactory(func(string, string, ze.EventBus, bool, bool, string, string, bool, int, string, string, int, string, string) (DHCPStopper, error) {
		return nil, errors.New("cannot start client")
	})

	log := slogutil.DiscardLogger()
	eb := newRecordingEventBus()

	// Not configured.
	cfgOff := &ifaceConfig{}
	settleMetricObjects(cfgOff)
	assert.Equal(t, stateNotConfigured, scrapeSubjects(t).state(t, metricTargetDaemon, aboutDHCPAuto, ""))

	// Disabled by an explicit DHCP block.
	cfgDisabled := &ifaceConfig{
		DHCPAuto: true,
		Ethernet: []ifaceEntry{{Name: "lan0", Units: []unitEntry{{Label: "0", IPv4: &ipv4Settings{DHCP: &dhcpUnitConfig{Enabled: true}}}}}},
	}
	settleMetricObjects(cfgDisabled)
	assert.Equal(t, stateDisabled, scrapeSubjects(t).state(t, metricTargetDaemon, aboutDHCPAuto, ""))

	// Missing when no ethernet interface exists.
	cfgAuto := &ifaceConfig{
		DHCPAuto: true,
		Ethernet: []ifaceEntry{{Name: "wan0", OSName: "eth0"}},
	}
	extendMetricObjects(cfgAuto)
	settleMetricObjects(cfgAuto)
	reconcileDHCP(cfgAuto, eb, map[dhcpUnitKey]dhcpEntry{}, log)
	assert.Equal(t, stateMissing, scrapeSubjects(t).state(t, metricTargetDaemon, aboutDHCPAuto, ""))

	// Unreadable when listing interfaces fails.
	stub.err = errors.New("backend list failed")
	reconcileDHCP(cfgAuto, eb, map[dhcpUnitKey]dhcpEntry{}, log)
	assert.Equal(t, stateUnreadable, scrapeSubjects(t).state(t, metricTargetDaemon, aboutDHCPAuto, ""))

	// Present when eth0 appears; resolved to configured name wan0 (AC-13) and missing when
	// client creation fails (AC-26).
	stub.err = nil
	stub.interfaces = []InterfaceInfo{card("eth0", 2, 0)}
	reconcileDHCP(cfgAuto, eb, map[dhcpUnitKey]dhcpEntry{}, log)
	lines := scrapeSubjects(t)
	assert.Equal(t, statePresent, lines.state(t, metricTargetDaemon, aboutDHCPAuto, ""))
	assert.Equal(t, stateMissing, lines.unitState(t, aboutDHCP, "wan0", ""))
	assert.Equal(t, noLines, lines.unitState(t, aboutDHCP, "eth0", ""))

	// Preserved across an accepted commit while client keeps running.
	settleMetricObjects(cfgAuto)
	assert.Equal(t, stateMissing, scrapeSubjects(t).unitState(t, aboutDHCP, "wan0", ""))

	// Turning dhcp-auto off clears the remembered target and sets not-configured.
	settleMetricObjects(cfgOff)
	lines = scrapeSubjects(t)
	assert.Equal(t, stateNotConfigured, lines.state(t, metricTargetDaemon, aboutDHCPAuto, ""))
	assert.Equal(t, noLines, lines.unitState(t, aboutDHCP, "wan0", ""))
}

// VALIDATES: spec-metrics-one-form-1-interfaces -- two PD-enabled units on one interface (one
// with a vlan-id) and a pppoe-client each have their own state and ze_interface_prefixes count
// under the configured interface name.
func TestDelegatedPrefixOfTwoUnits(t *testing.T) {
	isolateMetricObjects(t)
	cfg := &ifaceConfig{
		Ethernet: []ifaceEntry{{
			Name: "wan0",
			Units: []unitEntry{
				{Label: "0", IPv6: &ipv6Settings{DHCPv6: &dhcpv6UnitConfig{Enabled: true, PDRequested: true}}},
				{Label: "100", VLANID: 100, IPv6: &ipv6Settings{DHCPv6: &dhcpv6UnitConfig{Enabled: true, PDRequested: true}}},
			},
		}},
		PPPoEClient: []pppoeClientEntry{{
			Name: "pppoe0",
			IPv6: PPPoEClientIPv6{Enabled: true, DHCPv6: dhcpv6UnitConfig{Enabled: true, PDRequested: true}},
		}},
	}
	settleMetricObjects(cfg)

	ReportDelegatedPrefixState("wan0", "0", DHCPMetricPresent, 1)
	ReportDelegatedPrefixState("wan0", "100", DHCPMetricPresent, 2)
	ReportDelegatedPrefixState("pppoe0", "", DHCPMetricPresent, 3)

	lines := scrapeSubjects(t)
	assert.Equal(t, statePresent, lines.unitState(t, aboutDelegatedPrefix, "wan0", "0"))
	assert.Equal(t, statePresent, lines.unitState(t, aboutDelegatedPrefix, "wan0", "100"))
	assert.Equal(t, statePresent, lines.unitState(t, aboutDelegatedPrefix, "pppoe0", ""))
	assert.InDelta(t, 1, lines.number(t, `ze_interface_prefixes{about="delegated-prefix",interface="wan0",unit="0"}`), 0)
	assert.InDelta(t, 2, lines.number(t, `ze_interface_prefixes{about="delegated-prefix",interface="wan0",unit="100"}`), 0)
	assert.InDelta(t, 3, lines.number(t, `ze_interface_prefixes{about="delegated-prefix",interface="pppoe0"}`), 0)

	// Record/expiry in delegated_lease still leaves table intact without panicking.
	heldDelegations.record("pppoe0", netip.MustParsePrefix("2001:db8:1::/56"), time.Now(), 0, 0)
}

// VALIDATES: spec-metrics-one-form-1-interfaces AC-27 -- pppoe-client and pppoe-ipv6cp states,
// missing when no dialer exists, and renegotiation counts.
func TestPPPoEClientStates(t *testing.T) {
	isolateMetricObjects(t)
	cfg := &ifaceConfig{
		PPPoEClient: []pppoeClientEntry{
			{Name: "ppp0", SourceInterface: "eth0"},
			{Name: "ppp1", SourceInterface: "eth1", IPv6: PPPoEClientIPv6{Enabled: true}},
			{Name: "pppOff", Disable: true, SourceInterface: "eth2", IPv6: PPPoEClientIPv6{Enabled: true}},
		},
	}
	settleMetricObjects(cfg)

	lines := scrapeSubjects(t)
	assert.Equal(t, stateNotConfigured, lines.state(t, metricTargetInterface, aboutPPPoEIPv6CP, "ppp0"))
	assert.Equal(t, stateUnreadable, lines.state(t, metricTargetInterface, aboutPPPoEIPv6CP, "ppp1"))
	assert.Equal(t, stateDisabled, lines.state(t, metricTargetInterface, aboutPPPoEClient, "pppOff"))
	assert.Equal(t, stateDisabled, lines.state(t, metricTargetInterface, aboutPPPoEIPv6CP, "pppOff"))

	// Without a dialer (e.g. build without ze_l2tp), active PPPoE clients show missing and IPv6CP shows down.
	prevDialer := pppoeDialerVar
	t.Cleanup(func() { pppoeDialerVar = prevDialer })
	pppoeDialerVar = nil
	reconcilePPPoEClients(cfg, map[string]*PPPoEClient{}, &sync.Mutex{}, slogutil.DiscardLogger(), nil)
	lines = scrapeSubjects(t)
	assert.Equal(t, stateMissing, lines.state(t, metricTargetInterface, aboutPPPoEClient, "ppp0"))
	assert.Equal(t, stateMissing, lines.state(t, metricTargetInterface, aboutPPPoEClient, "ppp1"))
	assert.Equal(t, "down", lines.state(t, metricTargetInterface, aboutPPPoEIPv6CP, "ppp1"))

	// Session transitions and IPv6CP opened/closed + renegotiations.
	pppoeClientSubject.SetState(metrics.ObjectName{"ppp0"}, pppoeDiscovery)
	assert.Equal(t, "discovery", scrapeSubjects(t).state(t, metricTargetInterface, aboutPPPoEClient, "ppp0"))
	pppoeClientSubject.SetState(metrics.ObjectName{"ppp0"}, pppoeUp)
	pppoeClientSubject.SetState(metrics.ObjectName{"ppp0"}, pppoeDisconnected)
	assert.Equal(t, "disconnected", scrapeSubjects(t).state(t, metricTargetInterface, aboutPPPoEClient, "ppp0"))

	CountPPPoERenegotiation("ppp0")
	RecordPPPoEIPv6CPOpened("ppp0", true) // not-configured without ipv6
	RecordPPPoEIPv6CPOpened("ppp1", true)
	lines = scrapeSubjects(t)
	assert.Equal(t, stateNotConfigured, lines.state(t, metricTargetInterface, aboutPPPoEIPv6CP, "ppp0"))
	assert.Equal(t, "opened", lines.state(t, metricTargetInterface, aboutPPPoEIPv6CP, "ppp1"))
	assert.InDelta(t, 1, lines.number(t, `ze_interface_events_total{about="pppoe-client",interface="ppp0",result="renegotiated"}`), 0)

	RecordPPPoEIPv6CPOpened("ppp1", false)
	assert.Equal(t, "down", scrapeSubjects(t).state(t, metricTargetInterface, aboutPPPoEIPv6CP, "ppp1"))
}

// VALIDATES: spec-metrics-one-form-1-interfaces AC-30 -- after starting with an empty
// interface configuration, every subject owned by "interface" has completed initial
// reconciliation.
func TestInterfacePluginReconcilesEverySubject(t *testing.T) {
	startMetricEngine(t, `"dummy":{}`)
	subjects := metrics.SubjectsOwnedBy(componentNameInterface)
	require.NotEmpty(t, subjects)
	for _, s := range subjects {
		form := s.Form()
		assert.True(t, s.Complete(), "subject %s/%s not complete after empty configure", form.Target, form.About)
	}
}
