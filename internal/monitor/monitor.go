// Package monitor observes one run's containers and reference services during
// the measurement window. It reads cumulative counters, so results do not
// depend on catching a busy moment.
package monitor

import (
	"context"
	"sync"
	"time"

	"github.com/duc256/infraforge/internal/clock"
	"github.com/duc256/infraforge/internal/telemetry"
)

const (
	// Interval is the time between container samples.
	Interval = time.Second
	// SampleTimeout bounds every individual read.
	SampleTimeout = 2 * time.Second
	// maxSamples bounds memory: the contract allows at most 120 s.
	maxSamples = 200
)

// Target is a container of the monitored run.
type Target struct {
	Service, ID              string
	CPUMillicores, MemoryMiB int
}

// ContainerSample is one read of a container's cumulative counters.
type ContainerSample struct {
	Read             time.Time     `json:"read"` // engine clock
	CPU              time.Duration `json:"cpu_ns"`
	UserCPU          time.Duration `json:"cpu_user_ns"`
	KernelCPU        time.Duration `json:"cpu_kernel_ns"`
	Periods          uint64        `json:"cfs_periods"`
	ThrottledPeriods uint64        `json:"throttled_periods"`
	Throttled        time.Duration `json:"throttled_ns"`
	// Memory excludes inactive page cache, like "docker stats".
	Memory uint64 `json:"memory_bytes"`
	// Asked and Answered bracket the read on the host's monotonic clock, since
	// the monitor started.
	Asked    time.Duration `json:"host_asked_ns"`
	Answered time.Duration `json:"host_answered_ns"`
}

// Source supplies raw observations. Implementations must only read the exact
// container ID or endpoint they are given.
type Source interface {
	ContainerStats(ctx context.Context, id string) (ContainerSample, error)
	ServiceStats(ctx context.Context, baseURL string) (telemetry.Stack, error)
}

// Config describes one monitored run.
type Config struct {
	Source  Source
	Targets []Target
	BaseURL string
	// GeneratorCPU returns the load generator's cumulative CPU time.
	GeneratorCPU func() (time.Duration, bool)

	interval time.Duration // tests only
}

type boundary struct {
	taken     bool
	at        time.Duration // since the monitor started
	stack     *telemetry.Stack
	answered  time.Duration // when stack arrived
	generator *time.Duration
}

// Monitor samples between Begin and End. It owns one goroutine.
type Monitor struct {
	cfg        Config
	watch      clock.Stopwatch
	cancel     context.CancelFunc
	begin, end chan struct{}
	beginOnce  sync.Once
	endOnce    sync.Once
	done       chan struct{}

	// Written only by the goroutine; read after done is closed.
	first, last boundary
	rounds      int
	samples     [][]ContainerSample // by target
}

// Start prepares a monitor that ends when ctx does. Nothing is read before
// Begin.
func Start(ctx context.Context, cfg Config) *Monitor {
	if cfg.interval == 0 {
		cfg.interval = Interval
	}
	ctx, cancel := context.WithCancel(ctx)
	m := &Monitor{
		cfg: cfg, watch: clock.Start(), cancel: cancel,
		begin: make(chan struct{}), end: make(chan struct{}), done: make(chan struct{}),
		samples: make([][]ContainerSample, len(cfg.Targets)),
	}
	go m.loop(ctx)
	return m
}

// Begin marks the start of the window. It does not block.
func (m *Monitor) Begin() { m.beginOnce.Do(func() { close(m.begin) }) }

// End marks the end of the window. It does not block.
func (m *Monitor) End() { m.endOnce.Do(func() { close(m.end) }) }

// Stop aborts any sampling and waits for the goroutine to exit.
func (m *Monitor) Stop() {
	m.cancel()
	<-m.done
}

// Finish waits for the final sample after End, then returns the report. Each
// read is bounded, so this takes at most a few seconds.
func (m *Monitor) Finish() *Report {
	select {
	case <-m.done:
	case <-time.After(3 * SampleTimeout):
	}
	m.Stop()
	return m.report()
}

func (m *Monitor) loop(ctx context.Context) {
	defer close(m.done)
	select {
	case <-m.begin:
	case <-ctx.Done():
		return
	}
	tick := time.NewTicker(m.cfg.interval) // drops ticks while a read is slow
	defer tick.Stop()
	m.first = m.sample(ctx, true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.end:
			m.last = m.sample(ctx, true)
			return
		case <-tick.C:
			if m.rounds < maxSamples {
				m.sample(ctx, false)
			}
		}
	}
}

// sample reads every container once, concurrently. At the window boundaries it
// also reads the services' counters.
func (m *Monitor) sample(ctx context.Context, isBoundary bool) boundary {
	ctx, cancel := context.WithTimeout(ctx, SampleTimeout)
	defer cancel()
	b := boundary{taken: true, at: m.watch.Elapsed()}
	m.rounds++
	var wg sync.WaitGroup
	for i, t := range m.cfg.Targets {
		wg.Go(func() {
			asked := m.watch.Elapsed()
			if s, err := m.cfg.Source.ContainerStats(ctx, t.ID); err == nil {
				s.Asked, s.Answered = asked, m.watch.Elapsed()
				m.samples[i] = append(m.samples[i], s)
			}
		})
	}
	if isBoundary {
		if cpu, ok := m.cfg.GeneratorCPU(); ok {
			b.generator = &cpu
		}
		wg.Go(func() {
			if s, err := m.cfg.Source.ServiceStats(ctx, m.cfg.BaseURL); err == nil {
				b.stack, b.answered = &s, m.watch.Elapsed()
			}
		})
	}
	wg.Wait()
	return b
}
