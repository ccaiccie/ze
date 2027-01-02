// Design: docs/plugin-development/metrics.md -- DHCP, DHCPv6, and delegated prefixes in the metrics
// Overview: metric_objects.go -- the interfaces of a configuration, and when an object comes and goes
// Related: internal/plugins/iface/dhcp -- the DHCP client that writes these states and prefix counts
// Related: register.go -- reconcileDHCP, which sets waiting, missing, and dhcp-auto state

package iface

import (
	"log/slog"
	"slices"
	"sync"

	"github.com/ze-software/ze/internal/core/metrics"
)

const metricLabelUnit = "unit"

// The states of the subject dhcp.
const (
	dhcpNotConfigured metrics.State = iota
	dhcpDisabled
	dhcpWaiting
	dhcpPresent
	dhcpMissing
	dhcpUnreadable
)

// The states of the subject dhcpv6.
const (
	dhcpv6NotConfigured metrics.State = iota
	dhcpv6Disabled
	dhcpv6Waiting
	dhcpv6Present
	dhcpv6PrefixOnly
	dhcpv6Missing
	dhcpv6Unreadable
)

// The states of the subject delegated-prefix.
const (
	dpNotConfigured metrics.State = iota
	dpDisabled
	dpWaiting
	dpPresent
	dpMissing
	dpUnreadable
)

// The states of the daemon subject dhcp-auto.
const (
	dhcpAutoNotConfigured metrics.State = iota
	dhcpAutoDisabled
	dhcpAutoPresent
	dhcpAutoMissing
	dhcpAutoUnreadable
)

const (
	aboutDHCP            = "dhcp"
	aboutDHCPv6          = "dhcpv6"
	aboutDelegatedPrefix = "delegated-prefix"
	aboutDHCPAuto        = "dhcp-auto"
	numberPrefixes       = "prefixes"
	metricStateWaiting   = "waiting"
)

// dhcpSubject reports the DHCPv4 lease state of each configured unit, and of an interface or
// device without units.
var dhcpSubject = metrics.MustDeclareSubject(metrics.SubjectDeclaration{
	Target: metricTargetInterface,
	About:  aboutDHCP,
	Labels: []string{metricTargetInterface, metricLabelUnit},
	States: []string{
		dhcpNotConfigured: metricStateNotConfigured,
		dhcpDisabled:      metricStateDisabled,
		dhcpWaiting:       metricStateWaiting,
		dhcpPresent:       metricStatePresent,
		dhcpMissing:       metricStateMissing,
		dhcpUnreadable:    metricStateUnreadable,
	},
	Owner: componentNameInterface,
})

// dhcpv6Subject reports the DHCPv6 lease state of each configured unit and PPPoE client.
var dhcpv6Subject = metrics.MustDeclareSubject(metrics.SubjectDeclaration{
	Target: metricTargetInterface,
	About:  aboutDHCPv6,
	Labels: []string{metricTargetInterface, metricLabelUnit},
	States: []string{
		dhcpv6NotConfigured: metricStateNotConfigured,
		dhcpv6Disabled:      metricStateDisabled,
		dhcpv6Waiting:       metricStateWaiting,
		dhcpv6Present:       metricStatePresent,
		dhcpv6PrefixOnly:    "prefix-only",
		dhcpv6Missing:       metricStateMissing,
		dhcpv6Unreadable:    metricStateUnreadable,
	},
	Owner: componentNameInterface,
})

// delegatedPrefixSubject reports the state and count of delegated prefixes requested through
// DHCPv6 PD on each unit or PPPoE client.
var delegatedPrefixSubject = metrics.MustDeclareSubject(metrics.SubjectDeclaration{
	Target: metricTargetInterface,
	About:  aboutDelegatedPrefix,
	Labels: []string{metricTargetInterface, metricLabelUnit},
	States: []string{
		dpNotConfigured: metricStateNotConfigured,
		dpDisabled:      metricStateDisabled,
		dpWaiting:       metricStateWaiting,
		dpPresent:       metricStatePresent,
		dpMissing:       metricStateMissing,
		dpUnreadable:    metricStateUnreadable,
	},
	Numbers: []metrics.NumberDeclaration{{
		Type: numberPrefixes, Kind: metrics.NumberGauge,
	}},
	Owner: componentNameInterface,
})

