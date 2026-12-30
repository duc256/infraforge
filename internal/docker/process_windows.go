package docker

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

// isolate puts the CLI in its own process group. The user's Ctrl+C then reaches
// only InfraForge, which decides how each child stops; cancellation sends
// Ctrl+Break to the whole group so the Compose plugin stops with its parent.
func isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &windows.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	cmd.Cancel = func() error {
		if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(cmd.Process.Pid)); err != nil {
			return cmd.Process.Kill() // no console attached
		}
		return nil
	}
}
