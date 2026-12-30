package benchmark

import (
	"testing"
	"time"

	"github.com/duc256/infraforge/internal/experiment"
)

const ms = time.Millisecond

func at(start, end int, o Outcome) Attempt {
	return Attempt{Start: time.Duration(start) * ms, End: time.Duration(end) * ms, Outcome: o}
}

// Window under test: [1000 ms, 3000 ms).
func aggregate(a ...Attempt) (Counts, Metrics) { return Aggregate(a, time.Second, 2*time.Second) }

func TestNearestRank(t *testing.T) {
	for _, tc := range []struct{ n, p50, p95, p99 int }{
		{1, 1, 1, 1}, {2, 1, 2, 2}, {3, 2, 3, 3}, {19, 10, 19, 19}, {20, 10, 19, 20},
		{21, 11, 20, 21}, {100, 50, 95, 99}, {101, 51, 96, 100}, {200, 100, 190, 198},
	} {
		var in []Attempt
		for i := tc.n; i >= 1; i-- { // unsorted on purpose
			in = append(in, at(1000, 1000+i, Succeeded))
		}
		_, m := aggregate(in...)
		if *m.P50LatencyMS != float64(tc.p50) || *m.P95LatencyMS != float64(tc.p95) || *m.P99LatencyMS != float64(tc.p99) {
			t.Errorf("n=%d: got %v %v %v, want %d %d %d", tc.n, *m.P50LatencyMS, *m.P95LatencyMS, *m.P99LatencyMS, tc.p50, tc.p95, tc.p99)
		}
	}
}

func TestWindowAndCohortBoundaries(t *testing.T) {
	for name, tc := range map[string]struct {
		in   Attempt
		want Counts
	}{
		"warmup only":              {at(0, 999, Succeeded), Counts{}},
		"warmup crossing":          {at(990, 1000, Succeeded), Counts{WindowSuccessfulCompletions: 1}},
		"warmup crossing failure":  {at(990, 1010, Failed), Counts{}},
		"starts at window open":    {at(1000, 1001, Succeeded), Counts{1, 1, 0, 0, 1}},
		"last start, drains after": {at(2999, 3000, Succeeded), Counts{1, 1, 0, 0, 0}},
		"start at window close":    {at(3000, 3001, Succeeded), Counts{}},
		"timeout":                  {at(2000, 2500, TimedOut), Counts{1, 0, 1, 1, 0}},
		"failure":                  {at(2000, 2500, Failed), Counts{1, 0, 1, 0, 0}},
	} {
		if got, _ := aggregate(tc.in); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestCountsMayExceedCohortAndConserve(t *testing.T) {
	c, m := aggregate(
		at(900, 1100, Succeeded), at(950, 1200, Succeeded),
		at(1500, 1510, Succeeded), at(1500, 1600, Failed), at(1500, 1900, TimedOut), at(2990, 3100, Succeeded))
	if c != (Counts{Attempted: 4, Successful: 2, Failed: 2, Timeouts: 1, WindowSuccessfulCompletions: 3}) {
		t.Errorf("counts %+v", c)
	}
	if m.ThroughputRPS != 1.5 || *m.ErrorRatePercent != 50 || *m.P50LatencyMS != 10 || *m.P99LatencyMS != 110 {
		t.Errorf("metrics %+v", m)
	}
}

func TestUndefinedMetrics(t *testing.T) {
	lenient := experiment.SuccessCriteria{MaxP95LatencyMS: 1e9, MaxErrorRatePercent: 100}
	_, none := aggregate()
	if none.ThroughputRPS != 0 || none.ErrorRatePercent != nil || none.P50LatencyMS != nil || none.MeetsCriteria(lenient) {
		t.Errorf("zero attempts: %+v", none)
	}
	_, failed := aggregate(at(1500, 1600, Failed))
	if *failed.ErrorRatePercent != 100 || failed.P95LatencyMS != nil || failed.P99LatencyMS != nil || failed.MeetsCriteria(lenient) {
		t.Errorf("zero successes: %+v", failed)
	}
}

func TestCriteriaAreInclusive(t *testing.T) {
	_, m := aggregate(at(1500, 1510, Succeeded), at(1500, 1520, Failed)) // 0.5 rps, p95 10 ms, 50 %
	exact := experiment.SuccessCriteria{MinThroughputRPS: 0.5, MaxP95LatencyMS: 10, MaxErrorRatePercent: 50}
	if !m.MeetsCriteria(exact) {
		t.Error("exact thresholds must pass")
	}
	for name, change := range map[string]func(*experiment.SuccessCriteria){
		"throughput": func(s *experiment.SuccessCriteria) { s.MinThroughputRPS = 0.51 },
		"latency":    func(s *experiment.SuccessCriteria) { s.MaxP95LatencyMS = 9.99 },
		"errors":     func(s *experiment.SuccessCriteria) { s.MaxErrorRatePercent = 49.9 },
	} {
		sc := exact
		change(&sc)
		if m.MeetsCriteria(sc) {
			t.Errorf("missed %s threshold must fail", name)
		}
	}
}
