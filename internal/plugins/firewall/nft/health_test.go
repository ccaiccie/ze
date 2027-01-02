package firewallnft

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ze-software/ze/internal/component/firewall"
	"github.com/ze-software/ze/internal/core/health"
	"github.com/ze-software/ze/internal/core/report"
)

func TestFirewallHealthCheckHealthy(t *testing.T) {
	report.ResetForTest()
	defer report.ResetForTest()

	status, _ := checkFirewallHealth()
	assert.Equal(t, health.StatusHealthy, status, "healthy when no warnings")
}

func TestFirewallHealthCheckWarningCodes(t *testing.T) {
	report.ResetForTest()
	defer report.ResetForTest()

	report.RaiseWarning("firewall", "firewall-stale-table", "ze_filter", "stale", nil)
	status, reason := checkFirewallHealth()
	assert.Equal(t, health.StatusDegraded, status)
	assert.Contains(t, reason, "stale")
}

// auditStubBackend answers ListTables with a fixed set and nothing else. The
// health check reads only that method, so the other three refuse rather than
// returning a plausible empty answer.
type auditStubBackend struct {
	tables []firewall.Table
}

func (b *auditStubBackend) Apply([]firewall.Table) error { return errors.New("stub: Apply") }
func (b *auditStubBackend) ListTables() ([]firewall.Table, error) {
	return b.tables, nil
}

func (b *auditStubBackend) GetCounters(string) ([]firewall.ChainCounters, error) {
	return nil, errors.New("stub: GetCounters")
}
func (b *auditStubBackend) Close() error { return nil }

// TestFirewallHealthReportsATableTheKernelLost drives the health poll, not the
// audit helper, because the poll is where the answer reached the operator.
//
// VALIDATES: a desired ze_* table the kernel no longer has makes the firewall
// health check report StatusDegraded and name the table.
// PREVENTS: the audit's `continue` over an absent table. ze_vrrp carries the
// RFC 9568 Section 6.4.3 accept filter, so this poll was the only thing that
// could tell an operator a backup router had started accepting packets for the
// virtual address, and it answered healthy.
func TestFirewallHealthReportsATableTheKernelLost(t *testing.T) {
	report.ResetForTest()
	defer report.ResetForTest()

	stub := &auditStubBackend{tables: []firewall.Table{
		{Name: "ze_filter", Family: firewall.FamilyInet},
	}}
	require.NoError(t, firewall.RegisterBackend("kernel-health-missing", func() (firewall.Backend, error) { return stub, nil }))
	// A cleanup runs after the deferred CloseBackend below, so the backend is
	// no longer active when it is unregistered, and a -count rerun registers
	// it again.
	t.Cleanup(func() {
		if err := firewall.UnregisterBackendForTest("kernel-health-missing"); err != nil {
			t.Errorf("UnregisterBackendForTest: %v", err)
		}
	})
	require.NoError(t, firewall.LoadBackend("kernel-health-missing"))
	defer func() { _ = firewall.CloseBackend() }()

	firewall.StoreLastApplied([]firewall.Table{
		{Name: "ze_filter", Family: firewall.FamilyInet},
		{Name: "ze_vrrp", Family: firewall.FamilyInet},
	})
	defer firewall.StoreLastApplied(nil)

	status, reason := checkFirewallHealth()
	assert.Equal(t, health.StatusDegraded, status)
	assert.Contains(t, reason, "ze_vrrp")
}

// TestFirewallHealthSaysWhenItCouldNotCheck pins the other outcome the check
// used to fold into healthy.
//
// VALIDATES: with tables applied and no backend loaded, the health check
// reports StatusDegraded and says the audit could not run.
// PREVENTS: checkFirewallHealth discarding the audit's return. Zero findings
// from an audit that never read the kernel is the absence of an answer, and it
// was published as "healthy".
func TestFirewallHealthSaysWhenItCouldNotCheck(t *testing.T) {
	report.ResetForTest()
	defer report.ResetForTest()

	require.NoError(t, firewall.CloseBackend())
	firewall.StoreLastApplied([]firewall.Table{{Name: "ze_vrrp", Family: firewall.FamilyInet}})
	defer firewall.StoreLastApplied(nil)

	status, reason := checkFirewallHealth()
	assert.Equal(t, health.StatusDegraded, status)
	assert.Contains(t, reason, "could not run")
}

