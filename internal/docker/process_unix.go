//go:build unix

package docker

import (
	"os/exec"
	"syscall"
)

// isolate puts the CLI in its own process group so the user's Ctrl+C reaches
// only InfraForge, and cancellation interrupts the CLI with its plugins.
func isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGINT) }
}
