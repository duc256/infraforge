package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/duc256/infraforge/internal/assets"
	"github.com/duc256/infraforge/internal/orchestrator"
	"github.com/duc256/infraforge/internal/planner"
	"github.com/duc256/infraforge/internal/report"
)

// exec runs the CLI with a runtime factory that fails the test if Docker would
// be used.
func exec(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	a := app{stdout: &out, stderr: &errOut, newRuntime: func(*assets.Source) (orchestrator.Runtime, error) {
		t.Errorf("%v must not reach Docker", args)
		return nil, os.ErrInvalid
	}}
	return a.main(context.Background(), args), out.String(), errOut.String()
}

func TestExitCodesWithoutDocker(t *testing.T) {
	duplicate := filepath.Join(t.TempDir(), "duplicate.json")
	raw, err := os.ReadFile("../../examples/smoke.json")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(duplicate, bytes.Replace(raw, []byte(`"name"`), []byte(`"name": "x", "name"`), 1), 0o600)
	const synthetic = "../../contracts/fixtures/synthetic-result.json"
	runs := filepath.Join(t.TempDir(), "runs")

	for _, tc := range []struct {
		args []string
		code int
		want string // substring of stdout on success, stderr otherwise
	}{
		{[]string{"--help"}, 0, "Usage:"},
		{[]string{"plan", "--help"}, 0, "Usage:"},
		{[]string{"--version"}, 0, "infraforge " + Version + "\n"},
		{[]string{"version"}, 0, "source sha256:"},
		{[]string{"help", "cleanup"}, 0, "Usage: infraforge cleanup"},
		{[]string{"help", "deploy"}, 2, "unknown command"},
		{[]string{"validate", "."}, 2, "this is a directory"},
		{[]string{"run", "../../examples/smoke.json", "--source", ".", "--out", runs}, 2, "not an InfraForge checkout"},
		{[]string{"validate", "../../examples/baseline.json"}, 0, "valid"},
		{[]string{"validate", "../../examples/smoke.json"}, 0, "valid"},
		{[]string{"plan", "../../examples/baseline.json"}, 0, "3 services"},
		{nil, 2, "Usage:"},
		{[]string{"repeat", "../../examples/smoke.json", "--count", "1", "--out", runs}, 2, "--count"},
		{[]string{"repeat", "../../examples/smoke.json", "--count", "21", "--out", runs}, 2, "--count"},
		{[]string{"repeat", "../../contracts/fixtures/invalid-cache.json", "--out", runs}, 2, "cache"},
		{[]string{"compare", synthetic}, 2, "expects 2 argument"},
		{[]string{"compare", synthetic, synthetic}, 2, "synthetic"},
		{[]string{"compare", "../../examples/smoke.json", synthetic}, 2, "missing properties"},
		{[]string{"observe-idle", "../../examples/smoke.json", "--duration", "4", "--out", runs}, 2, "--duration"},
		{[]string{"observe-idle", "../../examples/smoke.json", "--settle", "61", "--out", runs}, 2, "--settle"},
		{[]string{"observe-idle", "../../contracts/fixtures/invalid-cache.json", "--out", runs}, 2, "cache"},
		{[]string{"observe-idle"}, 2, "expects 1 argument"},
		{[]string{"validate", "../experiment/testdata/archlab-export.experiment.json"}, 0, "valid"},
		{[]string{"deploy"}, 2, "unknown command"},
		{[]string{"validate"}, 2, "expects 1 argument"},
		{[]string{"validate", "missing.json"}, 2, "missing.json"},
		{[]string{"plan", "../../examples/baseline.json", "--bogus"}, 2, "bogus"},
		{[]string{"validate", duplicate}, 2, "duplicate key"},
		{[]string{"validate", "../../contracts/fixtures/invalid-version.json"}, 2, "schema_version"},
		{[]string{"run", "../../contracts/fixtures/invalid-cache.json", "--out", runs}, 2, "cache"},
		{[]string{"run", "../../contracts/fixtures/invalid-pool-budget.json", "--out", runs}, 2, "pool budget"},
	} {
		code, out, errOut := exec(t, tc.args...)
		stream := errOut
		if tc.code == 0 {
			stream = out
		}
		if code != tc.code || !strings.Contains(stream, tc.want) {
			t.Errorf("%v: exit %d, output %q; want %d with %q", tc.args, code, stream, tc.code, tc.want)
		}
	}
	if _, err := os.Stat(runs); err == nil {
		t.Error("invalid input created a run directory")
	}
}

