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
)

const sample = `title = "x"
[[params.modules]]
  name = "a"
  tag = "v1"
  blurb = "b"
[[params.releases]]
  repo = "a"
  tag = "v1"
  what = "w"
[[params.releases]]
  repo = "a"
  tag = "v0"
  what = "w0"
`

func TestDamagedTouchesOnlyTheFirstEntryOfTheTable(t *testing.T) {
	for _, d := range damages {
		got, err := Damaged(sample, "releases", "what", d)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(got, `what = "w0"`) != 1 {
			t.Errorf("%s: the second entry was touched:\n%s", d, got)
		}
		if strings.Contains(got, `what = "w"`) {
			t.Errorf("%s: the first entry still has its value:\n%s", d, got)
		}
		switch d {
		case Deleted:
			if !strings.Contains(got, `[[params.modules]]`) || strings.Count(got, "what") != 1 {
				t.Errorf("deleted: wrong lines removed:\n%s", got)
			}
		case Empty:
			if !strings.Contains(got, `what = ""`) {
				t.Errorf("empty:\n%s", got)
			}
		case Blank:
			if !strings.Contains(got, `what = "   "`) {
				t.Errorf("blank:\n%s", got)
			}
		default:
			// A wrong type: the key stays, with a value of another TOML type.
			if !strings.Contains(got, "what = "+replacement[d]+"\n") || replacement[d] == "" {
				t.Errorf("%s:\n%s", d, got)
			}
		}
	}
}

func TestDamagedRefusesWhatIsNotThere(t *testing.T) {
	if _, err := Damaged(sample, "releases", "nope", Deleted); err == nil {
		t.Error("an absent key was damaged without an error")
	}
	if _, err := Damaged(sample, "cta", "kind", Deleted); err == nil {
		t.Error("an absent table was damaged without an error")
	}
	// "tag" must not match a longer key such as "tagline" nor leak into the next table.
	if _, err := Damaged("[[params.modules]]\n  tagline = \"x\"\n[[params.releases]]\n  tag = \"v\"\n", "modules", "tag", Deleted); err == nil {
		t.Error("tagline was taken for tag, or the next table was searched")
	}
	if _, err := Damaged(sample, "releases", "what", Damage("x")); err == nil {
		t.Error("an unknown damage was accepted")
	}
}

func site(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "hugo.toml"), []byte(sample), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

// runnerFor refuses a damaged configuration with msg, or accepts it when
// accept is set; the untouched configuration always builds.
func runnerFor(accept bool, msg string) Runner {
	return func(_, config, _ string) (int, string, error) {
		b, err := os.ReadFile(config)
		if err != nil {
			return -1, "", err
		}
		if bytes.Equal(b, []byte(sample)) || accept {
			return 0, "", nil
		}
		return 1, "ERROR " + msg + "\n", nil
	}
}

func TestCheckJudgesByStatusAndMessage(t *testing.T) {
	s := site(t)
	work := t.TempDir()
	good := `hugo.toml: [[params.releases]] entry number 1 (1-based; a, tag v1) has a missing, empty or blank "what" key`

	r, err := Check(runnerFor(false, good), s, work, "releases", "what", Deleted)
	if err != nil || !r.OK || r.Status != 1 {
		t.Errorf("a refusal with the right message: %+v, %v", r, err)
	}
	r, _ = Check(runnerFor(true, ""), s, work, "releases", "what", Deleted)
	if r.OK || r.Status != 0 {
		t.Errorf("an accepted damaged card counted as refused: %+v", r)
	}
	// Non-zero exit, but about another key: not this guard.
	r, _ = Check(runnerFor(false, strings.Replace(good, `"what"`, `"tag"`, 1)), s, work, "releases", "what", Deleted)
	if r.OK {
		t.Errorf("a refusal naming another key counted: %+v", r)
	}
	// Non-zero exit with no guard message at all (a build broken anyway).
	r, _ = Check(runnerFor(false, "unrelated failure"), s, work, "releases", "what", Deleted)
	if r.OK {
		t.Errorf("an unrelated failure counted as a refusal: %+v", r)
	}
	// The source configuration is never modified.
	b, _ := os.ReadFile(filepath.Join(s, "hugo.toml"))
	if string(b) != sample {
		t.Error("the source site was modified")
	}
}

