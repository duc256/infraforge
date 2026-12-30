package series

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/duc256/infraforge/internal/benchmark"
	"github.com/duc256/infraforge/internal/experiment"
	"github.com/duc256/infraforge/internal/orchestrator"
	"github.com/duc256/infraforge/internal/report"
)

func p(v float64) *float64 { return &v }

func TestDescribe(t *testing.T) {
	s := Describe([]*float64{p(4), nil, p(2), p(9), p(5)})
	if s.N != 4 || s.Undefined != 1 || *s.Median != 4.5 || *s.Min != 2 || *s.Max != 9 || math.Abs(*s.StdDev-2.943920) > 1e-6 {
		t.Errorf("%+v median %v sd %v", s, *s.Median, *s.StdDev)
	}
	if s := Describe([]*float64{p(3)}); *s.Median != 3 || s.StdDev != nil {
		t.Error("one value has no sample standard deviation")
	}
	if s := Describe([]*float64{nil}); s.N != 0 || s.Median != nil || s.Undefined != 1 {
		t.Errorf("%+v", s)
	}
}

func outcome(id, status, cleanup string, requests int) *orchestrator.Outcome {
	e, _ := experiment.Load("../../examples/smoke.json")
	r := report.NewMeasured(id, "test", *e)
	if status == report.StatusCompleted {
		var a []benchmark.Attempt
		for range requests {
			a = append(a, benchmark.Attempt{Start: 2 * time.Second, End: 2*time.Second + time.Duration(requests)*time.Millisecond, Outcome: benchmark.Succeeded})
		}
		r.Complete(benchmark.Aggregate(a, time.Second, 5*time.Second))
	}
	r.Status, r.CleanupStatus = status, cleanup
	return &orchestrator.Outcome{Result: r}
}

func execute(t *testing.T, ctx context.Context, results ...any) (*Series, int, error) {
	t.Helper()
	calls := 0
	s, dir, err := Execute(ctx, Options{
		Count: len(results), OutDir: t.TempDir(), Logf: func(string, ...any) {},
		RunOnce: func(context.Context, string) (*orchestrator.Outcome, error) {
			calls++
			if e, bad := results[calls-1].(error); bad {
				return nil, e
			}
			return results[calls-1].(*orchestrator.Outcome), nil
		},
	})
	if s != nil {
		raw, readErr := os.ReadFile(filepath.Join(dir, File))
		var stored Series
		if readErr != nil || json.Unmarshal(raw, &stored) != nil || stored.Completed != s.Completed || len(stored.Runs) != len(results) {
			t.Errorf("stored summary differs: %v", readErr)
		}
	}
	return s, calls, err
}

func TestFailedRunsAreKeptAndDisclosed(t *testing.T) {
	ok := report.CleanupSucceeded
	s, calls, err := execute(t, t.Context(),
		outcome("a", report.StatusCompleted, ok, 10), outcome("b", report.StatusFailed, ok, 0), outcome("c", report.StatusCompleted, ok, 20))
	if err != nil || calls != 3 || s.Completed != 2 || s.Runs[1].Status != report.StatusFailed || s.Runs[1].RunID != "b" {
		t.Fatalf("%v %+v", err, s)
	}
	if got := s.Summary["successful_throughput_rps"]; got.N != 2 || *got.Median != 3 {
		t.Errorf("throughput %+v", got)
	}
}

func TestSeriesStopsWhenLaterRunsWouldBeAffected(t *testing.T) {
	good := outcome("a", report.StatusCompleted, report.CleanupSucceeded, 1)
	for name, second := range map[string]any{
		"cancelled":      outcome("b", report.StatusCancelled, report.CleanupSucceeded, 0),
		"cleanup failed": outcome("b", report.StatusFailed, report.CleanupFailed, 0),
		"cannot start":   errors.New("engine down"),
	} {
		s, calls, err := execute(t, t.Context(), good, second, good)
		if err == nil || calls != 2 || s.Runs[2].Status != statusNotStarted || s.Completed != 1 {
			t.Errorf("%s: calls %d err %v", name, calls, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, calls, err := execute(t, ctx, good, good); !errors.Is(err, context.Canceled) || calls != 0 {
		t.Errorf("cancelled before start: %d calls, %v", calls, err)
	}
}

func TestCountIsBounded(t *testing.T) {
	for _, n := range []int{-1, 0, 1, 21} {
		if _, _, err := Execute(t.Context(), Options{Count: n, OutDir: t.TempDir()}); err == nil {
			t.Errorf("count %d accepted", n)
		}
	}
}
