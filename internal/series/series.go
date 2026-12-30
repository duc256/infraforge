// Package series repeats one experiment and summarizes the independent runs.
package series

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/duc256/infraforge/internal/benchmark"
	"github.com/duc256/infraforge/internal/experiment"
	"github.com/duc256/infraforge/internal/monitor"
	"github.com/duc256/infraforge/internal/orchestrator"
	"github.com/duc256/infraforge/internal/report"
)

const (
	MinCount     = 2
	MaxCount     = 20
	DefaultCount = 5

	// File is the summary's name inside the series directory.
	File = "series.json"

	statusNotStarted = "not_started"
)

// Series is the stored summary. Raw evidence stays in each run's own result.
type Series struct {
	Format     string                `json:"format"`
	SeriesID   string                `json:"series_id"`
	Experiment experiment.Experiment `json:"experiment"`
	Requested  int                   `json:"requested_repetitions"`
	Completed  int                   `json:"completed_repetitions"`
	Runs       []Run                 `json:"runs"`
	// Summary covers completed runs only; Runs lists every other outcome.
	Summary map[string]Stats `json:"summary"`
	Notes   []string         `json:"notes"`
}

// Run is one repetition, successful or not.
type Run struct {
	Repetition    int                `json:"repetition"`
	RunID         string             `json:"run_id,omitempty"`
	Status        string             `json:"status"`
	Evaluation    string             `json:"evaluation"`
	CleanupStatus string             `json:"cleanup_status"`
	Counts        *benchmark.Counts  `json:"counts"`
	Metrics       *benchmark.Metrics `json:"metrics"`
	Warnings      []string           `json:"warnings"`
	Result        string             `json:"result,omitempty"` // relative to the series
	observed      *monitor.Report
}

// Stats describes one metric across runs. N counts runs where it was defined.
type Stats struct {
	N         int      `json:"n"`
	Undefined int      `json:"undefined"`
	Median    *float64 `json:"median"`
	Min       *float64 `json:"min"`
	Max       *float64 `json:"max"`
	StdDev    *float64 `json:"sample_stddev"` // null below two values
}

// Describe computes Stats over the defined values.
func Describe(values []*float64) Stats {
	var v []float64
	for _, p := range values {
		if p != nil {
			v = append(v, *p)
		}
	}
	s := Stats{N: len(v), Undefined: len(values) - len(v)}
	if len(v) == 0 {
		return s
	}
	slices.Sort(v)
	median := v[len(v)/2]
	if len(v)%2 == 0 {
		median = (v[len(v)/2-1] + v[len(v)/2]) / 2
	}
	s.Median, s.Min, s.Max = &median, &v[0], &v[len(v)-1]
	if len(v) > 1 {
		var mean, squares float64
		for _, x := range v {
			mean += x / float64(len(v))
		}
		for _, x := range v {
			squares += (x - mean) * (x - mean)
		}
		sd := math.Sqrt(squares / float64(len(v)-1))
		s.StdDev = &sd
	}
	return s
}

// Options configures a series. RunOnce must execute one fully isolated run
// below the given directory.
type Options struct {
	Experiment experiment.Experiment
	Count      int
	OutDir     string
	RunOnce    func(ctx context.Context, outDir string) (*orchestrator.Outcome, error)
	Logf       func(format string, args ...any)
}

