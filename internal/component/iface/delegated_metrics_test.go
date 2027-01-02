// Design: docs/guide/pppoe.md -- numbering a LAN unit from a delegated prefix
// Related: metric_dhcp.go -- delegatedPrefixSubject and ReportDelegatedPrefixState

package iface

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ze-software/ze/internal/core/metrics"
)

// TestDelegatedPrefixesHeldMetric checks that ze_interface_prefixes and the
// delegated-prefix state follow the delegations a pppoe-client's lease holds:
// starting at 0, then 1, 2, 1, and back to 0 (missing) after expiry.
func TestDelegatedPrefixesHeldMetric(t *testing.T) {
	isolateMetricObjects(t)
	reg := metrics.NewPrometheusRegistry()
	reg.RegisterSubjects()

	settleMetricObjects(&ifaceConfig{
		PPPoEClient: []pppoeClientEntry{{
			Name: "pppoe0",
			IPv6: PPPoEClientIPv6{
				Enabled: true,
				DHCPv6:  dhcpv6UnitConfig{Enabled: true, PDRequested: true},
			},
		}},
	})

	scrape := func() string {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/metrics", http.NoBody)
		reg.Handler().ServeHTTP(recorder, request)
		return recorder.Body.String()
	}

	initial := scrape()
	if !strings.Contains(initial, `ze_interface_prefixes{about="delegated-prefix",interface="pppoe0"} 0`+"\n") {
		t.Fatalf("initial scrape missing zero prefixes gauge: %s", initial)
	}
	if !strings.Contains(initial, `ze_interface_state{about="delegated-prefix",interface="pppoe0",state="unreadable"} 1`+"\n") {
		t.Fatalf("initial scrape missing unreadable state: %s", initial)
	}

	steps := []struct {
		state DHCPMetricState
		held  int
		wantS string
		wantN string
	}{
		{DHCPMetricPresent, 1, "present", "1"},
		{DHCPMetricPresent, 2, "present", "2"},
		{DHCPMetricPresent, 1, "present", "1"},
		{DHCPMetricMissing, 0, "missing", "0"},
	}
	for _, step := range steps {
		ReportDelegatedPrefixState("pppoe0", "", step.state, step.held)
		body := scrape()
		numLine := `ze_interface_prefixes{about="delegated-prefix",interface="pppoe0"} ` + step.wantN + "\n"
		if !strings.Contains(body, numLine) {
			t.Fatalf("after reporting %d prefixes: exporter missing %q: %s", step.held, numLine, body)
		}
		stateLine := `ze_interface_state{about="delegated-prefix",interface="pppoe0",state="` + step.wantS + `"} 1` + "\n"
		if !strings.Contains(body, stateLine) {
			t.Fatalf("after reporting state %s: exporter missing %q: %s", step.wantS, stateLine, body)
		}
	}
}
