// Package orchestrator manages the experiment lifecycle: provision, measure,
// diagnose, clean up and report.
package orchestrator

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/duc256/infraforge/internal/compose"
	"github.com/duc256/infraforge/internal/monitor"
	"github.com/duc256/infraforge/internal/planner"
)

// Host describes the container engine chosen for a run.
type Host struct {
	DaemonID          string // recovery only; never exported in a result
	ServerVersion     string
	ComposeVersion    string
	OperatingSystem   string
	KernelVersion     string
	Architecture      string
	CPUs              int
	MemoryBytes       int64
	RunningContainers int
}

// Project identifies one run's isolated Compose project.
type Project struct {
	Name string // exact Compose project name
	Dir  string // absolute run directory
	File string // absolute path of the generated Compose file
}

// BuildDir holds the reference service source while images are built. It exists
// only then; a killed run can leave it behind until "cleanup".
func (p Project) BuildDir() string { return filepath.Join(p.Dir, "build") }

// Container is the observed state of one project container.
type Container struct {
	ID        string
	Service   string
	ImageID   string
	State     string
	Health    string
	ExitCode  int
	OOMKilled bool
	NanoCPUs  int64
	Memory    int64
}

// Resource is one engine object owned by a project.
type Resource struct{ Kind, ID string }

func (r Resource) String() string { return r.Kind + " " + r.ID }

// Runtime is the container engine boundary. Implementations must scope every
// call to the exact project they are given.
type Runtime interface {
	monitor.Source
	// Preflight checks the engine without creating anything.
	Preflight(ctx context.Context) (Host, error)
	// PrepareImages may use only the project's BuildDir on disk.
	PrepareImages(ctx context.Context, p Project) (compose.Images, error)
	// Provision creates the project and returns once every service is healthy.
	Provision(ctx context.Context, p Project) error
	// Endpoint returns the balancer's verified loopback base URL.
	Endpoint(ctx context.Context, p Project) (string, error)
	// Ready makes one end-to-end check: balancer, every replica, database.
	Ready(ctx context.Context, baseURL string) error
	Inspect(ctx context.Context, project string) ([]Container, error)
	Logs(ctx context.Context, p Project) ([]byte, error)
	Down(ctx context.Context, p Project) error
	Resources(ctx context.Context, project string) ([]Resource, error)
	Remove(ctx context.Context, resources []Resource) error
}

// checkCapacity compares the plan to the engine's real capacity, leaving
// headroom for the engine itself.
func checkCapacity(p *planner.Plan, h Host) error {
	const headroomMillicores, headroomMiB = 500, 512
	needCPU, needMem := p.Totals.CPUMillicores+headroomMillicores, p.Totals.MemoryMiB+headroomMiB
	if haveCPU := h.CPUs * 1000; needCPU > haveCPU {
		return fmt.Errorf("Docker has %dm CPU but this experiment needs %dm including %dm headroom", haveCPU, needCPU, headroomMillicores)
	}
	if haveMem := int(h.MemoryBytes >> 20); needMem > haveMem {
		return fmt.Errorf("Docker has %d MiB memory but this experiment needs %d MiB including %d MiB headroom", haveMem, needMem, headroomMiB)
	}
	return nil
}

// checkContainers verifies that exactly the planned services are running
// healthily with the planned limits.
func checkContainers(p *planner.Plan, got []Container) error {
	byService := map[string]Container{}
	for _, c := range got {
		byService[c.Service] = c
	}
	if len(got) != len(p.Services) || len(byService) != len(p.Services) {
		return fmt.Errorf("expected %d containers, found %d", len(p.Services), len(got))
	}
	for _, s := range p.Services {
		c, ok := byService[s.Name]
		switch {
		case !ok:
			return fmt.Errorf("service %s has no container", s.Name)
		case c.OOMKilled:
			return fmt.Errorf("service %s ran out of memory (limit %d MiB)", s.Name, s.MemoryMiB)
		case c.State != "running":
			return fmt.Errorf("service %s is %s (exit code %d)", s.Name, c.State, c.ExitCode)
		case c.NanoCPUs != int64(s.CPUMillicores)*1_000_000 || c.Memory != int64(s.MemoryMiB)<<20:
			return fmt.Errorf("service %s is running with resource limits that differ from the plan", s.Name)
		}
	}
	return nil
}
