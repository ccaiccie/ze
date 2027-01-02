// Design: docs/architecture/diagnostics/production-diagnostics.md -- background dataplane drift metrics
// Design: docs/plugin-development/metrics.md -- the form of these metrics, and when their series exist
// Related: monitor.go -- the worker that publishes these series

package drift

import (
	"slices"
	"sync"
	"time"

	"github.com/ze-software/ze/internal/core/metrics"
)

const (
	metricTargetDataplane = "dataplane"
	metricAboutDrift      = "drift"
	metricOwnerDrift      = "drift"
	metricNumberDiffs     = "differences"
	metricNumberChecks    = "checks_total"
	metricDetailResult    = "result"
)

// dataplaneState is what the background monitor knows about one dataplane. It is
// the state label, and an operator writes it in an alert.
type dataplaneState string

const (
	// stateNotConfigured says that the background checks are off.
	stateNotConfigured dataplaneState = "not-configured"
	// stateNotChecked says that the checks are on and none has run yet, since the
	// start of Ze or since the plugin of the dataplane came back.
	stateNotChecked dataplaneState = "not-checked"
	// stateClean says that the last check found no difference.
	stateClean dataplaneState = "clean"
	// stateDrifted says that the last check found differences.
	stateDrifted dataplaneState = "drifted"
	// stateUnavailable says that the dataplane cannot be checked now. It lasts
	// where Ze has no way to read the dataplane, such as the firewall on VPP, so
	// it is not the same as a read that failed.
	stateUnavailable dataplaneState = "unavailable"
	// stateUnreadable says that the last check failed or got no answer, or that
	// nobody runs who could answer one.
	stateUnreadable dataplaneState = "unreadable"
)

const (
	subjectStateNotConfigured metrics.State = iota
	subjectStateNotChecked
	subjectStateClean
	subjectStateDrifted
	subjectStateUnavailable
	subjectStateUnreadable
)

// driftSubject declares the dataplane drift metrics under Ze's one-form
// subject model. Only MustDeclareSubject owns these series names.
var driftSubject = metrics.MustDeclareSubject(metrics.SubjectDeclaration{
	Target: metricTargetDataplane,
	About:  metricAboutDrift,
	Labels: []string{metricTargetDataplane},
	States: []string{
		subjectStateNotConfigured: string(stateNotConfigured),
		subjectStateNotChecked:    string(stateNotChecked),
		subjectStateClean:         string(stateClean),
		subjectStateDrifted:       string(stateDrifted),
		subjectStateUnavailable:   string(stateUnavailable),
		subjectStateUnreadable:    string(stateUnreadable),
	},
	Numbers: []metrics.NumberDeclaration{
		{
			Type: metricNumberDiffs,
			Kind: metrics.NumberGauge,
		},
		{
			Type: metricNumberChecks,
			Kind: metrics.NumberCounter,
			Details: []metrics.DetailDeclaration{{
				Label: metricDetailResult,
				Options: []string{
					string(stateClean),
					string(stateDrifted),
					string(stateUnavailable),
					string(stateUnreadable),
				},
			}},
		},
	},
	Owner: metricOwnerDrift,
})

// checkOutcome is what one check says about its dataplane. differences counts
// only for stateClean and stateDrifted: the other two measured nothing.
type checkOutcome struct {
	state       dataplaneState
	differences int
}

// publishedDataplane is one dataplane that has series.
type publishedDataplane struct {
	state dataplaneState
	// differences is what the last check that could read found.
	differences int
	// answering says that a checker ran for it when the worker last looked.
	answering bool
	// configured says that a configured plugin declared it, now or before, so that
	// its absence from dataplaneNames.configured is a removal.
	configured bool
	// absentSince is when the dataplane was first found in neither set of
	// dataplaneNames. Zero while it is in one.
	absentSince    time.Time
	published      bool
	publishedState dataplaneState
}

// dataplaneNames is what the worker reads at one moment. The two sets answer two
// questions: whom a check can ask now, and which dataplanes exist because the
// configuration holds their plugin. A dataplane that is in one of them has series.
type dataplaneNames struct {
	answering  []string
	configured []string
}

