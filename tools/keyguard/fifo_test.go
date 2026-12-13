//go:build linux || darwin

package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A FIFO where hugo.toml belongs blocks an open forever. It must be refused by
// name, without opening it, on the reading side (the site) and on the writing
// side (the work directory).
func TestAFifoConfigIsRefusedWithoutBlocking(t *testing.T) {
	s := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(s, "hugo.toml"), 0o644); err != nil {
		t.Skipf("no FIFOs here: %v", err)
	}
	work := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(work, "hugo.toml"), 0o644); err != nil {
		t.Fatal(err)
	}
	site2 := site(t)
	done := make(chan [2]error, 1)
	go func() {
		a := Run(never(t), s, filepath.Join(t.TempDir(), "w"), &bytes.Buffer{})
		_, b := Check(never(t), site2, work, "releases", "what", Deleted)
		done <- [2]error{a, b}
	}()
	select {
	case errs := <-done:
		for i, err := range errs {
			if err == nil || !strings.Contains(err.Error(), "not a regular file") {
				t.Errorf("side %d: a FIFO was not refused by name: %v", i, err)
			}
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a FIFO blocked the run")
	}
}
