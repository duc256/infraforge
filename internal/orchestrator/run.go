package orchestrator

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/duc256/infraforge/internal/benchmark"
	"github.com/duc256/infraforge/internal/clock"
	"github.com/duc256/infraforge/internal/compose"
	"github.com/duc256/infraforge/internal/hostinfo"
	"github.com/duc256/infraforge/internal/monitor"
	"github.com/duc256/infraforge/internal/planner"
	"github.com/duc256/infraforge/internal/report"
)

// Stage bounds. Provision's own readiness wait (120 s) is the tighter limit.
const (
	PreflightTimeout   = 30 * time.Second
	imageTimeout       = 10 * time.Minute
	ReadinessTimeout   = 120 * time.Second
	provisionTimeout   = ReadinessTimeout + 30*time.Second
	inspectTimeout     = 20 * time.Second
	diagnosticsTimeout = 20 * time.Second
	cleanupTimeout     = 60 * time.Second
)

const unavailable = "unavailable"

// Options configures one run.
type Options struct {
	Plan          *planner.Plan
	OutDir        string
	Runtime       Runtime
	Benchmark     func(context.Context, benchmark.Config) ([]benchmark.Attempt, error)
	Logf          func(format string, args ...any)
	EngineVersion string
	EngineCommit  string
	// EngineSource identifies the source of a packaged executable.
	EngineSource string
	// AssetsDigest identifies the reference service source being built.
	AssetsDigest string
	// DisableMonitoring turns off resource observation, to assess its overhead.
	DisableMonitoring bool
	// KeepAttempts stores every request's timing as a diagnostic.
	KeepAttempts bool
}

// Outcome is a finished run. Err explains a failed or cancelled result.
type Outcome struct {
	Dir    string
	Result *report.Result
	Err    error
}

type run struct {
	Options
	meta        Metadata
	project     Project
	result      *report.Result
	provisioned bool // set before the first resource-creating call
	release     func()
}

// Run executes the experiment. It returns an error, with no side effects in
// Docker, if the run could not begin; afterwards every ending, including
// cancellation, yields an Outcome with a stored result.
func Run(ctx context.Context, o Options) (*Outcome, error) {
	var attempts []benchmark.Attempt
	r, runErr, err := o.lifecycle(ctx, func(ctx context.Context, r *run, s stack) (err error) {
		attempts, err = r.measure(ctx, s)
		return err
	})
	if err != nil {
		return nil, err
	}
	defer r.release()
	if runErr == nil {
		w := o.Plan.Experiment.Workload
		r.result.Complete(benchmark.Aggregate(attempts, seconds(w.WarmupSeconds), seconds(w.DurationSeconds)))
	}
	if err := r.result.Save(filepath.Join(r.project.Dir, ResultFile)); err != nil {
		return nil, errors.Join(runErr, fmt.Errorf("save result: %w", err))
	}
	return &Outcome{Dir: filepath.Join(o.OutDir, r.meta.RunID), Result: r.result, Err: runErr}, nil
}

// stack is a provisioned, verified architecture.
type stack struct {
	url        string
	containers []Container
}

