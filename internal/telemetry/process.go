package telemetry

import (
	"time"

	"github.com/duc256/infraforge/internal/hostinfo"
)

// Process ties a snapshot to the service's own CPU use at the same instant.
// Unlike the container counter it excludes health-check processes, which run as
// separate executables in the same container.
type Process struct {
	// At is the container's wall clock, which is the Docker engine's clock.
	At    time.Time `json:"at"`
	CPUNS *int64    `json:"process_cpu_ns"` // null when unavailable
}

// ReadProcess reads the calling process.
func ReadProcess() Process {
	p := Process{At: time.Now()}
	if cpu, ok := hostinfo.ProcessCPU(); ok {
		ns := cpu.Nanoseconds()
		p.CPUNS = &ns
	}
	return p
}