func TestCheckAndRunReturnTheirErrors(t *testing.T) {
	s := site(t)
	work := t.TempDir()
	ok := runnerFor(false, "x")
	boom := errors.New("boom")

	calls := 0
	counted := func(site, config, dest string) (int, string, error) {
		calls++
		return ok(site, config, dest)
	}
	// Each error must be the one of ITS operation, not a later one that
	// happens to fail too: the error names the file, and no build was run.
	empty := t.TempDir() // no hugo.toml
	if _, err := Check(counted, empty, work, "releases", "what", Deleted); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Check: a site without hugo.toml: %v", err)
	}
	if err := Run(counted, empty, t.TempDir(), &bytes.Buffer{}); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Run: a site without hugo.toml: %v", err)
	}
	if _, err := Check(counted, s, work, "releases", "nope", Deleted); err == nil || !strings.Contains(err.Error(), `no key "nope"`) {
		t.Errorf("Check: a key absent from the data: %v", err)
	}
	if _, err := Check(counted, s, filepath.Join(work, "missing"), "releases", "what", Deleted); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Check: an unwritable work directory: %v", err)
	}
	if calls != 0 {
		t.Errorf("a build ran after an error: %d", calls)
	}
	// A control that exits non-zero stops the run: no damaged build follows.
	calls = 0
	red := func(string, string, string) (int, string, error) { calls++; return 2, "boom", nil }
	if err := Run(red, s, t.TempDir(), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "does not build") || calls != 1 {
		t.Errorf("a failing control: %v after %d builds", err, calls)
	}
	failing := func(string, string, string) (int, string, error) { return -1, "", boom }
	if _, err := Check(failing, s, work, "releases", "what", Deleted); !errors.Is(err, boom) {
		t.Errorf("Check: a runner error was lost: %v", err)
	}
	if err := Run(failing, s, t.TempDir(), &bytes.Buffer{}); !errors.Is(err, boom) {
		t.Errorf("Run: a runner error on the control was lost: %v", err)
	}
	// A work directory that cannot be created (its parent is a file).
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var pe *fs.PathError
	err := Run(ok, s, filepath.Join(file, "w"), &bytes.Buffer{})
	if !errors.As(err, &pe) || pe.Op != "lstat" {
		t.Errorf("Run: an uncreatable work directory: %v", err)
	}
	// A configuration that lacks a guarded key cannot be damaged: not a pass.
	bare := t.TempDir()
	if err := os.WriteFile(filepath.Join(bare, "hugo.toml"), []byte("title = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Run(func(string, string, string) (int, string, error) { return 0, "", nil }, bare, t.TempDir(), &bytes.Buffer{}); err == nil {
		t.Error("Run: a configuration with no cards passed")
	}
	// A runner that fails on the first damaged build but not on the control.
	calls = 0
	late := func(string, string, string) (int, string, error) {
		calls++
		if calls > 1 {
			return -1, "", boom
		}
		return 0, "", nil
	}
	if err := Run(late, s, t.TempDir(), &bytes.Buffer{}); !errors.Is(err, boom) {
		t.Errorf("Run: a runner error on a damaged build was lost: %v", err)
	}
	if calls != 2 {
		t.Errorf("Run went on after an error: %d builds", calls)
	}
}

