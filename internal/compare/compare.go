// Package compare contrasts two completed measured results.
package compare

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/duc256/infraforge/internal/planner"
	"github.com/duc256/infraforge/internal/report"
)

// Kind says what a comparison can be about.
type Kind string

const (
	Identical    Kind = "identical_configuration"
	Architecture Kind = "architecture"
	Workload     Kind = "workload"
	Mixed        Kind = "architecture_and_workload"
)

type Comparison struct {
	Format      string       `json:"format"`
	Kind        Kind         `json:"kind"`
	A           Side         `json:"a"`
	B           Side         `json:"b"`
	Differences []Difference `json:"configuration_differences"`
	Metrics     []Metric     `json:"metrics"`
	Environment []Difference `json:"environment_differences"`
	Limitations []string     `json:"limitations"`
}

type Side struct {
	ResultID   string `json:"result_id"`
	Name       string `json:"name"`
	Evaluation string `json:"evaluation"`
	Attempted  int    `json:"attempted"`
	Failed     int    `json:"failed"`
}

// Difference holds a field's two values; a missing field is null.
type Difference struct {
	Field string `json:"field"`
	A     any    `json:"a"`
	B     any    `json:"b"`
}

// Metric changes are B relative to A. Absolute is null if either value is
// missing; Relative is also null if A is zero.
type Metric struct {
	Name            string   `json:"name"`
	Unit            string   `json:"unit"`
	A               *float64 `json:"a"`
	B               *float64 `json:"b"`
	Absolute        *float64 `json:"absolute_change"`
	RelativePercent *float64 `json:"relative_change_percent"`
}

// checkEvidence rejects anything that is not a finished real measurement.
func checkEvidence(r *report.Result) error {
	switch {
	case r.ResultType != "measured":
		return fmt.Errorf("it is a %s result, not a measurement", r.ResultType)
	case r.Provenance.SyntheticFixture:
		return errors.New("it is a synthetic fixture, not evidence")
	case r.Status != report.StatusCompleted:
		return fmt.Errorf("its status is %q; only completed runs can be compared", r.Status)
	case r.CleanupStatus != report.CleanupSucceeded:
		return fmt.Errorf("its cleanup status is %q", r.CleanupStatus)
	}
	return nil
}

// Results compares b to a.
func Results(a, b *report.Result) (*Comparison, error) {
	for _, s := range []struct {
		label string
		r     *report.Result
	}{{"first", a}, {"second", b}} {
		if err := checkEvidence(s.r); err != nil {
			return nil, fmt.Errorf("the %s report cannot be used: %w", s.label, err)
		}
	}
	if a.ResultID == b.ResultID {
		return nil, errors.New("both reports are the same run")
	}
	if a.Provenance.ReferenceVersion != b.Provenance.ReferenceVersion {
		return nil, fmt.Errorf("the reports measured different reference applications (%s and %s)", a.Provenance.ReferenceVersion, b.Provenance.ReferenceVersion)
	}
	if a.Provenance.MetricPolicy != b.Provenance.MetricPolicy {
		return nil, errors.New("the reports use different metric policies")
	}

	c := &Comparison{Format: "infraforge-comparison-v1", A: side(a), B: side(b), Limitations: []string{}}
	ea, eb := flatten(a.Experiment), flatten(b.Experiment)
	delete(ea, "name") // display names are not experimental inputs
	delete(eb, "name")
	c.Differences = diff(ea, eb)
	var arch, work, criteria bool
	for _, d := range c.Differences {
		switch section, _, _ := strings.Cut(d.Field, "."); section {
		case "architecture":
			arch = true
		case "success_criteria":
			criteria = true
		default:
			work = true
		}
	}
	switch {
	case arch && work:
		c.Kind = Mixed
	case arch:
		c.Kind = Architecture
	case work:
		c.Kind = Workload
	default:
		c.Kind = Identical
	}

	c.Environment = environmentDifferences(a.Provenance, b.Provenance)
	am, bm := a.Metrics, b.Metrics
	c.Metrics = []Metric{
		metric("successful_throughput_rps", "requests/s", &am.ThroughputRPS, &bm.ThroughputRPS),
		metric("p50_latency_ms", "ms", am.P50LatencyMS, bm.P50LatencyMS),
		metric("p95_latency_ms", "ms", am.P95LatencyMS, bm.P95LatencyMS),
		metric("p99_latency_ms", "ms", am.P99LatencyMS, bm.P99LatencyMS),
		metric("error_rate_percent", "%", am.ErrorRatePercent, bm.ErrorRatePercent),
	}

	note := func(when bool, text string) {
		if when {
			c.Limitations = append(c.Limitations, text)
		}
	}
	note(true, "Each side is a single run. A difference may be normal run-to-run variation; no statistical significance is claimed. Use \"infraforge repeat\" to measure variation.")
	note(c.Kind == Identical, "The configurations are identical, so differences show variation, not the effect of a change.")
	note(c.Kind == Mixed, "Architecture and workload both changed, so a difference cannot be attributed to either one.")
	note(c.Kind == Workload, "The workload or dataset changed, so this does not compare architectures.")
	note(criteria, "Success criteria differ, so the pass/fail evaluations are not directly comparable.")
	note(len(c.Environment) > 0, "The environments differ; see environment differences.")
	c.Limitations = append(c.Limitations, limitNotes(a, b)...)
	note(a.Provenance.Environment["resource_monitoring"] != b.Provenance.Environment["resource_monitoring"], "Resource monitoring was not the same in both runs.")
	note(am.P99LatencyMS != nil && a.Counts.Successful < 1000 || bm.P99LatencyMS != nil && b.Counts.Successful < 1000,
		"At least one run has fewer than 1000 successful requests, so its p99 rests on fewer than 10 observations.")
	for _, s := range []struct {
		label string
		r     *report.Result
	}{{"A", a}, {"B", b}} {
		for _, w := range s.r.Warnings {
			c.Limitations = append(c.Limitations, "Run "+s.label+" warning: "+w)
		}
	}
	return c, nil
}

