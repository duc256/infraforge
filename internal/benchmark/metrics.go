package benchmark

import (
	"slices"
	"time"

	"github.com/duc256/infraforge/internal/experiment"
)

// Attempt is one finished request, with offsets from the workload's t=0.
type Attempt struct {
	Start, End time.Duration
	Outcome    Outcome
}

type Outcome uint8

const (
	Failed Outcome = iota
	Succeeded
	TimedOut
)

func (o Outcome) String() string {
	return [...]string{"failed", "succeeded", "timeout"}[o]
}

type Counts struct {
	Attempted                   int `json:"attempted"`
	Successful                  int `json:"successful"`
	Failed                      int `json:"failed"`
	Timeouts                    int `json:"timeouts"`
	WindowSuccessfulCompletions int `json:"window_successful_completions"`
}

// Metrics follow the window-cohort-v1 policy. Nil means undefined.
type Metrics struct {
	ThroughputRPS    float64  `json:"successful_throughput_rps"`
	P50LatencyMS     *float64 `json:"p50_latency_ms"`
	P95LatencyMS     *float64 `json:"p95_latency_ms"`
	P99LatencyMS     *float64 `json:"p99_latency_ms"`
	ErrorRatePercent *float64 `json:"error_rate_percent"`
}

// Aggregate computes window-cohort-v1 counts and metrics. The cohort is the
// attempts started in [warmup, warmup+duration); throughput counts successful
// completions in that window regardless of when they started.
func Aggregate(attempts []Attempt, warmup, duration time.Duration) (Counts, Metrics) {
	inWindow := func(t time.Duration) bool { return t >= warmup && t < warmup+duration }
	var c Counts
	var latencies []time.Duration
	for _, a := range attempts {
		if a.Outcome == Succeeded && inWindow(a.End) {
			c.WindowSuccessfulCompletions++
		}
		if !inWindow(a.Start) {
			continue
		}
		c.Attempted++
		switch a.Outcome {
		case Succeeded:
			c.Successful++
			latencies = append(latencies, a.End-a.Start)
		case TimedOut:
			c.Timeouts++
			c.Failed++
		default:
			c.Failed++
		}
	}
	m := Metrics{ThroughputRPS: float64(c.WindowSuccessfulCompletions) / duration.Seconds()}
	if c.Attempted > 0 {
		rate := 100 * float64(c.Failed) / float64(c.Attempted)
		m.ErrorRatePercent = &rate
	}
	slices.Sort(latencies)
	m.P50LatencyMS = nearestRank(latencies, 50)
	m.P95LatencyMS = nearestRank(latencies, 95)
	m.P99LatencyMS = nearestRank(latencies, 99)
	return c, m
}

// nearestRank returns element ceil(percent*n/100), one-indexed, in milliseconds.
func nearestRank(sorted []time.Duration, percent int) *float64 {
	if len(sorted) == 0 {
		return nil
	}
	rank := (percent*len(sorted) + 99) / 100 // integer ceiling avoids float error
	ms := float64(sorted[rank-1]) / float64(time.Millisecond)
	return &ms
}

// MeetsCriteria reports whether every threshold is met. An undefined metric
// never meets its threshold.
func (m Metrics) MeetsCriteria(sc experiment.SuccessCriteria) bool {
	return m.ThroughputRPS >= sc.MinThroughputRPS &&
		m.P95LatencyMS != nil && *m.P95LatencyMS <= sc.MaxP95LatencyMS &&
		m.ErrorRatePercent != nil && *m.ErrorRatePercent <= sc.MaxErrorRatePercent
}
