// Design: docs/architecture/traffic/tc-original-qdisc-restore.md -- re-apply traffic control when a managed kernel interface is recreated
// Related: backend_linux.go -- Apply stores the desired per-device QoS restored here
// Related: register_doctor_codes.go -- doctor-traffic-recreated-reapply raised and cleared here

//go:build linux

package trafficnetlink

import (
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"

	"github.com/vishvananda/netlink"

	"github.com/ze-software/ze/internal/component/plugin/registry"
	"github.com/ze-software/ze/internal/core/events"
	ifaceevents "github.com/ze-software/ze/internal/core/iface/events"
	"github.com/ze-software/ze/internal/core/report"
	"github.com/ze-software/ze/internal/core/slogutil"
	"github.com/ze-software/ze/internal/core/textbuf"
	"github.com/ze-software/ze/pkg/ze"
)

func logger() *slog.Logger {
	return slogutil.Logger(trafficReportSource)
}

type ifaceCreatedPayload struct {
	Name  string `json:"name"`
	Index int    `json:"index"`
}

// recreatedLinkFollower subscribes to interface/created on the EventBus and
// runs one long-lived worker goroutine that re-applies kernel TC state when a
// managed interface (such as a kernel tunnel whose encapsulation changed) is
// deleted and recreated with a new interface index. Safe for concurrent use.
//
// Lifecycle: followRecreatedLinks or newRecreatedLinkFollower starts the
// worker; the owner MUST call Stop and then Wait without holding any lock
// taken by reapply.
type recreatedLinkFollower struct {
	reapply func(device string) error

	pendingMu sync.Mutex
	pending   map[string]struct{}

	wake chan struct{}
	stop chan struct{}
	done chan struct{}
	once sync.Once
	drop func()
}

// followRecreatedLinks attaches a recreatedLinkFollower to the process EventBus
// when one is present, and returns nil when no EventBus exists.
func followRecreatedLinks(b *backend) *recreatedLinkFollower {
	bus := registry.GetEventBus()
	if bus == nil {
		return nil
	}
	return newRecreatedLinkFollower(bus, b.reapplyRecreatedDevice)
}

// newRecreatedLinkFollower starts a recreatedLinkFollower on bus and calls
// reapply for each created device name. bus and reapply MUST NOT be nil. The
// caller MUST call Stop and then Wait when done.
func newRecreatedLinkFollower(bus ze.EventBus, reapply func(device string) error) *recreatedLinkFollower {
	f := &recreatedLinkFollower{
		reapply: reapply,
		pending: make(map[string]struct{}),
		wake:    make(chan struct{}, 1),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	unsub := bus.Subscribe(ifaceevents.Namespace, ifaceevents.EventCreated, events.AsString(f.onCreated))
	f.drop = unsub
	go f.run()
	return f
}

func (f *recreatedLinkFollower) onCreated(data string) {
	var payload ifaceCreatedPayload
	if err := json.Unmarshal([]byte(data), &payload); err != nil {
		return
	}
	if payload.Name == "" {
		return
	}
	f.pendingMu.Lock()
	f.pending[payload.Name] = struct{}{}
	f.pendingMu.Unlock()
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *recreatedLinkFollower) takePending() []string {
	f.pendingMu.Lock()
	defer f.pendingMu.Unlock()
	if len(f.pending) == 0 {
		return nil
	}
	names := make([]string, 0, len(f.pending))
	for name := range f.pending {
		names = append(names, name)
	}
	clear(f.pending)
	slices.Sort(names)
	return names
}

func (f *recreatedLinkFollower) run() {
	defer close(f.done)
	for {
		select {
		case <-f.stop:
			return
		case <-f.wake:
			for _, dev := range f.takePending() {
				if f.isStopped() {
					return
				}
				_ = f.reapply(dev)
			}
		}
	}
}

func (f *recreatedLinkFollower) isStopped() bool {
	select {
	case <-f.stop:
		return true
	default:
		return false
	}
}

// Stop unsubscribes from interface/created and stops the worker goroutine. Does
// not wait for an in-progress reapply, so callers holding locks reapply takes
// may call Stop first and Wait after releasing those locks. Idempotent.
func (f *recreatedLinkFollower) Stop() {
	if f == nil {
		return
	}
	f.once.Do(func() {
		if f.drop != nil {
			f.drop()
		}
		close(f.stop)
	})
}

// Wait blocks until the worker goroutine exits. The caller MUST have called Stop
// and MUST NOT hold any lock taken by reapply.
func (f *recreatedLinkFollower) Wait() {
	if f == nil {
		return
	}
	<-f.done
}

func (b *backend) reapplyRecreatedDevice(osName string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	// refuse-by-default: guards followRecreatedLinks -- a closed backend ignores late interface events from teardown
	if b.closed {
		return nil
	}
	qos, tracked := b.applied[osName]
	// refuse-by-default: guards followRecreatedLinks -- EventCreated fires for every link on the host, not only TC-managed ones
	if !tracked {
		return nil
	}
	snap, hasSnap := b.snapshots[osName]
	// refuse-by-default: guards followRecreatedLinks -- without a prior snapshot there is no prior index identity to compare against
	if !hasSnap {
		return nil
	}
	link, err := b.ops.linkByName(osName)
	if err != nil {
		if _, gone := errors.AsType[netlink.LinkNotFoundError](err); gone {
			// refuse-by-default: guards followRecreatedLinks -- link was deleted before the worker looked it up
			return nil
		}
		reportRecreatedReapplyFailure(osName, err)
		return err
	}
	if snap.compareLink(link, b.bootID) != linkOther {
		return nil
	}
	if err := b.ensureSnapshot(link, qos.Ingress.Set(), qos.Egress.Set(), qos.Qdisc.Type != 0); err != nil {
		reportRecreatedReapplyFailure(osName, err)
		return err
	}
	if err := b.applyInterface(link, &qos); err != nil {
		reportRecreatedReapplyFailure(osName, err)
		return err
	}
	clearRecreatedReapplyWarning(osName)
	logger().Debug("trafficnetlink: re-applied traffic control after kernel interface recreate",
		"interface", osName, "ifindex", link.Attrs().Index)
	return nil
}

func reportRecreatedReapplyFailure(device string, err error) {
	var tb textbuf.Buffer
	msg := tb.Str("Traffic control reapply after kernel interface ").Str(device).
		Str(" was recreated failed: ").Err(err).String()
	logger().Warn(msg, "interface", device, "error", err,
		"code", codeDoctorTrafficRecreatedReapply, "fix", recreatedReapplyFix)
	report.RaiseWarningFix(trafficReportSource, codeDoctorTrafficRecreatedReapply,
		device, report.FitMessage(msg), recreatedReapplyFix)
}

func clearRecreatedReapplyWarning(device string) {
	report.ClearWarning(trafficReportSource, codeDoctorTrafficRecreatedReapply, device)
}
