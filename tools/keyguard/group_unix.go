//go:build unix

package main

import (
	"io/fs"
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

// killGroup kills what is left of cmd's process group, whatever way the
// command ended: a grandchild that outlived hugo is still in the group. A
// group with no member answers ESRCH, which is the wanted state.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// systemAlias reports whether a symlink is owned by root: the system's own
// aliases (/var, /tmp on macOS), which no user planted.
func systemAlias(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0
}