// dhcpAutoSubject reports whether Ze's dhcp-auto mode found an Ethernet interface.
var dhcpAutoSubject = metrics.MustDeclareSubject(metrics.SubjectDeclaration{
	Target: metricTargetDaemon,
	About:  aboutDHCPAuto,
	States: []string{
		dhcpAutoNotConfigured: metricStateNotConfigured,
		dhcpAutoDisabled:      metricStateDisabled,
		dhcpAutoPresent:       metricStatePresent,
		dhcpAutoMissing:       metricStateMissing,
		dhcpAutoUnreadable:    metricStateUnreadable,
	},
	Owner: componentNameInterface,
})

// dhcpAutoTarget remembers the interface name last chosen by dhcp-auto so every later Extend
// and Reconcile keeps it on dhcpSubject while dhcp-auto remains active. Guarded by
// listedInterfaces.mu on the objects path and dhcpAutoMu for updates in reconcileDHCP.
var (
	dhcpAutoMu     sync.Mutex
	dhcpAutoTarget string
)

func getDHCPAutoTarget() string {
	dhcpAutoMu.Lock()
	defer dhcpAutoMu.Unlock()
	return dhcpAutoTarget
}

func setDHCPAutoTarget(name string) {
	dhcpAutoMu.Lock()
	dhcpAutoTarget = name
	dhcpAutoMu.Unlock()
	if name == "" {
		return
	}
	dhcpSubject.Extend([]metrics.ObjectUse{{Name: metrics.ObjectName{name}, Use: metrics.UseOn}})
}

// dhcpObjects answers the configured objects of the subject dhcp, including any target last
// chosen by dhcp-auto while it stays active.
func dhcpObjects(interfaces []configuredInterface) []metrics.ObjectUse {
	objects := make([]metrics.ObjectUse, 0, len(interfaces)+1)
	for i := range interfaces {
		c := &interfaces[i]
		if c.isPPPoE {
			objects = append(objects, metrics.ObjectUse{
				Name: metrics.ObjectName{c.name}, Use: metrics.UseOff,
			})
			continue
		}
		if len(c.units) == 0 {
			objects = append(objects, metrics.ObjectUse{
				Name: metrics.ObjectName{c.name}, Use: metrics.UseOff,
			})
			continue
		}
		for j := range c.units {
			u := &c.units[j]
			use := metrics.UseOff
			if u.IPv4 != nil && u.IPv4.DHCP != nil && u.IPv4.DHCP.Enabled {
				use = useOf(c.disabled || u.Disable)
			}
			objects = append(objects, metrics.ObjectUse{
				Name: metrics.ObjectName{c.name, u.Label}, Use: use,
			})
		}
	}
	if auto := getDHCPAutoTarget(); auto != "" {
		objects = append(objects, metrics.ObjectUse{
			Name: metrics.ObjectName{auto}, Use: metrics.UseOn,
		})
	}
	return objects
}

// dhcpv6Objects answers the configured objects of the subject dhcpv6.
func dhcpv6Objects(interfaces []configuredInterface) []metrics.ObjectUse {
	objects := make([]metrics.ObjectUse, 0, len(interfaces))
	for i := range interfaces {
		c := &interfaces[i]
		if c.isPPPoE {
			use := metrics.UseOff
			if c.pppoeIPv6 && c.pppoeDHCPv6 {
				use = useOf(c.disabled)
			}
			objects = append(objects, metrics.ObjectUse{
				Name: metrics.ObjectName{c.name}, Use: use,
			})
			continue
		}
		if len(c.units) == 0 {
			objects = append(objects, metrics.ObjectUse{
				Name: metrics.ObjectName{c.name}, Use: metrics.UseOff,
			})
			continue
		}
		for j := range c.units {
			u := &c.units[j]
			use := metrics.UseOff
			if u.IPv6 != nil && u.IPv6.DHCPv6 != nil && u.IPv6.DHCPv6.Enabled {
				use = useOf(c.disabled || u.Disable)
			}
			objects = append(objects, metrics.ObjectUse{
				Name: metrics.ObjectName{c.name, u.Label}, Use: use,
			})
		}
	}
	return objects
}

