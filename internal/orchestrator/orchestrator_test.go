package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/duc256/infraforge/internal/benchmark"
	"github.com/duc256/infraforge/internal/compose"
	"github.com/duc256/infraforge/internal/experiment"
	"github.com/duc256/infraforge/internal/monitor"
	"github.com/duc256/infraforge/internal/planner"
	"github.com/duc256/infraforge/internal/report"
	"github.com/duc256/infraforge/internal/telemetry"
)

func init() {
	settleDelay, recoveryPause, recoveryWindow = time.Millisecond, time.Millisecond, 30*time.Millisecond
}

// fake simulates an engine that also holds an unrelated project.
type fake struct {
	plan      *planner.Plan
	calls     []string
	failAt    string // call that returns an error
	onCall    func(name string)
	resources map[string][]Resource
	late      []Resource // appears only after Down, like an in-flight create
	stuck     bool       // Remove and Down have no effect
	inspected int
	dieAfter  int // Inspect number from which api-1 is reported dead
	host      Host
	unready   int // Ready failures before it recovers
	statIDs   sync.Map
	stack     func(read int) telemetry.Stack
	reads     int
}

const other = "someone-elses-project"

func newFake(p *planner.Plan) *fake {
	return &fake{
		plan: p, host: Host{DaemonID: "daemon-1", CPUs: 20, MemoryBytes: 16 << 30},
		resources: map[string][]Resource{other: {{"container", "foreign"}, {"volume", "foreign-data"}}},
	}
}

func (f *fake) call(ctx context.Context, name string) error {
	f.calls = append(f.calls, name)
	if f.onCall != nil {
		f.onCall(name)
	}
	if f.failAt == name {
		return errors.New(name + " exploded")
	}
	return ctx.Err()
}

func (f *fake) Preflight(ctx context.Context) (Host, error) { return f.host, f.call(ctx, "preflight") }
func (f *fake) PrepareImages(ctx context.Context, _ Project) (compose.Images, error) {
	return compose.Images{API: "sha256:a", Balancer: "sha256:b", Database: "pg"}, f.call(ctx, "images")
}
func (f *fake) Provision(ctx context.Context, p Project) error {
	// Even a failed or interrupted start can leave resources behind.
	f.resources[p.Name] = []Resource{{"container", "c1"}, {"network", "n1"}, {"volume", "v1"}}
	return f.call(ctx, "provision")
}
func (f *fake) Endpoint(ctx context.Context, _ Project) (string, error) {
	return "http://127.0.0.1:1", f.call(ctx, "endpoint")
}
func (f *fake) Ready(ctx context.Context, _ string) error {
	if f.unready > 0 {
		f.unready--
		return errors.New("503")
	}
	return ctx.Err()
}
func (f *fake) ContainerStats(ctx context.Context, id string) (monitor.ContainerSample, error) {
	f.statIDs.Store(id, true)
	return monitor.ContainerSample{}, ctx.Err()
}
func (f *fake) ServiceStats(ctx context.Context, _ string) (telemetry.Stack, error) {
	if f.stack != nil {
		f.reads++
		return f.stack(f.reads), nil
	}
	return telemetry.Stack{}, ctx.Err()
}
func (f *fake) Inspect(ctx context.Context, _ string) ([]Container, error) {
	f.inspected++
	var out []Container
	for _, s := range f.plan.Services {
		c := Container{ID: "id-" + s.Name, Service: s.Name, State: "running", NanoCPUs: int64(s.CPUMillicores) * 1e6, Memory: int64(s.MemoryMiB) << 20}
		if f.dieAfter > 0 && f.inspected >= f.dieAfter && s.Name == "api-1" {
			c.State, c.OOMKilled = "exited", true
		}
		out = append(out, c)
	}
	return out, f.call(ctx, "inspect")
}
func (f *fake) Logs(ctx context.Context, _ Project) ([]byte, error) {
	return []byte("log line\n"), f.call(ctx, "logs")
}
func (f *fake) Down(ctx context.Context, p Project) error {
	if !f.stuck {
		f.resources[p.Name], f.late = f.late, nil
	}
	return f.call(ctx, "down")
}
func (f *fake) Resources(ctx context.Context, project string) ([]Resource, error) {
	return slices.Clone(f.resources[project]), f.call(ctx, "resources")
}
func (f *fake) Remove(ctx context.Context, rs []Resource) error {
	if !f.stuck {
		for p := range f.resources {
			f.resources[p] = slices.DeleteFunc(f.resources[p], func(r Resource) bool { return slices.Contains(rs, r) })
		}
	}
	return f.call(ctx, "remove")
}

