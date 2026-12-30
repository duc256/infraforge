// Package cli implements the infraforge command line.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/duc256/infraforge"
	"github.com/duc256/infraforge/internal/assets"
	"github.com/duc256/infraforge/internal/benchmark"
	"github.com/duc256/infraforge/internal/docker"
	"github.com/duc256/infraforge/internal/experiment"
	"github.com/duc256/infraforge/internal/orchestrator"
	"github.com/duc256/infraforge/internal/planner"
	"github.com/duc256/infraforge/internal/report"
)

// Version is the engine version recorded in results. A "-dev" version is not
// released.
const Version = "1.0.0"

// sourceDigest identifies the source a packaged executable was built from. Only
// tools/package sets it, at link time; other builds carry a commit instead.
var sourceDigest string

// Exit codes. An unmet SLO is still a successful execution.
const (
	ExitOK        = 0
	ExitFailure   = 1
	ExitUsage     = 2
	ExitCancelled = 130
)

type app struct {
	stdout, stderr io.Writer
	newRuntime     func(*assets.Source) (orchestrator.Runtime, error)
	bench          func(context.Context, benchmark.Config) ([]benchmark.Attempt, error)
	doctorTimeout  time.Duration
}

// Main runs the CLI and returns the process exit code.
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	a := app{
		stdout: stdout, stderr: stderr, bench: benchmark.Run, doctorTimeout: orchestrator.PreflightTimeout,
		newRuntime: func(s *assets.Source) (orchestrator.Runtime, error) { return docker.New(s) },
	}
	return a.main(ctx, args)
}

func (a app) main(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.stderr, usage)
		return ExitUsage
	}
	switch args[0] {
	case "help", "--help", "-h", "/?":
		if len(args) == 1 {
			fmt.Fprint(a.stdout, usage)
			return ExitOK
		}
		text, ok := commandHelp[args[1]]
		if !ok {
			return a.fail(ExitUsage, fmt.Errorf("unknown command %q; run \"infraforge help\"", args[1]))
		}
		fmt.Fprint(a.stdout, text)
		return ExitOK
	case "version", "--version":
		return a.version()
	}
	commands := map[string]func(context.Context, []string) int{
		"doctor": a.doctor, "validate": a.validate, "plan": a.plan, "run": a.run, "cleanup": a.cleanup,
		"repeat": a.repeat, "compare": a.compare, "observe-idle": a.observeIdle,
	}
	cmd, ok := commands[args[0]]
	if !ok {
		return a.fail(ExitUsage, fmt.Errorf("unknown command %q; run \"infraforge help\"", args[0]))
	}
	return cmd(ctx, args[1:])
}

func (a app) fail(code int, err error) int {
	fmt.Fprintf(a.stderr, "error: %s\n", strings.ReplaceAll(err.Error(), "\n", "\n  "))
	return code
}

// errHelp signals that usage was already printed on request.
var errHelp = errors.New("help requested")

// parse accepts flags before or after positional arguments.
func (a app) parse(fs *flag.FlagSet, args []string, positional ...string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var got []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(a.stdout, commandHelp[fs.Name()])
				return nil, errHelp
			}
			return nil, fmt.Errorf("%w; run \"infraforge help %s\"", err, fs.Name())
		}
		if fs.NArg() == 0 {
			break
		}
		got, args = append(got, fs.Arg(0)), fs.Args()[1:]
	}
	if len(got) != len(positional) {
		return nil, fmt.Errorf("%s expects %d argument(s) %s, got %d; run \"infraforge help %s\"",
			fs.Name(), len(positional), strings.Join(positional, " "), len(got), fs.Name())
	}
	return got, nil
}

func (a app) usageError(err error) int {
	if errors.Is(err, errHelp) {
		return ExitOK
	}
	return a.fail(ExitUsage, err)
}

// fileError names the file once; errors from opening it already do.
func fileError(path string, err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s: %w", path, pe.Err)
	}
	return fmt.Errorf("%s: %w", path, err)
}

