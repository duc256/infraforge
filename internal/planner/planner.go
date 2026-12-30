// Package planner turns a validated experiment into an explicit, deterministic
// execution plan. It performs no I/O.
package planner

import (
	"fmt"
	"strings"

	"github.com/duc256/infraforge/internal/experiment"
)

// InfraForge host policy (contracts/SEMANTICS.md). These are provisional safety
// caps, not measured capacity.
const (
	MaxVirtualUsers       = 500
	MaxTotalCPUMillicores = 6000
	MaxTotalMemoryMiB     = 8192
	MaxRequestAttempts    = 250_000

	BalancerName          = "balancer"
	BalancerCPUMillicores = 250
	BalancerMemoryMiB     = 128

	ServicePort  = 8080
	DatabasePort = 5432
)

type Role string

const (
	RoleDatabase Role = "database"
	RoleAPI      Role = "api"
	RoleBalancer Role = "load_balancer"
)

// Service is one container in the plan.
type Service struct {
	Name          string   `json:"name"`
	Role          Role     `json:"role"`
	CPUMillicores int      `json:"cpu_millicores"`
	MemoryMiB     int      `json:"memory_mib"`
	DependsOn     []string `json:"depends_on"`
	Networks      []string `json:"networks"`
	// PublishedLocally is true only for the balancer, on 127.0.0.1.
	PublishedLocally bool     `json:"published_locally"`
	DBPoolSize       int      `json:"db_pool_size,omitempty"`
	MaxConnections   int      `json:"max_connections,omitempty"`
	Upstreams        []string `json:"upstreams,omitempty"`
}

type Totals struct {
	Services      int `json:"services"`
	CPUMillicores int `json:"cpu_millicores"`
	MemoryMiB     int `json:"memory_mib"`
	DBPoolSlots   int `json:"db_pool_slots"`
}

type Limits struct {
	MaxVirtualUsers    int `json:"max_virtual_users"`
	MaxCPUMillicores   int `json:"max_cpu_millicores"`
	MaxMemoryMiB       int `json:"max_memory_mib"`
	MaxRequestAttempts int `json:"max_request_attempts"`
}

type Plan struct {
	Experiment experiment.Experiment `json:"experiment"`
	Services   []Service             `json:"services"`
	Totals     Totals                `json:"totals"`
	HostPolicy Limits                `json:"host_policy"`
}

// Build produces the plan, rejecting experiments outside the host policy.
func Build(e *experiment.Experiment) (*Plan, error) {
	app, db := e.Architecture.Application, e.Architecture.Database
	p := &Plan{
		Experiment: *e,
		HostPolicy: Limits{MaxVirtualUsers, MaxTotalCPUMillicores, MaxTotalMemoryMiB, MaxRequestAttempts},
	}
	p.Services = append(p.Services, Service{
		Name: "db", Role: RoleDatabase,
		CPUMillicores: db.CPUMillicores, MemoryMiB: db.MemoryMiB,
		DependsOn: []string{}, Networks: []string{"data"},
		MaxConnections: db.MaxConnections,
	})
	var apis []string
	for i := 1; i <= app.Replicas; i++ {
		name := fmt.Sprintf("api-%d", i)
		apis = append(apis, name)
		p.Services = append(p.Services, Service{
			Name: name, Role: RoleAPI,
			CPUMillicores: app.CPUMillicores, MemoryMiB: app.MemoryMiB,
			DependsOn: []string{"db"}, Networks: []string{"data", "edge"},
			DBPoolSize: app.DBPoolSize,
		})
	}
	p.Services = append(p.Services, Service{
		Name: BalancerName, Role: RoleBalancer,
		CPUMillicores: BalancerCPUMillicores, MemoryMiB: BalancerMemoryMiB,
		DependsOn: apis, Networks: []string{"edge"},
		PublishedLocally: true, Upstreams: apis,
	})
	for _, s := range p.Services {
		p.Totals.Services++
		p.Totals.CPUMillicores += s.CPUMillicores
		p.Totals.MemoryMiB += s.MemoryMiB
		p.Totals.DBPoolSlots += s.DBPoolSize
	}

	var problems []string
	exceeds := func(what string, got, limit int, unit string) {
		if got > limit {
			problems = append(problems, fmt.Sprintf("%s %d%s exceeds the host policy limit of %d%s", what, got, unit, limit, unit))
		}
	}
	exceeds("virtual_users", e.Workload.VirtualUsers, MaxVirtualUsers, "")
	exceeds("total CPU", p.Totals.CPUMillicores, MaxTotalCPUMillicores, "m")
	exceeds("total memory", p.Totals.MemoryMiB, MaxTotalMemoryMiB, " MiB")
	if len(problems) > 0 {
		return nil, fmt.Errorf("experiment matches the contract but is unsafe to run locally:\n%s", strings.Join(problems, "\n"))
	}
	return p, nil
}