func side(r *report.Result) Side {
	return Side{r.ResultID, r.Experiment.Name, r.Evaluation, r.Counts.Attempted, r.Counts.Failed}
}

func metric(name, unit string, a, b *float64) Metric {
	m := Metric{Name: name, Unit: unit, A: a, B: b}
	if a == nil || b == nil {
		return m
	}
	change := *b - *a
	m.Absolute = &change
	if *a != 0 {
		relative := 100 * change / *a
		m.RelativePercent = &relative
	}
	return m
}

func environmentDifferences(a, b report.Provenance) []Difference {
	ea, eb := flatten(a.Environment), flatten(b.Environment)
	ea["engine_version"], eb["engine_version"] = a.EngineVersion, b.EngineVersion
	for _, m := range []map[string]any{ea, eb} {
		delete(m, "started_at")     // always differs
		delete(m, "service_limits") // compared by limitNotes
	}
	out := diff(ea, eb)
	// The experiment cannot set the balancer's limits, so a difference in them
	// is one of the environment. Other services repeat the configuration.
	la, lb := actualLimits(a), actualLimits(b)
	if x, y := la[planner.BalancerName], lb[planner.BalancerName]; la != nil && lb != nil && x != y {
		out = append(out, Difference{"service_limits.balancer", x, y})
	}
	return out
}

// limits are a service's enforced limits, as observed on its container.
type limits struct {
	CPUMillicores int `json:"cpu_millicores"`
	MemoryMiB     int `json:"memory_mib"`
}

// actualLimits returns nil if the report does not record them.
func actualLimits(p report.Provenance) map[string]limits {
	raw, _ := json.Marshal(p.Environment["service_limits"])
	var list []struct {
		Service string `json:"service"`
		limits
	}
	if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
		return nil
	}
	out := map[string]limits{}
	for _, s := range list {
		out[s.Service] = s.limits
	}
	return out
}

// expectedProvenance is what a reader needs to judge whether two runs are
// comparable.
var expectedProvenance = []string{
	"engine_commit", "images", "docker_server", "docker_compose", "docker_cpus", "docker_memory_bytes",
	"docker_kernel", "host_os", "host_arch", "host_logical_cpus", "host_memory_bytes", "generator_clock",
}

func recorded(r *report.Result, key string) bool {
	v, ok := r.Provenance.Environment[key]
	return ok && v != nil && v != "unavailable"
}

// limitNotes warns when recorded evidence does not support the comparison.
func limitNotes(a, b *report.Result) []string {
	var notes []string
	for _, s := range []struct {
		label string
		r     *report.Result
	}{{"A", a}, {"B", b}} {
		var missing []string
		for _, k := range expectedProvenance {
			if k == "engine_commit" && recorded(s.r, "engine_source") {
				continue // packaged builds record their source instead
			}
			if !recorded(s.r, k) {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			notes = append(notes, fmt.Sprintf("Run %s does not record: %s. Differences in these cannot be detected.", s.label, strings.Join(missing, ", ")))
		}
		actual := actualLimits(s.r.Provenance)
		if actual == nil {
			notes = append(notes, "Run "+s.label+" does not record the limits its services really had, so equal conditions cannot be confirmed.")
			continue
		}
		plan, err := planner.Build(&s.r.Experiment)
		if err != nil {
			continue // outside this version's host policy; nothing to check against
		}
		for _, want := range plan.Services {
			if want.Role == planner.RoleBalancer {
				continue // compared between the runs below
			}
			got, ok := actual[want.Name]
			if !ok {
				notes = append(notes, fmt.Sprintf("Run %s does not record the limits of %s.", s.label, want.Name))
			} else if got != (limits{want.CPUMillicores, want.MemoryMiB}) {
				notes = append(notes, fmt.Sprintf("INCOMPATIBLE: in run %s, %s really had %dm CPU and %d MiB, but its experiment declares %dm and %d MiB.",
					s.label, want.Name, got.CPUMillicores, got.MemoryMiB, want.CPUMillicores, want.MemoryMiB))
			}
		}
	}
	if la, lb := actualLimits(a.Provenance), actualLimits(b.Provenance); la != nil && lb != nil {
		x, okA := la[planner.BalancerName]
		y, okB := lb[planner.BalancerName]
		switch {
		case !okA || !okB:
			notes = append(notes, "The load balancer's limits are not recorded in both runs.")
		case x != y:
			notes = append(notes, fmt.Sprintf("INCOMPATIBLE: the load balancer had different limits (%dm and %d MiB in A, %dm and %d MiB in B). The experiment does not declare them, so the measured change may come from the balancer.",
				x.CPUMillicores, x.MemoryMiB, y.CPUMillicores, y.MemoryMiB))
		}
	}
	return notes
}

// flatten turns nested objects into dotted leaf paths. Arrays are leaves.
func flatten(v any) map[string]any {
	raw, _ := json.Marshal(v)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	out := map[string]any{}
	var walk func(string, map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			if child, ok := v.(map[string]any); ok {
				walk(prefix+k+".", child)
			} else {
				out[prefix+k] = v
			}
		}
	}
	walk("", doc)
	return out
}

func diff(a, b map[string]any) []Difference {
	keys := maps.Clone(a)
	maps.Copy(keys, b)
	out := []Difference{}
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if !reflect.DeepEqual(a[k], b[k]) {
			out = append(out, Difference{k, a[k], b[k]})
		}
	}
	return out
}
