// Package experiment defines the typed shared experiment and its semantic rules.
package experiment

import (
	"fmt"

	"github.com/duc256/infraforge/internal/contract"
)

// ReservedConnections are PostgreSQL slots the contract keeps for
// system, admin and readiness use.
const ReservedConnections = 5

type Experiment struct {
	SchemaVersion   string          `json:"schema_version"`
	Name            string          `json:"name"`
	Architecture    Architecture    `json:"architecture"`
	Dataset         Dataset         `json:"dataset"`
	Workload        Workload        `json:"workload"`
	SuccessCriteria SuccessCriteria `json:"success_criteria"`
}

type Architecture struct {
	LoadBalancer LoadBalancer `json:"load_balancer"`
	Application  Application  `json:"application"`
	Database     Database     `json:"database"`
	Cache        Cache        `json:"cache"`
}

type LoadBalancer struct {
	Strategy string `json:"strategy"`
}

type Application struct {
	Type          string `json:"type"`
	Replicas      int    `json:"replicas"`
	CPUMillicores int    `json:"cpu_millicores"`
	MemoryMiB     int    `json:"memory_mib"`
	DBPoolSize    int    `json:"db_pool_size"`
}

type Database struct {
	Type           string `json:"type"`
	CPUMillicores  int    `json:"cpu_millicores"`
	MemoryMiB      int    `json:"memory_mib"`
	MaxConnections int    `json:"max_connections"`
}

type Cache struct {
	Enabled bool `json:"enabled"`
}

type Dataset struct {
	ProductCount int    `json:"product_count"`
	Seed         uint32 `json:"seed"`
}

type Workload struct {
	Type             string `json:"type"`
	VirtualUsers     int    `json:"virtual_users"`
	ThinkTimeMS      int    `json:"think_time_ms"`
	RequestTimeoutMS int    `json:"request_timeout_ms"`
	WarmupSeconds    int    `json:"warmup_seconds"`
	DurationSeconds  int    `json:"duration_seconds"`
	AccessPattern    string `json:"access_pattern"`
	Seed             uint32 `json:"seed"`
}

type SuccessCriteria struct {
	MinThroughputRPS    float64 `json:"min_throughput_rps"`
	MaxP95LatencyMS     float64 `json:"max_p95_latency_ms"`
	MaxErrorRatePercent float64 `json:"max_error_rate_percent"`
}

// Parse decodes and fully validates an experiment document.
func Parse(data []byte) (*Experiment, error) {
	var e Experiment
	if err := contract.DecodeExperiment(data, &e); err != nil {
		return nil, err
	}
	if err := e.Validate(); err != nil {
		return nil, err
	}
	return &e, nil
}

// Load reads and parses an experiment file.
func Load(path string) (*Experiment, error) {
	data, err := contract.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Validate applies the semantic rules that the schema cannot express.
func (e *Experiment) Validate() error {
	app, db := e.Architecture.Application, e.Architecture.Database
	total, budget := app.Replicas*app.DBPoolSize, db.MaxConnections-ReservedConnections
	if total > budget {
		return fmt.Errorf(
			"connection pool budget exceeded: %d replicas x db_pool_size %d = %d, but max_connections %d - %d reserved = %d",
			app.Replicas, app.DBPoolSize, total, db.MaxConnections, ReservedConnections, budget)
	}
	return nil
}
