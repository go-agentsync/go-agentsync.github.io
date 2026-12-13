package main

import (
	"bytes"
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

// fakeSite writes the files copySite expects.
func fakeSite(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(d, "hugo.toml"), []byte(sample), 0o644))
	must(os.WriteFile(filepath.Join(d, "go.mod"), []byte("module x\n"), 0o644))
	must(os.WriteFile(filepath.Join(d, "go.sum"), nil, 0o644))
	must(os.MkdirAll(filepath.Join(d, "layouts"), 0o755))
	must(os.WriteFile(filepath.Join(d, "layouts", "index.html"), []byte("x"), 0o644))
	return d
}

// runnerFor refuses a damaged copy with msg, or accepts it when accept is set.
func runnerFor(accept bool, msg string) Runner {
	return func(dir string) (int, string, error) {
		b, err := os.ReadFile(filepath.Join(dir, "hugo.toml"))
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
	site := fakeSite(t)
	work := filepath.Join(t.TempDir(), "w")
	good := `hugo.toml: [[params.releases]] entry number 1 (1-based; a, tag v1) has a missing, empty or blank "what" key`

	r, err := Check(runnerFor(false, good), site, work, "releases", "what", Deleted)
	if err != nil || !r.OK || r.Status != 1 {
		t.Errorf("a refusal with the right message: %+v, %v", r, err)
	}
	r, _ = Check(runnerFor(true, ""), site, work, "releases", "what", Deleted)
	if r.OK || r.Status != 0 {
		t.Errorf("an accepted damaged card counted as refused: %+v", r)
	}
	// Non-zero exit, but about another key: not this guard.
	r, _ = Check(runnerFor(false, strings.Replace(good, `"what"`, `"tag"`, 1)), site, work, "releases", "what", Deleted)
	if r.OK {
		t.Errorf("a refusal naming another key counted: %+v", r)
	}
	// Non-zero exit with no guard message at all (a build broken anyway).
	r, _ = Check(runnerFor(false, "unrelated failure"), site, work, "releases", "what", Deleted)
	if r.OK {
		t.Errorf("an unrelated failure counted as a refusal: %+v", r)
	}
	// The scratch copy is damaged; the source is not.
	b, _ := os.ReadFile(filepath.Join(site, "hugo.toml"))
	if string(b) != sample {
		t.Error("the source site was modified")
	}
}

func TestRunReportsEveryKeyAndFailsOnAnAcceptedCard(t *testing.T) {
	site := fakeSite(t)
	var out bytes.Buffer
	// Refuses every damage with the right message for whichever key was damaged.
	refuse := func(dir string) (int, string, error) {
		b, _ := os.ReadFile(filepath.Join(dir, "hugo.toml"))
		if string(b) == sample {
			return 0, "", nil
		}
		var msgs []string
		for _, g := range guarded {
			for _, k := range g.Keys {
				msgs = append(msgs, "[["+"params."+g.Table+"]] entry number 1 (x) has a missing, empty or blank \""+k+"\" key")
			}
		}
		// Only the damaged key's line must be present: find it by diffing against sample.
		for _, m := range msgs {
			key := m[strings.Index(m, `blank "`)+len(`blank "`):]
			key = key[:strings.Index(key, `"`)]
			table := m[len("[[params."):strings.Index(m, "]]")]
			if _, err := Damaged(sample, table, key, Deleted); err != nil {
				continue
			}
			for _, d := range damages {
				if x, _ := Damaged(sample, table, key, d); x == string(b) {
					return 1, m + "\n", nil
				}
			}
		}
		return 1, "unrelated\n", nil
	}
	if err := Run(refuse, site, filepath.Join(t.TempDir(), "w"), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	want := 0
	for _, g := range guarded {
		want += len(g.Keys) * len(damages)
	}
	if got := strings.Count(out.String(), ": exit 1, refused"); got != want {
		t.Errorf("%d refusals reported, want %d\n%s", got, want, out.String())
	}
	out.Reset()
	if err := Run(runnerFor(true, ""), site, filepath.Join(t.TempDir(), "w"), &out); err == nil {
		t.Error("a build that accepts every damaged card passed")
	}
	// A control that fails is not a measurement.
	if err := Run(func(string) (int, string, error) { return 2, "boom", nil }, site, filepath.Join(t.TempDir(), "w"), &out); err == nil {
		t.Error("a failing control passed")
	}
}

func TestRootCmdAndMain(t *testing.T) {
	var out, errb bytes.Buffer
	cmd := RootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs([]string{"--site", fakeSite(t), "--hugo", filepath.Join(t.TempDir(), "no-such-hugo")})
	if err := cmd.Execute(); err == nil {
		t.Fatal("a missing hugo binary passed")
	}
	cmd = RootCmd()
	cmd.SetArgs([]string{"extra"})
	cmd.SetErr(&errb)
	if err := cmd.Execute(); err == nil {
		t.Error("a positional argument was accepted")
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
	if err := Run(hugoRunner(hugo), "../..", filepath.Join(t.TempDir(), "w"), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
}