// delegatedPrefixObjects answers the configured objects of the subject delegated-prefix.
func delegatedPrefixObjects(interfaces []configuredInterface) []metrics.ObjectUse {
	objects := make([]metrics.ObjectUse, 0, len(interfaces))
	for i := range interfaces {
		c := &interfaces[i]
		if c.isPPPoE {
			use := metrics.UseOff
			if c.pppoeIPv6 && c.pppoeDHCPv6 && c.pppoePD {
				use = useOf(c.disabled)
			}
			objects = append(objects, metrics.ObjectUse{
				Name: metrics.ObjectName{c.name}, Use: use,
			})
			continue
		}
		if len(c.units) == 0 {
			objects = append(objects, metrics.ObjectUse{
				Name: metrics.ObjectName{c.name}, Use: metrics.UseOff,
			})
			continue
		}
		for j := range c.units {
			u := &c.units[j]
			use := metrics.UseOff
			if u.IPv6 != nil && u.IPv6.DHCPv6 != nil && u.IPv6.DHCPv6.Enabled && u.IPv6.DHCPv6.PDRequested {
				use = useOf(c.disabled || u.Disable)
			}
			objects = append(objects, metrics.ObjectUse{
				Name: metrics.ObjectName{c.name, u.Label}, Use: use,
			})
		}
	}
	return objects
}

// dhcpAutoObjects answers how dhcpAutoSubject is used by cfg.
func dhcpAutoObjects(cfg *ifaceConfig) []metrics.ObjectUse {
	if cfg == nil {
		return []metrics.ObjectUse{{Use: metrics.UseOff}}
	}
	if !cfg.DHCPAuto {
		return []metrics.ObjectUse{{Use: metrics.UseOff}}
	}
	if dhcpDeclared(cfg) {
		return []metrics.ObjectUse{{Use: metrics.UseDisabled}}
	}
	return []metrics.ObjectUse{{Use: metrics.UseOn}}
}

// DHCPMetricState names the observable lease states reported by the DHCP client.
type DHCPMetricState uint8

const (
	DHCPMetricWaiting DHCPMetricState = iota
	DHCPMetricPresent
	DHCPMetricPrefixOnly
	DHCPMetricMissing
)

// ReportDHCPv4State updates ze_interface_state{about="dhcp"} for one configured unit or
// dhcp-auto target.
func ReportDHCPv4State(ifaceName, unit string, state DHCPMetricState) {
	if ifaceName == "" {
		return
	}
	object := metrics.ObjectName{ifaceName, unit}
	switch state {
	case DHCPMetricWaiting:
		dhcpSubject.SetState(object, dhcpWaiting)
	case DHCPMetricPresent:
		dhcpSubject.SetState(object, dhcpPresent)
	case DHCPMetricPrefixOnly:
		panic("BUG: iface dhcp subject has no prefix-only state")
	case DHCPMetricMissing:
		dhcpSubject.SetState(object, dhcpMissing)
	}
}

// ReportDHCPv6State updates ze_interface_state{about="dhcpv6"} for one configured unit or
// PPPoE client.
func ReportDHCPv6State(ifaceName, unit string, state DHCPMetricState) {
	if ifaceName == "" {
		return
	}
	object := metrics.ObjectName{ifaceName, unit}
	switch state {
	case DHCPMetricWaiting:
		dhcpv6Subject.SetState(object, dhcpv6Waiting)
	case DHCPMetricPresent:
		dhcpv6Subject.SetState(object, dhcpv6Present)
	case DHCPMetricPrefixOnly:
		dhcpv6Subject.SetState(object, dhcpv6PrefixOnly)
	case DHCPMetricMissing:
		dhcpv6Subject.SetState(object, dhcpv6Missing)
	}
}

