package middleware

import "testing"

func TestIsSSEStreamRoute(t *testing.T) {
	for _, route := range []string{
		"/api/job-descriptions/stream",
		"/api/crawls/stream",
		"/api/scoring/stream",
	} {
		if !isSSEStreamRoute(route) {
			t.Fatalf("expected %s to be treated as SSE stream", route)
		}
	}
	for _, route := range []string{
		"/api/job-descriptions",
		"/api/crawls/active",
		"/api/auth/config",
		"",
	} {
		if isSSEStreamRoute(route) {
			t.Fatalf("expected %s not to be treated as SSE stream", route)
		}
	}
}