func smokePlan(t *testing.T) *planner.Plan {
	t.Helper()
	e, err := experiment.Load("../../examples/smoke.json")
	if err != nil {
		t.Fatal(err)
	}
	p, err := planner.Build(e)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func options(t *testing.T, f *fake) Options {
	return Options{
		Plan: f.plan, OutDir: t.TempDir(), Runtime: f, EngineVersion: "test", EngineCommit: "unavailable",
		Logf: func(string, ...any) {},
		Benchmark: func(ctx context.Context, c benchmark.Config) ([]benchmark.Attempt, error) {
			c.OnPhase("measure")
			c.OnPhase("drain")
			return []benchmark.Attempt{{Start: 2 * time.Second, End: 2*time.Second + 4*time.Millisecond, Outcome: benchmark.Succeeded}}, ctx.Err()
		},
	}
}

// check asserts what must hold for every outcome: a valid stored result, no
// leftovers of our own and untouched foreign resources.
func check(t *testing.T, f *fake, o *Outcome, status, cleanup string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(o.Dir, ResultFile))
	if err != nil {
		t.Fatal(err)
	}
	r, err := report.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != status || r.CleanupStatus != cleanup {
		t.Errorf("status %s, cleanup %s; want %s, %s (err %v)", r.Status, r.CleanupStatus, status, cleanup, o.Err)
	}
	if (status == report.StatusCompleted) != (r.Metrics != nil) {
		t.Errorf("status %s with metrics %v", status, r.Metrics)
	}
	if len(f.resources[other]) != 2 {
		t.Error("foreign resources were touched")
	}
	for p, rs := range f.resources {
		if p != other && len(rs) > 0 && cleanup != report.CleanupFailed {
			t.Errorf("leftovers in %s: %v", p, rs)
		}
	}
}

func TestSuccessfulRun(t *testing.T) {
	f := newFake(smokePlan(t))
	f.host.RunningContainers = 2
	o, err := Run(t.Context(), options(t, f))
	if err != nil || o.Err != nil {
		t.Fatal(err, o)
	}
	check(t, f, o, report.StatusCompleted, report.CleanupSucceeded)
	want := "preflight images provision endpoint inspect inspect inspect logs inspect down resources resources"
	if got := strings.Join(f.calls, " "); got != want {
		t.Errorf("call order\n got %s\nwant %s", got, want)
	}
	for _, s := range f.plan.Services {
		if _, ok := f.statIDs.LoadAndDelete("id-" + s.Name); !ok {
			t.Errorf("%s was not monitored", s.Name)
		}
	}
	f.statIDs.Range(func(id, _ any) bool { t.Errorf("monitored foreign container %v", id); return true })
	if o.Result.Components["observability"] == nil {
		t.Error("observations missing from the result")
	}
	if len(o.Result.Warnings) != 2 { // other containers; the fake has no rates
		t.Errorf("warnings %v", o.Result.Warnings)
	}
	m, err := loadMetadata(o.Dir)
	if err != nil || m.CleanedAt == nil {
		t.Errorf("metadata %+v, %v", m, err)
	}
	raw, _ := os.ReadFile(filepath.Join(o.Dir, ResultFile))
	home, _ := os.UserHomeDir()
	hostname, _ := os.Hostname()
	for _, secret := range []string{o.Dir, home, hostname, "daemon-1"} {
		escaped, _ := json.Marshal(secret)
		if strings.Contains(string(raw), strings.Trim(string(escaped), `"`)) {
			t.Errorf("result leaks %q", secret)
		}
	}
}

