// Design: docs/architecture/traffic/tc-original-qdisc-restore.md -- re-applying TC after recreated kernel interface
// Related: recreated_linux.go -- recreatedLinkFollower and reapplyRecreatedDevice
// Related: backend_linux_test.go -- fakeTCOps and registerSnapshotStore

//go:build linux

package trafficnetlink

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/vishvananda/netlink"

	"github.com/ze-software/ze/internal/component/traffic"
	ifaceevents "github.com/ze-software/ze/internal/core/iface/events"
	"github.com/ze-software/ze/internal/core/report"
)

type fakeRecreatedEventBus struct {
	mu     sync.Mutex
	nextID int
	subs   map[string]map[int]func(any)
}

func newFakeRecreatedEventBus() *fakeRecreatedEventBus {
	return &fakeRecreatedEventBus{subs: make(map[string]map[int]func(any))}
}

func (b *fakeRecreatedEventBus) Subscribe(namespace, eventType string, handler func(any)) func() {
	if handler == nil {
		return func() {}
	}
	key := namespace + "/" + eventType
	b.mu.Lock()
	if b.subs[key] == nil {
		b.subs[key] = make(map[int]func(any))
	}
	id := b.nextID
	b.nextID++
	b.subs[key][id] = handler
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.subs[key], id)
		b.mu.Unlock()
	}
}

func (b *fakeRecreatedEventBus) Emit(namespace, eventType string, payload any) (int, error) {
	key := namespace + "/" + eventType
	b.mu.Lock()
	handlers := make([]func(any), 0, len(b.subs[key]))
	for _, fn := range b.subs[key] {
		handlers = append(handlers, fn)
	}
	b.mu.Unlock()
	for _, fn := range handlers {
		fn(payload)
	}
	return len(handlers), nil
}

func (b *fakeRecreatedEventBus) subscriberCount(namespace, eventType string) int {
	key := namespace + "/" + eventType
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs[key])
}

func emitCreatedEvent(t *testing.T, bus *fakeRecreatedEventBus, name string, index int) {
	t.Helper()
	payload := `{"name":"` + name + `","index":` + strconv.Itoa(index) + `}`
	if _, err := bus.Emit(ifaceevents.Namespace, ifaceevents.EventCreated, payload); err != nil {
		t.Fatalf("emit %s/%s for %q: %v", ifaceevents.Namespace, ifaceevents.EventCreated, name, err)
	}
}

func clearRecreatedWarningsForTest() {
	warnings := report.Warnings()
	for i := range warnings {
		w := &warnings[i]
		if w.Source == trafficReportSource && w.Code == codeDoctorTrafficRecreatedReapply {
			report.ClearWarning(w.Source, w.Code, w.Subject)
		}
	}
}

func findRecreatedWarningsForTest() []report.Issue {
	var out []report.Issue
	warnings := report.Warnings()
	for i := range warnings {
		w := &warnings[i]
		if w.Source == trafficReportSource && w.Code == codeDoctorTrafficRecreatedReapply {
			out = append(out, *w)
		}
	}
	return out
}

func waitUntil(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func setupRecreatedBackend(t *testing.T, ops *fakeTCOps) (*backend, *fakeRecreatedEventBus, chan error) {
	t.Helper()
	clearRecreatedWarningsForTest()
	b := testBackend(t, ops)
	b.kernelDevice = func(name string) (string, error) { return name, nil }
	bus := newFakeRecreatedEventBus()
	reapplyDone := make(chan error, 16)
	b.recreated = newRecreatedLinkFollower(bus, func(device string) error {
		err := b.reapplyRecreatedDevice(device)
		reapplyDone <- err
		return err
	})
	t.Cleanup(func() {
		_ = b.Close()
		clearRecreatedWarningsForTest()
	})
	return b, bus, reapplyDone
}

func waitReapplyResult(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for recreated-link reapply worker")
		return nil
	}
}

