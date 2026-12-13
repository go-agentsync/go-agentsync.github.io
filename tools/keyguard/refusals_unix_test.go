//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// locked makes dir unreadable and untraversable for the test, restoring the
// mode at the end so TempDir can clean up. It skips when the mode is not
// enforced (root).
func locked(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("permissions are not enforced for this user")
	}
}

// truncate is the identity at and under the bound, and cuts only above it.
func TestTruncateIsTheIdentityAtTheBound(t *testing.T) {
	for _, n := range []int{0, 1, 9, 10} {
		s := strings.Repeat("a", n)
		if got := truncate(s, 10); got != s {
			t.Errorf("len %d under a bound of 10 changed to %q", n, got)
		}
	}
	if got := truncate(strings.Repeat("a", 11), 10); !strings.Contains(got, "truncated: 10 of 11 bytes") {
		t.Errorf("len 11 under a bound of 10 gave %q", got)
	}
}

// A build whose context is already cancelled never starts hugo: the stand-in
// leaves no pid file.
func TestACancelledContextStartsNothing(t *testing.T) {
	d := t.TempDir()
	fake, hugoPid, _ := fakeHugo(t, d, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st, _, err := hugoRunnerCtx(ctx, fake)(d, d, d)
	if st != -1 || err == nil || !strings.Contains(err.Error(), "interrupted before hugo started") {
		t.Fatalf("status %d, err %v", st, err)
	}
	if _, err := os.Stat(hugoPid); err == nil {
		t.Error("hugo was started under a cancelled context")
	}
}

// prepare itself refuses a symlinked parent: nothing is created through it.
func TestPrepareRefusesASymlinkedParentOnItsOwn(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := prepare(filepath.Join(base, "link", "sub", "w")); err == nil {
		t.Fatal("prepare accepted a work directory under a symlink")
	}
	if entries, _ := os.ReadDir(real); len(entries) != 0 {
		t.Errorf("prepare wrote through the symlink: %v", entries)
	}
}

// A parent that cannot be inspected is refused, not skipped over.
func TestAnUninspectableParentIsRefused(t *testing.T) {
	base := t.TempDir()
	lk := filepath.Join(base, "lk")
	if err := os.Mkdir(lk, 0o755); err != nil {
		t.Fatal(err)
	}
	locked(t, lk)
	if got, err := canonical(filepath.Join(lk, "x", "w")); err == nil {
		t.Fatalf("canonical accepted an uninspectable parent: %s", got)
	}
}

// A relative path whose working directory is gone cannot be settled.
func TestARelativeWorkWithoutACwdIsRefused(t *testing.T) {
	old := absPath
	absPath = func(string) (string, error) { return "", os.ErrInvalid }
	t.Cleanup(func() { absPath = old })
	if got, err := canonical("w"); err == nil {
		t.Fatalf("canonical settled a relative path without a cwd: %s", got)
	}
}

func TestCleanPublicOfAMissingDirectoryIsAccepted(t *testing.T) {
	if err := cleanPublic(filepath.Join(t.TempDir(), "public")); err != nil {
		t.Fatalf("an absent public is not debris: %v", err)
	}
}

func TestCleanPublicRefusesAFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "public")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := cleanPublic(p)
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("public as a file: %v", err)
	}
}

func TestCleanPublicRefusesWhatItCannotInspect(t *testing.T) {
	base := t.TempDir()
	lk := filepath.Join(base, "lk")
	if err := os.Mkdir(lk, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(lk, "public"), 0o755); err != nil {
		t.Fatal(err)
	}
	locked(t, lk)
	if err := cleanPublic(filepath.Join(lk, "public")); err == nil {
		t.Error("a public behind an unreadable parent was accepted")
	}
}

func TestCleanPublicRefusesAnUnreadableEmptyPublic(t *testing.T) {
	pub := filepath.Join(t.TempDir(), "public")
	if err := os.Mkdir(pub, 0o755); err != nil {
		t.Fatal(err)
	}
	locked(t, pub)
	if err := cleanPublic(pub); err == nil {
		t.Error("an unreadable public was accepted as empty")
	}
}
