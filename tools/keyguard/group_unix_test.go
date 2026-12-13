//go:build unix

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// alive reports whether pid still runs. A killed process that nobody has
// reaped yet is a zombie and still answers signal 0, so zombies are polled out.
func alive(pid int) bool {
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// The timeout kills the build's whole process group: a hugo that starts a
// child (the go command, for modules) and waits for it leaves no child behind.
func TestTimeoutKillsTheGrandchildToo(t *testing.T) {
	d := t.TempDir()
	pidFile := filepath.Join(d, "grandchild.pid")
	script := "#!/bin/sh\nsleep 120 &\necho $! > " + pidFile + "\nwait\n"
	fake := filepath.Join(d, "hugo")
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := buildTimeout
	buildTimeout = 500 * time.Millisecond
	defer func() { buildTimeout = old }()

	st, _, err := hugoRunner(fake)(d, d, d)
	if err == nil || !strings.Contains(err.Error(), "did not finish") || st == 0 {
		t.Fatalf("a build that never ends: status %d, %v", st, err)
	}
	b, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatalf("the stand-in never started its child: %v", rerr)
	}
	pid, perr := strconv.Atoi(strings.TrimSpace(string(b)))
	if perr != nil || pid <= 1 {
		t.Fatalf("the child's pid: %q, %v", b, perr)
	}
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
	// The group kill is synchronous; the wait here is only for init to reap.
	for i := 0; i < 100 && alive(pid); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if alive(pid) {
		t.Errorf("the grandchild %d outlived the timeout", pid)
	}
}
