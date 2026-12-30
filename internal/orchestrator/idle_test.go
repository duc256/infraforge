package orchestrator

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"compress/gzip"

	"github.com/duc256/infraforge/internal/benchmark"
	"github.com/duc256/infraforge/internal/report"
	"github.com/duc256/infraforge/internal/telemetry"
)

// loadIdle reads the stored diagnostic and checks that nothing could mistake
// it for a measured result.
func loadIdle(t *testing.T, dir string) Idle {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, IdleFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := report.Parse(raw); err == nil {
		t.Error("an idle diagnostic was accepted as a measured report")
	}
	if _, err := os.Stat(filepath.Join(dir, ResultFile)); err == nil {
		t.Error("an idle diagnostic wrote a result")
	}
	var i Idle
	if err := json.Unmarshal(raw, &i); err != nil {
		t.Fatal(err)
	}
	return i
}

func idleOptions(t *testing.T, f *fake) Options {
	o := options(t, f)
	o.Benchmark = func(context.Context, benchmark.Config) ([]benchmark.Attempt, error) {
		t.Error("an idle diagnostic ran the workload")
		return nil, nil
	}
	return o
}

func leftovers(t *testing.T, f *fake) {
	t.Helper()
	for p, rs := range f.resources {
		if want := map[bool]int{true: 2}[p == other]; len(rs) != want {
			t.Errorf("%s has %d resources, want %d", p, len(rs), want)
		}
	}
}

func TestObserveIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(smokePlan(t))
		o, err := ObserveIdle(t.Context(), idleOptions(t, f), 10*time.Second, 30*time.Second)
		if err != nil || o.Err != nil {
			t.Fatal(err, o)
		}
		i := loadIdle(t, o.Dir)
		if i.Format != IdleVersion || i.Status != report.StatusCompleted || i.CleanupStatus != report.CleanupSucceeded || i.Observations == nil || len(i.Raw.Boundaries) != 2 {
			t.Errorf("%+v", i)
		}
		leftovers(t, f)
	})
}

func TestObserveIdleRejectsTraffic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(smokePlan(t))
		f.stack = func(read int) telemetry.Stack {
			var d telemetry.Durations
			return telemetry.Stack{Forwarded: map[string]uint64{"api-1": uint64(read)}, APIs: map[string]*telemetry.API{"api-1": {Query: d.Snapshot()}}}
		}
		o, err := ObserveIdle(t.Context(), idleOptions(t, f), 0, 5*time.Second)
		if err != nil || o.Err == nil {
			t.Fatal(err, o)
		}
		if i := loadIdle(t, o.Dir); i.Status != report.StatusFailed || i.Observations != nil || i.Raw == nil {
			t.Errorf("%+v", i)
		}
		leftovers(t, f)
	})
}

func TestObserveIdleCancellation(t *testing.T) {
	for name, after := range map[string]time.Duration{"settling": 5 * time.Second, "observing": 15 * time.Second} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), after)
				defer cancel()
				f := newFake(smokePlan(t))
				o, err := ObserveIdle(ctx, idleOptions(t, f), 10*time.Second, 30*time.Second)
				if err != nil {
					t.Fatal(err)
				}
				i := loadIdle(t, o.Dir)
				if i.Status != report.StatusCancelled || i.CleanupStatus != report.CleanupSucceeded || i.Observations != nil {
					t.Errorf("%+v", i)
				}
				leftovers(t, f)
			})
		})
	}
}

func TestObserveIdleBounds(t *testing.T) {
	for _, d := range [][2]time.Duration{{-1, 30 * time.Second}, {2 * time.Minute, 30 * time.Second}, {0, time.Second}, {0, time.Hour}} {
		f := newFake(smokePlan(t))
		if _, err := ObserveIdle(t.Context(), idleOptions(t, f), d[0], d[1]); err == nil || len(f.calls) > 0 {
			t.Errorf("%v accepted, or Docker was used: %v", d, f.calls)
		}
	}
}

func TestKeepAttempts(t *testing.T) {
	for _, keep := range []bool{false, true} {
		f := newFake(smokePlan(t))
		opt := options(t, f)
		opt.KeepAttempts = keep
		o, err := Run(t.Context(), opt)
		if err != nil || o.Err != nil {
			t.Fatal(err, o)
		}
		file, err := os.Open(filepath.Join(o.Dir, "diagnostics", "attempts.csv.gz"))
		if !keep {
			if err == nil {
				t.Error("attempts stored without being asked")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		z, err := gzip.NewReader(file)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(z)
		if want := "start_ns,end_ns,outcome\n2000000000,2004000000,succeeded\n"; err != nil || string(got) != want {
			t.Errorf("got %q, %v", got, err)
		}
	}
}
