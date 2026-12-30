package compare

import (
	"strings"
	"testing"
	"time"

	"github.com/duc256/infraforge/internal/benchmark"
	"github.com/duc256/infraforge/internal/experiment"
	"github.com/duc256/infraforge/internal/report"
)

func result(t *testing.T, id string, outcome benchmark.Outcome, n int) *report.Result {
	t.Helper()
	e, err := experiment.Load("../../examples/smoke.json")
	if err != nil {
		t.Fatal(err)
	}
	r := report.NewMeasured(id, "v", *e)
	var a []benchmark.Attempt
	for range n {
		a = append(a, benchmark.Attempt{Start: 2 * time.Second, End: 2010 * time.Millisecond, Outcome: outcome})
	}
	r.Complete(benchmark.Aggregate(a, time.Second, 5*time.Second))
	r.CleanupStatus = report.CleanupSucceeded
	r.Provenance.Environment["docker_server"] = "1"
	return r
}

func TestKinds(t *testing.T) {
	for want, change := range map[Kind]func(*report.Result){
		Identical: func(r *report.Result) {
			r.Experiment.Name = "renamed"
			r.Experiment.SuccessCriteria.MinThroughputRPS = 1
		},
		Architecture: func(r *report.Result) { r.Experiment.Architecture.Application.Replicas = 3 },
		Workload:     func(r *report.Result) { r.Experiment.Dataset.Seed = 1 },
		Mixed: func(r *report.Result) {
			r.Experiment.Architecture.Application.Replicas = 3
			r.Experiment.Workload.VirtualUsers = 9
		},
	} {
		b := result(t, "b", benchmark.Succeeded, 20)
		change(b)
		c, err := Results(result(t, "a", benchmark.Succeeded, 10), b)
		if err != nil || c.Kind != want {
			t.Errorf("%s: got %v, %v", want, c, err)
		}
		if !strings.Contains(c.Limitations[0], "no statistical significance") {
			t.Error("missing significance disclaimer")
		}
	}
}

