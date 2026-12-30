// Package hostinfo reads host facts the standard library does not expose.
package hostinfo

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

type memoryStatusEx struct {
	length, load                                                  uint32
	totalPhys, availPhys, totalPage, availPage, totalVirt, avVirt uint64
	availExtended                                                 uint64
}

// MemoryBytes returns installed physical memory, or false if unavailable.
func MemoryBytes() (uint64, bool) {
	var m memoryStatusEx
	m.length = uint32(unsafe.Sizeof(m))
	ok, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&m)))
	return m.totalPhys, ok != 0
}
