package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type result struct {
	status  int
	latency time.Duration
}

func main() {
	target := flag.String("target", "http://analyzer.highload.svc.cluster.local:8080", "only this lab service or loopback")
	mode := flag.String("mode", "ingest", "ingest, mixed, cache, recompute")
	rps := flag.Int("rps", 500, "scheduled requests per second")
	seconds := flag.Int("seconds", 60, "test seconds")
	workers := flag.Int("workers", 40, "bounded concurrency")
	flag.Parse()
	if (*target != "http://analyzer.highload.svc.cluster.local:8080" && *target != "http://127.0.0.1:8080") || *rps < 1 || *rps > 1300 || *seconds < 1 || *seconds > 300 || *workers < 1 || *workers > 64 || !strings.Contains("|ingest|mixed|cache|recompute|", "|"+*mode+"|") {
		fmt.Fprintln(os.Stderr, "invalid lab load configuration")
		os.Exit(2)
	}
	c := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: *workers, MaxConnsPerHost: *workers}, Timeout: 4 * time.Second}
	jobs := make(chan int, *workers)
	resultCh := make(chan result, 2**workers)
	var wg sync.WaitGroup
	for i := 0; i < *workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				stream := fmt.Sprintf("bench%03d", j%128)
				get := *mode == "cache" || *mode == "recompute" || (*mode == "mixed" && j%5 == 1)
				start := time.Now()
				var rr *http.Response
				var e error
				if get {
					path := "/analyze?stream=" + stream
					if *mode == "recompute" {
						path += "&mode=recompute"
					}
					rr, e = c.Get(*target + path)
				} else {
					metric := 1000 + (j*19)%57
					if j%1171 == 0 {
						metric += 250
					}
					payload := fmt.Sprintf(`{"stream":"%s","timestamp":"%s","cpu":%d,"rps":%d}`, stream, time.Now().UTC().Format(time.RFC3339Nano), j%100, metric)
					rr, e = c.Post(*target+"/analyze", "application/json", bytes.NewBufferString(payload))
				}
				status := 0
				if e == nil {
					status = rr.StatusCode
					_, e = io.Copy(io.Discard, rr.Body)
					rr.Body.Close()
					if e != nil {
						status = 0
					}
				}
				resultCh <- result{status, time.Since(start)}
			}
		}()
	}
	lat := make([]float64, 0, *seconds**rps)
	codes := make(map[int]int)
	ok := 0
	done := make(chan struct{})
	go func() {
		for v := range resultCh {
			codes[v.status]++
			if v.status >= 200 && v.status < 300 {
				ok++
				lat = append(lat, float64(v.latency)/float64(time.Millisecond))
			}
		}
		close(done)
	}()
	start := time.Now()
	dropped := 0
	for i := 0; i < *seconds**rps; i++ {
		when := start.Add(time.Duration(i) * time.Second / time.Duration(*rps))
		if d := time.Until(when); d > 0 {
			time.Sleep(d)
		}
		// Dropped schedule slots are explicit, not sent later in a catch-up burst.
		if time.Since(when) > 50*time.Millisecond {
			dropped++
			continue
		}
		select {
		case jobs <- i:
		default:
			dropped++
		}
	}
	close(jobs)
	wg.Wait()
	close(resultCh)
	<-done
	elapsed := time.Since(start).Seconds()
	// A completed schedule shorter than the requested window still uses that window.
	if elapsed < float64(*seconds) {
		elapsed = float64(*seconds)
	}
	sort.Float64s(lat)
	p := func(q float64) float64 {
		if len(lat) == 0 {
			return 0
		}
		return lat[int(float64(len(lat)-1)*q)]
	}
	result := map[string]any{"timestamp_end_utc": time.Now().UTC(), "mode": *mode, "target": *target, "target_rps": *rps, "configured_duration_s": *seconds,
		"elapsed_s": elapsed, "success": ok, "successful_rps": float64(ok) / elapsed, "http_codes": codes, "dropped_schedule": dropped, "p50_ms": p(.5), "p95_ms": p(.95), "p99_ms": p(.99)}
	json.NewEncoder(os.Stdout).Encode(result)
	if ok == 0 {
		os.Exit(1)
	}
}