func loadPlan(path string) (*planner.Plan, error) {
	e, err := experiment.Load(path)
	if err != nil {
		return nil, fileError(path, err)
	}
	p, err := planner.Build(e)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

func (a app) validate(_ context.Context, args []string) int {
	pos, err := a.parse(flag.NewFlagSet("validate", flag.ContinueOnError), args, "<experiment.json>")
	if err != nil {
		return a.usageError(err)
	}
	p, err := loadPlan(pos[0])
	if err != nil {
		return a.fail(ExitUsage, err)
	}
	fmt.Fprintf(a.stdout, "valid: %q matches contract %s and the local host policy\n", p.Experiment.Name, p.Experiment.SchemaVersion)
	return ExitOK
}

func (a app) plan(_ context.Context, args []string) int {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	pos, err := a.parse(fs, args, "<experiment.json>")
	if err != nil {
		return a.usageError(err)
	}
	p, err := loadPlan(pos[0])
	if err != nil {
		return a.fail(ExitUsage, err)
	}
	if *asJSON {
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(p); err != nil {
			return a.fail(ExitFailure, err)
		}
		return ExitOK
	}
	w := p.Experiment.Workload
	fmt.Fprintf(a.stdout, "Plan for %q (nothing has been started)\n\n", p.Experiment.Name)
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVICE\tROLE\tCPU\tMEMORY\tDB POOL\tDEPENDS ON\tHOST ACCESS")
	for _, s := range p.Services {
		pool, deps, access := "-", "-", "none"
		if s.DBPoolSize > 0 {
			pool = fmt.Sprint(s.DBPoolSize)
		}
		if len(s.DependsOn) > 0 {
			deps = strings.Join(s.DependsOn, ",")
		}
		if s.PublishedLocally {
			access = "127.0.0.1, dynamic port"
		}
		fmt.Fprintf(tw, "%s\t%s\t%dm\t%d MiB\t%s\t%s\t%s\n", s.Name, s.Role, s.CPUMillicores, s.MemoryMiB, pool, deps, access)
	}
	tw.Flush()
	db := p.Experiment.Architecture.Database
	fmt.Fprintf(a.stdout, "\nTotals:   %d services, %dm CPU, %d MiB memory, %d of %d usable database connections\n",
		p.Totals.Services, p.Totals.CPUMillicores, p.Totals.MemoryMiB, p.Totals.DBPoolSlots, db.MaxConnections-experiment.ReservedConnections)
	fmt.Fprintf(a.stdout, "Dataset:  %d products, seed %d\n", p.Experiment.Dataset.ProductCount, p.Experiment.Dataset.Seed)
	fmt.Fprintf(a.stdout, "Workload: %d users, %d ms think time, %d ms timeout, %d s warmup + %d s measured, seed %d\n",
		w.VirtualUsers, w.ThinkTimeMS, w.RequestTimeoutMS, w.WarmupSeconds, w.DurationSeconds, w.Seed)
	return ExitOK
}

func (a app) doctor(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	source := fs.String("source", "", "")
	if _, err := a.parse(fs, args); err != nil {
		return a.usageError(err)
	}
	code := ExitOK
	fmt.Fprintf(a.stdout, "[ok]   infraforge %s, %s, %s/%s\n", Version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	src, err := loadSource(*source)
	switch {
	case err != nil:
		fmt.Fprintf(a.stdout, "[FAIL] %v\n", err)
		code = ExitFailure
	case *source == "":
		fmt.Fprintf(a.stdout, "[ok]   reference services %.12s, included in this executable\n", src.Digest())
	default:
		fmt.Fprintf(a.stdout, "[ok]   reference services %.12s, from --source\n", src.Digest())
	}
	rt, err := a.newRuntime(src)
	if err != nil {
		return a.fail(ExitFailure, err)
	}
	limited, cancel := context.WithTimeout(ctx, a.doctorTimeout)
	defer cancel()
	h, err := rt.Preflight(limited)
	if err != nil {
		if ctx.Err() != nil {
			return a.fail(ExitCancelled, errors.New("cancelled"))
		}
		if limited.Err() != nil {
			err = fmt.Errorf("no answer within %v; restart Docker and retry", a.doctorTimeout)
		}
		fmt.Fprintf(a.stdout, "[FAIL] docker: %v\n", err)
		return ExitFailure
	}
	fmt.Fprintf(a.stdout, "[ok]   Docker %s (%s, Linux containers, %s)\n", h.ServerVersion, h.OperatingSystem, h.Architecture)
	fmt.Fprintf(a.stdout, "[ok]   Docker Compose %s\n", h.ComposeVersion)
	fmt.Fprintf(a.stdout, "[info] Docker capacity: %d CPUs, %d MiB memory; host policy allows %dm CPU and %d MiB per experiment\n",
		h.CPUs, h.MemoryBytes>>20, planner.MaxTotalCPUMillicores, planner.MaxTotalMemoryMiB)
	if h.RunningContainers > 0 {
		fmt.Fprintf(a.stdout, "[warn] %d other container(s) running; they can disturb measurements\n", h.RunningContainers)
	}
	return code
}

func (a app) run(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var f runFlags
	f.register(fs)
	pos, err := a.parse(fs, args, "<experiment.json>")
	if err != nil {
		return a.usageError(err)
	}
	p, err := loadPlan(pos[0])
	if err != nil {
		return a.fail(ExitUsage, err)
	}
	src, err := loadSource(f.source)
	if err != nil {
		return a.fail(ExitUsage, err)
	}
	outcome, err := a.execute(ctx, p, f, src, f.out)
	if err != nil {
		if ctx.Err() != nil {
			return a.fail(ExitCancelled, errors.New("cancelled before any resources were created"))
		}
		return a.fail(ExitFailure, err)
	}
	a.summarize(outcome)
	switch outcome.Result.Status {
	case report.StatusCompleted:
		return ExitOK
	case report.StatusCancelled:
		return a.fail(ExitCancelled, errors.New("run cancelled; no metrics were reported"))
	}
	code := a.fail(ExitFailure, outcome.Err)
	if outcome.Result.CleanupStatus == report.CleanupFailed {
		a.recoveryHint(outcome.Dir)
	}
	return code
}

func (a app) version() int {
	state := ""
	if strings.HasSuffix(Version, "-dev") {
		state = " (unreleased development build)"
	}
	fmt.Fprintf(a.stdout, "infraforge %s%s\n", Version, state)
	fmt.Fprintf(a.stdout, "  platform            %s/%s, %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	if sourceDigest != "" {
		fmt.Fprintf(a.stdout, "  built from source   %s\n", packagedSource())
	} else {
		fmt.Fprintf(a.stdout, "  source commit       %s\n", commit())
	}
	src, err := loadSource("")
	if err != nil {
		return a.fail(ExitFailure, err)
	}
	fmt.Fprintf(a.stdout, "  reference services  %s, source sha256:%s\n", report.ReferenceVersion, src.Digest())
	return ExitOK
}

func (a app) recoveryHint(dir string) {
	fmt.Fprintf(a.stderr, "Resources of this run may still exist. When Docker works again, remove them with:\n  infraforge cleanup \"%s\"\n", dir)
}

// outcomeText says which of the possible endings a run had. An unmet success
// criterion is a finding about the architecture, not a failed execution.
func outcomeText(r *report.Result) string {
	switch {
	case r.CleanupStatus == report.CleanupFailed:
		return "FAILED EXECUTION: cleanup failed, resources may remain"
	case r.Status == report.StatusCancelled:
		return "CANCELLED: no metrics were reported"
	case r.Status != report.StatusCompleted:
		return "FAILED EXECUTION: no metrics were reported"
	case r.Evaluation == report.EvaluationPass:
		return "COMPLETED: success criteria met"
	}
	return "COMPLETED: success criteria NOT met (the measurement itself is valid)"
}

func (a app) summarize(o *orchestrator.Outcome) {
	r := o.Result
	fmt.Fprintf(a.stdout, "\nStatus:   %s\nCleanup:  %s\n", r.Status, r.CleanupStatus)
	if r.Status == report.StatusCompleted {
		c, m, sc := r.Counts, r.Metrics, r.Experiment.SuccessCriteria
		fmt.Fprintf(a.stdout, "\nMeasured over %d s:\n", r.ObservationSeconds)
		fmt.Fprintf(a.stdout, "  Throughput  %.2f successful requests/s (required >= %g)\n", m.ThroughputRPS, sc.MinThroughputRPS)
		fmt.Fprintf(a.stdout, "  Latency     p50 %s, p95 %s, p99 %s (required p95 <= %g ms)\n",
			format(m.P50LatencyMS, "ms"), format(m.P95LatencyMS, "ms"), format(m.P99LatencyMS, "ms"), sc.MaxP95LatencyMS)
		fmt.Fprintf(a.stdout, "  Errors      %s (required <= %g %%)\n", format(m.ErrorRatePercent, "%"), sc.MaxErrorRatePercent)
		fmt.Fprintf(a.stdout, "  Requests    %d attempted, %d successful, %d failed (%d timeouts)\n", c.Attempted, c.Successful, c.Failed, c.Timeouts)
		a.printResources(r)
		fmt.Fprintf(a.stdout, "\nSuccess criteria: %s\n", strings.ToUpper(r.Evaluation))
	}
	for _, w := range r.Warnings {
		fmt.Fprintf(a.stdout, "Warning: %s\n", w)
	}
	fmt.Fprintf(a.stdout, "Result:  %s\nOutcome: %s\n", filepath.Join(o.Dir, orchestrator.ResultFile), outcomeText(r))
}

func format(v *float64, unit string) string {
	if v == nil {
		return "undefined"
	}
	return fmt.Sprintf("%.2f %s", *v, unit)
}

func (a app) cleanup(ctx context.Context, args []string) int {
	pos, err := a.parse(flag.NewFlagSet("cleanup", flag.ContinueOnError), args, "<run-dir>")
	if err != nil {
		return a.usageError(err)
	}
	rt, err := a.newRuntime(nil)
	if err != nil {
		return a.fail(ExitFailure, err)
	}
	if err := orchestrator.Cleanup(ctx, pos[0], rt, a.logf); err != nil {
		if ctx.Err() != nil {
			return a.fail(ExitCancelled, err)
		}
		return a.fail(ExitFailure, err)
	}
	fmt.Fprintln(a.stdout, "clean: no resources of this run remain")
	return ExitOK
}

// loadSource reads the reference service source: the copy in this executable, or
// a checkout if a developer asks for one.
func loadSource(checkout string) (*assets.Source, error) {
	if checkout == "" {
		return assets.Load(infraforge.Reference)
	}
	s, err := assets.Load(os.DirFS(checkout))
	if err != nil {
		return nil, fmt.Errorf("--source %s is not an InfraForge checkout: %w", checkout, err)
	}
	return s, nil
}

// packagedSource returns the packaged source's identity, if this is a packaged build.
func packagedSource() string {
	if sourceDigest == "" {
		return "unavailable"
	}
	return "sha256:" + sourceDigest
}

// commit returns the VCS revision stamped into the binary, if any.
func commit() string {
	revision, dirty := "unavailable", false
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				revision = s.Value
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
	}
	if dirty && revision != "unavailable" {
		revision += "-dirty"
	}
	return revision
}
