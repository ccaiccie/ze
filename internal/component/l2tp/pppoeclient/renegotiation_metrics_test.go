// Design: docs/architecture/l2tp/cpe-1-pppoe-client.md -- restart visibility.
// Related: internal/component/iface/metric_pppoe.go -- pppoe-client subject; connected_session.go -- counted entry.

package pppoeclient

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/ze-software/ze/internal/component/iface"
	"github.com/ze-software/ze/internal/component/l2tp/ppp"
	pppkernel "github.com/ze-software/ze/internal/component/l2tp/ppp/kernel"
	"github.com/ze-software/ze/internal/core/metrics"
)

// TestConnectedRenegotiationMetric scrapes the exporter after real network-phase
// restarts for two client names and one failed restart, binding the registry after
// counts are recorded.
func TestConnectedRenegotiationMetric(t *testing.T) {
	t.Cleanup(iface.EnablePPPoEMetricObjectsForConsumerTest("wan-a", "wan-b", "wan-failed"))

	for _, name := range []string{"wan-a", "wan-b", "wan-a"} {
		synctest.Test(t, func(t *testing.T) {
			w := newConnectedExchange()
			s, initial := w.session(t)
			s.cfg.name = name
			stop, done := make(chan struct{}), make(chan struct{})
			defer close(stop)
			go keepaliveLoop(s, done, stop, slog.New(slog.NewTextHandler(io.Discard, nil)))
			w.openLCP(t, 0, initial.magic)
			w.openIPCP(t, initial.ipcpIdentifier, 0)
			// The restart completes once the interface applied its result.
			applyPending(t, s)
			if w.passes() != 1 {
				t.Fatalf("restart did not pass IPv4 once applied: %v", w.modes)
			}
		})
	}
	synctest.Test(t, func(t *testing.T) {
		w := newConnectedExchange()
		w.modeFailure = pppkernel.NPModeDrop
		s, _ := w.session(t)
		s.cfg.name = "wan-failed"
		stop, done := make(chan struct{}), make(chan struct{})
		defer close(stop)
		go keepaliveLoop(s, done, stop, slog.New(slog.NewTextHandler(io.Discard, nil)))
		w.send(ppp.ProtoLCP, 1, 91, exchangePeerOptions(0))
		select {
		case <-done:
		default:
			t.Fatal("DROP failure did not end restart")
		}
	})

	reg := metrics.NewPrometheusRegistry()
	reg.RegisterSubjects()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/metrics", http.NoBody)
	reg.Handler().ServeHTTP(recorder, request)
	for _, want := range []string{
		`ze_interface_events_total{about="pppoe-client",interface="wan-a",result="renegotiated"} 2`,
		`ze_interface_events_total{about="pppoe-client",interface="wan-b",result="renegotiated"} 1`,
		`ze_interface_events_total{about="pppoe-client",interface="wan-failed",result="renegotiated"} 1`,
	} {
		if !strings.Contains(recorder.Body.String(), want+"\n") {
			t.Fatalf("exporter missing %s: %s", want, recorder.Body.String())
		}
	}
}