func TestFailuresAlwaysCleanUp(t *testing.T) {
	for stage, cleanup := range map[string]string{
		"images":    report.CleanupNotAttempted, // nothing was created yet
		"provision": report.CleanupSucceeded,
		"endpoint":  report.CleanupSucceeded,
		"inspect":   report.CleanupSucceeded,
	} {
		t.Run(stage, func(t *testing.T) {
			f := newFake(smokePlan(t))
			f.failAt = stage
			o, err := Run(t.Context(), options(t, f))
			if err != nil {
				t.Fatal(err)
			}
			if o.Err == nil || !strings.Contains(o.Err.Error(), stage+" exploded") {
				t.Errorf("cause lost: %v", o.Err)
			}
			check(t, f, o, report.StatusFailed, cleanup)
		})
	}
	t.Run("benchmark", func(t *testing.T) {
		f := newFake(smokePlan(t))
		opt := options(t, f)
		opt.Benchmark = func(context.Context, benchmark.Config) ([]benchmark.Attempt, error) {
			return nil, benchmark.ErrAttemptLimit
		}
		o, err := Run(t.Context(), opt)
		if err != nil || !errors.Is(o.Err, benchmark.ErrAttemptLimit) {
			t.Fatal(err, o)
		}
		check(t, f, o, report.StatusFailed, report.CleanupSucceeded)
	})
	t.Run("service dies during measurement", func(t *testing.T) {
		f := newFake(smokePlan(t))
		f.dieAfter = 2
		o, err := Run(t.Context(), options(t, f))
		if err != nil || o.Err == nil || !strings.Contains(o.Err.Error(), "ran out of memory") {
			t.Fatal(err, o)
		}
		check(t, f, o, report.StatusFailed, report.CleanupSucceeded)
		if _, err := os.Stat(filepath.Join(o.Dir, "diagnostics", "measurement.json")); err != nil {
			t.Error("diagnostic measurement missing")
		}
	})
}

func TestCancellation(t *testing.T) {
	for _, stage := range []string{"provision", "endpoint", "benchmark"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := newFake(smokePlan(t))
			f.onCall = func(name string) {
				if name == stage {
					cancel()
				}
			}
			f.late = []Resource{{"container", "created-after-down"}}
			opt := options(t, f)
			if stage == "benchmark" {
				opt.Benchmark = func(ctx context.Context, _ benchmark.Config) ([]benchmark.Attempt, error) {
					cancel()
					return nil, ctx.Err()
				}
			}
			o, err := Run(ctx, opt)
			if err != nil {
				t.Fatal(err)
			}
			check(t, f, o, report.StatusCancelled, report.CleanupSucceeded)
		})
	}
	t.Run("before anything exists", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		opt := options(t, newFake(smokePlan(t)))
		if _, err := Run(ctx, opt); err == nil {
			t.Fatal("expected an error")
		}
		if entries, _ := os.ReadDir(opt.OutDir); len(entries) > 0 {
			t.Error("a run directory was created")
		}
	})
}

func TestCleanupFailureFailsTheRunAndIsRecoverable(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := newFake(smokePlan(t))
	f.failAt = "resources"
	f.stuck = true
	f.onCall = func(name string) {
		if name == "endpoint" {
			cancel()
		}
	}
	o, err := Run(ctx, options(t, f)) // cancelled and cleanup failed: failed wins
	if err != nil {
		t.Fatal(err)
	}
	check(t, f, o, report.StatusFailed, report.CleanupFailed)

	f.failAt, f.stuck, f.onCall = "", false, nil
	build := filepath.Join(o.Dir, "build", "context") // as a killed run would leave it
	if err := os.MkdirAll(build, 0o755); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := os.Stat(filepath.Dir(build)); err == nil {
			t.Error("the temporary build directory remains")
		}
	}()
	if err := Cleanup(t.Context(), o.Dir, f, func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
	m, _ := loadMetadata(o.Dir)
	if m.CleanedAt == nil || len(f.resources[m.Project]) != 0 || len(f.resources[other]) != 2 {
		t.Errorf("recovery incomplete: %+v %v", m, f.resources)
	}
}

func TestCompletedMeasurementWithFailedCleanupIsNotCompleted(t *testing.T) {
	f := newFake(smokePlan(t))
	f.failAt, f.stuck = "resources", true
	o, err := Run(t.Context(), options(t, f))
	if err != nil {
		t.Fatal(err)
	}
	check(t, f, o, report.StatusFailed, report.CleanupFailed)
}

func TestInsufficientCapacityHasNoSideEffects(t *testing.T) {
	for name, h := range map[string]Host{
		"cpu":    {DaemonID: "d", CPUs: 3, MemoryBytes: 16 << 30},
		"memory": {DaemonID: "d", CPUs: 20, MemoryBytes: 3 << 30},
	} {
		f := newFake(smokePlan(t))
		f.host = h
		opt := options(t, f)
		if _, err := Run(t.Context(), opt); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if entries, _ := os.ReadDir(opt.OutDir); len(entries) > 0 || len(f.calls) != 1 {
			t.Errorf("%s: side effects: %v %v", name, entries, f.calls)
		}
	}
}

