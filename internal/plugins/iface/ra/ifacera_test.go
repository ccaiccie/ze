package ifacera

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ze-software/ze/internal/component/iface"
	"github.com/ze-software/ze/internal/core/metrics"
)

func scrapeRAMessages(t *testing.T, reg *metrics.PrometheusRegistry) string {
	t.Helper()
	rec := httptest.NewRecorder()
	reg.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/metrics", http.NoBody))
	return rec.Body.String()
}

// VALIDATES: spec-metrics-one-form-1-interfaces AC-8 and AC-21. router-advertisement
// counters exist at 0 once configured and split periodic vs solicited reasons cleanly
// (periodic excludes solicited), with no ze_iface_ra_* metric remaining.
func TestRASenderMetrics(t *testing.T) {
	cleanup := iface.EnableRAMetricObjectForConsumerTest([2]string{"eth0", "0"}, [2]string{"eth1", "0"})
	t.Cleanup(cleanup)

	reg := metrics.NewPrometheusRegistry()
	reg.RegisterSubjects()

	initial := scrapeRAMessages(t, reg)
	assert.Contains(t, initial, `ze_interface_messages_total{about="router-advertisement",interface="eth0",reason="periodic",unit="0"} 0`)
	assert.Contains(t, initial, `ze_interface_messages_total{about="router-advertisement",interface="eth0",reason="solicited",unit="0"} 0`)

	iface.CountRAPeriodic("eth0", "0")
	iface.CountRAPeriodic("eth0", "0")
	iface.CountRAPeriodic("eth1", "0")
	iface.CountRASolicited("eth0", "0")

	body := scrapeRAMessages(t, reg)
	assert.Contains(t, body, `ze_interface_messages_total{about="router-advertisement",interface="eth0",reason="periodic",unit="0"} 2`)
	assert.Contains(t, body, `ze_interface_messages_total{about="router-advertisement",interface="eth0",reason="solicited",unit="0"} 1`)
	assert.Contains(t, body, `ze_interface_messages_total{about="router-advertisement",interface="eth1",reason="periodic",unit="0"} 1`)
	assert.Contains(t, body, `ze_interface_messages_total{about="router-advertisement",interface="eth1",reason="solicited",unit="0"} 0`)
	assert.False(t, strings.Contains(body, "ze_iface_ra_sent_total"))
	assert.False(t, strings.Contains(body, "ze_iface_ra_solicited_total"))
}

// VALIDATES: counting Router Advertisements does nothing and never panics when no object
// is enabled or no registry is bound.
func TestRAMetricsWithoutRegistry(t *testing.T) {
	require.NotPanics(t, func() {
		iface.CountRAPeriodic("eth0", "0")
		iface.CountRASolicited("eth0", "0")
	})
}
