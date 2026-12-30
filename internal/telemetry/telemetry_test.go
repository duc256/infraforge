package telemetry

import (
	"testing"
	"time"
)

func TestDurationsIntervalStatistics(t *testing.T) {
	var d Durations
	d.Observe(5 * time.Second) // before the interval
	start := d.Snapshot()
	for range 94 {
		d.Observe(200 * time.Microsecond)
	}
	for range 6 {
		d.Observe(10 * time.Millisecond) // exactly on a bound
	}
	got, err := d.Snapshot().Sub(start)
	if err != nil {
		t.Fatal(err)
	}
	if got.Count != 100 || *got.MeanMS() < 0.7879 || *got.MeanMS() > 0.7881 {
		t.Errorf("count %d mean %v", got.Count, *got.MeanMS())
	}
	if p50, p95 := *got.QuantileBoundMS(50), *got.QuantileBoundMS(95); p50 != 0.25 || p95 != 10 {
		t.Errorf("p50 bound %v, p95 bound %v", p50, p95)
	}
}

func TestUndefinedAndResetStatistics(t *testing.T) {
	var d Durations
	empty := d.Snapshot()
	if empty.MeanMS() != nil || empty.QuantileBoundMS(95) != nil {
		t.Error("statistics of nothing must be undefined")
	}
	d.Observe(2 * time.Second)
	if d.Snapshot().QuantileBoundMS(50) != nil {
		t.Error("a value above the last bound has no upper bound")
	}
	if _, err := empty.Sub(d.Snapshot()); err == nil {
		t.Error("a counter reset must be detected")
	}
	if _, err := (DurationSnapshot{}).Sub(empty); err == nil {
		t.Error("a foreign layout must be rejected")
	}
}

// BenchmarkTimedObservation is the cost added to a request by one timed phase.
func BenchmarkTimedObservation(b *testing.B) {
	var d Durations
	for b.Loop() {
		began := time.Now()
		d.Observe(time.Since(began))
	}
}

// BenchmarkReadProcess is the cost of one process snapshot, taken twice per run.
func BenchmarkReadProcess(b *testing.B) {
	for b.Loop() {
		ReadProcess()
	}
}
