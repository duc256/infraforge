//go:build !windows

package clock

import "time"

// Source names the clock in measured provenance.
const Source = "Go monotonic clock"

var origin = time.Now()

func now() int64 { return int64(time.Since(origin)) }

func toDuration(ticks int64) time.Duration { return time.Duration(ticks) }
