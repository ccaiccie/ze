package metrics

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func histogramDeclaration() SubjectDeclaration {
	return SubjectDeclaration{
		Target: "peer",
		About:  "lifecycle",
		Labels: []string{"peer", "network_instance"},
		States: []string{"stopped", "established", "unreadable"},
		Numbers: []NumberDeclaration{{
			Type:    "duration_seconds",
			Kind:    NumberHistogram,
			Details: []DetailDeclaration{{Label: "phase", Options: []string{"dial-ok", "dial-fail"}}},
			Buckets: []float64{0.01, 0.1, 1.0},
		}},
		Owner: "bgp",
	}
}

// VALIDATES: spec-metrics-one-form-2-bgp Phase 1: NumberHistogram validation rules
// and numeric boundaries (0, 64, 65 buckets; NaN/Inf; non-increasing bounds;
// forbidden suffixes and "le" detail; Gauge vs Histogram collision).
// PREVENTS: invalid histograms or colliding Prometheus metric types reaching /metrics.
func TestNumberHistogramValidation(t *testing.T) {
	t.Run("rejects invalid declarations and boundary violations", func(t *testing.T) {
		valid64 := make([]float64, histogramBucketsMax)
		for i := range valid64 {
			valid64[i] = float64(i + 1)
		}
		tooMany65 := make([]float64, histogramBucketsMax+1)
		for i := range tooMany65 {
			tooMany65[i] = float64(i + 1)
		}

		// Maximum valid bucket count (64) is admitted.
		f := newSubjectFixture(t)
		d64 := histogramDeclaration()
		d64.Numbers[0].Buckets = valid64
		_, err := f.set.declare(&d64)
		require.NoError(t, err)

		for _, tc := range []struct {
			name   string
			change func(d *SubjectDeclaration)
			want   string
		}{
			{"empty buckets", func(d *SubjectDeclaration) { d.Numbers[0].Buckets = nil }, "at least one bucket"},
			{"65 buckets", func(d *SubjectDeclaration) { d.Numbers[0].Buckets = tooMany65 }, "at most 64 buckets"},
			{"NaN bucket", func(d *SubjectDeclaration) { d.Numbers[0].Buckets = []float64{0.1, math.NaN()} }, "not a finite number"},
			{"Inf bucket", func(d *SubjectDeclaration) { d.Numbers[0].Buckets = []float64{0.1, math.Inf(1)} }, "not a finite number"},
			{"equal buckets", func(d *SubjectDeclaration) { d.Numbers[0].Buckets = []float64{0.1, 0.1} }, "strictly increase"},
			{"decreasing buckets", func(d *SubjectDeclaration) { d.Numbers[0].Buckets = []float64{1.0, 0.5} }, "strictly increase"},
			{"suffix _total", func(d *SubjectDeclaration) { d.Numbers[0].Type = "duration_total" }, "must not end in _total"},
			{"suffix _bucket", func(d *SubjectDeclaration) { d.Numbers[0].Type = "duration_bucket" }, "must not end in _bucket, _sum or _count"},
			{"suffix _sum", func(d *SubjectDeclaration) { d.Numbers[0].Type = "duration_sum" }, "must not end in _bucket, _sum or _count"},
			{"suffix _count", func(d *SubjectDeclaration) { d.Numbers[0].Type = "duration_count" }, "must not end in _bucket, _sum or _count"},
			{"detail named le", func(d *SubjectDeclaration) {
				d.Numbers[0].Details = []DetailDeclaration{{Label: "le", Options: []string{"fast"}}}
			}, "detail label \"le\""},
			{"buckets on gauge", func(d *SubjectDeclaration) {
				d.Numbers = []NumberDeclaration{{Type: "items", Kind: NumberGauge, Buckets: []float64{1}}}
			}, "only a histogram has buckets"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sub := newSubjectFixture(t)
				decl := histogramDeclaration()
				tc.change(&decl)
				_, err := sub.set.declare(&decl)
				require.ErrorContains(t, err, tc.want)
			})
		}
	})

	t.Run("rejects gauge and histogram sharing a scrape name", func(t *testing.T) {
		f := newSubjectFixture(t)
		f.declare(t, histogramDeclaration())

		gaugeConflict := SubjectDeclaration{
			Target:  "peer",
			About:   "session",
			Labels:  []string{"peer", "network_instance"},
			States:  []string{"idle", "unreadable"},
			Numbers: []NumberDeclaration{{Type: "duration_seconds", Kind: NumberGauge}},
			Owner:   "bgp",
		}
		_, err := f.set.declare(&gaugeConflict)
		require.ErrorContains(t, err, "belongs to a histogram")
	})
}

