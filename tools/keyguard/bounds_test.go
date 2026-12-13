package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// Each error of the read and prepare paths is the error of ITS operation.
func TestEachFailureCarriesItsOwnError(t *testing.T) {
	d := t.TempDir()

	// A missing file: Lstat's error, not a panic on a nil FileInfo.
	if err := regular(filepath.Join(d, "absent")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("regular(absent) = %v, want ErrNotExist", err)
	}
	if _, err := readConfig(filepath.Join(d, "absent")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("readConfig(absent) = %v, want ErrNotExist", err)
	}

	// A reader that fails: its error comes back, not a truncated string.
	boom := errors.New("boom")
	if s, err := readLimited(iotest.ErrReader(boom)); !errors.Is(err, boom) || s != "" {
		t.Errorf("readLimited(failing) = %q, %v; want \"\", boom", s, err)
	}
	if _, err := readLimited(strings.NewReader(strings.Repeat("x", maxConfig+1))); err == nil {
		t.Error("readLimited accepted more than maxConfig bytes")
	}

	if os.Geteuid() == 0 {
		t.Skip("root reads what the mode forbids")
	}

	// A regular file that cannot be opened: the open's error.
	f := filepath.Join(d, "hugo.toml")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f, 0); err != nil {
		t.Fatal(err)
	}
	if s, err := readConfig(f); !errors.Is(err, fs.ErrPermission) || s != "" {
		t.Errorf("readConfig(chmod 0) = %q, %v; want \"\", ErrPermission", s, err)
	}

	// A work directory that cannot be listed: refused with the listing's
	// error, and Run never starts hugo.
	w := filepath.Join(d, "work")
	if err := os.Mkdir(w, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(w, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(w, 0o755) })
	if _, err := prepare(w); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("prepare(unlistable) = %v, want ErrPermission", err)
	}
	if err := Run(never(t), d, w, &bytes.Buffer{}); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Run(unlistable work) = %v, want ErrPermission", err)
	}
}

func never(t *testing.T) Runner {
	return func(string, string, string) (int, string, error) {
		t.Error("hugo was started")
		return 0, "", nil
	}
}

// What is already on disk under --work must still be there, byte for byte,
// after a refused run; the run never started hugo.
func TestAWorkDirectoryWithContentsIsRefusedAndLeftIntact(t *testing.T) {
	s := site(t)
	work := t.TempDir()
	keep := filepath.Join(work, "assets", "logo.svg")
	if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
		t.Fatal(err)
	}
	want := []byte("<svg>precious</svg>")
	if err := os.WriteFile(keep, want, 0o644); err != nil {
		t.Fatal(err)
	}
	err := Run(never(t), s, work, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "not empty") || !strings.Contains(err.Error(), work) {
		t.Fatalf("a non-empty --work was not refused by name: %v", err)
	}
	got, rerr := os.ReadFile(keep)
	if rerr != nil || !bytes.Equal(got, want) {
		t.Errorf("the file under --work did not survive: %q, %v", got, rerr)
	}
	// The same through the command: it is the flag that names the directory.
	cmd := RootCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"--site", s, "--work", work, "--hugo", "true"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("RootCmd: %v", err)
	}
	got, rerr = os.ReadFile(keep)
	if rerr != nil || !bytes.Equal(got, want) {
		t.Errorf("RootCmd: the file under --work did not survive: %q, %v", got, rerr)
	}
}

func TestAWorkPathThatIsAFileIsRefusedAndLeftIntact(t *testing.T) {
	s := site(t)
	f := filepath.Join(t.TempDir(), "work")
	if err := os.WriteFile(f, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Run(never(t), s, f, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("a file as --work: %v", err)
	}
	if b, err := os.ReadFile(f); err != nil || string(b) != "data" {
		t.Errorf("the file was touched: %q, %v", b, err)
	}
}

// An existing EMPTY directory is accepted, and is still there afterwards,
// empty: only what the run wrote is removed.
func TestAnEmptyWorkDirectoryIsKeptAndEmptied(t *testing.T) {
	s := site(t)
	work := t.TempDir()
	build := func(_, config, dest string) (int, string, error) {
		if err := os.MkdirAll(dest, 0o755); err != nil {
			return -1, "", err
		}
		return 0, "", nil
	}
	_ = Run(build, s, work, &bytes.Buffer{}) // the damaged builds are accepted: an error, not the point
	entries, err := os.ReadDir(work)
	if err != nil || len(entries) != 0 {
		t.Errorf("the empty work directory after the run: %v, %v", entries, err)
	}
}

func TestAWorkDirectoryTheRunCreatedIsRemoved(t *testing.T) {
	s := site(t)
	work := filepath.Join(t.TempDir(), "w")
	_ = Run(runnerFor(true, ""), s, work, &bytes.Buffer{})
	if _, err := os.Stat(work); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the created work directory was left behind: %v", err)
	}
}

func TestAWorkDirectoryThatCannotBeCreatedIsAnError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can create under a read-only directory")
	}
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(parent, 0o755)
	var pe *fs.PathError
	err := Run(never(t), site(t), filepath.Join(parent, "w"), &bytes.Buffer{})
	if !errors.As(err, &pe) || pe.Op != "mkdir" {
		t.Errorf("an uncreatable work directory: %v", err)
	}
}

