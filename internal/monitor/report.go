package monitor

import (
	"slices"

	"github.com/duc256/infraforge/internal/telemetry"
)

// Version identifies the layout below inside a result's "components".
const Version = "infraforge-observability-v1"

// Report summarizes a window. Every pointer is null when the value could not be
// observed; nothing is estimated.
type Report struct {
	Version         string                    `json:"version"`
	SampleIntervalS float64                   `json:"sample_interval_seconds"`
	WindowSeconds   *float64                  `json:"observed_window_seconds"`
	SamplingRounds  int                       `json:"sampling_rounds"`
	Services        map[string]*ServiceReport `json:"services"`
	Generator       GeneratorReport           `json:"load_generator"`
	Missing         []string                  `json:"missing"`
	Notes           []string                  `json:"notes"`
}

type ServiceReport struct {
	Samples        int               `json:"samples"`
	MissingSamples int               `json:"missing_samples"`
	CPU            *CPUReport        `json:"cpu"`
	Throttling     *ThrottlingReport `json:"cpu_throttling"`
	Memory         *MemoryReport     `json:"memory"`
	Requests       *RequestReport    `json:"requests,omitempty"`
	Database       *DatabaseReport   `json:"database_client,omitempty"`
}

type CPUReport struct {
	ObservedSeconds         float64  `json:"observed_seconds"`
	CPUSeconds              float64  `json:"cpu_seconds"`
	MeanMillicores          float64  `json:"mean_millicores"`
	QuotaMillicores         int      `json:"quota_millicores"`
	MeanQuotaPercent        float64  `json:"mean_quota_percent"`
	MaxIntervalQuotaPercent *float64 `json:"max_sampled_interval_quota_percent"`
}

// ThrottlingReport counts quota periods. The kernel only counts a period while
// the container wants CPU, so an idle container has none.
type ThrottlingReport struct {
	Periods          uint64   `json:"cfs_periods"`
	ThrottledPeriods uint64   `json:"throttled_periods"`
	ThrottledPercent *float64 `json:"throttled_periods_percent"`
	ThrottledSeconds float64  `json:"throttled_seconds"`
}

type MemoryReport struct {
	MeanSampledMiB float64 `json:"mean_sampled_mib"`
	MaxSampledMiB  float64 `json:"max_sampled_mib"`
	LimitMiB       int     `json:"limit_mib"`
}

type RequestReport struct {
	Forwarded    uint64   `json:"forwarded_by_balancer"`
	SharePercent *float64 `json:"share_percent"`
	Handled      *uint64  `json:"handled_by_replica"`
	Failures     *uint64  `json:"replica_failures"`
}

type DatabaseReport struct {
	Acquire       DurationReport `json:"connection_acquire"`
	EmptyAcquires uint64         `json:"acquires_that_waited"`
	Query         DurationReport `json:"query"`
}

type DurationReport struct {
	Count      uint64   `json:"count"`
	MeanMS     *float64 `json:"mean_ms"`
	P95BoundMS *float64 `json:"p95_upper_bound_ms"`
}

type GeneratorReport struct {
	CPUSeconds     *float64 `json:"cpu_seconds"`
	MeanMillicores *float64 `json:"mean_millicores"`
}

func (m *Monitor) report() *Report {
	r := &Report{
		Version: Version, SampleIntervalS: m.cfg.interval.Seconds(), SamplingRounds: m.rounds,
		Services: map[string]*ServiceReport{}, Missing: []string{},
		Notes: []string{
			"Boundaries: first sample when the measurement window opens, last when admission closes; each read takes a few milliseconds, so edges are approximate.",
			"CPU and throttling come from cumulative cgroup counters read through the Docker Engine API, over the engine's own timestamps.",
			"CPU quota periods are counted only while a container wants CPU, so an idle container has few or none.",
			"Maxima are the largest sampled values, not true maxima. Memory excludes inactive page cache.",
			"p95_upper_bound_ms is a histogram bucket bound: the true value is at most this.",
			"Request and database counts cover requests completed or forwarded between the two boundary reads, so they differ slightly from the cohort counts.",
			"Load generator CPU covers the whole InfraForge process, including this monitoring.",
		},
	}
	for i, t := range m.cfg.Targets {
		s := summarize(t, m.samples[i], m.rounds)
		r.Services[t.Service] = s
		if s.MissingSamples > 0 {
			r.Missing = append(r.Missing, t.Service+": some container samples")
		}
		if s.CPU == nil {
			r.Missing = append(r.Missing, t.Service+": CPU")
		}
		if s.Throttling == nil {
			r.Missing = append(r.Missing, t.Service+": CPU throttling")
		}
	}
	if !m.first.taken || !m.last.taken {
		r.Missing = append(r.Missing, "window boundary samples")
		return r
	}
	window := (m.last.at - m.first.at).Seconds()
	r.WindowSeconds = &window
	if m.first.generator != nil && m.last.generator != nil && window > 0 {
		used := (*m.last.generator - *m.first.generator).Seconds()
		milli := 1000 * used / window
		r.Generator = GeneratorReport{&used, &milli}
	} else {
		r.Missing = append(r.Missing, "load generator CPU")
	}
	r.addServices(m.first.stack, m.last.stack)
	slices.Sort(r.Missing)
	return r
}

