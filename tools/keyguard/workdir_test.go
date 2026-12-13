package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --work link/ : the trailing slash makes the kernel follow the link, so the
// run would write into a directory it never created.
func TestASymlinkAsWorkIsRefusedWithAndWithoutATrailingSlash(t *testing.T) {
	target := t.TempDir() // empty
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	for _, w := range []string{link, link + "/", link + "//"} {
		if err := Run(never(t), site(t), w, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Errorf("--work %q was not refused as a non-directory: %v", w, err)
		}
		if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
			t.Errorf("--work %q: something was written through the link: %v, %v", w, entries, err)
		}
	}
}

// --work a/b/c creates a, a/b and a/b/c; none of them stays behind.
func TestEveryDirectoryTheRunCreatedIsRemoved(t *testing.T) {
	root := t.TempDir()
	cleanup, err := prepare(filepath.Join(root, "a", "b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Errorf("left under the existing parent: %v, %v", entries, err)
	}
	// A parent that already existed is kept, with what is in it.
	keep := filepath.Join(root, "a")
	if err := os.MkdirAll(filepath.Join(keep, "mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	cleanup, err = prepare(filepath.Join(keep, "b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	entries, err := os.ReadDir(keep)
	if err != nil || len(entries) != 1 || entries[0].Name() != "mine" {
		t.Errorf("the existing parent after the run: %v, %v", entries, err)
	}
}

// A killed run leaves its marker, hugo.toml and public: the next run takes
// them over instead of refusing for ever. Anything else is still refused.
func TestTheDebrisOfAKilledRunIsTakenOverAndNothingElse(t *testing.T) {
	stale := func(t *testing.T, extra ...string) string {
		w := t.TempDir()
		if err := os.Mkdir(filepath.Join(w, "public"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range append([]string{workMarker, "hugo.toml"}, extra...) {
			p := filepath.Join(w, f)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return w
	}

	w := stale(t)
	cleanup, err := prepare(w)
	if err != nil {
		t.Fatalf("the debris of a killed run was refused: %v", err)
	}
	cleanup()
	if entries, err := os.ReadDir(w); err != nil || len(entries) != 0 {
		t.Errorf("the debris was not removed: %v, %v", entries, err)
	}

	// A stray file beside the debris: refused, and every file still there.
	w = stale(t, "notes.txt")
	if _, err := prepare(w); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("a stray file among the debris: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w, "notes.txt")); err != nil {
		t.Errorf("the stray file did not survive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w, "hugo.toml")); err != nil {
		t.Errorf("hugo.toml was removed from a refused directory: %v", err)
	}

	// No marker: a directory that merely holds a hugo.toml (the site itself)
	// is not ours. Run refuses it and the file stays.
	s := site(t)
	if err := Run(never(t), s, s, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("--work equal to --site: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(s, "hugo.toml")); err != nil || string(b) != sample {
		t.Errorf("the site's hugo.toml after a refused run: %q, %v", b, err)
	}

	// A marker that is a directory, or a hugo.toml that is a symlink, is not
	// what a run writes.
	w = t.TempDir()
	if err := os.Mkdir(filepath.Join(w, workMarker), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := prepare(w); err == nil {
		t.Error("a directory named like the marker was taken over")
	}
	w = stale(t)
	if err := os.Remove(filepath.Join(w, "hugo.toml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(w, workMarker), filepath.Join(w, "hugo.toml")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if _, err := prepare(w); err == nil {
		t.Error("a symlink named hugo.toml was taken over")
	}
}

// The marker is written where a run starts and gone where it ends, also for
// the default work directory under the site.
func TestTheMarkerIsGoneAfterARun(t *testing.T) {
	w := t.TempDir()
	_ = Run(runnerFor(true, ""), site(t), w, &bytes.Buffer{})
	if _, err := os.Stat(filepath.Join(w, workMarker)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the marker was left behind: %v", err)
	}
}

// An unreadable work directory, and a read-only empty one, are refused with
// the system's error and leave nothing behind: the two I/O refusals of prepare.
func TestAnUnreadableOrReadOnlyWorkDirIsRefused(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions: nothing can be refused")
	}
	for _, c := range []struct {
		name string
		mode os.FileMode
	}{
		{"unreadable", 0o000},
		// writable but not listable: only the listing refuses, so a prepare
		// that ignored the listing error would go on and write the marker.
		{"unlistable", 0o300},
		{"read-only", 0o555},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "w")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, c.mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o755) })
			cleanup, err := prepare(dir)
			if err == nil {
				cleanup()
				t.Fatalf("prepare accepted a %s work directory", c.name)
			}
			if !errors.Is(err, fs.ErrPermission) {
				t.Errorf("the refusal is not the permission error: %v", err)
			}
			if cleanup == nil {
				t.Error("a refused prepare returned a nil cleanup")
			}
		})
	}
}