func TestFirewallHealthCheckDriftWarning(t *testing.T) {
	report.ResetForTest()
	defer report.ResetForTest()

	report.RaiseWarning("firewall", "firewall-drift", "ze_filter", "drift detected", nil)
	status, reason := checkFirewallHealth()
	assert.Equal(t, health.StatusDegraded, status)
	assert.Contains(t, reason, "drift")
}

type recordOnlyAuditStub struct {
	auditStubBackend
	reason string
}

func (b *recordOnlyAuditStub) ReadbackUnavailable() string { return b.reason }

// VALIDATES: show health omits the firewall row while a RecordOnlyBackend
// (such as VPP) is active, direct checkFirewallHealth returns StatusDegraded
// rather than healthy, and switching to a readable backend includes it.
// PREVENTS: VPP firewall reporting "healthy" without reading VPP, or holding
// a permanent degraded health alarm on a sound VPP router.
func TestFirewallHealthOmittedForRecordOnlyBackend(t *testing.T) {
	report.ResetForTest()
	defer report.ResetForTest()

	const unavailableReason = "VPP firewall readback is not implemented; inspect with vppctl show acl-plugin acl"
	tables := []firewall.Table{{Name: "ze_filter", Family: firewall.FamilyInet}}

	recordOnly := &recordOnlyAuditStub{
		reason: unavailableReason,
	}
	recordOnly.tables = tables
	require.NoError(t, firewall.RegisterBackend("vpp-health-record-only", func() (firewall.Backend, error) { return recordOnly, nil }))
	t.Cleanup(func() {
		if err := firewall.UnregisterBackendForTest("vpp-health-record-only"); err != nil {
			t.Errorf("UnregisterBackendForTest record-only: %v", err)
		}
	})

	readable := &auditStubBackend{tables: tables}
	require.NoError(t, firewall.RegisterBackend("kernel-health-readable", func() (firewall.Backend, error) { return readable, nil }))
	t.Cleanup(func() {
		if err := firewall.UnregisterBackendForTest("kernel-health-readable"); err != nil {
			t.Errorf("UnregisterBackendForTest readable: %v", err)
		}
	})

	firewall.StoreLastApplied(tables)
	defer firewall.StoreLastApplied(nil)

	reg := &health.Registry{}
	reg.RegisterWhen("firewall", firewallHealthApplies, checkFirewallHealth)

	require.NoError(t, firewall.LoadBackend("vpp-health-record-only"))
	defer func() { _ = firewall.CloseBackend() }()

	assert.False(t, firewallHealthApplies(), "RecordOnlyBackend must omit firewall health row")
	res := reg.Check()
	assert.Equal(t, health.StatusHealthy, res.Status)
	assert.Empty(t, res.Components)

	directStatus, directReason := checkFirewallHealth()
	assert.Equal(t, health.StatusDegraded, directStatus)
	assert.Contains(t, directReason, "could not run")
	assert.Contains(t, directReason, unavailableReason)

	require.NoError(t, firewall.CloseBackend())
	require.NoError(t, firewall.LoadBackend("kernel-health-readable"))
	assert.True(t, firewallHealthApplies(), "readable backend must publish firewall health row")
	res = reg.Check()
	assert.Equal(t, health.StatusHealthy, res.Status)
	require.Len(t, res.Components, 1)
	assert.Equal(t, "firewall", res.Components[0].Name)
	assert.Equal(t, health.StatusHealthy, res.Components[0].Status)
}