// summarize reduces one container's samples. Two samples are the minimum for a
// rate.
func summarize(t Target, samples []ContainerSample, rounds int) *ServiceReport {
	s := &ServiceReport{Samples: len(samples), MissingSamples: rounds - len(samples)}
	if len(samples) == 0 {
		return s
	}
	mem := &MemoryReport{LimitMiB: t.MemoryMiB}
	for _, x := range samples {
		mib := float64(x.Memory) / (1 << 20)
		mem.MeanSampledMiB += mib / float64(len(samples))
		mem.MaxSampledMiB = max(mem.MaxSampledMiB, mib)
	}
	s.Memory = mem

	quota := float64(t.CPUMillicores)
	rate := func(a, b ContainerSample) (float64, bool) { // millicores
		dt := b.Read.Sub(a.Read)
		return 1000 * float64(b.CPU-a.CPU) / float64(dt), dt > 0 && b.CPU >= a.CPU
	}
	first, last := samples[0], samples[len(samples)-1]
	mean, ok := rate(first, last)
	if !ok || quota <= 0 {
		return s
	}
	s.CPU = &CPUReport{
		ObservedSeconds: last.Read.Sub(first.Read).Seconds(), CPUSeconds: (last.CPU - first.CPU).Seconds(),
		MeanMillicores: mean, QuotaMillicores: t.CPUMillicores, MeanQuotaPercent: 100 * mean / quota,
	}
	for i := 1; i < len(samples); i++ {
		// Very short intervals next to a boundary make rates meaningless.
		if samples[i].Read.Sub(samples[i-1].Read) < Interval/2 {
			continue
		}
		if v, ok := rate(samples[i-1], samples[i]); ok {
			v = 100 * v / quota
			if s.CPU.MaxIntervalQuotaPercent == nil || v > *s.CPU.MaxIntervalQuotaPercent {
				s.CPU.MaxIntervalQuotaPercent = &v
			}
		}
	}
	// Zero since the container started means the engine does not report periods.
	if last.Periods > 0 && last.Periods >= first.Periods && last.ThrottledPeriods >= first.ThrottledPeriods && last.Throttled >= first.Throttled {
		p, th := last.Periods-first.Periods, last.ThrottledPeriods-first.ThrottledPeriods
		s.Throttling = &ThrottlingReport{Periods: p, ThrottledPeriods: th, ThrottledSeconds: (last.Throttled - first.Throttled).Seconds()}
		if p > 0 {
			percent := 100 * float64(th) / float64(p)
			s.Throttling.ThrottledPercent = &percent
		}
	}
	return s
}

func (r *Report) addServices(first, last *telemetry.Stack) {
	if first == nil || last == nil {
		r.Missing = append(r.Missing, "request distribution and database client timings")
		return
	}
	var total uint64
	counts := map[string]uint64{}
	for name, end := range last.Forwarded {
		start, known := first.Forwarded[name]
		n, err := telemetry.Sub(end, start)
		if r.Services[name] == nil || !known || err != nil {
			r.Missing = append(r.Missing, name+": request distribution")
			continue
		}
		counts[name] = n
		total += n
	}
	for name, n := range counts {
		req := &RequestReport{Forwarded: n}
		if total > 0 {
			share := 100 * float64(n) / float64(total)
			req.SharePercent = &share
		}
		r.Services[name].Requests = req
		a, b := first.APIs[name], last.APIs[name]
		if a == nil || b == nil || !r.Services[name].addAPI(*a, *b) {
			r.Missing = append(r.Missing, name+": replica and database client timings")
		}
	}
}

func (s *ServiceReport) addAPI(a, b telemetry.API) bool {
	handled, err1 := telemetry.Sub(b.Requests, a.Requests)
	failures, err2 := telemetry.Sub(b.Failures, a.Failures)
	empty, err3 := telemetry.Sub(b.EmptyAcquires, a.EmptyAcquires)
	acquire, err4 := b.Acquire.Sub(a.Acquire)
	query, err5 := b.Query.Sub(a.Query)
	for _, err := range []error{err1, err2, err3, err4, err5} {
		if err != nil {
			return false
		}
	}
	s.Requests.Handled, s.Requests.Failures = &handled, &failures
	s.Database = &DatabaseReport{Acquire: durations(acquire), EmptyAcquires: empty, Query: durations(query)}
	return true
}

func durations(d telemetry.DurationSnapshot) DurationReport {
	return DurationReport{d.Count, d.MeanMS(), d.QuantileBoundMS(95)}
}
