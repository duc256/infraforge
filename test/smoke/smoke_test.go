// Package smoke runs the built CLI against a real Docker engine. It is opt-in:
// set INFRAFORGE_DOCKER_TESTS=1. Set INFRAFORGE_TEST_EXE to the absolute path of
// an executable to test that one, such as a packaged candidate.
package smoke

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/duc256/infraforge/internal/monitor"
	"github.com/duc256/infraforge/internal/orchestrator"
	"github.com/duc256/infraforge/internal/report"
	"github.com/duc256/infraforge/internal/series"
)

var repo, _ = filepath.Abs("../..")

// Every test uses up to three networks, and Docker's default address pools hold
// about 30, so the tests must not all run at once.
func TestMain(m *testing.M) {
	flag.Parse()
	flag.Set("test.parallel", "5")
	os.Exit(m.Run())
}

func build(t *testing.T) string {
	t.Helper()
	if os.Getenv("INFRAFORGE_DOCKER_TESTS") != "1" {
		t.Skip("set INFRAFORGE_DOCKER_TESTS=1 to run real Docker tests")
	}
	if exe := os.Getenv("INFRAFORGE_TEST_EXE"); exe != "" {
		return exe
	}
	exe := filepath.Join(t.TempDir(), "infraforge.exe")
	cmd := exec.Command("go", "build", "-o", exe, "./cmd/infraforge")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return exe
}

func docker(t *testing.T, args ...string) []string {
	t.Helper()
	out, err := exec.Command("docker", args...).Output()
	if err != nil {
		t.Fatalf("docker %v: %v", args, err)
	}
	return strings.Fields(string(out))
}

// owned lists resources labeled with exactly one run's project.
func owned(t *testing.T, project string) []string {
	t.Helper()
	filter := "label=com.docker.compose.project=" + project
	return slices.Concat(
		docker(t, "container", "ls", "-aq", "--filter", filter),
		docker(t, "network", "ls", "-q", "--filter", filter),
		docker(t, "volume", "ls", "-q", "--filter", filter))
}

// bystander creates unrelated resources that every test must leave alone.
func bystander(t *testing.T) (verify func()) {
	t.Helper()
	name := "bystander-" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-"))
	docker(t, "volume", "create", "--label", "com.docker.compose.project="+name, name)
	docker(t, "network", "create", "--label", "com.docker.compose.project="+name, name)
	docker(t, "run", "--detach", "--name", name, "--label", "com.docker.compose.project="+name, "--label", "com.docker.compose.service=api-1",
		"--network", name, "--entrypoint", "sleep", "postgres:18-alpine", "600")
	t.Cleanup(func() {
		docker(t, "container", "rm", "--force", "--volumes", name)
		docker(t, "network", "rm", name)
		docker(t, "volume", "rm", name)
	})
	return func() {
		if n := len(owned(t, name)); n != 3 {
			t.Errorf("unrelated resources were touched: %d of 3 remain", n)
		}
		if state := docker(t, "container", "inspect", "--format", "{{.State.Status}}", name); state[0] != "running" {
			t.Errorf("unrelated container is %v", state)
		}
	}
}

func runDir(t *testing.T, out string) string {
	t.Helper()
	dirs, _ := filepath.Glob(filepath.Join(out, "*"))
	if len(dirs) != 1 {
		t.Fatalf("expected one run directory, found %v", dirs)
	}
	return dirs[0]
}

