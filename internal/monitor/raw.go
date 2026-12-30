package monitor

import (
	"time"

	"github.com/duc256/infraforge/internal/telemetry"
)

// RawVersion identifies the layout of Raw.
const RawVersion = "infraforge-observation-raw-v1"

// Raw is everything a monitor read, for analysis outside InfraForge. All
// counters are cumulative since the container or process started.
type Raw struct {
	Version    string                       `json:"version"`
	Containers map[string][]ContainerSample `json:"container_samples"`
	Boundaries []Boundary                   `json:"boundaries"` // opening, closing; fewer if interrupted
	// Activity is null unless both boundaries have complete service counters.
	Activity *Activity `json:"activity"`
}

// Boundary is one edge of the window. Host times are monotonic, since the
// monitor started; Stack carries the services' own timestamps.
type Boundary struct {
	Asked        time.Duration    `json:"host_asked_ns"`
	Answered     time.Duration    `json:"host_stack_answered_ns"`
	GeneratorCPU *time.Duration   `json:"generator_cpu_ns"`
	Stack        *telemetry.Stack `json:"services"`
}

// Activity is what the services did between the two boundary snapshots.
type Activity struct {
	Balancer ServiceActivity            `json:"balancer"`
	APIs     map[string]ServiceActivity `json:"apis"`
}

// ServiceActivity separates workload from everything else that used CPU.
type ServiceActivity struct {
	Seconds           float64  `json:"seconds"` // between the service's own timestamps
	ProductRequests   uint64   `json:"product_requests"`
	ReadinessChecks   uint64   `json:"readiness_checks"`
	Snapshots         uint64   `json:"snapshots"`
	ProcessCPUSeconds *float64 `json:"process_cpu_seconds"`
	// DatabaseQueries counts completed product queries; every readiness check
	// adds one more query and every ping one empty round trip.
	DatabaseQueries *uint64 `json:"product_queries,omitempty"`
	DatabasePings   *uint64 `json:"database_pings,omitempty"`
}

// Raw returns every read. Call it after Finish or Stop.
func (m *Monitor) Raw() *Raw {
	r := &Raw{Version: RawVersion, Containers: map[string][]ContainerSample{}, Boundaries: []Boundary{}}
	for i, t := range m.cfg.Targets {
		r.Containers[t.Service] = m.samples[i]
	}
	for _, b := range []boundary{m.first, m.last} {
		if b.taken {
			r.Boundaries = append(r.Boundaries, Boundary{b.at, b.answered, b.generator, b.stack})
		}
	}
	if m.first.stack != nil && m.last.stack != nil {
		r.Activity = activity(m.first.stack, m.last.stack)
	}
	return r
}

func activity(first, last *telemetry.Stack) *Activity {
	ok := true
	sub := func(end, start uint64) uint64 {
		n, err := telemetry.Sub(end, start)
		ok = ok && err == nil
		return n
	}
	service := func(a, b telemetry.Process, x, y telemetry.Overhead) ServiceActivity {
		s := ServiceActivity{
			Seconds:         b.At.Sub(a.At).Seconds(),
			ReadinessChecks: sub(y.Readiness, x.Readiness), Snapshots: sub(y.Snapshots, x.Snapshots),
		}
		if a.CPUNS != nil && b.CPUNS != nil {
			cpu := float64(*b.CPUNS-*a.CPUNS) / 1e9
			s.ProcessCPUSeconds = &cpu
		}
		return s
	}
	out := &Activity{Balancer: service(first.Process, last.Process, first.Overhead, last.Overhead), APIs: map[string]ServiceActivity{}}
	for name, end := range last.Forwarded {
		start, known := first.Forwarded[name]
		a, b := first.APIs[name], last.APIs[name]
		if !known || a == nil || b == nil {
			return nil
		}
		out.Balancer.ProductRequests += sub(end, start)
		s := service(a.Process, b.Process, a.Overhead, b.Overhead)
		s.ProductRequests = sub(b.Requests, a.Requests)
		queries, pings := sub(b.Query.Count, a.Query.Count), sub(b.Pings, a.Pings)
		s.DatabaseQueries, s.DatabasePings = &queries, &pings
		out.APIs[name] = s
	}
	if !ok {
		return nil
	}
	return out
}
