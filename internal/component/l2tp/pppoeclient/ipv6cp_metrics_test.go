// Design: docs/architecture/l2tp/cpe-1-pppoe-client.md -- IPv6CP visibility.
// Related: internal/component/iface/metric_pppoe.go -- pppoe-ipv6cp subject; ipv6cp_client.go -- applyIPv6CP.

package pppoeclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/ze-software/ze/internal/component/iface"
	pppkernel "github.com/ze-software/ze/internal/component/l2tp/ppp/kernel"
	"github.com/ze-software/ze/internal/core/metrics"
	"github.com/ze-software/ze/internal/core/slogutil"
)

// ipv6cpMetricsRegistry enables pppoe-ipv6cp objects for the test clients and
// registers subjects against a fresh PrometheusRegistry.
func ipv6cpMetricsRegistry(t *testing.T, names ...string) *metrics.PrometheusRegistry {
	t.Helper()
	t.Cleanup(iface.EnablePPPoEMetricObjectsForConsumerTest(names...))
	reg := metrics.NewPrometheusRegistry()
	reg.RegisterSubjects()
	return reg
}

// scrapeIPv6CPOpened fails the test unless the exporter shows activeState == 1
// and all 4 remaining states == 0 for name.
func scrapeIPv6CPOpened(t *testing.T, reg *metrics.PrometheusRegistry, name, activeState string) {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/metrics", http.NoBody)
	reg.Handler().ServeHTTP(recorder, request)
	body := recorder.Body.String()
	for _, s := range []string{"not-configured", "disabled", "down", "opened", "unreadable"} {
		want := "0"
		if s == activeState {
			want = "1"
		}
		line := `ze_interface_state{about="pppoe-ipv6cp",interface="` + name + `",state="` + s + `"} ` + want + "\n"
		if !strings.Contains(body, line) {
			t.Fatalf("exporter missing %q: %s", line, body)
		}
	}
}

// TestIPv6CPOpenedMetric checks that the pppoe-ipv6cp state follows the session's
// IPv6CP state: opened once IPv6CP opened, down once the peer Protocol-Rejects it.
func TestIPv6CPOpenedMetric(t *testing.T) {
	reg := ipv6cpMetricsRegistry(t, "wan-v6")
	logger := slogutil.DiscardLogger()
	c, _, _ := openedIPv6CP(t)
	var v4, v6 []pppkernel.NPMode
	s := independenceSession(t, c, &v4, &v6)
	s.cfg.name = "wan-v6"

	if err := s.applyIPv6CP(ipv6cpOpened, logger); err != nil {
		t.Fatalf("apply opened: %v", err)
	}
	<-s.changes
	scrapeIPv6CPOpened(t, reg, "wan-v6", "opened")

	if err := s.applyIPv6CP(c.protocolRejected(), logger); err != nil {
		t.Fatalf("apply rejected: %v", err)
	}
	<-s.changes
	scrapeIPv6CPOpened(t, reg, "wan-v6", "down")
}

// TestIPv6CPOpenedMetricSessionEnd checks that pppoe-ipv6cp reads down once the
// session's worker ends, whatever IPv6CP state it ended in.
func TestIPv6CPOpenedMetricSessionEnd(t *testing.T) {
	reg := ipv6cpMetricsRegistry(t, "wan-end")
	synctest.Test(t, func(t *testing.T) {
		var v6 []pppkernel.NPMode
		_, s, done := ipcpIndependence(t, true, &v6)
		s.cfg.name = "wan-end"
		recordIPv6CPOpened("wan-end", true)
		stop := make(chan struct{})
		go keepaliveLoop(s, done, stop, slogutil.DiscardLogger())
		synctest.Wait()
		close(stop)
		<-done
	})
	scrapeIPv6CPOpened(t, reg, "wan-end", "down")
}
