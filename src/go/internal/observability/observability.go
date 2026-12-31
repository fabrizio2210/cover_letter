// Package observability provides a small, dependency-free Prometheus text
// exposition registry plus the standard internal metrics/health endpoints used
// by every long-running Cover Letter service.
package observability

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var defaultBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}

type labelValue struct {
	labels map[string]string
	key    string
}

type counterValue struct {
	labels map[string]string
	value  float64
}

type gaugeValue struct {
	labels map[string]string
	value  float64
}

type histogramValue struct {
	labels  map[string]string
	buckets []float64
	counts  []uint64
	sum     float64
	count   uint64
}

type Counter struct {
	registry *Registry
	name     string
	help     string
	mu       sync.Mutex
	values   map[string]*counterValue
}

type Gauge struct {
	registry *Registry
	name     string
	help     string
	mu       sync.Mutex
	values   map[string]*gaugeValue
}

type Histogram struct {
	registry *Registry
	name     string
	help     string
	buckets  []float64
	mu       sync.Mutex
	values   map[string]*histogramValue
}

type Registry struct {
	mu         sync.Mutex
	service    string
	start      time.Time
	counters   map[string]*Counter
	gauges     map[string]*Gauge
	histograms map[string]*Histogram
	collectors []func()
	heartbeat  atomic.Int64
	ready      atomic.Int64
}

var (
	globalMu sync.RWMutex
	global   *Registry
)

func serviceFromEnv() string {
	if value := strings.TrimSpace(os.Getenv("SERVICE_NAME")); value != "" {
		return value
	}
	return "coverletter"
}

// Init configures the process-wide registry for a service. It is safe to call
// multiple times; subsequent metric registrations resolve against the same
// registry while the service name is updated.
func Init(service string) *Registry {
	globalMu.Lock()
	defer globalMu.Unlock()
	service = strings.TrimSpace(service)
	if service == "" {
		service = serviceFromEnv()
	}
	if global == nil {
		global = &Registry{
			service:    service,
			start:      time.Now(),
			counters:   map[string]*Counter{},
			gauges:     map[string]*Gauge{},
			histograms: map[string]*Histogram{},
		}
		global.heartbeat.Store(time.Now().Unix())
		global.ready.Store(1)
	} else {
		global.service = service
	}
	return global
}

func Default() *Registry {
	globalMu.RLock()
	r := global
	globalMu.RUnlock()
	if r == nil {
		return Init(serviceFromEnv())
	}
	return r
}

func NewCounter(name, help string) *Counter {
	return Default().NewCounter(name, help)
}

func NewGauge(name, help string) *Gauge {
	return Default().NewGauge(name, help)
}

func NewHistogram(name, help string) *Histogram {
	return Default().NewHistogram(name, help, defaultBuckets)
}

func NewHistogramWithBuckets(name, help string, buckets []float64) *Histogram {
	return Default().NewHistogram(name, help, buckets)
}

func AddCollector(collector func()) {
	Default().AddCollector(collector)
}

func (r *Registry) NewCounter(name, help string) *Counter {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.counters[name]; ok {
		return existing
	}
	c := &Counter{registry: r, name: name, help: help, values: map[string]*counterValue{}}
	r.counters[name] = c
	return c
}

func (r *Registry) NewGauge(name, help string) *Gauge {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.gauges[name]; ok {
		return existing
	}
	g := &Gauge{registry: r, name: name, help: help, values: map[string]*gaugeValue{}}
	r.gauges[name] = g
	return g
}

func (r *Registry) NewHistogram(name, help string, buckets []float64) *Histogram {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.histograms[name]; ok {
		return existing
	}
	copied := append([]float64(nil), buckets...)
	sort.Float64s(copied)
	h := &Histogram{registry: r, name: name, help: help, buckets: copied, values: map[string]*histogramValue{}}
	r.histograms[name] = h
	return h
}

