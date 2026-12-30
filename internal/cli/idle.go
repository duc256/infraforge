package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/duc256/infraforge/internal/orchestrator"
	"github.com/duc256/infraforge/internal/report"
)

func (a app) observeIdle(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("observe-idle", flag.ContinueOnError)
	out, source := fs.String("out", "runs", ""), fs.String("source", "", "")
	settle, duration := fs.Int("settle", 10, ""), fs.Int("duration", 30, "")
	pos, err := a.parse(fs, args, "<experiment.json>")
	if err != nil {
		return a.usageError(err)
	}
	s, d := time.Duration(*settle)*time.Second, time.Duration(*duration)*time.Second
	if *settle < 0 || *settle > int(orchestrator.MaxIdleSettle.Seconds()) ||
		*duration < int(orchestrator.MinIdleDuration.Seconds()) || *duration > int(orchestrator.MaxIdleDuration.Seconds()) {
		return a.fail(ExitUsage, fmt.Errorf("--settle must be 0 to %g and --duration %g to %g seconds",
			orchestrator.MaxIdleSettle.Seconds(), orchestrator.MinIdleDuration.Seconds(), orchestrator.MaxIdleDuration.Seconds()))
	}
	p, err := loadPlan(pos[0])
	if err != nil {
		return a.fail(ExitUsage, err)
	}
	src, err := loadSource(*source)
	if err != nil {
		return a.fail(ExitUsage, err)
	}
	rt, err := a.newRuntime(src)
	if err != nil {
		return a.fail(ExitFailure, err)
	}
	o, err := orchestrator.ObserveIdle(ctx, orchestrator.Options{
		Plan: p, OutDir: *out, Runtime: rt, Logf: a.logf, EngineVersion: Version, EngineCommit: commit(), EngineSource: packagedSource(), AssetsDigest: src.Digest(),
	}, s, d)
	if err != nil {
		if ctx.Err() != nil {
			return a.fail(ExitCancelled, errors.New("cancelled before any resources were created"))
		}
		return a.fail(ExitFailure, err)
	}
	a.summarizeIdle(o)
	switch o.Idle.Status {
	case report.StatusCompleted:
		return ExitOK
	case report.StatusCancelled:
		return a.fail(ExitCancelled, errors.New("idle observation cancelled"))
	}
	code := a.fail(ExitFailure, o.Err)
	if o.Idle.CleanupStatus == report.CleanupFailed {
		a.recoveryHint(o.Dir)
	}
	return code
}

func (a app) summarizeIdle(o *orchestrator.IdleOutcome) {
	fmt.Fprintf(a.stdout, "\nIdle diagnostic (not a measured experiment)\nStatus:   %s\nCleanup:  %s\n", o.Idle.Status, o.Idle.CleanupStatus)
	if obs := o.Idle.Observations; obs != nil {
		fmt.Fprintln(a.stdout)
		tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  SERVICE\tCPU SECONDS\tOBSERVED\tMEAN CPU\tMAX MEMORY")
		for _, name := range slices.Sorted(maps.Keys(obs.Services)) {
			row := []any{name, "-", "-", "-", "-"}
			if c := obs.Services[name].CPU; c != nil {
				row[1], row[2], row[3] = fmt.Sprintf("%.4f", c.CPUSeconds), fmt.Sprintf("%.2f s", c.ObservedSeconds), fmt.Sprintf("%.2fm", c.MeanMillicores)
			}
			if m := obs.Services[name].Memory; m != nil {
				row[4] = fmt.Sprintf("%.0f of %d MiB", m.MaxSampledMiB, m.LimitMiB)
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", row...)
		}
		tw.Flush()
	}
	for _, w := range o.Idle.Warnings {
		fmt.Fprintf(a.stdout, "Warning: %s\n", w)
	}
	fmt.Fprintf(a.stdout, "Diagnostic: %s\n", filepath.Join(o.Dir, orchestrator.IdleFile))
}
