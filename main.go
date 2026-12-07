package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	streamID  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,48}$`)
	requests  = promauto.NewCounterVec(prometheus.CounterOpts{Name: "analyzer_http_requests_total", Help: "HTTP responses."}, []string{"route", "code"})
	latency   = promauto.NewHistogramVec(prometheus.HistogramOpts{Name: "analyzer_http_seconds", Help: "HTTP handler seconds.", Buckets: []float64{.001, .002, .005, .01, .02, .05, .1, .25, .5, 1}}, []string{"route"})
	evaluated = promauto.NewCounter(prometheus.CounterOpts{Name: "analyzer_evaluated_total", Help: "Samples evaluated after warmup."})
	anomalies = promauto.NewCounter(prometheus.CounterOpts{Name: "analyzer_anomalies_total", Help: "Samples above the absolute z-score threshold."})
	cacheHits = promauto.NewCounter(prometheus.CounterOpts{Name: "analyzer_cache_hits_total", Help: "Responses served from the Redis projection."})
)

type outcome struct {
	payload []byte
	err     error
}
type job struct {
	metric Metric
	done   chan outcome
}
type App struct {
	redis Redis
	jobs  chan job
}

func stateKey(stream string) string  { return "analyzer:state:" + stream }
func resultKey(stream string) string { return "analyzer:result:" + stream }

func (a App) ingest(m Metric) ([]byte, error) {
	// Retry cross-replica conflicts; Redis compares and commits both keys atomically.
	for i := 0; i < 16; i++ {
		old, e := a.redis.Do("GET", stateKey(m.Stream))
		if e != nil && !errors.Is(e, nilReply) {
			return nil, e
		}
		var s State
		if len(old) > 0 {
			if e = json.Unmarshal(old, &s); e != nil {
				return nil, e
			}
		}
		r := analyze(s.History, m)
		s.History = append(s.History, m.RPS)
		if len(s.History) > width+1 {
			s.History = s.History[len(s.History)-width-1:]
		}
		s.Last = m
		state, _ := json.Marshal(s)
		value, _ := json.Marshal(r)
		ok, e := a.redis.Do("EVAL", commit, "2", stateKey(m.Stream), resultKey(m.Stream), string(old), string(state), string(value))
		if e != nil {
			return nil, e
		}
		if string(ok) == "1" {
			if r.Ready {
				evaluated.Inc()
			}
			if r.Anomaly {
				anomalies.Inc()
			}
			return value, nil
		}
	}
	return nil, errors.New("stream write contention")
}

func (a App) read(id string, recompute bool) ([]byte, error) {
	if !recompute {
		raw, e := a.redis.Do("GET", resultKey(id))
		if e == nil {
			cacheHits.Inc()
			return raw, nil
		}
		if !errors.Is(e, nilReply) {
			return nil, e
		}
	}
	raw, e := a.redis.Do("GET", stateKey(id))
	if e != nil {
		return nil, e
	}
	var s State
	if e = json.Unmarshal(raw, &s); e != nil {
		return nil, e
	}
	if len(s.History) == 0 {
		return nil, nilReply
	}
	return json.Marshal(analyze(s.History[:len(s.History)-1], s.Last))
}

func (a App) route(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	code := http.StatusOK
	route := r.Method + ":" + r.URL.Path
	defer func() {
		requests.WithLabelValues(route, strconv.Itoa(code)).Inc()
		latency.WithLabelValues(route).Observe(time.Since(start).Seconds())
	}()
	var payload []byte
	var e error
	fail := func(status int, msg string) { code = status; http.Error(w, msg, status) }
	switch r.Method {
	case http.MethodPost:
		var m Metric
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if d.Decode(&m) != nil || !streamID.MatchString(m.Stream) || m.CPU < 0 || m.CPU > 100 || m.RPS < 0 || m.RPS > 1e8 {
			fail(http.StatusBadRequest, "invalid metric")
			return
		}
		if _, err := time.Parse(time.RFC3339Nano, m.Timestamp); err != nil {
			fail(http.StatusBadRequest, "timestamp must be RFC3339")
			return
		}
		done := make(chan outcome, 1)
		select {
		case a.jobs <- job{m, done}:
		default:
			fail(http.StatusServiceUnavailable, "queue full")
			return
		}
		select {
		case res := <-done:
			payload, e = res.payload, res.err
		case <-r.Context().Done():
			return
		}
	case http.MethodGet:
		id := r.URL.Query().Get("stream")
		if !streamID.MatchString(id) {
			fail(http.StatusBadRequest, "invalid stream")
			return
		}
		payload, e = a.read(id, r.URL.Query().Get("mode") == "recompute")
	default:
		fail(http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if errors.Is(e, nilReply) {
		fail(http.StatusNotFound, "stream not found")
		return
	}
	if e != nil {
		fail(http.StatusServiceUnavailable, "analytics temporarily unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(payload)
}

func main() {
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:6379"
	}
	a := App{Redis{addr, make(chan conn, 64)}, make(chan job, 256)}
	for i := 0; i < 24; i++ {
		go func() {
			for j := range a.jobs {
				body, e := a.ingest(j.metric)
				j.done <- outcome{body, e}
			}
		}()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if _, e := a.redis.Do("PING"); e != nil {
			http.Error(w, "redis unavailable", 503)
			return
		}
		fmt.Fprintln(w, "ready")
	})
	mux.Handle("GET /metrics", promhttp.Handler())
	mux.HandleFunc("POST /metrics", a.route)
	mux.HandleFunc("/analyze", a.route)
	server := &http.Server{Addr: ":8080", Handler: mux, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 4 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	log.Fatal(server.ListenAndServe())
}
