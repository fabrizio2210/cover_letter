import unittest

from src.python.common import observability


class ObservabilityTests(unittest.TestCase):
    def test_render_contains_metrics_and_histogram_buckets(self):
        observability.init("test-service")
        counter = observability.counter("coverletter_test_total", "test counter")
        counter.inc({"route": "/x"})
        gauge = observability.gauge("coverletter_test_gauge", "test gauge")
        gauge.set({}, 3)
        hist = observability.histogram("coverletter_test_duration_seconds", "test histogram", [1, 5])
        hist.observe(2)

        text = observability.REGISTRY.render()
        for expected in (
            'coverletter_build_info{service="test-service",version="dev"} 1',
            'coverletter_test_total{route="/x",service="test-service"} 1',
            'coverletter_test_gauge{service="test-service"} 3',
            'coverletter_test_duration_seconds_bucket{le="1",service="test-service"} 0',
            'coverletter_test_duration_seconds_bucket{le="5",service="test-service"} 1',
            'coverletter_test_duration_seconds_count{service="test-service"} 1',
        ):
            self.assertIn(expected, text)


if __name__ == "__main__":
    unittest.main()
