package hostinfo

import (
	"time"

	"golang.org/x/sys/windows"
)

// ProcessCPU returns the CPU time this process has used, or false if unavailable.
func ProcessCPU() (time.Duration, bool) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &user); err != nil {
		return 0, false
	}
	ticks := func(f windows.Filetime) int64 { return int64(f.HighDateTime)<<32 | int64(f.LowDateTime) }
	return time.Duration(ticks(kernel)+ticks(user)) * 100, true // 100 ns units
}