// TestRecreatedTunnelReappliesQdiscAndUpdatesSnapshot
// VALIDATES: recreating a managed kernel tunnel drops its qdisc and policers in
// the kernel and changes its interface index; EventCreated re-applies only that
// interface's root qdisc and ingress policer and updates the snapshot ifindex
// without disturbing unrelated interfaces.
// PREVENTS: silent loss of kernel TC shaping/policing after tunnel recreate.
func TestRecreatedTunnelReappliesQdiscAndUpdatesSnapshot(t *testing.T) {
	ops := newFakeTCOps()
	ops.links["gre0"] = testLink("gre0", 10)
	ops.qdiscs["gre0"] = []netlink.Qdisc{&netlink.GenericQdisc{QdiscAttrs: rootAttrs(10), QdiscType: qdiscTypeNoqueue}}
	ops.links["uplink"] = testLink("uplink", 2)
	ops.qdiscs["uplink"] = []netlink.Qdisc{originalFQ(2)}

	b, bus, reapplyDone := setupRecreatedBackend(t, ops)

	greQoS := traffic.InterfaceQoS{
		Interface: "gre0",
		Qdisc: traffic.Qdisc{
			Type:    traffic.QdiscTBF,
			RateBps: 10_000_000,
		},
		Ingress: traffic.NewPolicer(5_000_000),
	}
	uplinkQoS := desiredHTB("uplink")
	if err := b.Apply(context.Background(), map[string]traffic.InterfaceQoS{
		"gre0":   greQoS,
		"uplink": uplinkQoS,
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Simulate kernel delete+recreate of gre0 under a new ifindex and clean root.
	ops.replaced = nil
	ops.addedQdiscs = nil
	ops.added = nil
	ops.links["gre0"] = testLink("gre0", 11)
	ops.qdiscs["gre0"] = []netlink.Qdisc{&netlink.GenericQdisc{QdiscAttrs: rootAttrs(11), QdiscType: qdiscTypeNoqueue}}

	emitCreatedEvent(t, bus, "gre0", 11)
	if err := waitReapplyResult(t, reapplyDone); err != nil {
		t.Fatalf("reapplyRecreatedDevice error = %v, want nil", err)
	}

	if len(ops.replaced) != 1 || ops.replaced[0].Attrs().LinkIndex != 11 {
		t.Fatalf("replaced qdiscs = %+v, want 1 replace on ifindex 11", ops.replaced)
	}
	if len(ops.addedQdiscs) == 0 || ops.addedQdiscs[0].Attrs().LinkIndex != 11 {
		t.Fatalf("addedQdiscs = %+v, want ingress clsact on ifindex 11", ops.addedQdiscs)
	}
	b.mu.Lock()
	snap := b.snapshots["gre0"]
	b.mu.Unlock()
	if snap.IfIndex != 11 {
		t.Fatalf("snapshot IfIndex = %d, want 11", snap.IfIndex)
	}
}

// TestRecreatedEventWithSameIfIndexIsNoOp
// VALIDATES: EventCreated carrying the same ifindex as the active snapshot does
// not disturb the live qdisc.
// PREVENTS: churning healthy kernel qdiscs on initial monitor announcements.
func TestRecreatedEventWithSameIfIndexIsNoOp(t *testing.T) {
	ops := newFakeTCOps()
	ops.links["gre0"] = testLink("gre0", 10)
	ops.qdiscs["gre0"] = []netlink.Qdisc{originalFQ(10)}

	b, bus, reapplyDone := setupRecreatedBackend(t, ops)
	if err := b.Apply(context.Background(), map[string]traffic.InterfaceQoS{"gre0": desiredHTB("gre0")}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	ops.replaced = nil

	emitCreatedEvent(t, bus, "gre0", 10)
	if err := waitReapplyResult(t, reapplyDone); err != nil {
		t.Fatalf("reapplyRecreatedDevice error = %v, want nil", err)
	}
	if len(ops.replaced) != 0 {
		t.Fatalf("replaced = %d qdiscs, want 0 when ifindex unchanged", len(ops.replaced))
	}
}

// TestRecreatedEventForUntrackedDeviceIsIgnored
// VALIDATES: EventCreated for an unmanaged interface triggers no netlink lookups
// or qdisc changes.
// PREVENTS: interference with dynamic subscriber or unrelated host interfaces.
func TestRecreatedEventForUntrackedDeviceIsIgnored(t *testing.T) {
	ops := newFakeTCOps()
	_, bus, reapplyDone := setupRecreatedBackend(t, ops)
	ops.calls = nil

	emitCreatedEvent(t, bus, "ppp99", 99)
	if err := waitReapplyResult(t, reapplyDone); err != nil {
		t.Fatalf("reapplyRecreatedDevice error = %v, want nil", err)
	}
	if len(ops.calls) != 0 {
		t.Fatalf("unexpected tcOps calls for untracked device: %v", ops.calls)
	}
}

// TestRecreatedDeviceFailureRaisesWarningAndNextSuccessClearsIt
// VALIDATES: a failed reapply after recreate logs and raises
// doctor-traffic-recreated-reapply, and the next successful reapply clears it.
// PREVENTS: silent failure or stale warning after automatic recovery.
func TestRecreatedDeviceFailureRaisesWarningAndNextSuccessClearsIt(t *testing.T) {
	ops := newFakeTCOps()
	ops.links["gre0"] = testLink("gre0", 10)
	ops.qdiscs["gre0"] = []netlink.Qdisc{originalFQ(10)}

	b, bus, reapplyDone := setupRecreatedBackend(t, ops)
	if err := b.Apply(context.Background(), map[string]traffic.InterfaceQoS{"gre0": desiredHTB("gre0")}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	ops.links["gre0"] = testLink("gre0", 12)
	ops.qdiscs["gre0"] = []netlink.Qdisc{&netlink.GenericQdisc{QdiscAttrs: rootAttrs(12), QdiscType: qdiscTypeNoqueue}}
	ops.qdiscListErr = errors.New("netlink read error")

	emitCreatedEvent(t, bus, "gre0", 12)
	if err := waitReapplyResult(t, reapplyDone); err == nil {
		t.Fatal("reapplyRecreatedDevice error = nil, want injected failure")
	}
	warnings := findRecreatedWarningsForTest()
	if len(warnings) != 1 || warnings[0].Subject != "gre0" {
		t.Fatalf("warnings = %+v, want 1 warning for gre0", warnings)
	}

	ops.qdiscListErr = nil
	emitCreatedEvent(t, bus, "gre0", 12)
	if err := waitReapplyResult(t, reapplyDone); err != nil {
		t.Fatalf("recovery reapplyRecreatedDevice error = %v, want nil", err)
	}
	if warnings := findRecreatedWarningsForTest(); len(warnings) != 0 {
		t.Fatalf("warnings after recovery = %+v, want 0", warnings)
	}
}

// TestRestoreOriginalStopsFollowingRecreatedDevice
// VALIDATES: releasing traffic control on an interface stops recreated-link
// re-application for that interface.
// PREVENTS: re-attaching TC after traffic control ownership was removed.
func TestRestoreOriginalStopsFollowingRecreatedDevice(t *testing.T) {
	ops := newFakeTCOps()
	ops.links["gre0"] = testLink("gre0", 10)
	ops.qdiscs["gre0"] = []netlink.Qdisc{originalFQ(10)}

	b, bus, reapplyDone := setupRecreatedBackend(t, ops)
	if err := b.Apply(context.Background(), map[string]traffic.InterfaceQoS{"gre0": desiredHTB("gre0")}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if err := b.RestoreOriginal(context.Background(), "gre0"); err != nil {
		t.Fatalf("RestoreOriginal: %v", err)
	}
	ops.replaced = nil
	ops.links["gre0"] = testLink("gre0", 13)
	ops.qdiscs["gre0"] = []netlink.Qdisc{&netlink.GenericQdisc{QdiscAttrs: rootAttrs(13), QdiscType: qdiscTypeNoqueue}}

	emitCreatedEvent(t, bus, "gre0", 13)
	if err := waitReapplyResult(t, reapplyDone); err != nil {
		t.Fatalf("reapplyRecreatedDevice error = %v, want nil", err)
	}
	if len(ops.replaced) != 0 {
		t.Fatalf("replaced = %d qdiscs after RestoreOriginal, want 0", len(ops.replaced))
	}
}

// TestCloseStopsFollowerCleanly
// VALIDATES: Close unsubscribes and joins the recreated-link worker cleanly.
// PREVENTS: leaked EventBus subscriptions or goroutine hangs on backend close.
func TestCloseStopsFollowerCleanly(t *testing.T) {
	ops := newFakeTCOps()
	b, bus, _ := setupRecreatedBackend(t, ops)
	waitUntil(t, "EventCreated subscription", func() bool {
		return bus.subscriberCount(ifaceevents.Namespace, ifaceevents.EventCreated) == 1
	})
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := bus.subscriberCount(ifaceevents.Namespace, ifaceevents.EventCreated); got != 0 {
		t.Fatalf("EventCreated subscriber count after Close = %d, want 0", got)
	}
}
