package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"text/tabwriter"

	"github.com/duc256/infraforge/internal/compare"
	"github.com/duc256/infraforge/internal/contract"
	"github.com/duc256/infraforge/internal/report"
)

func loadResult(path string) (*report.Result, error) {
	data, err := contract.ReadFile(path)
	if err != nil {
		return nil, fileError(path, err)
	}
	r, err := report.Parse(data)
	if err != nil {
		return nil, fileError(path, err)
	}
	return r, nil
}

func (a app) compare(_ context.Context, args []string) int {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	pos, err := a.parse(fs, args, "<result-a.json>", "<result-b.json>")
	if err != nil {
		return a.usageError(err)
	}
	first, err := loadResult(pos[0])
	if err != nil {
		return a.fail(ExitUsage, err)
	}
	second, err := loadResult(pos[1])
	if err != nil {
		return a.fail(ExitUsage, err)
	}
	c, err := compare.Results(first, second)
	if err != nil {
		return a.fail(ExitUsage, err)
	}
	if *asJSON {
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(c); err != nil {
			return a.fail(ExitFailure, err)
		}
		return ExitOK
	}
	a.printComparison(c)
	return ExitOK
}

var kindTitles = map[compare.Kind]string{
	compare.Identical:    "repeat of an identical configuration",
	compare.Architecture: "architecture comparison (same workload)",
	compare.Workload:     "workload comparison (same architecture)",
	compare.Mixed:        "architecture and workload both differ",
}

func (a app) printComparison(c *compare.Comparison) {
	fmt.Fprintf(a.stdout, "Comparison: %s\n", kindTitles[c.Kind])
	for _, s := range []struct {
		label string
		side  compare.Side
	}{{"A", c.A}, {"B", c.B}} {
		fmt.Fprintf(a.stdout, "  %s  %s  %q  %d requests, %d failed, criteria %s\n",
			s.label, s.side.ResultID, s.side.Name, s.side.Attempted, s.side.Failed, s.side.Evaluation)
	}
	a.printDifferences("Configuration differences", c.Differences)

	fmt.Fprintln(a.stdout, "\nMeasured (change is B relative to A):")
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  METRIC\tA\tB\tCHANGE\tRELATIVE")
	names := map[string]string{
		"successful_throughput_rps": "Throughput", "p50_latency_ms": "Latency p50", "p95_latency_ms": "Latency p95",
		"p99_latency_ms": "Latency p99", "error_rate_percent": "Failure rate",
	}
	for _, m := range c.Metrics {
		change, relative := "undefined", "undefined"
		if m.Absolute != nil {
			change = fmt.Sprintf("%+.2f %s", *m.Absolute, m.Unit)
		}
		if m.RelativePercent != nil {
			relative = fmt.Sprintf("%+.1f %%", *m.RelativePercent)
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", names[m.Name], format(m.A, m.Unit), format(m.B, m.Unit), change, relative)
	}
	tw.Flush()
	a.printDifferences("Environment differences", c.Environment)
	fmt.Fprintln(a.stdout, "\nLimitations:")
	for _, l := range c.Limitations {
		fmt.Fprintf(a.stdout, "  - %s\n", l)
	}
}

func (a app) printDifferences(title string, ds []compare.Difference) {
	if len(ds) == 0 {
		fmt.Fprintf(a.stdout, "\n%s: none\n", title)
		return
	}
	fmt.Fprintf(a.stdout, "\n%s:\n", title)
	for _, d := range ds {
		fmt.Fprintf(a.stdout, "  %s: %s -> %s\n", d.Field, show(d.A), show(d.B))
	}
}

// show renders a value as JSON, which also escapes control characters.
func show(v any) string {
	if v == nil {
		return "(absent)"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "?"
	}
	return string(b)
}
