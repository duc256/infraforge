//go:build unix

package hostinfo

import (
	"syscall"
	"time"
)

// ProcessCPU returns the CPU time this process has used, or false if unavailable.
func ProcessCPU() (time.Duration, bool) {
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		return 0, false
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano()), true
}