func TestCheckContainersDetectsWrongLimits(t *testing.T) {
	p := smokePlan(t)
	got, _ := newFake(p).Inspect(t.Context(), "")
	if err := checkContainers(p, got); err != nil {
		t.Fatal(err)
	}
	got[0].Memory = 0
	if checkContainers(p, got) == nil {
		t.Error("missing memory limit accepted")
	}
	if checkContainers(p, got[1:]) == nil {
		t.Error("missing container accepted")
	}
}

func TestCleanupRefusesUntrustedMetadata(t *testing.T) {
	const id = "20261229t120000z-0a1b2c3d"
	for name, body := range map[string]string{
		"foreign project":   `{"format":1,"run_id":"` + id + `","project":"` + other + `","daemon_id":"daemon-1"}`,
		"malformed run ID":  `{"format":1,"run_id":"x","project":"infraforge-x","daemon_id":"daemon-1"}`,
		"empty":             `{}`,
		"not JSON":          `nope`,
		"different engine":  `{"format":1,"run_id":"` + id + `","project":"infraforge-` + id + `","daemon_id":"daemon-2"}`,
		"unknown format":    `{"format":2,"run_id":"` + id + `","project":"infraforge-` + id + `","daemon_id":"daemon-1"}`,
		"missing directory": "",
	} {
		dir := t.TempDir()
		if body != "" {
			if err := os.WriteFile(filepath.Join(dir, metadataFile), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		f := newFake(smokePlan(t))
		if err := Cleanup(t.Context(), dir, f, func(string, ...any) {}); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if slices.Contains(f.calls, "remove") || slices.Contains(f.calls, "resources") {
			t.Errorf("%s: touched resources: %v", name, f.calls)
		}
	}
}

func TestHealthAfterMeasurement(t *testing.T) {
	t.Run("transient", func(t *testing.T) {
		f := newFake(smokePlan(t))
		f.unready = 2
		o, err := Run(t.Context(), options(t, f))
		if err != nil {
			t.Fatal(err)
		}
		check(t, f, o, report.StatusCompleted, report.CleanupSucceeded)
		if !strings.Contains(strings.Join(o.Result.Warnings, ";"), "failed 2 readiness check(s)") {
			t.Errorf("recovery not disclosed: %v", o.Result.Warnings)
		}
	})
	t.Run("persistent", func(t *testing.T) {
		f := newFake(smokePlan(t))
		f.unready = 1 << 30
		o, err := Run(t.Context(), options(t, f))
		if err != nil || o.Err == nil || !strings.Contains(o.Err.Error(), "not healthy") {
			t.Fatal(err, o)
		}
		check(t, f, o, report.StatusFailed, report.CleanupSucceeded)
		if len(o.Result.Components) != 0 {
			t.Error("a failed run must not carry official observations")
		}
	})
}

func TestMonitoringCanBeDisabled(t *testing.T) {
	f := newFake(smokePlan(t))
	opt := options(t, f)
	opt.DisableMonitoring = true
	o, err := Run(t.Context(), opt)
	if err != nil {
		t.Fatal(err)
	}
	check(t, f, o, report.StatusCompleted, report.CleanupSucceeded)
	f.statIDs.Range(func(any, any) bool { t.Error("containers were read"); return false })
	if o.Result.Components["observability"] != nil || o.Result.Provenance.Environment["resource_monitoring"] != false {
		t.Error("disabled monitoring must be recorded as such")
	}
}

func TestCleanupRefusesActiveRun(t *testing.T) {
	f := newFake(smokePlan(t))
	opt := options(t, f)
	refused := false
	opt.Benchmark = func(context.Context, benchmark.Config) ([]benchmark.Attempt, error) {
		dirs, _ := filepath.Glob(filepath.Join(opt.OutDir, "*"))
		calls := len(f.calls)
		err := Cleanup(t.Context(), dirs[0], f, func(string, ...any) {})
		refused = errors.Is(err, ErrActive) && len(f.calls) == calls
		return nil, errors.New("stop here")
	}
	o, err := Run(t.Context(), opt)
	if err != nil {
		t.Fatal(err)
	}
	if !refused {
		t.Error("cleanup touched an active run")
	}
	// The lock is gone once the run ends, so recovery works.
	if err := Cleanup(t.Context(), o.Dir, f, func(string, ...any) {}); err != nil {
		t.Errorf("cleanup after the run: %v", err)
	}
}
