// Package telemetry defines the cumulative counters that the reference services
// expose and the monitor reads. Counters only grow; consumers subtract two
// snapshots to describe an interval.
package telemetry

import (
	"errors"
	"slices"
	"sync/atomic"
	"time"
)

// Path is the internal endpoint serving snapshots. It is not part of the
// measured workload.
const Path = "/internal/stats"

// BoundsMS are the inclusive upper bounds of the duration buckets. One more
// bucket holds everything above the last bound.
var BoundsMS = []float64{0.1, 0.25, 0.5, 1, 2.5, 5, 10, 25, 50, 100, 250, 500, 1000}

// Durations is a concurrent cumulative duration histogram.
type Durations struct {
	count, totalNS atomic.Uint64
	buckets        [14]atomic.Uint64
}

// Observe records one duration.
func (d *Durations) Observe(v time.Duration) {
	v = max(v, 0)
	i, _ := slices.BinarySearch(BoundsMS, float64(v)/float64(time.Millisecond))
	d.buckets[i].Add(1)
	d.totalNS.Add(uint64(v))
	d.count.Add(1)
}

// Snapshot copies the histogram. Under concurrent writes the fields may differ
// by the few observations in flight.
func (d *Durations) Snapshot() DurationSnapshot {
	s := DurationSnapshot{Count: d.count.Load(), TotalNS: d.totalNS.Load(), Buckets: make([]uint64, len(d.buckets))}
	for i := range d.buckets {
		s.Buckets[i] = d.buckets[i].Load()
	}
	return s
}

type DurationSnapshot struct {
	Count   uint64   `json:"count"`
	TotalNS uint64   `json:"total_ns"`
	Buckets []uint64 `json:"buckets"`
}

// API is one replica's snapshot. Only product requests are counted.
type API struct {
	Requests uint64 `json:"requests"`
	Failures uint64 `json:"failures"`
	// Acquire is the time to obtain a pooled connection.
	Acquire DurationSnapshot `json:"db_acquire"`
	// EmptyAcquires counts acquisitions that found no idle connection. It comes
	// from the pool itself and includes rare readiness probes.
	EmptyAcquires uint64 `json:"db_empty_acquires"`
	// Query is the time from sending the query to scanning its row. It includes
	// the network round trip and any wait for database CPU.
	Query DurationSnapshot `json:"db_query"`
	// Handler is the whole product handler, including Acquire and Query. It
	// excludes HTTP parsing before it and the final socket write after it.
	Handler DurationSnapshot `json:"handler"`
	// Pings counts liveness checks: the pool pings a connection that was idle
	// for over a second before handing it out, inside Acquire.
	Pings uint64 `json:"db_pings"`
	Overhead
	Process
}

// Overhead counts requests that are not workload but use the same CPU.
type Overhead struct {
	Readiness uint64 `json:"readiness_checks"`
	Snapshots uint64 `json:"snapshots"` // including the current one
}

// Stack is the balancer's snapshot, including every reachable replica.
type Stack struct {
	Forwarded map[string]uint64 `json:"forwarded"`
	APIs      map[string]*API   `json:"apis"` // nil when a replica did not answer
	// Handler is the balancer's whole product handler: forwarding, the upstream
	// exchange and copying the response, with the same exclusions as API.Handler.
	Handler DurationSnapshot `json:"handler"`
	Overhead
	Process
}

var errReset = errors.New("counter went backwards; the service restarted")

// Sub returns the growth of a counter.
func Sub(end, start uint64) (uint64, error) {
	if end < start {
		return 0, errReset
	}
	return end - start, nil
}

// Sub returns the observations made between two snapshots.
func (s DurationSnapshot) Sub(start DurationSnapshot) (DurationSnapshot, error) {
	if len(s.Buckets) != len(start.Buckets) || len(s.Buckets) != len(BoundsMS)+1 {
		return DurationSnapshot{}, errors.New("unexpected histogram layout")
	}
	out := DurationSnapshot{Buckets: make([]uint64, len(s.Buckets))}
	var err error
	if out.Count, err = Sub(s.Count, start.Count); err != nil {
		return out, err
	}
	if out.TotalNS, err = Sub(s.TotalNS, start.TotalNS); err != nil {
		return out, err
	}
	for i := range s.Buckets {
		if out.Buckets[i], err = Sub(s.Buckets[i], start.Buckets[i]); err != nil {
			return out, err
		}
	}
	return out, nil
}

// MeanMS is the exact mean, or nil without observations.
func (s DurationSnapshot) MeanMS() *float64 {
	if s.Count == 0 {
		return nil
	}
	ms := float64(s.TotalNS) / float64(s.Count) / 1e6
	return &ms
}

// QuantileBoundMS returns the upper bound of the bucket holding the
// nearest-rank percentile: the true value is at most this. It is nil without
// observations or if the value exceeds the last bound.
func (s DurationSnapshot) QuantileBoundMS(percent uint64) *float64 {
	var total, seen uint64
	for _, n := range s.Buckets {
		total += n
	}
	if total == 0 {
		return nil
	}
	rank := (percent*total + 99) / 100
	for i, n := range s.Buckets {
		if seen += n; seen >= rank {
			if i < len(BoundsMS) {
				bound := BoundsMS[i]
				return &bound
			}
			break
		}
	}
	return nil
}
