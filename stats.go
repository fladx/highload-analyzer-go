package main

import "math"

const width = 50

type Metric struct {
	Stream    string  `json:"stream"`
	Timestamp string  `json:"timestamp"`
	CPU       float64 `json:"cpu"`
	RPS       float64 `json:"rps"`
}
type Result struct {
	Metric
	Average  float64 `json:"rolling_rps"`
	Forecast float64 `json:"forecast_next_rps"`
	Z        float64 `json:"z_score"`
	Anomaly  bool    `json:"anomaly"`
	Ready    bool    `json:"ready"`
}
type State struct {
	History []float64 `json:"history"`
	Last    Metric    `json:"last"`
}

func analyze(history []float64, sample Metric) Result {
	if len(history) > width {
		history = history[len(history)-width:]
	}
	var mean, m2 float64
	for i, x := range history {
		d := x - mean
		mean += d / float64(i+1)
		m2 += d * (x - mean)
	}
	r := Result{Metric: sample, Average: mean, Forecast: mean, Ready: len(history) == width}
	if !r.Ready {
		r.Forecast = (mean*float64(len(history)) + sample.RPS) / float64(len(history)+1)
		return r
	}
	// A 1 RPS noise floor avoids division by zero for constant input.
	r.Z = (sample.RPS - mean) / math.Max(1, math.Sqrt(m2/float64(len(history))))
	r.Anomaly = math.Abs(r.Z) > 2
	r.Forecast = mean + (sample.RPS-history[0])/width
	return r
}
