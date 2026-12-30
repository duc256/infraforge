package clock

import (
	"testing"
	"time"
)

func TestStopwatchResolutionAndRate(t *testing.T) {
	sw, wall := Start(), time.Now()
	smallest, prev := time.Hour, sw.Elapsed()
	for time.Since(wall) < 100*time.Millisecond {
		e := sw.Elapsed()
		if e < prev {
			t.Fatalf("clock went backwards: %v after %v", e, prev)
		}
		if d := e - prev; d > 0 && d < smallest {
			smallest = d
		}
		prev = e
	}
	if smallest > 50*time.Microsecond {
		t.Errorf("clock step %v is too coarse for latency measurement", smallest)
	}
	if diff := (sw.Elapsed() - time.Since(wall)).Abs(); diff > 20*time.Millisecond {
		t.Errorf("stopwatch differs from wall clock by %v", diff)
	}
}