// A symlink where hugo.toml belongs is refused by name, and what it points at
// is not written.
func TestASymlinkedConfigIsRefusedAndNothingIsWrittenThroughIt(t *testing.T) {
	s := site(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	want := []byte("outside the tree")
	if err := os.WriteFile(outside, want, 0o644); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(work, "hugo.toml")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	_, err := Check(never(t), s, work, "releases", "what", Deleted)
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a symlinked WORK/hugo.toml: %v", err)
	}
	if got, _ := os.ReadFile(outside); !bytes.Equal(got, want) {
		t.Errorf("the file outside the tree was overwritten: %q", got)
	}
	// And the site's own configuration.
	s2 := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(s2, "hugo.toml")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if err := Run(never(t), s2, filepath.Join(t.TempDir(), "w"), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a symlinked site hugo.toml: %v", err)
	}
}

// padded returns the sample configuration, padded with a comment to exactly n
// bytes, with what = 0 so that damaging it to a boolean makes it grow.
func padded(n int) string {
	base := strings.Replace(sample, `what = "w"`, `what = 0`, 1) + "#"
	return base + strings.Repeat("x", n-len(base))
}

// The reader and the writer share one bound, and a configuration at the bound
// makes the round trip: what is written is what is read back.
func TestTheBoundIsTheSameOnBothSidesAndRoundTrips(t *testing.T) {
	d := t.TempDir()
	at := padded(maxConfig)
	p := filepath.Join(d, "at.toml")
	if err := writeConfig(p, at); err != nil {
		t.Fatalf("a configuration of exactly the bound was refused on write: %v", err)
	}
	got, err := readConfig(p)
	if err != nil || got != at {
		t.Fatalf("round trip at the bound: %d bytes back, %v", len(got), err)
	}
	over := padded(maxConfig + 1)
	if err := writeConfig(filepath.Join(d, "over.toml"), over); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("one byte over the bound was written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(d, "over.toml")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused write left a file: %v", err)
	}
	big := filepath.Join(d, "big.toml")
	if err := os.WriteFile(big, []byte(over), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfig(big); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("one byte over the bound was read: %v", err)
	}
	if _, err := readConfig(filepath.Join(d, "absent")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an absent file: %v", err)
	}
}

// A damage that grows the configuration past the bound is refused before any
// build: the tool does not write what it would refuse to read.
func TestADamageThatGrowsPastTheBoundIsRefusedBeforeTheBuild(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "hugo.toml"), []byte(padded(maxConfig)), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Check(never(t), d, t.TempDir(), "releases", "what", Bool)
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a damaged configuration over the bound: %v", err)
	}
}

func TestCappedKeepsTheHeadAndNeverFailsAWrite(t *testing.T) {
	c := &capped{max: 10}
	for _, s := range []string{"0123456", "789abcdef", "ghi"} {
		if n, err := c.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
	}
	if c.buf.String() != "0123456789" {
		t.Errorf("kept %q", c.buf.String())
	}
}

// yes(1) never stops and fills its pipe: the run must end by its timeout, and
// the cap holds the output of what ends by itself (TestCapped...).
func TestHugoRunnerKillsABuildThatNeverEnds(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep(1)")
	}
	// A stand-in for hugo that ignores its flags and never ends.
	d := t.TempDir()
	fake := filepath.Join(d, "hugo")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexec "+sleep+" 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := buildTimeout
	buildTimeout = 300 * time.Millisecond
	defer func() { buildTimeout = old }()
	st, _, err := hugoRunner(fake)(d, d, d)
	if err == nil || !strings.Contains(err.Error(), "did not finish") || st == 0 {
		t.Errorf("a build that never ends: status %d, %v", st, err)
	}
}

// Output from the site's data must not start a workflow command: the failing
// control's output is quoted, so it stays on one line.
func TestHugoOutputCannotInjectAWorkflowCommand(t *testing.T) {
	s := site(t)
	evil := func(string, string, string) (int, string, error) {
		return 2, "ERROR tag v1\n::warning::injected\n", nil
	}
	err := Run(evil, s, t.TempDir(), &bytes.Buffer{})
	if err == nil || strings.Contains(err.Error(), "\n") {
		t.Fatalf("the control's output reached the error unquoted: %q", err)
	}
	// The same for the guard's line in the report.
	var out bytes.Buffer
	sneaky := func(_, config, _ string) (int, string, error) {
		b, _ := os.ReadFile(config)
		if string(b) == sample {
			return 0, "", nil
		}
		return 1, "::warning::[[params.releases]] entry number 1 (v1) \"what\" key\n", nil
	}
	_ = Run(sneaky, s, t.TempDir(), &out)
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(l, "::") {
			t.Fatalf("a line of the report starts a workflow command: %q", l)
		}
	}
}

func FuzzDamaged(f *testing.F) {
	f.Add(sample, "releases", "what", "deleted")
	f.Add(sample, "modules", "tag", "table")
	f.Add("[[params.modules]]\n  tagline = \"x\"\n  tag=1\n", "modules", "tag", "blank")
	f.Add("[[params.releases]]", "releases", "", "empty")
	f.Add("", "", "", "")
	f.Fuzz(func(t *testing.T, toml, table, key, damage string) {
		got, err := Damaged(toml, table, key, Damage(damage))
		if err != nil {
			if got != "" {
				t.Fatalf("an error with a result: %q", got)
			}
			return
		}
		if got == toml && Damage(damage) != Deleted {
			if replacement[Damage(damage)] == "" {
				t.Fatalf("unknown damage %q accepted", damage)
			}
		}
		if Damage(damage) == Deleted && strings.Count(got, "\n") != strings.Count(toml, "\n")-1 {
			t.Fatalf("deleting a key removed %d lines", strings.Count(toml, "\n")-strings.Count(got, "\n"))
		}
		if Damage(damage) != Deleted && strings.Count(got, "\n") != strings.Count(toml, "\n") {
			t.Fatalf("damage %q changed the number of lines", damage)
		}
	})
}
