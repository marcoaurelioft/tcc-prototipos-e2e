package obs

import (
	"fmt"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Minimal Prometheus-style metrics (sem dependências externas).
// Exporta em /metrics no formato text/plain; version=0.0.4.

type Counter struct{ v uint64 }

func (c *Counter) Inc()         { atomic.AddUint64(&c.v, 1) }
func (c *Counter) Add(n uint64) { atomic.AddUint64(&c.v, n) }
func (c *Counter) Get() uint64  { return atomic.LoadUint64(&c.v) }

type Gauge struct{ v uint64 }

func (g *Gauge) Set(n uint64) { atomic.StoreUint64(&g.v, n) }
func (g *Gauge) Get() uint64  { return atomic.LoadUint64(&g.v) }
func (g *Gauge) Inc()         { atomic.AddUint64(&g.v, 1) }
func (g *Gauge) Dec() {
	for {
		current := atomic.LoadUint64(&g.v)
		if current == 0 {
			return
		}
		if atomic.CompareAndSwapUint64(&g.v, current, current-1) {
			return
		}
	}
}

// Histogram com buckets fixos (segundos)
type Histogram struct {
	buckets []float64
	counts  []uint64
	sum     uint64 // nanos
	count   uint64
	mu      sync.Mutex
}

func NewHistogram(buckets []float64) *Histogram {
	sort.Float64s(buckets)
	return &Histogram{buckets: buckets, counts: make([]uint64, len(buckets)+1)}
}

func (h *Histogram) Observe(d time.Duration) {
	n := d.Nanoseconds()
	atomic.AddUint64(&h.sum, uint64(n))
	atomic.AddUint64(&h.count, 1)
	sec := float64(n) / 1e9
	h.mu.Lock()
	defer h.mu.Unlock()
	idx := sort.SearchFloat64s(h.buckets, sec)
	h.counts[idx]++
}

type Metrics struct {
	Service string

	ReqTotal  map[string]*Counter   // key: route|code
	ReqErrors map[string]*Counter   // key: route|kind
	InFlight  map[string]*Gauge     // key: route
	Latency   map[string]*Histogram // key: route
	TxTotal   map[string]*Counter   // key: outcome
	TxLatency *Histogram
	QueueWait *Histogram

	mu sync.RWMutex
}

func New(service string) *Metrics {
	return &Metrics{
		Service:   service,
		ReqTotal:  make(map[string]*Counter),
		ReqErrors: make(map[string]*Counter),
		InFlight:  make(map[string]*Gauge),
		Latency:   make(map[string]*Histogram),
		TxTotal:   make(map[string]*Counter),
		TxLatency: NewHistogram([]float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}),
		QueueWait: NewHistogram([]float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}),
	}
}

func (m *Metrics) counter(mp map[string]*Counter, key string) *Counter {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := mp[key]
	if !ok {
		c = &Counter{}
		mp[key] = c
	}
	return c
}
func (m *Metrics) gauge(mp map[string]*Gauge, key string) *Gauge {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := mp[key]
	if !ok {
		g = &Gauge{}
		mp[key] = g
	}
	return g
}
func (m *Metrics) hist(mp map[string]*Histogram, key string) *Histogram {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := mp[key]
	if !ok {
		h = NewHistogram([]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5})
		mp[key] = h
	}
	return h
}

// Helpers
func (m *Metrics) IncReq(route, code string)                    { m.counter(m.ReqTotal, route+"|"+code).Inc() }
func (m *Metrics) IncErr(route, kind string)                    { m.counter(m.ReqErrors, route+"|"+kind).Inc() }
func (m *Metrics) IncInFlight(route string)                     { m.gauge(m.InFlight, route).Inc() }
func (m *Metrics) DecInFlight(route string)                     { m.gauge(m.InFlight, route).Dec() }
func (m *Metrics) ObserveLatency(route string, d time.Duration) { m.hist(m.Latency, route).Observe(d) }
func (m *Metrics) IncTransaction(outcome string)                { m.counter(m.TxTotal, outcome).Inc() }
func (m *Metrics) ObserveTransaction(d time.Duration)           { m.TxLatency.Observe(d) }
func (m *Metrics) ObserveQueueWait(d time.Duration)             { m.QueueWait.Observe(d) }

func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		var b strings.Builder

		// runtime gauges
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		b.WriteString(fmt.Sprintf("go_goroutines{service=\"%s\"} %d\n", m.Service, runtime.NumGoroutine()))
		b.WriteString(fmt.Sprintf("go_mem_alloc_bytes{service=\"%s\"} %d\n", m.Service, ms.Alloc))

		m.mu.RLock()
		defer m.mu.RUnlock()

		for k, c := range m.ReqTotal {
			parts := strings.Split(k, "|")
			route, code := parts[0], parts[1]
			b.WriteString(fmt.Sprintf("req_total{service=\"%s\",route=\"%s\",code=\"%s\"} %d\n", m.Service, route, code, c.Get()))
		}
		for k, c := range m.ReqErrors {
			parts := strings.Split(k, "|")
			route, kind := parts[0], parts[1]
			b.WriteString(fmt.Sprintf("req_errors_total{service=\"%s\",route=\"%s\",kind=\"%s\"} %d\n", m.Service, route, kind, c.Get()))
		}
		for route, g := range m.InFlight {
			b.WriteString(fmt.Sprintf("req_in_flight{service=\"%s\",route=\"%s\"} %d\n", m.Service, route, g.Get()))
		}
		for route, h := range m.Latency {
			writeHistogram(&b, "req_latency_seconds", m.Service, "route", route, h)
		}
		for outcome, counter := range m.TxTotal {
			b.WriteString(fmt.Sprintf("business_transactions_total{service=\"%s\",outcome=\"%s\"} %d\n", m.Service, outcome, counter.Get()))
		}
		writeHistogram(&b, "business_e2e_seconds", m.Service, "", "", m.TxLatency)
		writeHistogram(&b, "message_queue_wait_seconds", m.Service, "", "", m.QueueWait)

		_, _ = w.Write([]byte(b.String()))
	})
}

func writeHistogram(
	b *strings.Builder,
	metric,
	service,
	labelName,
	labelValue string,
	h *Histogram,
) {
	h.mu.Lock()
	defer h.mu.Unlock()

	labels := fmt.Sprintf("service=\"%s\"", service)
	if labelName != "" {
		labels += fmt.Sprintf(",%s=\"%s\"", labelName, labelValue)
	}

	cumulative := uint64(0)
	for i := 0; i < len(h.counts); i++ {
		cumulative += h.counts[i]
		le := "+Inf"
		if i < len(h.buckets) {
			le = strconv.FormatFloat(h.buckets[i], 'f', -1, 64)
		}
		b.WriteString(fmt.Sprintf("%s_bucket{%s,le=\"%s\"} %d\n", metric, labels, le, cumulative))
	}
	b.WriteString(fmt.Sprintf(
		"%s_sum{%s} %f\n",
		metric,
		labels,
		float64(atomic.LoadUint64(&h.sum))/1e9,
	))
	b.WriteString(fmt.Sprintf(
		"%s_count{%s} %d\n",
		metric,
		labels,
		atomic.LoadUint64(&h.count),
	))
}
