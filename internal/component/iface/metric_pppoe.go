// Design: docs/plugin-development/metrics.md -- PPPoE client and IPv6CP state in the metrics
// Overview: metric_objects.go -- the interfaces of a configuration, and when an object comes and goes
// Related: pppoe_client.go -- session state transitions and reconcilePPPoEClients
// Related: internal/component/l2tp/pppoeclient -- counts renegotiations and records IPv6CP opened/closed

package iface

import "github.com/ze-software/ze/internal/core/metrics"

// The states of the subject pppoe-client.
const (
	pppoeNotConfigured metrics.State = iota
	pppoeDisabled
	pppoeDisconnected
	pppoeDiscovery
	pppoeUp
	pppoeMissing
	pppoeUnreadable
)

// The states of the subject pppoe-ipv6cp.
const (
	pppoeIPv6CPNotConfigured metrics.State = iota
	pppoeIPv6CPDisabled
	pppoeIPv6CPDown
	pppoeIPv6CPOpened
	pppoeIPv6CPUnreadable
)

const (
	aboutPPPoEClient  = "pppoe-client"
	aboutPPPoEIPv6CP  = "pppoe-ipv6cp"
	pppoeRenegotiated = "renegotiated"
)

// pppoeClientSubject reports the session state and LCP renegotiations of each PPPoE client.
var pppoeClientSubject = metrics.MustDeclareSubject(metrics.SubjectDeclaration{
	Target: metricTargetInterface,
	About:  aboutPPPoEClient,
	Labels: []string{metricTargetInterface},
	States: []string{
		pppoeNotConfigured: metricStateNotConfigured,
		pppoeDisabled:      metricStateDisabled,
		pppoeDisconnected:  "disconnected",
		pppoeDiscovery:     "discovery",
		pppoeUp:            "up",
		pppoeMissing:       metricStateMissing,
		pppoeUnreadable:    metricStateUnreadable,
	},
	Numbers: []metrics.NumberDeclaration{{
		Type: numberEventsTotal, Kind: metrics.NumberCounter,
		Details: []metrics.DetailDeclaration{{Label: detailResult, Options: []string{pppoeRenegotiated}}},
	}},
	Owner: componentNameInterface,
})

// pppoeIPv6CPSubject reports whether IPv6CP is Opened on each IPv6-enabled PPPoE client.
var pppoeIPv6CPSubject = metrics.MustDeclareSubject(metrics.SubjectDeclaration{
	Target: metricTargetInterface,
	About:  aboutPPPoEIPv6CP,
	Labels: []string{metricTargetInterface},
	States: []string{
		pppoeIPv6CPNotConfigured: metricStateNotConfigured,
		pppoeIPv6CPDisabled:      metricStateDisabled,
		pppoeIPv6CPDown:          "down",
		pppoeIPv6CPOpened:        "opened",
		pppoeIPv6CPUnreadable:    metricStateUnreadable,
	},
	Owner: componentNameInterface,
})

// pppoeClientObjects answers the configured objects of the subject pppoe-client.
func pppoeClientObjects(interfaces []configuredInterface) []metrics.ObjectUse {
	objects := make([]metrics.ObjectUse, 0, len(interfaces))
	for i := range interfaces {
		use := metrics.UseOff
		if interfaces[i].isPPPoE {
			use = useOf(interfaces[i].disabled)
		}
		objects = append(objects, metrics.ObjectUse{
			Name: metrics.ObjectName{interfaces[i].name}, Use: use,
		})
	}
	return objects
}

// pppoeIPv6CPObjects answers the configured objects of the subject pppoe-ipv6cp.
func pppoeIPv6CPObjects(interfaces []configuredInterface) []metrics.ObjectUse {
	objects := make([]metrics.ObjectUse, 0, len(interfaces))
	for i := range interfaces {
		use := metrics.UseOff
		if interfaces[i].isPPPoE && interfaces[i].pppoeIPv6 {
			use = useOf(interfaces[i].disabled)
		}
		objects = append(objects, metrics.ObjectUse{
			Name: metrics.ObjectName{interfaces[i].name}, Use: use,
		})
	}
	return objects
}

// CountPPPoERenegotiation records one network-phase LCP renegotiation for client name.
func CountPPPoERenegotiation(name string) {
	if name == "" {
		return
	}
	c, found := pppoeClientSubject.CounterOf(metrics.ObjectName{name}, numberEventsTotal, pppoeRenegotiated)
	if found {
		c.Inc()
	}
}

// RecordPPPoEIPv6CPOpened updates ze_interface_state{about="pppoe-ipv6cp"} for client name.
func RecordPPPoEIPv6CPOpened(name string, opened bool) {
	if name == "" {
		return
	}
	state := pppoeIPv6CPDown
	if opened {
		state = pppoeIPv6CPOpened
	}
	pppoeIPv6CPSubject.SetState(metrics.ObjectName{name}, state)
}

// markPPPoEMissing sets missing for pppoe-client and down for IPv6-enabled pppoe-ipv6cp when
// no dialer or event bus starts the client.
func markPPPoEMissing(cfg *ifaceConfig) {
	if cfg == nil {
		return
	}
	for i := range cfg.PPPoEClient {
		e := &cfg.PPPoEClient[i]
		if e.Disable {
			continue
		}
		pppoeClientSubject.SetState(metrics.ObjectName{e.Name}, pppoeMissing)
		if e.IPv6.Enabled {
			pppoeIPv6CPSubject.SetState(metrics.ObjectName{e.Name}, pppoeIPv6CPDown)
		}
	}
}
