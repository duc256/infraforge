package monitor

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/duc256/infraforge/internal/telemetry"
)

type fakeSource struct {
	mu        sync.Mutex
	ids       []string
	urls      []string
	reads     int
	fail      func(id string, read int) bool
	block     bool
	stackDown bool
}

var epoch = time.Unix(1_800_000_000, 0)

func (f *fakeSource) ContainerStats(ctx context.Context, id string) (ContainerSample, error) {
	if f.block {
		<-ctx.Done()
		return ContainerSample{}, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, id)
	f.reads++
	if f.fail != nil && f.fail(id, f.reads) {
		return ContainerSample{}, errors.New("unavailable")
	}
	n := time.Duration(f.reads)
	return ContainerSample{Read: epoch.Add(n * time.Second), CPU: n * 100 * time.Millisecond, Periods: uint64(n) * 10, ThrottledPeriods: uint64(n), Throttled: n * time.Millisecond, Memory: uint64(n) << 20}, nil
}

func (f *fakeSource) ServiceStats(_ context.Context, url string) (telemetry.Stack, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.urls = append(f.urls, url)
	if f.stackDown {
		return telemetry.Stack{}, errors.New("down")
	}
	n := uint64(len(f.urls)) * 100
	var d telemetry.Durations
	for range n {
		d.Observe(time.Millisecond)
	}
	return telemetry.Stack{
		Forwarded: map[string]uint64{"api-1": n, "api-2": 3 * n},
		APIs:      map[string]*telemetry.API{"api-1": {Requests: n, Acquire: d.Snapshot(), Query: d.Snapshot()}, "api-2": nil},
	}, nil
}

func start(ctx context.Context, f *fakeSource) *Monitor {
	return Start(ctx, Config{
		Source: f, BaseURL: "http://run", interval: 5 * time.Millisecond,
		Targets:      []Target{{"api-1", "id-1", 200, 128}, {"api-2", "id-2", 200, 128}},
		GeneratorCPU: func() (time.Duration, bool) { return time.Second, true },
	})
}

func TestMonitorReadsOnlyItsTargets(t *testing.T) {
	f := &fakeSource{}
	m := start(t.Context(), f)
	time.Sleep(20 * time.Millisecond)
	if f.reads != 0 {
		t.Error("sampled before the window opened")
	}
	m.Begin()
	time.Sleep(40 * time.Millisecond)
	m.End()
	m.End() // idempotent
	r := m.Finish()
	for _, id := range f.ids {
		if id != "id-1" && id != "id-2" {
			t.Errorf("read unrelated container %q", id)
		}
	}
	if len(f.urls) != 2 || f.urls[0] != "http://run" {
		t.Errorf("service reads %v; want exactly the two boundaries", f.urls)
	}
	if r.WindowSeconds == nil || r.SamplingRounds < 3 || r.Services["api-1"].MissingSamples != 0 {
		t.Errorf("report %+v", r)
	}
	a, b := r.Services["api-1"], r.Services["api-2"]
	if a.Requests.Forwarded != 100 || *a.Requests.SharePercent != 25 || *b.Requests.SharePercent != 75 {
		t.Errorf("distribution %+v %+v", a.Requests, b.Requests)
	}
	if a.Database.Acquire.Count != 100 || *a.Database.Query.MeanMS != 1 || *a.Requests.Handled != 100 {
		t.Errorf("database %+v", a.Database)
	}
	if b.Database != nil || b.Requests.Handled != nil || !slices.Contains(r.Missing, "api-2: replica and database client timings") {
		t.Errorf("a silent replica must be reported missing: %+v %v", b, r.Missing)
	}
}

func TestSummarize(t *testing.T) {
	at := func(s, cpu float64, mem uint64) ContainerSample {
		return ContainerSample{
			Read: epoch.Add(time.Duration(s * 1e9)), CPU: time.Duration(cpu * 1e9), Memory: mem << 20,
			Periods: uint64(s * 10), ThrottledPeriods: uint64(s * 5), Throttled: time.Duration(s * 1e8),
		}
	}
	target := Target{"api-1", "x", 500, 256}
	s := summarize(target, []ContainerSample{at(0, 10, 50), at(1, 10.1, 90), at(2, 10.5, 60), at(2.01, 10.51, 60)}, 5)
	if s.MissingSamples != 1 || s.Memory.MaxSampledMiB != 90 || s.Memory.MeanSampledMiB != 65 {
		t.Errorf("%+v %+v", s, s.Memory)
	}
	near := func(got, want float64) bool { return got > want-0.01 && got < want+0.01 }
	if !near(s.CPU.CPUSeconds, 0.51) || !near(s.CPU.MeanMillicores, 253.73) || !near(s.CPU.MeanQuotaPercent, 50.75) {
		t.Errorf("%+v", s.CPU)
	}
	// 0.4 CPU seconds in 1 s of a 0.5 CPU quota; the 10 ms interval is ignored.
	if !near(*s.CPU.MaxIntervalQuotaPercent, 80) {
		t.Errorf("max interval %v", *s.CPU.MaxIntervalQuotaPercent)
	}
	if s.Throttling.Periods != 20 || *s.Throttling.ThrottledPercent != 50 {
		t.Errorf("%+v", s.Throttling)
	}

	for name, in := range map[string][]ContainerSample{
		"one sample":    {at(0, 1, 1)},
		"counter reset": {at(0, 10, 1), at(1, 0, 1)},
		"clock stopped": {at(1, 1, 1), at(1, 2, 1)},
	} {
		if s := summarize(target, in, len(in)); s.CPU != nil || s.Throttling != nil {
			t.Errorf("%s: invented CPU data %+v", name, s.CPU)
		}
	}
	if s := summarize(target, nil, 3); s.CPU != nil || s.Memory != nil || s.MissingSamples != 3 {
		t.Errorf("no samples: %+v", s)
	}
	idle := []ContainerSample{at(1, 1, 1), at(2, 1.001, 1)}
	idle[1].Periods, idle[1].ThrottledPeriods, idle[1].Throttled = idle[0].Periods, idle[0].ThrottledPeriods, idle[0].Throttled
	if s := summarize(target, idle, 2); s.Throttling == nil || s.Throttling.Periods != 0 || s.Throttling.ThrottledPercent != nil {
		t.Errorf("an idle container has observed zero periods and no percentage: %+v", s.Throttling)
	}
	unlimited := []ContainerSample{{Read: epoch}, {Read: epoch.Add(time.Second), CPU: time.Second}}
	if s := summarize(target, unlimited, 2); s.CPU == nil || s.Throttling != nil {
		t.Error("missing throttling data must stay missing")
	}
}

