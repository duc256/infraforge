package hostinfo

import (
	"testing"
	"time"
)

func TestHostFacts(t *testing.T) {
	if n, ok := MemoryBytes(); ok && n < 1<<28 {
		t.Errorf("implausible memory size %d", n)
	}
	before, ok := ProcessCPU()
	if !ok {
		t.Skip("process CPU time unavailable")
	}
	// Wait for CPU time, not wall time: a busy computer may run this rarely.
	began := time.Now()
	for time.Since(began) < 20*time.Second {
		if now, _ := ProcessCPU(); now-before >= 50*time.Millisecond {
			return
		}
	}
	t.Error("a busy loop of 20 s used less than 50 ms of CPU")
}
