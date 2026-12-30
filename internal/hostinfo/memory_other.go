//go:build !windows

// Package hostinfo reads host facts the standard library does not expose.
package hostinfo

import (
	"fmt"
	"os"
)

// MemoryBytes returns physical memory from /proc/meminfo, or false if unavailable.
func MemoryBytes() (uint64, bool) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	defer f.Close()
	var kib uint64
	if _, err := fmt.Fscanf(f, "MemTotal: %d kB", &kib); err != nil {
		return 0, false
	}
	return kib * 1024, true
}