func (r *Registry) AddCollector(collector func()) {
	if collector == nil {
		return
	}
	r.mu.Lock()
	r.collectors = append(r.collectors, collector)
	r.mu.Unlock()
}

func (r *Registry) TouchHeartbeat() {
	r.heartbeat.Store(time.Now().Unix())
}

func (r *Registry) SetReady(ready bool) {
	if ready {
		r.ready.Store(1)
	} else {
		r.ready.Store(0)
	}
}

func (r *Registry) Service() string { return r.service }

func (c *Counter) WithLabelNames(labelNames ...string) {}

func (c *Counter) Inc(labels map[string]string) {
	c.Add(labels, 1)
}

func (c *Counter) Add(labels map[string]string, value float64) {
	if c == nil {
		return
	}
	key := canonicalLabels(labels)
	c.mu.Lock()
	v, ok := c.values[key]
	if !ok {
		v = &counterValue{labels: copyLabels(labels)}
		c.values[key] = v
	}
	v.value += value
	c.mu.Unlock()
}

func (g *Gauge) Set(labels map[string]string, value float64) {
	if g == nil {
		return
	}
	key := canonicalLabels(labels)
	g.mu.Lock()
	v, ok := g.values[key]
	if !ok {
		v = &gaugeValue{labels: copyLabels(labels)}
		g.values[key] = v
	}
	v.value = value
	g.mu.Unlock()
}

func (g *Gauge) Add(labels map[string]string, delta float64) {
	if g == nil {
		return
	}
	key := canonicalLabels(labels)
	g.mu.Lock()
	v, ok := g.values[key]
	if !ok {
		v = &gaugeValue{labels: copyLabels(labels)}
		g.values[key] = v
	}
	v.value += delta
	g.mu.Unlock()
}

func (h *Histogram) Observe(labels map[string]string, value float64) {
	if h == nil {
		return
	}
	key := canonicalLabels(labels)
	h.mu.Lock()
	v, ok := h.values[key]
	if !ok {
		counts := make([]uint64, len(h.buckets)+1)
		v = &histogramValue{labels: copyLabels(labels), buckets: h.buckets, counts: counts}
		h.values[key] = v
	}
	for i, upper := range v.buckets {
		if value <= upper {
			v.counts[i]++
		}
	}
	v.counts[len(v.buckets)]++
	v.sum += value
	v.count++
	h.mu.Unlock()
}

func canonicalLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(labels[k])
	}
	return b.String()
}

func copyLabels(labels map[string]string) map[string]string {
	if len(labels) == 0 {
		return nil
	}
	out := make(map[string]string, len(labels))
	for k, v := range labels {
		out[k] = v
	}
	return out
}

func (r *Registry) withService(labels map[string]string) map[string]string {
	out := copyLabels(labels)
	if out == nil {
		out = map[string]string{}
	}
	if _, ok := out["service"]; !ok {
		out["service"] = r.service
	}
	return out
}

func formatLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf(`%s="%s"`, k, escapeLabelValue(labels[k])))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func escapeLabelValue(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, "\n", `\n`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	return value
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'g', -1, 64)
}