func TestChangesAndDifferences(t *testing.T) {
	a, b := result(t, "a", benchmark.Succeeded, 10), result(t, "b", benchmark.Succeeded, 15)
	b.Experiment.Architecture.Application.Replicas = 3
	b.Provenance.Environment["docker_server"] = "2"
	b.Provenance.Environment["started_at"] = "later"
	c, err := Results(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if m := c.Metrics[0]; *m.Absolute != 1 || *m.RelativePercent != 50 {
		t.Errorf("throughput %+v", m)
	}
	if m := c.Metrics[4]; *m.Absolute != 0 || m.RelativePercent != nil {
		t.Errorf("a zero baseline has no relative change: %+v", m)
	}
	if len(c.Differences) != 1 || c.Differences[0].Field != "architecture.application.replicas" || c.Differences[0].B != 3.0 {
		t.Errorf("differences %+v", c.Differences)
	}
	if len(c.Environment) != 1 || c.Environment[0].Field != "docker_server" {
		t.Errorf("environment %+v", c.Environment)
	}
}

func TestMissingLatency(t *testing.T) {
	c, err := Results(result(t, "a", benchmark.Failed, 10), result(t, "b", benchmark.Succeeded, 10))
	if err != nil {
		t.Fatal(err)
	}
	if m := c.Metrics[1]; m.A != nil || m.Absolute != nil || m.RelativePercent != nil {
		t.Errorf("p50 %+v", m)
	}
	if m := c.Metrics[0]; *m.Absolute != 2 || m.RelativePercent != nil {
		t.Errorf("throughput from zero %+v", m)
	}
}

func TestRejectsUnsuitableEvidence(t *testing.T) {
	for want, change := range map[string]func(*report.Result){
		"synthetic": func(r *report.Result) { r.Provenance.SyntheticFixture = true },
		`"failed"`:  func(r *report.Result) { r.Status = report.StatusFailed },
		"cancelled": func(r *report.Result) { r.Status = report.StatusCancelled },
		"predicted": func(r *report.Result) { r.ResultType = "predicted" },
		"same run":  func(r *report.Result) { r.ResultID = "a" },
		"reference": func(r *report.Result) { r.Provenance.ReferenceVersion = "catalog-api-v2" },
		"cleanup":   func(r *report.Result) { r.CleanupStatus = report.CleanupNotAttempted },
	} {
		b := result(t, "b", benchmark.Succeeded, 1)
		change(b)
		if _, err := Results(result(t, "a", benchmark.Succeeded, 1), b); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

func withLimits(r *report.Result, balancerCPU, apiCPU int) *report.Result {
	r.Provenance.Environment["service_limits"] = []map[string]any{
		{"service": "balancer", "cpu_millicores": balancerCPU, "memory_mib": 128},
		{"service": "api-1", "cpu_millicores": apiCPU, "memory_mib": 512},
		{"service": "db", "cpu_millicores": 2000, "memory_mib": 2048},
	}
	for _, k := range expectedProvenance {
		r.Provenance.Environment[k] = "known"
	}
	return r
}

func TestActualLimitsAndProvenance(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(b *report.Result)
		want   string // "" means no warning about limits or provenance
	}{
		"equal":             {func(*report.Result) {}, ""},
		"balancer differs":  {func(b *report.Result) { withLimits(b, 1000, 1000) }, "INCOMPATIBLE: the load balancer had different limits (250m and 128 MiB in A, 1000m and 128 MiB in B)"},
		"undeclared limit":  {func(b *report.Result) { withLimits(b, 250, 500) }, "INCOMPATIBLE: in run B, api-1 really had 500m"},
		"limits missing":    {func(b *report.Result) { b.Provenance.Environment["service_limits"] = "unavailable" }, "Run B does not record the limits"},
		"provenance absent": {func(b *report.Result) { delete(b.Provenance.Environment, "images") }, "Run B does not record: images."},
		"commit unknown":    {func(b *report.Result) { b.Provenance.Environment["engine_commit"] = "unavailable" }, "Run B does not record: engine_commit."},
	} {
		t.Run(name, func(t *testing.T) {
			a := withLimits(result(t, "a", benchmark.Succeeded, 2000), 250, 1000)
			b := withLimits(result(t, "b", benchmark.Succeeded, 2000), 250, 1000)
			tc.change(b)
			c, err := Results(a, b)
			if err != nil {
				t.Fatal(err)
			}
			all := strings.Join(c.Limitations, "\n")
			if tc.want == "" && (strings.Contains(all, "INCOMPATIBLE") || strings.Contains(all, "not record") || len(c.Environment) != 0) || !strings.Contains(all, tc.want) {
				t.Errorf("want %q, got\n%s\n%v", tc.want, all, c.Environment)
			}
			if differs := len(c.Environment) == 1 && c.Environment[0].Field == "service_limits.balancer"; differs != (name == "balancer differs") {
				t.Errorf("environment %+v", c.Environment)
			}
		})
	}
}

// A packaged executable has no commit; the hash of its source replaces it.
func TestPackagedSourceIdentifiesTheEngine(t *testing.T) {
	packaged := func(id, source string) *report.Result {
		r := withLimits(result(t, id, benchmark.Succeeded, 2000), 250, 1000)
		r.Provenance.Environment["engine_commit"] = "unavailable"
		r.Provenance.Environment["engine_source"] = source
		return r
	}
	c, err := Results(packaged("a", "sha256:x"), packaged("b", "sha256:y"))
	if err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(c.Limitations, "\n"); strings.Contains(all, "not record") {
		t.Error(all)
	}
	if len(c.Environment) != 1 || c.Environment[0].Field != "engine_source" {
		t.Errorf("environment %+v", c.Environment)
	}
}