func TestMissingObservationsAreListed(t *testing.T) {
	f := &fakeSource{stackDown: true, fail: func(id string, _ int) bool { return id == "id-2" }}
	m := start(t.Context(), f)
	m.Begin()
	time.Sleep(15 * time.Millisecond)
	m.End()
	r := m.Finish()
	all := strings.Join(r.Missing, "; ")
	for _, want := range []string{"api-2: CPU", "api-2: some container samples", "request distribution and database"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing list lacks %q: %s", want, all)
		}
	}
	if r.Services["api-1"].Requests != nil || r.Services["api-2"].Memory != nil {
		t.Error("unavailable values were invented")
	}
}

func TestMonitorStops(t *testing.T) {
	for name, stop := range map[string]func(context.CancelFunc, *Monitor){
		"context cancelled": func(cancel context.CancelFunc, m *Monitor) { cancel() },
		"stopped":           func(_ context.CancelFunc, m *Monitor) { m.Stop() },
	} {
		for _, begun := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			m := start(ctx, &fakeSource{block: true}) // reads hang until cancelled
			if begun {
				m.Begin()
				time.Sleep(10 * time.Millisecond)
			}
			stop(cancel, m)
			select {
			case <-m.done:
			case <-time.After(time.Second):
				t.Errorf("%s (begun=%v): goroutine still running", name, begun)
			}
			if r := m.report(); r.WindowSeconds != nil {
				t.Errorf("%s: an interrupted window has no length", name)
			}
			cancel()
		}
	}
}

func TestRawActivity(t *testing.T) {
	cpu := func(ns int64) *int64 { return &ns }
	snap := func(at time.Duration, n uint64) *telemetry.Stack {
		var d telemetry.Durations
		for range n {
			d.Observe(time.Millisecond)
		}
		p := telemetry.Process{At: epoch.Add(at), CPUNS: cpu(int64(n) * 1000)}
		o := telemetry.Overhead{Readiness: n / 10, Snapshots: n / 50}
		return &telemetry.Stack{
			Forwarded: map[string]uint64{"api-1": n + 1}, Overhead: o, Process: p,
			APIs: map[string]*telemetry.API{"api-1": {Requests: n, Query: d.Snapshot(), Pings: n / 5, Overhead: o, Process: p}},
		}
	}
	a := activity(snap(0, 100), snap(30*time.Second, 400))
	b, api := a.Balancer, a.APIs["api-1"]
	if b.ProductRequests != 300 || b.ReadinessChecks != 30 || b.Snapshots != 6 || b.Seconds != 30 || *b.ProcessCPUSeconds != 0.0003 {
		t.Errorf("balancer %+v", b)
	}
	if api.ProductRequests != 300 || *api.DatabaseQueries != 300 || *api.DatabasePings != 60 {
		t.Errorf("api %+v", api)
	}
	if activity(snap(0, 400), snap(time.Second, 100)) != nil {
		t.Error("a restarted service must not yield activity")
	}
	broken := snap(time.Second, 500)
	broken.APIs["api-1"] = nil
	if activity(snap(0, 100), broken) != nil {
		t.Error("a silent replica must not yield activity")
	}
}

func TestRawKeepsPartialReads(t *testing.T) {
	m := start(t.Context(), &fakeSource{})
	m.Begin()
	time.Sleep(20 * time.Millisecond)
	m.Stop() // interrupted: no closing boundary
	r := m.Raw()
	if len(r.Boundaries) != 1 || r.Activity != nil || len(r.Containers["api-1"]) == 0 {
		t.Errorf("raw %+v", r)
	}
	for _, s := range r.Containers["api-1"] {
		if s.Answered < s.Asked || s.Answered == 0 {
			t.Errorf("host times %v %v", s.Asked, s.Answered)
		}
	}
}