// Render returns the Prometheus text exposition for the registry.
func (r *Registry) Render() string {
	// Collectors update gauges from cheap external state (Redis queues, pings).
	r.mu.Lock()
	collectors := append([]func(){}, r.collectors...)
	r.mu.Unlock()
	for _, collector := range collectors {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					log.Printf("observability collector panic: %v", recovered)
				}
			}()
			collector()
		}()
	}

	var b strings.Builder
	version := strings.TrimSpace(os.Getenv("APP_VERSION"))
	if version == "" {
		version = "dev"
	}
	buildLabels := r.withService(map[string]string{"version": version})
	fmt.Fprintf(&b, "# HELP coverletter_build_info Build information for the running service.\n")
	fmt.Fprintf(&b, "# TYPE coverletter_build_info gauge\n")
	fmt.Fprintf(&b, "coverletter_build_info%s 1\n", formatLabels(buildLabels))

	fmt.Fprintf(&b, "# HELP coverletter_start_time_seconds Unix timestamp when the process started.\n")
	fmt.Fprintf(&b, "# TYPE coverletter_start_time_seconds gauge\n")
	fmt.Fprintf(&b, "coverletter_start_time_seconds%s %s\n", formatLabels(r.withService(nil)), formatFloat(float64(r.start.Unix())))

	fmt.Fprintf(&b, "# HELP coverletter_heartbeat_timestamp_seconds Unix timestamp of the last process heartbeat.\n")
	fmt.Fprintf(&b, "# TYPE coverletter_heartbeat_timestamp_seconds gauge\n")
	fmt.Fprintf(&b, "coverletter_heartbeat_timestamp_seconds%s %d\n", formatLabels(r.withService(nil)), r.heartbeat.Load())

	fmt.Fprintf(&b, "# HELP coverletter_ready Whether the service reports ready.\n")
	fmt.Fprintf(&b, "# TYPE coverletter_ready gauge\n")
	fmt.Fprintf(&b, "coverletter_ready%s %d\n", formatLabels(r.withService(nil)), r.ready.Load())

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	fmt.Fprintf(&b, "# HELP coverletter_process_goroutines Current number of goroutines.\n")
	fmt.Fprintf(&b, "# TYPE coverletter_process_goroutines gauge\n")
	fmt.Fprintf(&b, "coverletter_process_goroutines%s %d\n", formatLabels(r.withService(nil)), runtime.NumGoroutine())
	fmt.Fprintf(&b, "# HELP coverletter_process_heap_alloc_bytes Bytes of allocated heap objects.\n")
	fmt.Fprintf(&b, "# TYPE coverletter_process_heap_alloc_bytes gauge\n")
	fmt.Fprintf(&b, "coverletter_process_heap_alloc_bytes%s %d\n", formatLabels(r.withService(nil)), mem.Alloc)
	fmt.Fprintf(&b, "# HELP coverletter_process_memory_sys_bytes Total memory obtained from the OS.\n")
	fmt.Fprintf(&b, "# TYPE coverletter_process_memory_sys_bytes gauge\n")
	fmt.Fprintf(&b, "coverletter_process_memory_sys_bytes%s %d\n", formatLabels(r.withService(nil)), mem.Sys)

	r.mu.Lock()
	counters := make([]*Counter, 0, len(r.counters))
	for _, c := range r.counters {
		counters = append(counters, c)
	}
	gauges := make([]*Gauge, 0, len(r.gauges))
	for _, g := range r.gauges {
		gauges = append(gauges, g)
	}
	histograms := make([]*Histogram, 0, len(r.histograms))
	for _, h := range r.histograms {
		histograms = append(histograms, h)
	}
	r.mu.Unlock()

	sort.Slice(counters, func(i, j int) bool { return counters[i].name < counters[j].name })
	for _, c := range counters {
		fmt.Fprintf(&b, "# HELP %s %s\n", c.name, c.help)
		fmt.Fprintf(&b, "# TYPE %s counter\n", c.name)
		c.mu.Lock()
		series := make([]labelValue, 0, len(c.values))
		values := map[string]float64{}
		for key, v := range c.values {
			series = append(series, labelValue{labels: r.withService(v.labels), key: key})
			values[key] = v.value
		}
		sort.Slice(series, func(i, j int) bool { return canonicalLabels(series[i].labels) < canonicalLabels(series[j].labels) })
		for _, s := range series {
			originalKey := keyWithoutService(s.labels, r.service)
			fmt.Fprintf(&b, "%s%s %s\n", c.name, formatLabels(s.labels), formatFloat(values[originalKey]))
		}
		c.mu.Unlock()
	}

	sort.Slice(gauges, func(i, j int) bool { return gauges[i].name < gauges[j].name })
	for _, g := range gauges {
		fmt.Fprintf(&b, "# HELP %s %s\n", g.name, g.help)
		fmt.Fprintf(&b, "# TYPE %s gauge\n", g.name)
		g.mu.Lock()
		type gaugeSeries struct {
			labels map[string]string
			value  float64
		}
		rows := make([]gaugeSeries, 0, len(g.values))
		for _, v := range g.values {
			rows = append(rows, gaugeSeries{labels: r.withService(v.labels), value: v.value})
		}
		sort.Slice(rows, func(i, j int) bool { return canonicalLabels(rows[i].labels) < canonicalLabels(rows[j].labels) })
		for _, row := range rows {
			fmt.Fprintf(&b, "%s%s %s\n", g.name, formatLabels(row.labels), formatFloat(row.value))
		}
		g.mu.Unlock()
	}

	sort.Slice(histograms, func(i, j int) bool { return histograms[i].name < histograms[j].name })
	for _, h := range histograms {
		fmt.Fprintf(&b, "# HELP %s %s\n", h.name, h.help)
		fmt.Fprintf(&b, "# TYPE %s histogram\n", h.name)
		h.mu.Lock()
		keys := make([]string, 0, len(h.values))
		for key := range h.values {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			v := h.values[key]
			cumulative := uint64(0)
			for i, upper := range v.buckets {
				cumulative = v.counts[i]
				labels := r.withService(v.labels)
				labels["le"] = formatFloat(upper)
				fmt.Fprintf(&b, "%s_bucket%s %d\n", h.name, formatLabels(labels), cumulative)
			}
			infLabels := r.withService(v.labels)
			infLabels["le"] = "+Inf"
			fmt.Fprintf(&b, "%s_bucket%s %d\n", h.name, formatLabels(infLabels), v.count)
			fmt.Fprintf(&b, "%s_sum%s %s\n", h.name, formatLabels(r.withService(v.labels)), formatFloat(v.sum))
			fmt.Fprintf(&b, "%s_count%s %d\n", h.name, formatLabels(r.withService(v.labels)), v.count)
		}
		h.mu.Unlock()
	}
	return b.String()
}

