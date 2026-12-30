// Package clock provides a high-resolution monotonic clock.
//
// On Windows, Go's time.Now advances in roughly 0.5 ms steps, too coarse for
// millisecond-scale request latencies, so the performance counter is used there.
package clock

import "time"

// Stopwatch measures elapsed monotonic time from its creation.
type Stopwatch struct{ origin int64 }

// Start returns a running stopwatch.
func Start() Stopwatch { return Stopwatch{now()} }

// Elapsed returns the time since Start.
func (s Stopwatch) Elapsed() time.Duration { return toDuration(now() - s.origin) }