// lifecycle provisions an isolated stack, runs work on it and always cleans up.
// The returned error means the run never began. Otherwise the caller must
// release the run after storing its outcome; runErr explains a failed or
// cancelled one, which the result's status already reflects.
func (o Options) lifecycle(ctx context.Context, work func(context.Context, *run, stack) error) (r *run, runErr, err error) {
	o.Logf("preflight: checking Docker")
	pctx, cancel := context.WithTimeout(ctx, PreflightTimeout)
	defer cancel()
	host, err := o.Runtime.Preflight(pctx)
	if err != nil {
		return nil, nil, err
	}
	if err := checkCapacity(o.Plan, host); err != nil {
		return nil, nil, err
	}
	r, err = o.begin(host)
	if err != nil {
		return nil, nil, err
	}

	s, runErr := r.provision(ctx)
	if runErr == nil {
		runErr = work(ctx, r, s)
	}
	cancelled := runErr != nil && ctx.Err() != nil

	// From here on, work proceeds even if the user cancelled.
	cleanupCtx := context.WithoutCancel(ctx)
	if r.provisioned {
		r.diagnose(cleanupCtx)
		o.Logf("cleanup: removing this run's resources (please wait)")
		if err := r.cleanup(cleanupCtx); err != nil {
			r.result.CleanupStatus = report.CleanupFailed
			r.result.Warnings = append(r.result.Warnings, "cleanup failed; resources may remain")
			runErr = errors.Join(runErr, fmt.Errorf("cleanup: %w", err))
			cancelled = false // the contract makes a cleanup failure a failed execution
		} else {
			r.result.CleanupStatus = report.CleanupSucceeded
		}
	}

	if cancelled {
		r.result.Status = report.StatusCancelled
	}
	if runErr != nil {
		r.writeDiagnostic("error.txt", []byte(runErr.Error()+"\n"))
	}
	return r, runErr, nil
}

