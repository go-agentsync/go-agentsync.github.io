//go:build unix

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestHelperKeyguard is not a test: re-executed with KEYGUARD_AS_PROCESS set,
// it IS keyguard, so a test can send it a real signal.
func TestHelperKeyguard(t *testing.T) {
	if os.Getenv("KEYGUARD_AS_PROCESS") != "1" {
		t.Skip("helper process")
	}
	main2 := RootCmd()
	main2.SetArgs(os.Args[len(os.Args)-6:])
	if err := main2.Execute(); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func readPid(t *testing.T, p string) int {
	t.Helper()
	for i := 0; i < 200; i++ {
		if b, err := os.ReadFile(p); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && n > 1 {
				return n
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no pid in %s", p)
	return 0
}

func waitDead(t *testing.T, what string, pid int) {
	t.Helper()
	for i := 0; i < 100 && alive(pid); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if alive(pid) {
		syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("%s (pid %d) is still alive", what, pid)
	}
}

// fakeHugo starts a grandchild that holds on, records both pids, and (when
// stay is set) waits for it like hugo waiting for the go command.
func fakeHugo(t *testing.T, dir string, stay bool) (path, hugoPid, childPid string) {
	t.Helper()
	path = filepath.Join(dir, "hugo")
	hugoPid, childPid = filepath.Join(dir, "hugo.pid"), filepath.Join(dir, "child.pid")
	script := "#!/bin/sh\necho $$ > " + hugoPid + "\nsleep 120 >/dev/null 2>&1 &\necho $! > " + childPid + "\n"
	if stay {
		script += "wait\n"
	}
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return
}

// On a NORMAL exit the grandchild used to stay alive: only a timeout killed
// the group. Measured here by the process state, not by the return value.
func TestTheGrandchildDoesNotOutliveANormalExit(t *testing.T) {
	d := t.TempDir()
	fake, _, childPid := fakeHugo(t, d, false)
	st, _, err := hugoRunner(fake)(d, d, d)
	if err != nil || st != 0 {
		t.Fatalf("the stand-in: status %d, %v", st, err)
	}
	pid := readPid(t, childPid)
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
	waitDead(t, "the grandchild of a build that exited 0", pid)
}

// A cancelled context mid-build is reported as an interruption, never as a
// timeout, and the build's group is dead afterwards.
func TestACancelledBuildIsReportedAsInterruptedNotAsATimeout(t *testing.T) {
	d := t.TempDir()
	fake, hugoPid, childPid := fakeHugo(t, d, true)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		readPid(t, childPid)
		cancel()
	}()
	st, _, err := hugoRunnerCtx(ctx, fake)(d, d, d)
	if st != -1 || err == nil {
		t.Fatalf("status %d, err %v: a cancelled build must be an error", st, err)
	}
	if !strings.Contains(err.Error(), "interrupted") || strings.Contains(err.Error(), "did not finish") {
		t.Errorf("a cancellation was reported as: %v", err)
	}
	hp, cp := readPid(t, hugoPid), readPid(t, childPid)
	t.Cleanup(func() { syscall.Kill(hp, syscall.SIGKILL); syscall.Kill(cp, syscall.SIGKILL) })
	waitDead(t, "hugo", hp)
	waitDead(t, "the grandchild", cp)
}

// SIGTERM to keyguard in the middle of a build: hugo and its grandchild die,
// and the scratch directory holds neither the marker nor the copied
// configuration afterwards.
func TestASignalKillsTheBuildAndLeavesNoDebris(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			d := t.TempDir()
			fake, hugoPid, childPid := fakeHugo(t, d, true)
			work := filepath.Join(t.TempDir(), "w")
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperKeyguard$", "--",
				"--site", site(t), "--hugo", fake, "--work", work)
			cmd.Env = append(os.Environ(), "KEYGUARD_AS_PROCESS=1")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { cmd.Process.Kill() })
			hp, cp := readPid(t, hugoPid), readPid(t, childPid)
			t.Cleanup(func() { syscall.Kill(hp, syscall.SIGKILL); syscall.Kill(cp, syscall.SIGKILL) })
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err == nil {
					t.Error("keyguard exited 0 after a signal")
				}
			case <-time.After(30 * time.Second):
				t.Fatal("keyguard did not exit after the signal")
			}
			waitDead(t, "hugo", hp)
			waitDead(t, "the grandchild", cp)
			if entries, err := os.ReadDir(work); err == nil {
				t.Errorf("debris left in the scratch directory: %v", entries)
			}
		})
	}
}