func TestRunReportsEveryKeyAndFailsOnAnAcceptedCard(t *testing.T) {
	s := site(t)
	var out bytes.Buffer
	// Refuses a damaged configuration with the guard's message for the key
	// that differs from the sample.
	refuse := func(_, config, _ string) (int, string, error) {
		b, _ := os.ReadFile(config)
		if string(b) == sample {
			return 0, "", nil
		}
		for _, g := range guarded {
			for _, k := range g.Keys {
				for _, d := range damages {
					if x, err := Damaged(sample, g.Table, k, d); err == nil && x == string(b) {
						return 1, "[[params." + g.Table + "]] entry number 1 (x) has a missing, empty or blank \"" + k + "\" key\n", nil
					}
				}
			}
		}
		return 1, "unrelated\n", nil
	}
	// The sample has no "name" nor repeated tag keys that collide? Every guarded key exists in it.
	if err := Run(refuse, s, t.TempDir(), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	want := 0
	for _, g := range guarded {
		want += len(g.Keys) * len(damages)
	}
	if got := strings.Count(out.String(), ": exit 1, refused"); got != want {
		t.Errorf("%d refusals reported, want %d\n%s", got, want, out.String())
	}
	if !strings.Contains(out.String(), "control (undamaged configuration): exit 0") {
		t.Errorf("the control is not reported:\n%s", out.String())
	}
	out.Reset()
	if err := Run(runnerFor(true, ""), s, t.TempDir(), &out); err == nil || !strings.Contains(out.String(), "NOT REFUSED") {
		t.Errorf("a build that accepts every damaged card passed: %v\n%s", err, out.String())
	}
	// A control that fails is not a measurement.
	failing := func(string, string, string) (int, string, error) { return 2, "boom", nil }
	if err := Run(failing, s, t.TempDir(), &out); err == nil {
		t.Error("a failing control passed")
	}
}

func TestHugoRunnerStatusAndStartFailure(t *testing.T) {
	d := t.TempDir()
	if st, _, err := hugoRunner("true")(d, d, d); err != nil || st != 0 {
		t.Errorf("true: status %d, err %v", st, err)
	}
	if st, _, err := hugoRunner("false")(d, d, d); err != nil || st != 1 {
		t.Errorf("false: status %d, err %v", st, err)
	}
	st, _, err := hugoRunner(filepath.Join(d, "no-such-hugo"))(d, d, d)
	if err == nil || st == 0 {
		t.Errorf("a binary that cannot start gave status %d, err %v", st, err)
	}
}

func TestMessageFindsTheGuardLine(t *testing.T) {
	out := "noise\nERROR hugo.toml: [[params.modules]] entry number 1 (1-based; a) blank\nmore\n"
	if got := Message(out, "modules"); !strings.Contains(got, "entry number 1") || strings.HasPrefix(got, " ") {
		t.Errorf("Message = %q", got)
	}
	if got := Message(out, "releases"); got != "" {
		t.Errorf("Message for another table = %q", got)
	}
}

func TestRootCmdAndMain(t *testing.T) {
	var out, errb bytes.Buffer
	cmd := RootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs([]string{"--site", site(t), "--work", filepath.Join(t.TempDir(), "w"), "--hugo", filepath.Join(t.TempDir(), "no-such-hugo")})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("a missing hugo binary passed")
	}
	if !strings.Contains(err.Error(), "no-such-hugo") {
		t.Errorf("the start failure is not the error reported: %v", err)
	}
	cmd = RootCmd()
	cmd.SetArgs([]string{"extra"})
	cmd.SetErr(&errb)
	if err := cmd.Execute(); err == nil {
		t.Error("a positional argument was accepted")
	}
	// The default work directory is under the site and is removed afterwards.
	s := site(t)
	cmd = RootCmd()
	cmd.SetErr(&errb)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--site", s, "--hugo", "true"})
	if err := cmd.Execute(); err == nil {
		t.Error("a hugo that accepts every damaged card passed")
	}
	if _, err := os.Stat(filepath.Join(s, ".keyguard")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the default work directory was left behind: %v", err)
	}
	code := -1
	osExit = func(c int) { code = c }
	defer func() { osExit = os.Exit }()
	old := os.Args
	os.Args = []string{"keyguard", "--site", t.TempDir(), "--hugo", "no-such-hugo"}
	defer func() { os.Args = old }()
	main()
	if code != 1 {
		t.Errorf("main exited %d, want 1", code)
	}
}

// TestTheRealSite runs the real hugo on the real site, the one measurement
// that no fake can stand in for. CI always has hugo; a developer without it
// sees an explicit skip, and `go run ./tools/keyguard` is the check itself.
func TestTheRealSite(t *testing.T) {
	hugo, err := exec.LookPath("hugo")
	if err != nil {
		t.Skip("hugo is not installed: run `go run ./tools/keyguard` where it is")
	}
	var out bytes.Buffer
	if err := Run(hugoRunner(hugo), "../..", t.TempDir(), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	// The command's own default (a relative site, the work directory under it)
	// must build too: hugo resolves a relative --config against the source.
	out.Reset()
	cmd := RootCmd()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--site", "../..", "--hugo", hugo})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("--site ../.. with the default work directory: %v\n%s", err, out.String())
	}
	if _, err := os.Stat("../../.keyguard"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the default work directory was left behind: %v", err)
	}
}