func readDataplaneNames() dataplaneNames {
	return dataplaneNames{answering: Subsystems(), configured: configuredSubsystems()}
}

func (n dataplaneNames) contains(name string) bool {
	if slices.Contains(n.answering, name) {
		return true
	}
	return slices.Contains(n.configured, name)
}

// monitorSeries publishes background drift monitor state and counts through
// driftSubject. Because driftSubject holds state and monotonic counters
// independently of any PrometheusRegistry, late or replaced registries expose
// the full live series set without resetting counts. Safe for concurrent use.
type monitorSeries struct {
	mu         sync.Mutex
	subject    *metrics.Subject
	checking   bool // false while the interval is 0
	dataplanes map[string]*publishedDataplane
	onState    func(name string, state dataplaneState)
}

func newMonitorSeries() monitorSeries {
	return monitorSeries{
		subject:    driftSubject,
		dataplanes: make(map[string]*publishedDataplane),
	}
}

func (s *monitorSeries) target() *metrics.Subject {
	if s.subject != nil {
		return s.subject
	}
	return driftSubject
}

// SetMetricsRegistry binds Ze's declared metric subjects (including
// driftSubject) to reg so scrapes on reg expose every dataplane drift series
// immediately. A nil reg is a safe no-op. Safe for concurrent use.
func SetMetricsRegistry(reg metrics.Registry) { monitor.setMetricsRegistry(reg) }

func (m *monitorState) setMetricsRegistry(reg metrics.Registry) { m.series.setRegistry(reg) }

func (s *monitorSeries) setRegistry(reg metrics.Registry) {
	if reg == nil {
		return
	}
	if subjects, can := reg.(interface{ RegisterSubjects() }); can {
		subjects.RegisterSubjects()
	}
}

// follow makes the set of series match names. A new name gets all its series. A
// configured one keeps them while its plugin is down, and loses them at once when it
// is configured no more. Any other name that is gone keeps them for absenceGrace.
// checking says whether the background checks are on: the numbers exist only while
// they are.
func (s *monitorSeries) follow(names dataplaneNames, checking bool, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.checking != checking {
		s.checking = checking
		for _, d := range s.dataplanes {
			d.state, d.differences = s.initialStateLocked(), 0
			if checking && !d.answering {
				d.state = stateUnreadable
			}
		}
	}
	for _, name := range names.answering {
		s.addLocked(name, true)
	}
	// A plugin that is starting declares its dataplane before it answers, so a new
	// name here is not-checked, and the first sweep without an answer corrects it.
	for _, name := range names.configured {
		s.addLocked(name, false)
		s.dataplanes[name].configured = true
	}
	for name, d := range s.dataplanes {
		if slices.Contains(names.answering, name) {
			s.setAnsweringLocked(d, true)
			d.absentSince = time.Time{}
			continue
		}
		if slices.Contains(names.configured, name) {
			s.setAnsweringLocked(d, false)
			d.absentSince = time.Time{}
			continue
		}
		if d.configured {
			delete(s.dataplanes, name)
			continue
		}
		if d.absentSince.IsZero() {
			s.setAnsweringLocked(d, false)
			d.absentSince = now
			continue
		}
		if now.Sub(d.absentSince) >= absenceGrace {
			delete(s.dataplanes, name)
			continue
		}
		s.setAnsweringLocked(d, false)
	}
	s.reconcileSubjectLocked()
}

// addLocked gives name an entry in s.dataplanes. It changes nothing if present.
func (s *monitorSeries) addLocked(name string, answering bool) {
	if _, known := s.dataplanes[name]; known {
		return
	}
	s.dataplanes[name] = &publishedDataplane{state: s.initialStateLocked(), answering: answering}
}

// setAnsweringLocked updates the expected state when a checker stops or comes
// back so stale clean results do not linger while nothing answers, and a
// restarting plugin enters not-checked until the next sweep.
func (s *monitorSeries) setAnsweringLocked(d *publishedDataplane, answering bool) {
	if d.answering == answering {
		return
	}
	d.answering = answering
	if !s.checking {
		return
	}
	if !answering {
		d.state = stateUnreadable
		return
	}
	if d.state == stateUnreadable {
		d.state = stateNotChecked
	}
}

