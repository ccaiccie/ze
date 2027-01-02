// Design: docs/plugin-development/metrics.md -- cost of scraping one-form interface subjects
// Related: metric_traffic_test.go -- isolateMetricObjects helper

package iface

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ze-software/ze/internal/core/metrics"
)

func benchmarkMetricScrapeConfig(count int) (*ifaceConfig, []InterfaceInfo) {
	entries := make([]ifaceEntry, count)
	infos := make([]InterfaceInfo, count)
	for i := range count {
		name := fmt.Sprintf("eth%d", i)
		entries[i] = ifaceEntry{
			Name:  name,
			Units: []unitEntry{{Label: "0"}},
		}
		infos[i] = InterfaceInfo{
			Name:   name,
			OsName: name,
			Index:  i + 1,
			Type:   linkTypeDevice,
			State:  LinkStateUp,
			Stats: &InterfaceStats{
				RxBytes:   uint64(1000 + i),
				TxBytes:   uint64(2000 + i),
				RxPackets: uint64(10 + i),
				TxPackets: uint64(20 + i),
			},
		}
	}
	return &ifaceConfig{Ethernet: entries}, infos
}

func resetBenchmarkMetricObjects() {
	listedInterfaces.mu.Lock()
	defer listedInterfaces.mu.Unlock()
	listedInterfaces.reloadIsOpen = false
	listedInterfaces.follow(nil)
	listedInterfaces.followInstances(nil)
	listedInterfaces.devices = nil
	listedInterfaces.tables = instanceTables{}
	setDHCPAutoTarget("")
	metrics.RemoveSubjectObjects(componentNameInterface)
}

func countInterfaceMetricLines(body string) int {
	lines := 0
	for line := range strings.Lines(body) {
		if strings.HasPrefix(line, "ze_interface_") {
			lines++
		}
	}
	return lines
}

// VALIDATES: spec-metrics-one-form-1-interfaces AC-22 -- measures Prometheus scrape latency,
// allocations, and uncompressed text size for 100 and 1,000 configured interfaces (one unit each).
func BenchmarkScrapeThousandInterfaces(b *testing.B) {
	for _, count := range []int{100, 1000} {
		b.Run(fmt.Sprintf("interfaces=%d", count), func(b *testing.B) {
			resetBenchmarkMetricObjects()
			b.Cleanup(resetBenchmarkMetricObjects)

			cfg, infos := benchmarkMetricScrapeConfig(count)
			backendsMu.Lock()
			prevBackend := loadActiveBackend()
			storeActiveBackendLocked(&stubBackend{interfaces: infos}, "")
			backendsMu.Unlock()
			b.Cleanup(func() {
				backendsMu.Lock()
				storeExactActiveBackendLocked(prevBackend)
				backendsMu.Unlock()
			})

			settleMetricObjects(cfg)
			tracker := newRateTracker()
			tracker.collect()

			reg := metrics.NewPrometheusRegistry()
			reg.RegisterSubjects()
			handler := reg.Handler()
			req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "/metrics", http.NoBody)

			warm := httptest.NewRecorder()
			handler.ServeHTTP(warm, req)
			require.Equal(b, http.StatusOK, warm.Code)
			body := warm.Body.String()
			require.Equal(b, 63*count, countInterfaceMetricLines(body))
			bodyLen := len(body)

			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					b.Fatalf("unexpected scrape status %d", rec.Code)
				}
			}
			b.ReportMetric(float64(bodyLen), "bytes/scrape")
		})
	}
}