func loadResult(t *testing.T, dir string) *report.Result {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "result.json"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := report.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSmokeRun(t *testing.T) {
	t.Parallel()
	exe, untouched, out := build(t), bystander(t), t.TempDir()
	cmd := exec.Command(exe, "run", "examples/smoke.json", "--out", out)
	cmd.Dir = repo
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	dir := runDir(t, out)
	r := loadResult(t, dir)
	if r.Status != report.StatusCompleted || r.CleanupStatus != report.CleanupSucceeded || r.Provenance.SyntheticFixture {
		t.Errorf("status %s, cleanup %s", r.Status, r.CleanupStatus)
	}
	if r.Counts.Successful == 0 || r.Counts.WindowSuccessfulCompletions == 0 {
		t.Errorf("no successful product responses: %+v", r.Counts)
	}
	checkObservations(t, r)
	checkRaw(t, dir)
	if left := owned(t, "infraforge-"+filepath.Base(dir)); len(left) > 0 {
		t.Errorf("leftovers: %v", left)
	}
	untouched()
}

// checkObservations verifies that real counters arrived for exactly the run's
// services. The bystander poses as a second "api-1", so reading it by service
// name instead of by project would corrupt the result.
func checkObservations(t *testing.T, r *report.Result) {
	t.Helper()
	raw, _ := json.Marshal(r.Components["observability"])
	var o monitor.Report
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatal(err)
	}
	if len(o.Missing) > 0 || len(o.Services) != 3 || o.WindowSeconds == nil || *o.WindowSeconds < 4.9 || *o.WindowSeconds > 6 {
		t.Errorf("observations incomplete: %s", raw)
		return
	}
	for name, s := range o.Services {
		if s.CPU == nil || s.CPU.CPUSeconds <= 0 || s.Memory.MaxSampledMiB <= 0 || s.Throttling == nil {
			t.Errorf("%s: %+v", name, s)
		}
	}
	api := o.Services["api-1"]
	low, high := uint64(r.Counts.Attempted)*9/10, uint64(r.Counts.Attempted)*11/10
	if n := *api.Requests.Handled; n < low || n > high || api.Database.Query.Count != n || *api.Database.Query.MeanMS <= 0 {
		t.Errorf("api-1 handled %d of %d attempted requests; database %+v", n, r.Counts.Attempted, api.Database)
	}
}

// checkRaw verifies the counters used for calibration.
func checkRaw(t *testing.T, dir string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "diagnostics", "observations.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Raw monitor.Raw }
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	a := doc.Raw.Activity
	if len(doc.Raw.Boundaries) != 2 || a == nil {
		t.Fatalf("raw observations incomplete: %s", data)
	}
	api := a.APIs["api-1"]
	if api.ProcessCPUSeconds == nil || *api.ProcessCPUSeconds <= 0 || a.Balancer.ProcessCPUSeconds == nil || *a.Balancer.ProcessCPUSeconds <= 0 || api.Snapshots != 1 || a.Balancer.Snapshots != 1 {
		t.Errorf("activity %+v", a)
	}
	for name, samples := range doc.Raw.Containers {
		first, last := samples[0], samples[len(samples)-1]
		if last.UserCPU+last.KernelCPU <= first.UserCPU+first.KernelCPU {
			t.Errorf("%s: user and kernel CPU did not advance", name)
		}
	}
}

func loadIdle(t *testing.T, dir string) orchestrator.Idle {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "idle.json"))
	if err != nil {
		t.Fatal(err)
	}
	var i orchestrator.Idle
	if err := json.Unmarshal(raw, &i); err != nil {
		t.Fatal(err)
	}
	return i
}

func TestIdleDiagnostic(t *testing.T) {
	t.Parallel()
	exe, untouched, out := build(t), bystander(t), t.TempDir()
	cmd := exec.Command(exe, "observe-idle", "examples/smoke.json", "--settle", "1", "--duration", "5", "--out", out)
	cmd.Dir = repo
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	dir := runDir(t, out)
	i := loadIdle(t, dir)
	if i.Status != report.StatusCompleted || i.CleanupStatus != report.CleanupSucceeded || i.Observations == nil || len(i.Observations.Missing) > 0 {
		raw, _ := json.Marshal(i)
		t.Fatalf("%s", raw)
	}
	if a := i.Raw.Activity; a == nil || a.Balancer.ProductRequests != 0 || *a.APIs["api-1"].DatabaseQueries != 0 {
		t.Errorf("activity %+v", a)
	}
	if left := owned(t, "infraforge-"+filepath.Base(dir)); len(left) > 0 {
		t.Errorf("leftovers: %v", left)
	}
	untouched()
}

