//go:build !unix

package main

import (
	"io/fs"
	"os/exec"
)

// ownGroup: there is no process group to kill here; the timeout kills the
// direct child, as exec.CommandContext does.
func ownGroup(*exec.Cmd) {}

// killGroup: nothing to kill beyond what ownGroup's caller already waited for.
func killGroup(*exec.Cmd) {}

// systemAlias: no ownership test here, so no symlink is excused.
func systemAlias(fs.FileInfo) bool { return false }