// VALIDATES: spec-metrics-one-form-2-bgp Phase 1: NumberHistogram scrape output,
// cumulative buckets, sum, sample count, UseOff omission, Hold/PutBack preservation,
// and Form() metadata.
// PREVENTS: broken histogram serialization, missing +Inf sample counts, or lost
// observations across hold/restore cycles.
func TestNumberHistogramScrape(t *testing.T) {
	f := newSubjectFixture(t)
	decl := histogramDeclaration()
	decl.States = append([]string{"not-configured"}, decl.States...)
	subject := f.declare(t, decl)

	form := subject.Form()
	require.Len(t, form.Numbers, 1)
	assert.False(t, form.Numbers[0].Counter)
	assert.True(t, form.Numbers[0].Histogram)
	assert.Equal(t, []float64{0.01, 0.1, 1.0}, form.Numbers[0].Buckets)

	subject.Reconcile([]ObjectUse{
		{Name: ObjectName{"edge-1", "default"}, Use: UseOn},
		{Name: ObjectName{"edge-off", "default"}, Use: UseOff},
	})

	h, ok := subject.HistogramOf(ObjectName{"edge-1", "default"}, "duration_seconds", "dial-ok")
	require.True(t, ok)
	h.Observe(0.005) // le=0.01, 0.1, 1.0
	h.Observe(0.05)  // le=0.1, 1.0
	h.Observe(2.5)   // +Inf only

	_, okOff := subject.HistogramOf(ObjectName{"edge-off", "default"}, "duration_seconds", "dial-ok")
	assert.False(t, okOff)

	held := f.set.holdObjects("bgp")
	f.set.removeObjects("bgp")
	held.PutBack()

	// Gather verifies typed dto.MetricType_HISTOGRAM buckets and sum/count.
	families, err := f.reg.registry.Gather()
	require.NoError(t, err)
	var histFamily *dto.MetricFamily
	for _, fam := range families {
		if fam.GetName() == "ze_peer_duration_seconds" {
			histFamily = fam
			break
		}
	}
	require.NotNil(t, histFamily)
	assert.Equal(t, dto.MetricType_HISTOGRAM, histFamily.GetType())
	require.Len(t, histFamily.GetMetric(), 2)

	for _, metric := range histFamily.GetMetric() {
		phase := ""
		for _, pair := range metric.GetLabel() {
			assert.NotEqual(t, "edge-off", pair.GetValue())
			if pair.GetName() == "phase" {
				phase = pair.GetValue()
			}
		}
		his := metric.GetHistogram()
		require.NotNil(t, his)
		if phase == "dial-ok" {
			assert.Equal(t, uint64(3), his.GetSampleCount())
			assert.InDelta(t, 2.555, his.GetSampleSum(), 1e-9)
			require.Len(t, his.GetBucket(), 3)
			assert.Equal(t, []uint64{1, 2, 2}, []uint64{
				his.GetBucket()[0].GetCumulativeCount(),
				his.GetBucket()[1].GetCumulativeCount(),
				his.GetBucket()[2].GetCumulativeCount(),
			})
		} else {
			assert.Equal(t, "dial-fail", phase)
			assert.Equal(t, uint64(0), his.GetSampleCount())
		}
	}

	// Verify /metrics text exposition succeeds cleanly with 200 OK.
	rec := httptest.NewRecorder()
	f.reg.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `ze_peer_duration_seconds_bucket{about="lifecycle",network_instance="default",peer="edge-1",phase="dial-ok",le="0.01"} 1`)
	assert.Contains(t, body, `ze_peer_duration_seconds_bucket{about="lifecycle",network_instance="default",peer="edge-1",phase="dial-ok",le="+Inf"} 3`)
	assert.Contains(t, body, `ze_peer_duration_seconds_count{about="lifecycle",network_instance="default",peer="edge-1",phase="dial-ok"} 3`)

	// Verify Observe allocates nothing on the hot path.
	allocs := testing.AllocsPerRun(100, func() {
		h.Observe(0.02)
	})
	assert.Zero(t, allocs)
}