func TestEveryCommandHasItsOwnHelp(t *testing.T) {
	for name := range commandHelp {
		code, out, _ := exec(t, name, "--help")
		if code != 0 || !strings.HasPrefix(out, "Usage: infraforge "+name) || !strings.Contains(usage, "  "+name) {
			t.Errorf("%s: exit %d\n%s", name, code, out)
		}
	}
	if len(commandHelp) != 8 {
		t.Errorf("%d commands documented", len(commandHelp))
	}
}

func TestOutcomeTextSeparatesEndings(t *testing.T) {
	for want, r := range map[string]report.Result{
		"criteria met":                {Status: report.StatusCompleted, Evaluation: report.EvaluationPass, CleanupStatus: report.CleanupSucceeded},
		"criteria NOT met":            {Status: report.StatusCompleted, Evaluation: report.EvaluationFail, CleanupStatus: report.CleanupSucceeded},
		"FAILED EXECUTION: no metric": {Status: report.StatusFailed, CleanupStatus: report.CleanupSucceeded},
		"CANCELLED":                   {Status: report.StatusCancelled, CleanupStatus: report.CleanupSucceeded},
		"cleanup failed":              {Status: report.StatusFailed, CleanupStatus: report.CleanupFailed},
	} {
		if got := outcomeText(&r); !strings.Contains(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestPlanJSONIsPureAndDeterministic(t *testing.T) {
	_, first, _ := exec(t, "plan", "../../examples/three-replicas.json", "--json")
	_, second, _ := exec(t, "plan", "--json", "../../examples/three-replicas.json")
	var p planner.Plan
	if err := json.Unmarshal([]byte(first), &p); err != nil {
		t.Fatalf("stdout is not pure JSON: %v", err)
	}
	if first != second || p.Totals.Services != 5 {
		t.Errorf("not deterministic or wrong totals: %+v", p.Totals)
	}
}

// hungEngine never answers, like a wedged Docker Desktop.
type hungEngine struct{ orchestrator.Runtime }

func (hungEngine) Preflight(ctx context.Context) (orchestrator.Host, error) {
	<-ctx.Done()
	return orchestrator.Host{}, ctx.Err()
}

func TestDoctorIsBounded(t *testing.T) {
	var out, errOut bytes.Buffer
	a := app{
		stdout: &out, stderr: &errOut, doctorTimeout: 20 * time.Millisecond,
		newRuntime: func(*assets.Source) (orchestrator.Runtime, error) { return hungEngine{}, nil },
	}
	if code := a.main(t.Context(), []string{"doctor"}); code != ExitFailure || !strings.Contains(out.String(), "no answer within 20ms") {
		t.Errorf("exit %d, output %q", code, out.String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if code := a.main(ctx, []string{"doctor"}); code != ExitCancelled {
		t.Errorf("cancelled doctor: exit %d", code)
	}
}

// writeResult stores a valid completed result by adjusting the fixture in
// memory. It is test input, not a measurement.
func writeResult(t *testing.T, id string, replicas string) string {
	t.Helper()
	raw, err := os.ReadFile("../../contracts/fixtures/synthetic-result.json")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.NewReplacer(`"synthetic-example-only"`, `"`+id+`"`, `"synthetic_fixture": true`, `"synthetic_fixture": false`,
		`"replicas": 1`, `"replicas": `+replicas).Replace(string(raw))
	path := filepath.Join(t.TempDir(), id+".json")
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCompareOutputs(t *testing.T) {
	x, y := writeResult(t, "run-x", "1"), writeResult(t, "run-y", "3")
	code, out, _ := exec(t, "compare", x, y)
	for _, want := range []string{"architecture comparison", "architecture.application.replicas: 1 -> 3", "Throughput", "+0.0 %", "no statistical significance"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("exit %d, output lacks %q:\n%s", code, want, out)
		}
	}
	code, out, _ = exec(t, "compare", "--json", x, writeResult(t, "run-z", "1"))
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != 0 || doc["kind"] != "identical_configuration" {
		t.Errorf("exit %d, %v, kind %v", code, err, doc["kind"])
	}
}
