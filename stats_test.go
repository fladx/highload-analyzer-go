package main

import (
	"math"
	"testing"
)

func TestAnomalyMetrics(t *testing.T) {
	var tp, tn, fp, fn int
	// Normal points and both signed outlier directions; truth is the injected label.
	for stream := 0; stream < 20; stream++ {
		h := make([]float64, 50)
		base := float64(100 + stream*5)
		for i := range h {
			h[i] = base + float64((i*3)%17-8)
		}
		for i := 0; i < 200; i++ {
			spike := i%19 == 0
			next := base + float64((i*7+stream)%17-8)
			if spike {
				if (i+stream)%2 == 0 {
					next += 55
				} else {
					next -= 55
				}
			}
			r := analyze(h, Metric{RPS: next})
			if !r.Ready {
				t.Fatal("unexpected warmup")
			}
			switch {
			case spike && r.Anomaly:
				tp++
			case spike:
				fn++
			case r.Anomaly:
				fp++
			default:
				tn++
			}
			h = append(h[1:], next)
		}
	}
	acc := float64(tp+tn) / float64(tp+tn+fp+fn)
	fpr := float64(fp) / float64(fp+tn)
	recall := float64(tp) / float64(tp+fn)
	t.Logf("TP=%d TN=%d FP=%d FN=%d accuracy=%.4f recall=%.4f FPR=%.4f", tp, tn, fp, fn, acc, recall, fpr)
	if acc <= .7 || recall <= .7 || fpr >= .1 {
		t.Fatalf("thresholds not met")
	}
}
func TestWindowAndConstantBaseline(t *testing.T) {
	h := make([]float64, 50)
	for i := range h {
		h[i] = 100
	}
	r := analyze(append([]float64{3000}, h...), Metric{RPS: 110})
	if !r.Ready || !r.Anomaly || math.Abs(r.Z-10) > 1e-12 || math.Abs(r.Forecast-100.2) > 1e-12 {
		t.Fatalf("wrong result %+v", r)
	}
	if analyze(h[:49], Metric{RPS: 110}).Ready {
		t.Fatal("warmup ignored")
	}
	if analyze(h, Metric{RPS: 102}).Anomaly {
		t.Fatal("threshold must be strictly greater than 2")
	}
	if !analyze(h, Metric{RPS: 90}).Anomaly {
		t.Fatal("negative outlier was ignored")
	}
}

func BenchmarkWindow50(b *testing.B) {
	hist := make([]float64, 50)
	for i := range hist {
		hist[i] = float64(900 + i%17)
	}
	sample := Metric{RPS: 946}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		result = analyze(hist, sample)
	}
}

var result Result
