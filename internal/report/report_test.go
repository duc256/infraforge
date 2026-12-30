package report

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/duc256/infraforge/internal/benchmark"
	"github.com/duc256/infraforge/internal/experiment"
)

func smoke(t *testing.T) experiment.Experiment {
	t.Helper()
	e, err := experiment.Load("../../examples/smoke.json")
	if err != nil {
		t.Fatal(err)
	}
	return *e
}

func TestSyntheticFixtureParses(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/fixtures/synthetic-result.json")
	if err != nil {
		t.Fatal(err)
	}
	r, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Provenance.SyntheticFixture {
		t.Error("the fixture must stay labeled synthetic")
	}
}

func TestSaveStates(t *testing.T) {
	path := func(t *testing.T) string { return filepath.Join(t.TempDir(), "result.json") }
	attempts := []benchmark.Attempt{{Start: 2 * time.Second, End: 2*time.Second + 5*time.Millisecond, Outcome: benchmark.Succeeded}}

	for name, change := range map[string]func(*Result){
		"failed":    func(*Result) {},
		"cancelled": func(r *Result) { r.Status = StatusCancelled; r.CleanupStatus = CleanupSucceeded },
		"completed": func(r *Result) { r.Complete(benchmark.Aggregate(attempts, time.Second, 5*time.Second)) },
		"completed with nothing attempted": func(r *Result) {
			r.Complete(benchmark.Aggregate(nil, time.Second, 5*time.Second))
		},
	} {
		r := NewMeasured("id", "test", smoke(t))
		change(r)
		p := path(t)
		if err := r.Save(p); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		raw, _ := os.ReadFile(p)
		if got, err := Parse(raw); err != nil || got.Status != r.Status {
			t.Errorf("%s: round trip: %v", name, err)
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".tmp-*")); len(left) > 0 {
			t.Errorf("%s: temporary file left behind", name)
		}
	}

	for name, change := range map[string]func(*Result){
		"metrics on a failed run":   func(r *Result) { r.Counts = &benchmark.Counts{} },
		"completed without metrics": func(r *Result) { r.Status, r.Evaluation = StatusCompleted, EvaluationPass },
		"completed with failed cleanup": func(r *Result) {
			r.Complete(benchmark.Aggregate(attempts, time.Second, 5*time.Second))
			r.CleanupStatus = CleanupFailed
		},
		"count mismatch": func(r *Result) {
			r.Complete(benchmark.Aggregate(attempts, time.Second, 5*time.Second))
			r.Counts.Attempted++
		},
	} {
		r := NewMeasured("id", "test", smoke(t))
		change(r)
		p := path(t)
		if err := r.Save(p); err == nil {
			t.Errorf("%s: invalid result was written", name)
		}
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s: file exists", name)
		}
	}
}
