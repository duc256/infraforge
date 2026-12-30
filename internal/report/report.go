// Package report builds, checks and stores shared-contract result documents.
package report

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/duc256/infraforge/internal/benchmark"
	"github.com/duc256/infraforge/internal/contract"
	"github.com/duc256/infraforge/internal/experiment"
)

const (
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"

	CleanupSucceeded    = "succeeded"
	CleanupFailed       = "failed"
	CleanupNotAttempted = "not_attempted"

	EvaluationPass = "pass"
	EvaluationFail = "fail"
	NotEvaluated   = "not_evaluated"

	ReferenceVersion = "catalog-api-v1"
	MetricPolicy     = "window-cohort-v1"
)

// Result is the shared result document v1.0.
type Result struct {
	SchemaVersion      string                `json:"schema_version"`
	ResultID           string                `json:"result_id"`
	ResultType         string                `json:"result_type"`
	Experiment         experiment.Experiment `json:"experiment"`
	Status             string                `json:"status"`
	ObservationSeconds int                   `json:"observation_seconds"`
	Counts             *benchmark.Counts     `json:"counts"`
	Metrics            *benchmark.Metrics    `json:"metrics"`
	Provenance         Provenance            `json:"provenance"`
	Evaluation         string                `json:"evaluation"`
	CleanupStatus      string                `json:"cleanup_status"`
	Warnings           []string              `json:"warnings"`
	Components         map[string]any        `json:"components"`
}

type Provenance struct {
	EngineVersion    string         `json:"engine_version"`
	ReferenceVersion string         `json:"reference_version"`
	MetricPolicy     string         `json:"metric_policy"`
	SyntheticFixture bool           `json:"synthetic_fixture"`
	Environment      map[string]any `json:"environment"`
	ModelProfile     map[string]any `json:"model_profile"`
}

// NewMeasured returns a failed, unevaluated result. Only Complete can turn it
// into a completed one, so no early exit can look like a success.
func NewMeasured(id, engineVersion string, e experiment.Experiment) *Result {
	return &Result{
		SchemaVersion: "1.0", ResultID: id, ResultType: "measured", Experiment: e,
		Status: StatusFailed, Evaluation: NotEvaluated, CleanupStatus: CleanupNotAttempted,
		Provenance: Provenance{
			EngineVersion: engineVersion, ReferenceVersion: ReferenceVersion,
			MetricPolicy: MetricPolicy, Environment: map[string]any{},
		},
		Warnings: []string{}, Components: map[string]any{},
	}
}

// Complete attaches a full measurement and evaluates the success criteria.
func (r *Result) Complete(c benchmark.Counts, m benchmark.Metrics) {
	r.Status, r.Counts, r.Metrics = StatusCompleted, &c, &m
	r.ObservationSeconds = r.Experiment.Workload.DurationSeconds
	r.Evaluation = EvaluationFail
	if m.MeetsCriteria(r.Experiment.SuccessCriteria) {
		r.Evaluation = EvaluationPass
	}
}

// Parse decodes a result and checks both schema and count invariants.
func Parse(data []byte) (*Result, error) {
	var r Result
	if err := contract.DecodeResult(data, &r); err != nil {
		return nil, err
	}
	return &r, r.checkInvariants()
}

func (r *Result) checkInvariants() error {
	if err := r.Experiment.Validate(); err != nil {
		return err
	}
	if r.Status != StatusCompleted {
		return nil
	}
	c, m := r.Counts, r.Metrics
	switch {
	case c.Attempted != c.Successful+c.Failed:
		return errors.New("attempted must equal successful + failed")
	case c.Timeouts > c.Failed:
		return errors.New("timeouts must be a subset of failed")
	case r.ObservationSeconds != r.Experiment.Workload.DurationSeconds:
		return errors.New("a completed result must observe the full duration")
	case (c.Successful == 0) != (m.P50LatencyMS == nil) ||
		(c.Successful == 0) != (m.P95LatencyMS == nil) ||
		(c.Successful == 0) != (m.P99LatencyMS == nil):
		return errors.New("latencies must be null exactly when no request succeeded")
	case (c.Attempted == 0) != (m.ErrorRatePercent == nil):
		return errors.New("error rate must be null exactly when nothing was attempted")
	case !nearly(m.ThroughputRPS, float64(c.WindowSuccessfulCompletions)/float64(r.ObservationSeconds)):
		return errors.New("throughput does not match the window completions")
	case m.ErrorRatePercent != nil && !nearly(*m.ErrorRatePercent, 100*float64(c.Failed)/float64(c.Attempted)):
		return errors.New("error rate does not match the counts")
	case m.P50LatencyMS != nil && (*m.P50LatencyMS > *m.P95LatencyMS || *m.P95LatencyMS > *m.P99LatencyMS):
		return errors.New("latency percentiles must not decrease")
	case r.CleanupStatus == CleanupFailed:
		return errors.New("a result with failed cleanup cannot be completed")
	case (r.Evaluation == EvaluationPass) != m.MeetsCriteria(r.Experiment.SuccessCriteria):
		return errors.New("evaluation does not match the success criteria")
	}
	return nil
}

// nearly tolerates only floating-point rounding between implementations.
func nearly(a, b float64) bool { return math.Abs(a-b) <= 1e-9*max(1, math.Abs(a), math.Abs(b)) }

// Save validates the result against the shared schema and writes it atomically.
func (r *Result) Save(path string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if _, err := Parse(data); err != nil {
		return fmt.Errorf("refusing to write an invalid result: %w", err)
	}
	return WriteFile(path, append(data, '\n'))
}

// WriteFile writes data to path through a temporary file and rename, so readers
// never observe a partial document.
func WriteFile(path string, data []byte) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
