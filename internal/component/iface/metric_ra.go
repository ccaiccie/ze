// Design: docs/plugin-development/metrics.md -- router advertisements in the metrics
// Overview: metric_objects.go -- the interfaces of a configuration, and when an object comes and goes
// Related: reconcile_ra.go -- starts and stops senders and sets present or missing
// Related: internal/plugins/iface/ra -- counts periodic and solicited advertisements

package iface

import "github.com/ze-software/ze/internal/core/metrics"

// The states of the subject router-advertisement.
const (
	raNotConfigured metrics.State = iota
	raDisabled
	raPresent
	raMissing
	raUnreadable
)

const (
	aboutRA             = "router-advertisement"
	numberMessagesTotal = "messages_total"
	detailReason        = "reason"
	raReasonPeriodic    = "periodic"
	raReasonSolicited   = "solicited"
)

// raSubject reports the sender state and sent advertisement counts of each configured unit.
var raSubject = metrics.MustDeclareSubject(metrics.SubjectDeclaration{
	Target: metricTargetInterface,
	About:  aboutRA,
	Labels: []string{metricTargetInterface, metricLabelUnit},
	States: []string{
		raNotConfigured: metricStateNotConfigured,
		raDisabled:      metricStateDisabled,
		raPresent:       metricStatePresent,
		raMissing:       metricStateMissing,
		raUnreadable:    metricStateUnreadable,
	},
	Numbers: []metrics.NumberDeclaration{{
		Type: numberMessagesTotal, Kind: metrics.NumberCounter,
		Details: []metrics.DetailDeclaration{{Label: detailReason, Options: []string{raReasonPeriodic, raReasonSolicited}}},
	}},
	Owner: componentNameInterface,
})

// raObjects answers the configured objects of the subject router-advertisement.
func raObjects(interfaces []configuredInterface) []metrics.ObjectUse {
	objects := make([]metrics.ObjectUse, 0, len(interfaces))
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
			if u.IPv6 != nil && u.IPv6.RouterAdvertisement != nil && u.IPv6.RouterAdvertisement.Enabled {
				use = useOf(c.disabled || u.Disable)
			}
			objects = append(objects, metrics.ObjectUse{
				Name: metrics.ObjectName{c.name, u.Label}, Use: use,
			})
		}
	}
	return objects
}

// CountRAPeriodic records one unsolicited Router Advertisement sent on (ifaceName, unit).
func CountRAPeriodic(ifaceName, unit string) {
	c, found := raSubject.CounterOf(metrics.ObjectName{ifaceName, unit}, numberMessagesTotal, raReasonPeriodic)
	if found {
		c.Inc()
	}
}

// CountRASolicited records one solicited Router Advertisement sent on (ifaceName, unit).
func CountRASolicited(ifaceName, unit string) {
	c, found := raSubject.CounterOf(metrics.ObjectName{ifaceName, unit}, numberMessagesTotal, raReasonSolicited)
	if found {
		c.Inc()
	}
}

// markRAMissing sets missing on every configured router-advertisement unit that cannot run.
func markRAMissing(cfg *ifaceConfig) {
	forEachEnabledUnit(cfg, func(ifaceName string, u *unitEntry) {
		if u.IPv6 == nil {
			return
		}
		if u.IPv6.RouterAdvertisement == nil {
			return
		}
		if !u.IPv6.RouterAdvertisement.Enabled {
			return
		}
		raSubject.SetState(metrics.ObjectName{ifaceName, u.Label}, raMissing)
	})
}