func keyWithoutService(labels map[string]string, service string) string {
	rest := copyLabels(labels)
	if _, ok := rest["service"]; ok {
		delete(rest, "service")
	}
	_ = service
	return canonicalLabels(rest)
}

// ServerOptions configures the internal observability HTTP server.
type ServerOptions struct {
	Service   string
	Addr      string
	Readiness func() map[string]bool
}

// StartServer starts the internal metrics/health server on Addr (default :9090).
// It is best-effort: callers should log and continue if the port cannot bind.
func StartServer(opts ServerOptions) error {
	service := strings.TrimSpace(opts.Service)
	if service == "" {
		service = serviceFromEnv()
	}
	r := Init(service)
	addr := strings.TrimSpace(opts.Addr)
	if addr == "" {
		addr = strings.TrimSpace(os.Getenv("METRICS_ADDR"))
	}
	if addr == "" {
		addr = ":9090"
	}
	readiness := opts.Readiness
	if readiness != nil {
		r.AddCollector(func() {
			checkReadiness(r, readiness)
		})
	}
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			r.TouchHeartbeat()
		}
	}()

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(r.Render()))
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, req *http.Request) {
		if readiness == nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		deps := checkReadiness(r, readiness)
		ready := true
		for _, ok := range deps {
			if !ok {
				ready = false
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if !ready {
			w.WriteHeader(http.StatusServiceUnavailable)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"ready": ready, "dependencies": deps})
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("observability server stopped: %v", err)
		}
	}()
	return nil
}

func checkReadiness(r *Registry, readiness func() map[string]bool) map[string]bool {
	deps := readiness()
	gauge := r.NewGauge("coverletter_dependency_up", "Whether a service dependency is reachable.")
	ready := true
	for name, ok := range deps {
		value := 0.0
		if ok {
			value = 1
		} else {
			ready = false
		}
		gauge.Set(map[string]string{"dependency": name}, value)
	}
	r.SetReady(ready)
	return deps
}
