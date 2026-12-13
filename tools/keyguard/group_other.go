//go:build !unix

package main

import "os/exec"

// ownGroup: there is no process group to kill here; the timeout kills the
// direct child, as exec.CommandContext does.
func ownGroup(*exec.Cmd) {}
