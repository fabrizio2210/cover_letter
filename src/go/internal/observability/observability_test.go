package observability

import (
	"strings"
	"testing"
)

func TestRenderIncludesServiceLabelsAndHistogramBuckets(t *testing.T) {
	r := Init("test-service")
	counter := r.NewCounter("coverletter_test_total", "test counter")
	counter.Inc(map[string]string{"route": "/x"})
	gauge := r.NewGauge("coverletter_test_gauge", "test gauge")
	gauge.Set(nil, 3)
	hist := r.NewHistogram("coverletter_test_duration_seconds", "test histogram", []float64{1, 5})
	hist.Observe(nil, 2)

	text := r.Render()
	for _, want := range []string{
		`coverletter_build_info{service="test-service",version="dev"} 1`,
		`coverletter_test_total{route="/x",service="test-service"} 1`,
		`coverletter_test_gauge{service="test-service"} 3`,
		`coverletter_test_duration_seconds_bucket{le="1",service="test-service"} 0`,
		`coverletter_test_duration_seconds_bucket{le="5",service="test-service"} 1`,
		`coverletter_test_duration_seconds_count{service="test-service"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q in exposition:\n%s", want, text)
		}
	}
}
