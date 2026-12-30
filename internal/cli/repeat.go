package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/duc256/infraforge/internal/assets"
	"github.com/duc256/infraforge/internal/monitor"
	"github.com/duc256/infraforge/internal/orchestrator"
	"github.com/duc256/infraforge/internal/planner"
	"github.com/duc256/infraforge/internal/report"
	"github.com/duc256/infraforge/internal/series"
)

// runFlags are shared by "run" and "repeat".
type runFlags struct {
	out, source string
	noMonitor   bool
	attempts    bool
}

func (f *runFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.out, "out", "runs", "")
	fs.StringVar(&f.source, "source", "", "")
	fs.BoolVar(&f.noMonitor, "no-monitor", false, "")
	fs.BoolVar(&f.attempts, "keep-attempts", false, "")
}

func (a app) logf(format string, args ...any) { fmt.Fprintf(a.stdout, format+"\n", args...) }

// execute performs one isolated run with its own runtime and credentials.
func (a app) execute(ctx context.Context, p *planner.Plan, f runFlags, src *assets.Source, out string) (*orchestrator.Outcome, error) {
	rt, err := a.newRuntime(src)
	if err != nil {
		return nil, err
	}
	return orchestrator.Run(ctx, orchestrator.Options{
		Plan: p, OutDir: out, Runtime: rt, Benchmark: a.bench, Logf: a.logf,
		EngineVersion: Version, EngineCommit: commit(), EngineSource: packagedSource(), AssetsDigest: src.Digest(), DisableMonitoring: f.noMonitor, KeepAttempts: f.attempts,
	})
}

func (a app) repeat(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("repeat", flag.ContinueOnError)
	var f runFlags
	f.register(fs)
	count := fs.Int("count", series.DefaultCount, "")
	pos, err := a.parse(fs, args, "<experiment.json>")
	if err != nil {
		return a.usageError(err)
	}
	if *count < series.MinCount || *count > series.MaxCount {
		return a.fail(ExitUsage, fmt.Errorf("--count must be between %d and %d", series.MinCount, series.MaxCount))
	}
	p, err := loadPlan(pos[0])
	if err != nil {
		return a.fail(ExitUsage, err)
	}
	src, err := loadSource(f.source)
	if err != nil {
		return a.fail(ExitUsage, err)
	}
	s, seriesDir, err := series.Execute(ctx, series.Options{
		Experiment: p.Experiment, Count: *count, OutDir: f.out, Logf: a.logf,
		RunOnce: func(ctx context.Context, out string) (*orchestrator.Outcome, error) {
			o, err := a.execute(ctx, p, f, src, out)
			if err == nil {
				a.summarize(o)
				if o.Result.CleanupStatus == report.CleanupFailed {
					a.recoveryHint(o.Dir)
				}
			}
			return o, err
		},
	})
	if s == nil {
		return a.fail(ExitFailure, err)
	}
	a.printSeries(s, seriesDir)
	switch {
	case ctx.Err() != nil:
		return a.fail(ExitCancelled, errors.New("series cancelled; its summary covers only the completed repetitions"))
	case err != nil:
		return a.fail(ExitFailure, err)
	case s.Completed < s.Requested:
		return a.fail(ExitFailure, fmt.Errorf("%d of %d repetitions did not complete", s.Requested-s.Completed, s.Requested))
	}
	return ExitOK
}

func (a app) printSeries(s *series.Series, dir string) {
	fmt.Fprintf(a.stdout, "\n=== series of %q: %d of %d repetitions completed ===\n\n", s.Experiment.Name, s.Completed, s.Requested)
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RUN\tSTATUS\tCRITERIA\tREQ/S\tP50 MS\tP95 MS\tP99 MS\tFAILED %")
	for _, r := range s.Runs {
		fmt.Fprintf(tw, "%d\t%s\t%s", r.Repetition, r.Status, r.Evaluation)
		if m := r.Metrics; m != nil {
			fmt.Fprintf(tw, "\t%s\t%s\t%s\t%s\t%s", cell(&m.ThroughputRPS), cell(m.P50LatencyMS), cell(m.P95LatencyMS), cell(m.P99LatencyMS), cell(m.ErrorRatePercent))
		} else {
			fmt.Fprint(tw, "\t-\t-\t-\t-\t-")
		}
		fmt.Fprintln(tw)
	}
	tw.Flush()
	fmt.Fprintln(a.stdout, "\nAcross completed runs:")
	fmt.Fprintln(tw, "METRIC\tN\tMEDIAN\tMIN\tMAX\tSTDDEV")
	for _, name := range slices.Sorted(maps.Keys(s.Summary)) {
		v := s.Summary[name]
		fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\t%s\n", name, v.N, cell(v.Median), cell(v.Min), cell(v.Max), cell(v.StdDev))
	}
	tw.Flush()
	fmt.Fprintln(a.stdout, "\nLatency rows summarize each run's own percentile; they are not pooled percentiles.")
	fmt.Fprintf(a.stdout, "Series: %s\n", filepath.Join(dir, series.File))
}

func cell(v *float64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%.2f", *v)
}

// printResources shows the observations of one completed run.
func (a app) printResources(r *report.Result) {
	o, ok := r.Components["observability"].(*monitor.Report)
	if !ok {
		return
	}
	fmt.Fprintf(a.stdout, "\nResources during the window (sampled every %g s; maxima are sampled values):\n", o.SampleIntervalS)
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  SERVICE\tCPU OF QUOTA\tMAX\tTHROTTLED\tMAX MEMORY\tREQUEST SHARE\tDB WAIT\tDB QUERY")
	for _, name := range slices.Sorted(maps.Keys(o.Services)) {
		s := o.Services[name]
		row := []string{"-", "-", "-", "-", "-", "-", "-"}
		if s.CPU != nil {
			row[0], row[1] = format(&s.CPU.MeanQuotaPercent, "%"), format(s.CPU.MaxIntervalQuotaPercent, "%")
		}
		if s.Throttling != nil {
			row[2] = format(s.Throttling.ThrottledPercent, "% of periods")
		}
		if s.Memory != nil {
			row[3] = fmt.Sprintf("%.0f of %d MiB", s.Memory.MaxSampledMiB, s.Memory.LimitMiB)
		}
		if s.Requests != nil {
			row[4] = format(s.Requests.SharePercent, "%")
		}
		if s.Database != nil {
			row[5], row[6] = format(s.Database.Acquire.MeanMS, "ms mean"), format(s.Database.Query.MeanMS, "ms mean")
		}
		fmt.Fprintf(tw, "  %s\t%s\n", name, strings.Join(row, "\t"))
	}
	tw.Flush()
	if g := o.Generator.MeanMillicores; g != nil {
		fmt.Fprintf(a.stdout, "  Load generator: %.0fm CPU on the host\n", *g)
	}
}