// publish takes the outcomes of one sweep. A dataplane without an outcome is one
// whose plugin is away, so nobody read it and no check is counted; one that
// first appeared after the sweep started keeps not-checked until the next one.
func (s *monitorSeries) publish(outcomes map[string]checkOutcome, before dataplaneNames) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.checking {
		return
	}
	subject := s.target()
	for name, d := range s.dataplanes {
		outcome, answered := outcomes[name]
		if !answered {
			if !before.contains(name) {
				continue
			}
			d.state = stateUnreadable
			s.writeStateLocked(subject, name, d)
			continue
		}
		d.state = outcome.state
		switch outcome.state {
		case stateClean, stateDrifted:
			d.differences = outcome.differences
		case stateUnavailable, stateUnreadable:
			// The number stays, and the state says that it is not to be trusted.
		case stateNotConfigured, stateNotChecked:
			panic("BUG: drift: a check ended in a state that no check gives")
		}
		obj := driftObjectName(name)
		if g, ok := subject.GaugeOf(obj, metricNumberDiffs); ok {
			g.Set(float64(d.differences))
		}
		if c, ok := subject.CounterOf(obj, metricNumberChecks, string(outcome.state)); ok {
			c.Inc()
		}
		s.writeStateLocked(subject, name, d)
	}
}

// reconcileSubjectLocked reconciles the subject's objects with s.dataplanes and
// pushes each active dataplane's state and differences gauge.
func (s *monitorSeries) reconcileSubjectLocked() {
	subject := s.target()
	use := metrics.UseOff
	if s.checking {
		use = metrics.UseOn
	}
	objects := make([]metrics.ObjectUse, 0, len(s.dataplanes))
	for name := range s.dataplanes {
		objects = append(objects, metrics.ObjectUse{Name: driftObjectName(name), Use: use})
	}
	subject.Reconcile(objects)
	if !s.checking {
		for name, d := range s.dataplanes {
			s.notifyStateLocked(name, stateNotConfigured, d)
		}
		return
	}
	for name, d := range s.dataplanes {
		if g, ok := subject.GaugeOf(driftObjectName(name), metricNumberDiffs); ok {
			g.Set(float64(d.differences))
		}
		s.writeStateLocked(subject, name, d)
	}
}

func (s *monitorSeries) writeStateLocked(subject *metrics.Subject, name string, d *publishedDataplane) {
	subject.SetState(driftObjectName(name), toSubjectState(d.state))
	s.notifyStateLocked(name, d.state, d)
}

func (s *monitorSeries) notifyStateLocked(name string, st dataplaneState, d *publishedDataplane) {
	if !d.published || d.publishedState != st {
		d.published = true
		d.publishedState = st
		if s.onState != nil {
			s.onState(name, st)
		}
	}
}

// initialStateLocked answers the state of a dataplane that no check has read.
func (s *monitorSeries) initialStateLocked() dataplaneState {
	if s.checking {
		return stateNotChecked
	}
	return stateNotConfigured
}

// metricDataplane maps a drift subsystem name to the value of the Prometheus
// dataplane label. The two FIB writers register as fib-kernel and fib-vpp in
// show system drift and doctor findings, while the Prometheus metrics name
// those dataplanes kernel and vpp to match the rest of the ze_dataplane_*
// family (docs/plugin-development/metric-names.tsv).
func metricDataplane(subsystem string) string {
	switch subsystem {
	case "fib-kernel":
		return "kernel"
	case "fib-vpp":
		return "vpp"
	default:
		return subsystem
	}
}

func driftObjectName(subsystem string) metrics.ObjectName {
	return metrics.ObjectName{metricDataplane(subsystem)}
}

func toSubjectState(st dataplaneState) metrics.State {
	switch st {
	case stateNotChecked:
		return subjectStateNotChecked
	case stateClean:
		return subjectStateClean
	case stateDrifted:
		return subjectStateDrifted
	case stateUnavailable:
		return subjectStateUnavailable
	case stateUnreadable:
		return subjectStateUnreadable
	case stateNotConfigured:
		panic("BUG: drift: SetState cannot set not-configured directly")
	default:
		panic("BUG: drift: unknown dataplane state " + string(st))
	}
}