// Execute performs the repetitions one after another and returns the summary
// and its directory. A failed repetition is recorded and the series continues,
// except after a cancellation, a failed cleanup or a run that could not start:
// those would affect or repeat in every later run. The summary is rewritten
// after each repetition, so it survives a crash.
func Execute(ctx context.Context, o Options) (*Series, string, error) {
	if o.Count < MinCount || o.Count > MaxCount {
		return nil, "", fmt.Errorf("repetition count must be between %d and %d", MinCount, MaxCount)
	}
	id := "series-" + orchestrator.NewRunID(time.Now())
	dir := filepath.Join(o.OutDir, id)
	if err := os.MkdirAll(o.OutDir, 0o755); err != nil {
		return nil, "", err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, "", err
	}
	s := &Series{
		Format: "infraforge-series-v1", SeriesID: id, Experiment: o.Experiment, Requested: o.Count,
		Notes: []string{
			"Every repetition used new containers, a newly seeded database and its own warmup.",
			"Latency rows summarize each run's own percentile. They are not percentiles of the pooled requests.",
			"Repetitions ran one after another, so slow changes on the host can affect them together.",
		},
	}
	for i := range o.Count {
		s.Runs = append(s.Runs, Run{Repetition: i + 1, Status: statusNotStarted, Evaluation: report.NotEvaluated, CleanupStatus: report.CleanupNotAttempted, Warnings: []string{}})
	}
	var stop error
	for i := range s.Runs {
		if ctx.Err() != nil {
			stop = ctx.Err()
			break
		}
		o.Logf("\n=== repetition %d of %d ===", i+1, o.Count)
		outcome, err := o.RunOnce(ctx, dir)
		if err != nil {
			s.Runs[i].Status = report.StatusFailed
			if ctx.Err() != nil {
				s.Runs[i].Status = report.StatusCancelled
			}
			stop = fmt.Errorf("repetition %d could not run: %w", i+1, err)
			break
		}
		s.Runs[i].fill(outcome)
		if err := s.save(dir); err != nil {
			return nil, "", err
		}
		if outcome.Result.CleanupStatus == report.CleanupFailed {
			stop = fmt.Errorf("repetition %d left resources behind; recover it before running more: %w", i+1, outcome.Err)
			break
		}
		if outcome.Result.Status == report.StatusCancelled {
			stop = context.Canceled
			break
		}
	}
	if err := s.save(dir); err != nil {
		return nil, "", errors.Join(stop, err)
	}
	return s, dir, stop
}

func (r *Run) fill(o *orchestrator.Outcome) {
	res := o.Result
	r.RunID, r.Status, r.Evaluation, r.CleanupStatus = res.ResultID, res.Status, res.Evaluation, res.CleanupStatus
	r.Counts, r.Metrics, r.Warnings = res.Counts, res.Metrics, res.Warnings
	r.Result = res.ResultID + "/" + orchestrator.ResultFile
	r.observed, _ = res.Components["observability"].(*monitor.Report)
}

func (s *Series) save(dir string) error {
	s.summarize()
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return report.WriteFile(filepath.Join(dir, File), append(data, '\n'))
}

func (s *Series) summarize() {
	values := map[string][]*float64{}
	add := func(name string, v *float64) { values[name] = append(values[name], v) }
	s.Completed = 0
	for _, r := range s.Runs {
		if r.Status != report.StatusCompleted {
			continue
		}
		s.Completed++
		m := r.Metrics
		add("successful_throughput_rps", &m.ThroughputRPS)
		add("p50_latency_ms", m.P50LatencyMS)
		add("p95_latency_ms", m.P95LatencyMS)
		add("p99_latency_ms", m.P99LatencyMS)
		add("error_rate_percent", m.ErrorRatePercent)
		if r.observed == nil {
			continue
		}
		for name, svc := range r.observed.Services {
			var cpu, throttled *float64
			if svc.CPU != nil {
				cpu = &svc.CPU.MeanQuotaPercent
			}
			if svc.Throttling != nil {
				throttled = svc.Throttling.ThrottledPercent
			}
			add("cpu_quota_percent."+name, cpu)
			add("throttled_periods_percent."+name, throttled)
			if svc.Database != nil {
				add("db_acquire_mean_ms."+name, svc.Database.Acquire.MeanMS)
				add("db_query_mean_ms."+name, svc.Database.Query.MeanMS)
			}
		}
	}
	s.Summary = map[string]Stats{}
	for name, v := range values {
		s.Summary[name] = Describe(v)
	}
}
