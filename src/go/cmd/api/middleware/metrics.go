package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"sync"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/observability"
	"github.com/gin-gonic/gin"
)

func isSSEStreamRoute(route string) bool {
	switch route {
	case "/api/job-descriptions/stream", "/api/crawls/stream", "/api/scoring/stream":
		return true
	default:
		return false
	}
}

const (
	requestIDHeader    = "X-Request-ID"
	maxRequestIDLength = 64
)

var (
	metricsOnce             sync.Once
	httpRequests            *observability.Counter
	httpDuration            *observability.Histogram
	httpInFlight            *observability.Gauge
	authFailures            *observability.Counter
	httpRequestsTotalWindow = &rollingWindow{}
)

func isSafeRequestID(value string) bool {
	if len(value) == 0 || len(value) > maxRequestIDLength {
		return false
	}
	for index := 0; index < len(value); index++ {
		ch := value[index]
		switch {
		case ch >= 'a' && ch <= 'z':
		case ch >= 'A' && ch <= 'Z':
		case ch >= '0' && ch <= '9':
		case ch == '.', ch == '_', ch == ':', ch == '-':
		default:
			return false
		}
	}
	return true
}

func newRequestID() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err == nil {
		return hex.EncodeToString(raw)
	}
	return strconv.FormatInt(time.Now().UnixNano(), 36)
}

// RequestID propagates a valid caller-supplied request identifier or generates a
// new safe identifier. The sanitized identifier is echoed in the response and
// available in Gin context.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		requestID := c.GetHeader(requestIDHeader)
		if !isSafeRequestID(requestID) {
			requestID = newRequestID()
		}
		c.Set("requestId", requestID)
		c.Writer.Header().Set(requestIDHeader, requestID)
		c.Next()
	}
}

// Metrics records low-cardinality RED metrics for every API request.
func Metrics() gin.HandlerFunc {
	initMetrics()
	return func(c *gin.Context) {
		start := time.Now()
		httpInFlight.Add(map[string]string{"route": "all"}, 1)
		c.Next()
		httpInFlight.Add(map[string]string{"route": "all"}, -1)

		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		status := c.Writer.Status()
		class := strconv.Itoa(status / 100)
		labels := map[string]string{
			"route":        route,
			"method":       c.Request.Method,
			"status_class": class,
		}
		httpRequests.Inc(labels)
		if !isSSEStreamRoute(route) {
			duration := time.Since(start).Seconds()
			httpDuration.Observe(map[string]string{"route": route, "method": c.Request.Method}, duration)
			httpRequestsTotalWindow.record(status, duration)
		}
		if status == 401 || status == 403 {
			kind := "unauthorized"
			if status == 403 {
				kind = "forbidden"
			}
			authFailures.Inc(map[string]string{"kind": kind})
		}
	}
}

func initMetrics() {
	metricsOnce.Do(func() {
		httpRequests = observability.NewCounter(
			"coverletter_http_requests_total",
			"Total HTTP requests handled by the API.",
		)
		httpDuration = observability.NewHistogram(
			"coverletter_http_request_duration_seconds",
			"HTTP request duration in seconds.",
		)
		httpInFlight = observability.NewGauge(
			"coverletter_http_requests_in_flight",
			"Current number of in-flight HTTP requests.",
		)
		authFailures = observability.NewCounter(
			"coverletter_auth_failures_total",
			"Authentication and authorization failures by kind.",
		)
		observability.NewGauge(
			"coverletter_http_requests_in_flight",
			"Current number of in-flight HTTP requests.",
		)
		ratio := observability.NewGauge(
			"coverletter_http_5xx_ratio_5m",
			"Fraction of HTTP responses with status >= 500 over the rolling 5 minute window.",
		)
		avg := observability.NewGauge(
			"coverletter_http_request_duration_seconds_avg_5m",
			"Average HTTP request duration in seconds over the rolling 5 minute window.",
		)
		observability.AddCollector(func() {
			count, errors, sum := httpRequestsTotalWindow.snapshot()
			ratioValue := 0.0
			if count > 0 {
				ratioValue = float64(errors) / float64(count)
			}
			ratio.Set(nil, ratioValue)
			avgValue := 0.0
			if count > 0 {
				avgValue = sum / float64(count)
			}
			avg.Set(nil, avgValue)
		})
	})
}

type windowBucket struct {
	minute   int64
	count    int64
	errors   int64
	duration float64
}

type rollingWindow struct {
	mu      sync.Mutex
	buckets [5]windowBucket
}

func (w *rollingWindow) record(status int, duration float64) {
	minute := time.Now().Unix() / 60
	w.mu.Lock()
	defer w.mu.Unlock()
	index := int(minute % int64(len(w.buckets)))
	if index < 0 {
		index += len(w.buckets)
	}
	bucket := &w.buckets[index]
	if bucket.minute != minute {
		*bucket = windowBucket{minute: minute}
	}
	bucket.count++
	if status >= 500 {
		bucket.errors++
	}
	bucket.duration += duration
}

func (w *rollingWindow) snapshot() (int64, int64, float64) {
	minute := time.Now().Unix() / 60
	w.mu.Lock()
	defer w.mu.Unlock()
	var count, errors int64
	var duration float64
	for _, bucket := range w.buckets {
		if bucket.minute == 0 || minute-bucket.minute > int64(len(w.buckets)) || bucket.minute > minute {
			continue
		}
		count += bucket.count
		errors += bucket.errors
		duration += bucket.duration
	}
	return count, errors, duration
}