// ReportDelegatedPrefixState updates ze_interface_state and ze_interface_prefixes for
// about="delegated-prefix" on one configured unit or PPPoE client.
func ReportDelegatedPrefixState(ifaceName, unit string, state DHCPMetricState, held int) {
	if ifaceName == "" {
		return
	}
	object := metrics.ObjectName{ifaceName, unit}
	if gauge, found := delegatedPrefixSubject.GaugeOf(object, numberPrefixes); found {
		gauge.Set(float64(held))
	}
	switch state {
	case DHCPMetricWaiting:
		delegatedPrefixSubject.SetState(object, dpWaiting)
	case DHCPMetricPresent:
		delegatedPrefixSubject.SetState(object, dpPresent)
	case DHCPMetricPrefixOnly:
		panic("BUG: iface delegated-prefix subject has no prefix-only state")
	case DHCPMetricMissing:
		delegatedPrefixSubject.SetState(object, dpMissing)
	}
}

// markDHCPMissing sets missing on every configured DHCP, DHCPv6, and delegated-prefix
// client when clients cannot be started in this run (no factory or no event bus).
func markDHCPMissing(cfg *ifaceConfig) {
	if cfg == nil {
		return
	}
	for _, p := range configuredDHCP(cfg) {
		markDHCPClientMissing(p)
	}
	if !cfg.DHCPAuto {
		return
	}
	if dhcpDeclared(cfg) {
		return
	}
	if dhcpClientFactory == nil {
		dhcpAutoSubject.SetState(metrics.ObjectName{}, dhcpAutoMissing)
		return
	}
	name, mac, permMAC, err := discoverPrimaryEthernetDevice(slog.New(slog.DiscardHandler))
	switch {
	case err != nil:
		dhcpAutoSubject.SetState(metrics.ObjectName{}, dhcpAutoUnreadable)
	case name == "":
		dhcpAutoSubject.SetState(metrics.ObjectName{}, dhcpAutoMissing)
	default:
		dhcpAutoSubject.SetState(metrics.ObjectName{}, dhcpAutoPresent)
		metricIface := resolveDHCPAutoMetricInterface(name, mac, permMAC, cfg)
		setDHCPAutoTarget(metricIface)
		ReportDHCPv4State(metricIface, "", DHCPMetricMissing)
	}
}

func markDHCPClientMissing(p dhcpParams) {
	if p.v4 {
		ReportDHCPv4State(p.metricIface, p.metricUnit, DHCPMetricMissing)
	}
	if p.v6 {
		ReportDHCPv6State(p.metricIface, p.metricUnit, DHCPMetricMissing)
	}
	if p.v6 && p.pdRequested {
		ReportDelegatedPrefixState(p.metricIface, p.metricUnit, DHCPMetricMissing, 0)
	}
}

func markDHCPClientWaiting(p dhcpParams) {
	if p.v4 {
		ReportDHCPv4State(p.metricIface, p.metricUnit, DHCPMetricWaiting)
	}
	if p.v6 {
		ReportDHCPv6State(p.metricIface, p.metricUnit, DHCPMetricWaiting)
	}
	if p.v6 && p.pdRequested {
		ReportDelegatedPrefixState(p.metricIface, p.metricUnit, DHCPMetricWaiting, 0)
	}
}

// resolveDHCPAutoMetricInterface returns the metric interface name for device: the name of
// the configured interface standing for it (os-name or match-mac), or device itself.
func resolveDHCPAutoMetricInterface(device, mac, permMAC string, cfg *ifaceConfig) string {
	listedInterfaces.mu.Lock()
	name, shown := listedInterfaces.objectOfDevice(device)
	listedInterfaces.mu.Unlock()
	if shown && name != "" && name != device {
		return name
	}
	if cfg != nil {
		entries := allIfaceEntries(cfg)
		for _, candidate := range []string{normalizeMAC(permMAC), normalizeMAC(mac)} {
			if candidate == "" {
				continue
			}
			if idx := slices.IndexFunc(entries, func(e ifaceEntry) bool {
				return normalizeMAC(e.MatchMAC) == candidate
			}); idx >= 0 {
				return entries[idx].Name
			}
		}
	}
	if shown {
		return name
	}
	return device
}
