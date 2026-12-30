package smoke

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

// ownGroup lets the test interrupt the CLI without interrupting itself.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &windows.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

// interrupt sends Ctrl+Break, which Go delivers as os.Interrupt like Ctrl+C.
func interrupt(cmd *exec.Cmd) error {
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(cmd.Process.Pid))
}