func TestInterruptedIdleDiagnostic(t *testing.T) {
	t.Parallel()
	exe, untouched, out := build(t), bystander(t), t.TempDir()
	cmd, log := startCommand(t, "observe:", exe, "observe-idle", "examples/smoke.json", "--settle", "0", "--out", out)
	time.Sleep(2500 * time.Millisecond)
	dir := runDir(t, out)
	if err := interrupt(cmd); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, cmd, log); code != 130 {
		t.Errorf("exit code %d, want 130\n%s", code, log)
	}
	i := loadIdle(t, dir)
	if i.Status != report.StatusCancelled || i.CleanupStatus != report.CleanupSucceeded || i.Observations != nil || len(i.Raw.Boundaries) != 1 {
		t.Errorf("%+v", i)
	}
	if left := owned(t, "infraforge-"+filepath.Base(dir)); len(left) > 0 {
		t.Errorf("leftovers: %v", left)
	}
	untouched()
}

// syncBuffer collects output that is read while the process still writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// ended reports an early, unsuccessful end, so that waiting for a stage need not
// time out. A series goes on after a completed repetition.
func ended(log *syncBuffer) bool {
	s := log.String()
	return strings.Contains(s, "Outcome: FAILED") || strings.Contains(s, "Outcome: CANCELLED")
}

// start launches a run and returns once it prints the given stage.
func start(t *testing.T, exe, out, stage string) (*exec.Cmd, *syncBuffer) {
	t.Helper()
	return startCommand(t, stage, exe, "run", "examples/baseline.json", "--out", out)
}

func startCommand(t *testing.T, stage, exe string, args ...string) (*exec.Cmd, *syncBuffer) {
	t.Helper()
	log := &syncBuffer{}
	cmd := exec.Command(exe, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = repo, log, log
	ownGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Minute); !strings.Contains(log.String(), stage); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) || ended(log) {
			cmd.Process.Kill()
			t.Fatalf("stage %q never started:\n%s", stage, log)
		}
	}
	return cmd, log
}

func waitExit(t *testing.T, cmd *exec.Cmd, log *syncBuffer) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { cmd.Process.Kill() })
	defer stop()
	err := cmd.Wait()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("%v\n%s", err, log)
	}
	return cmd.ProcessState.ExitCode()
}

func TestInterruptCleansUp(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, stage string
		during      func(t *testing.T, exe, dir, project string)
	}{
		{"provisioning", "provision:", nil},
		{"warmup", "warmup:", nil},
		{"measurement window", "measure:", checkActiveRun},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exe, untouched, out := build(t), bystander(t), t.TempDir()
			cmd, log := start(t, exe, out, tc.stage)
			time.Sleep(1500 * time.Millisecond) // let the stage get under way
			dir := runDir(t, out)
			project := "infraforge-" + filepath.Base(dir)
			if len(owned(t, project)) == 0 {
				t.Error("nothing existed when interrupting; the test would prove nothing")
			}
			if tc.during != nil {
				tc.during(t, exe, dir, project)
			}
			if strings.Contains(log.String(), "drain:") || tc.name == "warmup" && strings.Contains(log.String(), "measure:") {
				t.Errorf("the %s stage was already over:\n%s", tc.name, log)
			}
			began := time.Now()
			if err := interrupt(cmd); err != nil {
				t.Fatal(err)
			}
			code := waitExit(t, cmd, log)
			t.Logf("exit %d, %v after the interrupt\n%s", code, time.Since(began).Round(time.Millisecond), log)
			if code != 130 {
				t.Errorf("exit code %d, want 130", code)
			}
			r := loadResult(t, dir)
			if r.Status != report.StatusCancelled || r.CleanupStatus != report.CleanupSucceeded || r.Metrics != nil {
				t.Errorf("status %s, cleanup %s, metrics %v", r.Status, r.CleanupStatus, r.Metrics)
			}
			if left := owned(t, project); len(left) > 0 {
				t.Errorf("leftovers: %v", left)
			}
			untouched()
		})
	}
}

