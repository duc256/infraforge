package clock

import (
	"math/bits"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Source names the clock in measured provenance.
const Source = "QueryPerformanceCounter"

var (
	kernel32  = windows.NewLazySystemDLL("kernel32.dll")
	counter   = kernel32.NewProc("QueryPerformanceCounter")
	frequency = func() uint64 {
		var f int64
		// Documented never to fail on supported Windows versions.
		kernel32.NewProc("QueryPerformanceFrequency").Call(uintptr(unsafe.Pointer(&f)))
		return uint64(f)
	}()
)

func now() int64 {
	var c int64
	counter.Call(uintptr(unsafe.Pointer(&c)))
	return c
}

func toDuration(ticks int64) time.Duration {
	hi, lo := bits.Mul64(uint64(max(ticks, 0)), uint64(time.Second))
	q, _ := bits.Div64(hi, lo, frequency)
	return time.Duration(q)
}
