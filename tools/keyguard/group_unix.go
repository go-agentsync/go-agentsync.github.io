//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// ownGroup puts cmd in a process group of its own and makes the timeout kill
// that whole group: killing only the direct child leaves its children alive,
// holding the output pipe, until they end by themselves.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// A negative pid is the group; the leader's pid is the group id.
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