// checkActiveRun uses a run that is being measured to verify protection from
// "cleanup" and the restricted database role.
func checkActiveRun(t *testing.T, exe, dir, project string) {
	before := owned(t, project)
	out, err := exec.Command(exe, "cleanup", dir).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "still active") {
		t.Errorf("cleanup of an active run: %v\n%s", err, out)
	}
	if after := owned(t, project); !slices.Equal(before, after) {
		t.Errorf("cleanup changed an active run: %v to %v", before, after)
	}

	db := docker(t, "ps", "--quiet", "--filter", "label=com.docker.compose.project="+project, "--filter", "label=com.docker.compose.service=db")[0]
	psql := func(user, sql string) (string, error) {
		out, err := exec.Command("docker", "exec", db, "psql", "-X", "-At", "-v", "ON_ERROR_STOP=1", "-U", user, "-d", "catalog", "-c", sql).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if got, err := psql("catalog_app", "SELECT name || price_cents FROM products WHERE id = 1"); err != nil || got != "Product-18061" {
		t.Errorf("restricted role cannot read: %q, %v", got, err)
	}
	for _, sql := range []string{
		"INSERT INTO products VALUES (0, 'x', 1)", "UPDATE products SET price_cents = 0", "DELETE FROM products",
		"TRUNCATE products", "DROP TABLE products", "CREATE TABLE evil (id int)", "CREATE TEMP TABLE evil (id int)",
		"CREATE ROLE evil", "ALTER ROLE catalog_app SUPERUSER", "SET ROLE catalog",
	} {
		if out, err := psql("catalog_app", sql); err == nil || !strings.Contains(out, "permission denied") && !strings.Contains(out, "must be owner") {
			t.Errorf("restricted role ran %q: %s", sql, out)
		}
	}
	// The API really connects as that role, and only as that role.
	got, err := psql("catalog", "SELECT DISTINCT usename FROM pg_stat_activity WHERE client_addr IS NOT NULL")
	if err != nil || got != "catalog_app" {
		t.Errorf("API connects as %q, %v", got, err)
	}
}

// A killed process cannot clean up after itself; the cleanup command must.
func TestCleanupRecoversKilledRun(t *testing.T) {
	t.Parallel()
	exe, untouched, out := build(t), bystander(t), t.TempDir()
	cmd, _ := start(t, exe, out, "warmup:")
	cmd.Process.Kill()
	cmd.Wait()
	dir := runDir(t, out)
	project := "infraforge-" + filepath.Base(dir)
	before := owned(t, project)
	if len(before) == 0 {
		t.Fatal("the killed run left nothing to recover")
	}
	log, err := exec.Command(exe, "cleanup", dir).CombinedOutput()
	t.Logf("%d resources before cleanup\n%s", len(before), log)
	if err != nil {
		t.Fatal(err)
	}
	if left := owned(t, project); len(left) > 0 {
		t.Errorf("leftovers: %v", left)
	}
	untouched()
}

// An interrupted series keeps its finished repetition, records the cancelled
// one, never starts the rest and leaves nothing behind.
func TestInterruptedSeries(t *testing.T) {
	t.Parallel()
	exe, untouched, out := build(t), bystander(t), t.TempDir()
	cmd, log := startCommand(t, "=== repetition 2 of 3 ===", exe, "repeat", "examples/smoke.json", "--count", "3", "--out", out)
	time.Sleep(5 * time.Second)
	if err := interrupt(cmd); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, cmd, log); code != 130 {
		t.Errorf("exit code %d, want 130\n%s", code, log)
	}
	raw, err := os.ReadFile(filepath.Join(runDir(t, out), "series.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s series.Series
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range s.Runs {
		got = append(got, r.Status)
		if r.RunID != "" && len(owned(t, "infraforge-"+r.RunID)) > 0 {
			t.Errorf("repetition %d left resources", r.Repetition)
		}
	}
	if !slices.Equal(got, []string{"completed", "cancelled", "not_started"}) || s.Completed != 1 {
		t.Errorf("repetitions %v", got)
	}
	untouched()
}