// begin creates the unique run directory and its recovery metadata.
func (o Options) begin(host Host) (*run, error) {
	meta := newMetadata(time.Now(), host.DaemonID)
	out, err := filepath.Abs(o.OutDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	dir := filepath.Join(out, meta.RunID)
	if err := os.Mkdir(dir, 0o755); err != nil { // Mkdir never reuses a directory
		return nil, err
	}
	// Hold the lock before recovery metadata exists, so "cleanup" can never see
	// an unlocked active run.
	release, err := acquireLock(dir)
	if err != nil {
		return nil, err
	}
	r := &run{
		release: release,
		Options: o, meta: meta,
		project: Project{Name: meta.Project, Dir: dir, File: filepath.Join(dir, ComposeFile)},
		result:  report.NewMeasured(meta.RunID, o.EngineVersion, o.Plan.Experiment),
	}
	r.result.Provenance.Environment = r.environment(host)
	if host.RunningContainers > 0 {
		r.result.Warnings = append(r.result.Warnings,
			fmt.Sprintf("%d unrelated container(s) were running and may have affected the measurement", host.RunningContainers))
	}
	plan, err := json.MarshalIndent(o.Plan, "", "  ")
	if err == nil {
		err = report.WriteFile(filepath.Join(dir, "plan.json"), append(plan, '\n'))
	}
	if err == nil {
		err = meta.save(dir)
	}
	if err != nil {
		release()
		return nil, err
	}
	o.Logf("run directory: %s", filepath.Join(o.OutDir, meta.RunID))
	return r, nil
}

// provision runs every stage before the load: images, start, readiness and
// verification of the containers.
func (r *run) provision(ctx context.Context) (stack, error) {
	var none stack
	env := r.result.Provenance.Environment

	r.Logf("images: building and verifying reference images (first build can take minutes)")
	ictx, cancel := context.WithTimeout(ctx, imageTimeout)
	defer cancel()
	images, err := r.Runtime.PrepareImages(ictx, r.project)
	if err != nil {
		return none, fmt.Errorf("prepare images: %w", err)
	}
	env["images"] = images
	file, err := compose.Compile(r.Plan, r.project.Name, images)
	if err != nil {
		return none, fmt.Errorf("compile: %w", err)
	}
	if err := report.WriteFile(r.project.File, file); err != nil {
		return none, fmt.Errorf("store Compose file: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return none, err
	}

	r.Logf("provision: starting %d services and waiting for readiness", len(r.Plan.Services))
	r.provisioned = true
	upCtx, cancel := context.WithTimeout(ctx, provisionTimeout)
	defer cancel()
	if err := r.Runtime.Provision(upCtx, r.project); err != nil {
		return none, fmt.Errorf("provision: %w", err)
	}
	url, err := r.Runtime.Endpoint(upCtx, r.project)
	if err != nil {
		return none, fmt.Errorf("resolve endpoint: %w", err)
	}
	containers, err := r.verify(ctx)
	if err != nil {
		return none, fmt.Errorf("verify services: %w", err)
	}
	env["service_limits"] = serviceLimits(containers)
	return stack{url, containers}, nil
}

func (r *run) startMonitor(ctx context.Context, s stack) *monitor.Monitor {
	return monitor.Start(ctx, monitor.Config{
		Source: r.Runtime, Targets: r.targets(s.containers), BaseURL: s.url, GeneratorCPU: hostinfo.ProcessCPU,
	})
}

// measure runs the workload, up to and including the post-measurement check.
func (r *run) measure(ctx context.Context, s stack) ([]benchmark.Attempt, error) {
	w := r.Plan.Experiment.Workload
	var mon *monitor.Monitor
	if !r.DisableMonitoring {
		mon = r.startMonitor(ctx, s)
		defer mon.Stop()
	}
	attempts, err := r.Benchmark(ctx, benchmark.Config{
		BaseURL: s.url, Users: w.VirtualUsers, Seed: w.Seed,
		ProductCount: r.Plan.Experiment.Dataset.ProductCount,
		ThinkTime:    time.Duration(w.ThinkTimeMS) * time.Millisecond,
		Timeout:      time.Duration(w.RequestTimeoutMS) * time.Millisecond,
		Warmup:       seconds(w.WarmupSeconds),
		Duration:     seconds(w.DurationSeconds),
		MaxAttempts:  planner.MaxRequestAttempts,
		OnPhase: func(phase string) {
			switch phase {
			case "warmup":
				r.Logf("warmup: %d users for %d s", w.VirtualUsers, w.WarmupSeconds)
			case "measure":
				if mon != nil {
					mon.Begin()
				}
				r.Logf("measure: %d users for %d s", w.VirtualUsers, w.DurationSeconds)
			default:
				if mon != nil {
					mon.End()
				}
				r.Logf("%s: waiting for outstanding requests", phase)
			}
		},
	})
	if err != nil {
		return nil, fmt.Errorf("benchmark: %w", err)
	}
	r.saveMeasurement(attempts)
	var observed *monitor.Report
	if mon != nil {
		observed = mon.Finish()
		if data, err := json.Marshal(map[string]any{"summary": observed, "raw": mon.Raw()}); err == nil {
			r.writeDiagnostic("observations.json", append(data, '\n'))
		}
	}
	if r.KeepAttempts {
		r.saveAttempts(attempts)
	}
	if err := r.verifyAfterMeasurement(ctx, s.url); err != nil {
		return nil, fmt.Errorf("services did not survive the measurement: %w", err)
	}
	// Only a valid measurement carries observations in the official result.
	if observed != nil {
		r.result.Components["observability"] = observed
		if len(observed.Missing) > 0 {
			r.warn("some resource observations are missing; see components.observability.missing")
		}
	}
	return attempts, nil
}

func (r *run) targets(containers []Container) []monitor.Target {
	var out []monitor.Target
	for _, s := range r.Plan.Services {
		for _, c := range containers {
			if c.Service == s.Name {
				out = append(out, monitor.Target{Service: s.Name, ID: c.ID, CPUMillicores: s.CPUMillicores, MemoryMiB: s.MemoryMiB})
			}
		}
	}
	return out
}

func (r *run) warn(message string) { r.result.Warnings = append(r.result.Warnings, message) }

// recoveryWindow is how long services may take to answer again after the load
// ends. Variables only so tests need not wait.
var (
	recoveryWindow = 10 * time.Second
	recoveryPause  = 500 * time.Millisecond
)

// verifyAfterMeasurement decides whether the declared architecture survived:
//   - a container that stopped, ran out of memory or lost its limits fails the run;
//   - the stack must answer a live end-to-end readiness check. Failures are
//     retried for recoveryWindow, because queued work may still be finishing.
//     Recovery completes the run with a warning; no recovery fails it.
//
// Docker's own health status is only a warning: it is refreshed every 30 s, so
// it can be stale in either direction, while the live check is current.
func (r *run) verifyAfterMeasurement(ctx context.Context, url string) error {
	if _, err := r.verify(ctx); err != nil {
		return err
	}
	failures := 0
	for deadline := time.Now().Add(recoveryWindow); ; failures++ {
		err := r.Runtime.Ready(ctx, url)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("services are running but not healthy %v after the load ended: %w", recoveryWindow, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(recoveryPause):
		}
	}
	if failures > 0 {
		r.warn(fmt.Sprintf("services failed %d readiness check(s) after the measurement, then recovered", failures))
	}
	// Look again: a container may have died while recovering.
	containers, err := r.verify(ctx)
	if err != nil {
		return err
	}
	for _, c := range containers {
		if c.Health == "unhealthy" {
			r.warn(fmt.Sprintf("Docker reported %s as unhealthy, but the live check passed", c.Service))
		}
	}
	return nil
}

func (r *run) verify(ctx context.Context) ([]Container, error) {
	ctx, cancel := context.WithTimeout(ctx, inspectTimeout)
	defer cancel()
	containers, err := r.Runtime.Inspect(ctx, r.project.Name)
	if err != nil {
		return nil, err
	}
	return containers, checkContainers(r.Plan, containers)
}

// saveMeasurement keeps the measurement separately, so it stays available for
// diagnosis if a later step makes the official result a failure.
func (r *run) saveMeasurement(attempts []benchmark.Attempt) {
	w := r.Plan.Experiment.Workload
	c, m := benchmark.Aggregate(attempts, seconds(w.WarmupSeconds), seconds(w.DurationSeconds))
	data, err := json.MarshalIndent(map[string]any{
		"note":                     "Diagnostic only. result.json is the official outcome.",
		"attempts_incl_warmup":     len(attempts),
		"cohort_counts":            c,
		"window_cohort_v1_metrics": m,
	}, "", "  ")
	if err == nil {
		r.writeDiagnostic("measurement.json", append(data, '\n'))
	}
}

// saveAttempts keeps every request, including warmup, for later analysis.
// Rows are grouped by user, in user order; times count from the workload start.
func (r *run) saveAttempts(attempts []benchmark.Attempt) {
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	fmt.Fprintln(z, "start_ns,end_ns,outcome")
	for _, a := range attempts {
		fmt.Fprintf(z, "%d,%d,%s\n", a.Start.Nanoseconds(), a.End.Nanoseconds(), a.Outcome)
	}
	if err := z.Close(); err == nil {
		r.writeDiagnostic("attempts.csv.gz", buf.Bytes())
	}
}

func (r *run) diagnose(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, diagnosticsTimeout)
	defer cancel()
	if logs, err := r.Runtime.Logs(ctx, r.project); err == nil {
		r.writeDiagnostic("services.log", logs)
	} else {
		r.Logf("warning: service logs unavailable: %v", err)
	}
	if containers, err := r.Runtime.Inspect(ctx, r.project.Name); err == nil {
		if data, err := json.MarshalIndent(containers, "", "  "); err == nil {
			r.writeDiagnostic("containers.json", append(data, '\n'))
		}
	}
}

// writeDiagnostic is best effort: diagnostics never change a run's outcome.
func (r *run) writeDiagnostic(name string, data []byte) {
	dir := filepath.Join(r.project.Dir, "diagnostics")
	err := os.MkdirAll(dir, 0o755)
	if err == nil {
		err = report.WriteFile(filepath.Join(dir, name), data)
	}
	if err != nil {
		r.Logf("warning: could not write diagnostic %s: %v", name, err)
	}
}

func (r *run) cleanup(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	downErr := r.Runtime.Down(ctx, r.project)
	if err := removeProject(ctx, r.Runtime, r.project.Name); err != nil {
		return errors.Join(downErr, err)
	}
	// Verified empty: a Down error no longer matters.
	return r.meta.markCleaned(r.project.Dir)
}

func (m Metadata) markCleaned(dir string) error {
	now := time.Now().UTC()
	m.CleanedAt = &now
	return m.save(dir)
}

// settleDelay separates confirmations that nothing remains. An interrupted
// "compose up" can still have a create request in flight inside the engine.
var settleDelay = time.Second

// removeProject removes whatever still carries the exact project label and
// returns nil only after two consecutive empty listings.
func removeProject(ctx context.Context, rt Runtime, project string) error {
	var removeErr error
	for empty := 0; ; {
		left, err := rt.Resources(ctx, project)
		if err != nil {
			return errors.Join(removeErr, fmt.Errorf("list remaining resources: %w", err))
		}
		if len(left) == 0 {
			if empty++; empty == 2 {
				return nil
			}
		} else {
			empty = 0
			removeErr = rt.Remove(ctx, left)
		}
		select {
		case <-ctx.Done():
			return errors.Join(removeErr, fmt.Errorf("resources remain: %v", left))
		case <-time.After(settleDelay):
		}
	}
}

// Cleanup recovers an interrupted run, touching only resources that carry its
// recorded project label on the engine that created them. It refuses a run that
// is still active.
func Cleanup(ctx context.Context, dir string, rt Runtime, logf func(string, ...any)) error {
	meta, err := loadMetadata(dir)
	if err != nil {
		return err
	}
	release, err := acquireLock(dir)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	host, err := rt.Preflight(ctx)
	if err != nil {
		return err
	}
	if host.DaemonID != meta.DaemonID {
		return errors.New("this run was created on a different Docker engine; switch to that Docker context and retry")
	}
	found, err := rt.Resources(ctx, meta.Project)
	if err != nil {
		return err
	}
	logf("project %s: %d resource(s) found", meta.Project, len(found))
	if err := removeProject(ctx, rt, meta.Project); err != nil {
		return err
	}
	if err := os.RemoveAll(Project{Dir: dir}.BuildDir()); err != nil {
		return fmt.Errorf("the Docker resources are gone, but a temporary directory is not: %w", err)
	}
	return meta.markCleaned(dir)
}

// environment records measured provenance. It must never contain host names,
// user names, credentials or absolute paths.
func (r *run) environment(h Host) map[string]any {
	env := map[string]any{
		"generator_location":  "host process via 127.0.0.1",
		"generator_clock":     clock.Source,
		"host_os":             runtime.GOOS,
		"host_arch":           runtime.GOARCH,
		"host_logical_cpus":   runtime.NumCPU(),
		"host_memory_bytes":   any(unavailable),
		"go_version":          runtime.Version(),
		"engine_commit":       r.EngineCommit,
		"engine_source":       cmp.Or(r.EngineSource, unavailable),
		"reference_assets":    "sha256:" + r.AssetsDigest,
		"docker_server":       h.ServerVersion,
		"docker_compose":      h.ComposeVersion,
		"docker_platform":     h.OperatingSystem,
		"docker_kernel":       h.KernelVersion,
		"docker_arch":         h.Architecture,
		"docker_cpus":         h.CPUs,
		"docker_memory_bytes": h.MemoryBytes,
		"other_containers":    h.RunningContainers,
		"started_at":          r.meta.CreatedAt.Format(time.RFC3339),
		"images":              any(unavailable),
		"service_limits":      any(unavailable),
		"resource_monitoring": !r.DisableMonitoring,
	}
	if bytes, ok := hostinfo.MemoryBytes(); ok {
		env["host_memory_bytes"] = bytes
	}
	return env
}

func serviceLimits(containers []Container) []map[string]any {
	out := make([]map[string]any, 0, len(containers))
	for _, c := range containers {
		out = append(out, map[string]any{
			"service": c.Service, "cpu_millicores": c.NanoCPUs / 1_000_000,
			"memory_mib": c.Memory >> 20, "image_id": c.ImageID,
		})
	}
	slices.SortFunc(out, func(a, b map[string]any) int {
		return strings.Compare(a["service"].(string), b["service"].(string))
	})
	return out
}

func seconds(n int) time.Duration { return time.Duration(n) * time.Second }
