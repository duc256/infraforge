package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/duc256/infraforge/internal/experiment"
	"github.com/duc256/infraforge/internal/monitor"
	"github.com/duc256/infraforge/internal/report"
)

const (
	// IdleFile is deliberately not ResultFile: an idle diagnostic is not a
	// measured experiment and no command accepts it as one.
	IdleFile    = "idle.json"
	IdleVersion = "infraforge-idle-diagnostic-v1"

	MaxIdleSettle   = 60 * time.Second
	MinIdleDuration = 5 * time.Second
	MaxIdleDuration = 120 * time.Second
)

// Idle describes a provisioned stack that received no product requests.
type Idle struct {
	Format          string                  `json:"format"`
	DiagnosticID    string                  `json:"diagnostic_id"`
	Status          string                  `json:"status"`
	CleanupStatus   string                  `json:"cleanup_status"`
	EngineVersion   string                  `json:"engine_version"`
	Architecture    experiment.Architecture `json:"architecture"`
	Dataset         experiment.Dataset      `json:"dataset"`
	SettleSeconds   float64                 `json:"settle_seconds"`
	DurationSeconds float64                 `json:"requested_duration_seconds"`
	Environment     map[string]any          `json:"environment"`
	// Observations is null unless the full duration was observed.
	Observations *monitor.Report `json:"observations"`
	Raw          *monitor.Raw    `json:"raw"`
	Warnings     []string        `json:"warnings"`
	Notes        []string        `json:"notes"`
}

// IdleOutcome is a finished diagnostic. Err explains a failed or cancelled one.
type IdleOutcome struct {
	Dir  string
	Idle *Idle
	Err  error
}

// ObserveIdle provisions the plan's architecture with the same isolation and
// cleanup as Run, waits for settle and observes it for duration. The plan's
// workload is not executed.
func ObserveIdle(ctx context.Context, o Options, settle, duration time.Duration) (*IdleOutcome, error) {
	if settle < 0 || settle > MaxIdleSettle || duration < MinIdleDuration || duration > MaxIdleDuration {
		return nil, fmt.Errorf("idle observation needs 0 to %v of settling and %v to %v of duration", MaxIdleSettle, MinIdleDuration, MaxIdleDuration)
	}
	idle := &Idle{
		Format: IdleVersion, EngineVersion: o.EngineVersion,
		Architecture: o.Plan.Experiment.Architecture, Dataset: o.Plan.Experiment.Dataset,
		SettleSeconds: settle.Seconds(), DurationSeconds: duration.Seconds(),
		Notes: []string{
			"Diagnostic only. This is not a measured experiment report: no product request was sent.",
			"Docker's health checks continue. Each one starts a short process inside its container, and the balancer's check also makes the API query the database.",
			"Instrumentation reads the services' counters once at each boundary, through the balancer.",
		},
	}
	r, runErr, err := o.lifecycle(ctx, func(ctx context.Context, r *run, s stack) error {
		return r.observeIdle(ctx, s, idle, settle, duration)
	})
	if err != nil {
		return nil, err
	}
	defer r.release()
	if runErr != nil {
		idle.Observations = nil
	} else {
		r.result.Status = report.StatusCompleted
	}
	idle.DiagnosticID, idle.Status, idle.CleanupStatus = r.meta.RunID, r.result.Status, r.result.CleanupStatus
	idle.Environment, idle.Warnings = r.result.Provenance.Environment, r.result.Warnings
	data, err := json.MarshalIndent(idle, "", "  ")
	if err == nil {
		err = report.WriteFile(filepath.Join(r.project.Dir, IdleFile), append(data, '\n'))
	}
	if err != nil {
		return nil, errors.Join(runErr, fmt.Errorf("save idle diagnostic: %w", err))
	}
	return &IdleOutcome{Dir: filepath.Join(o.OutDir, r.meta.RunID), Idle: idle, Err: runErr}, nil
}

func (r *run) observeIdle(ctx context.Context, s stack, idle *Idle, settle, duration time.Duration) error {
	mon := r.startMonitor(ctx, s)
	defer func() {
		mon.Stop()
		idle.Raw = mon.Raw() // kept even when incomplete
	}()
	r.Logf("settle: no traffic for %v", settle)
	if err := sleep(ctx, settle); err != nil {
		return err
	}
	r.Logf("observe: no traffic for %v", duration)
	mon.Begin()
	if err := sleep(ctx, duration); err != nil {
		return err
	}
	mon.End()
	observed := mon.Finish()
	if err := r.verifyAfterMeasurement(ctx, s.url); err != nil {
		return fmt.Errorf("services did not stay healthy: %w", err)
	}
	if a := mon.Raw().Activity; a != nil && a.Balancer.ProductRequests > 0 {
		return fmt.Errorf("the stack was not idle: %d product requests arrived", a.Balancer.ProductRequests)
	}
	idle.Observations = observed
	if len(observed.Missing) > 0 {
		r.warn("some resource observations are missing; see observations.missing")
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
