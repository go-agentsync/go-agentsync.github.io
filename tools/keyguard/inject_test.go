package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// readsAsCommand is the Actions runner's own reading of a log line, taken
// STRICTER than the runner: the V1 form (`##[name]`) is found anywhere in a
// line, the V2 form (`::name::`) after leading blanks; here `::` anywhere
// counts. Source: ActionCommand.TryParse / TryParseV2 in actions/runner, and
// docs.github.com/en/actions/reference/workflow-commands-for-github-actions.
func readsAsCommand(line string) bool {
	return strings.Contains(line, "##[") || strings.Contains(line, "::")
}

// hostile is text a hugo.toml value could carry into hugo's output.
var hostile = []string{
	"##[warning]x",
	"v1 ##[add-mask]secret",
	"a\n##[stop-commands]tok\nb",
	"::warning::x",
	"  ::stop-commands::tok",
	"x\r::add-mask::s",
	":::error::x",
	"####[error]x",
	"#\x5b#[warning]x",
	"##\x00[warning]x",
	" ::warning::x",
	`\x5b`,
	"",
}

// inert is the sink of untrusted text: one line, no command, same text back.
func TestInertNeverYieldsACommandAndRoundTrips(t *testing.T) {
	for _, s := range hostile {
		q := inert(s)
		if readsAsCommand(q) {
			t.Errorf("inert(%q) = %s reads as a workflow command", s, q)
		}
		for _, c := range []byte(q) {
			if c < 0x20 || c == 0x7f {
				t.Errorf("inert(%q) = %q holds the control byte %#x", s, q, c)
			}
		}
		if got, err := strconv.Unquote(q); err != nil || got != s {
			t.Errorf("inert(%q) = %s unquotes to %q, %v", s, q, got, err)
		}
	}
}

func FuzzInert(f *testing.F) {
	for _, s := range hostile {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		q := inert(s)
		if readsAsCommand(q) || strings.ContainsAny(q, "\n\r") {
			t.Fatalf("inert(%q) = %q", s, q)
		}
		if got, err := strconv.Unquote(q); err != nil || got != s {
			t.Fatalf("inert(%q) = %s does not round-trip: %q, %v", s, q, got, err)
		}
	})
}

// FuzzMessage drives the report's sink the way hugo's output reaches it: the
// guard's line is found among arbitrary text, is bounded, and once quoted
// reads as no command and as one line.
func FuzzMessage(f *testing.F) {
	for _, s := range hostile {
		f.Add(s, "releases")
	}
	f.Add(strings.Repeat("\xff##[add-mask]", 600), "modules")
	f.Fuzz(func(t *testing.T, out, table string) {
		m := Message("ERROR [["+"params."+table+"]] entry number 1 "+out+"\n", table)
		if len(m) > maxMessage+64 {
			t.Fatalf("Message is %d bytes", len(m))
		}
		q := inert(m)
		if readsAsCommand(q) || strings.ContainsAny(q, "\n\r") {
			t.Fatalf("inert(Message) = %q", q)
		}
		if got, err := strconv.Unquote(q); err != nil || got != m {
			t.Fatalf("inert(Message) does not round-trip: %v", err)
		}
	})
}

// The layout's own errorf sinks, measured on the real hugo: a repo and a tag
// carrying a newline, `::` and `##[` come out as inert text, on one line, and
// the build still fails (the data is wrong, and is named).
func TestRealHugoNamesHostileDataInertly(t *testing.T) {
	hugo, err := exec.LookPath("hugo")
	if err != nil {
		t.Skip("hugo is not installed: CI always has it")
	}
	src, err := readConfig("../../hugo.toml")
	if err != nil {
		t.Fatal(err)
	}
	const first = "  repo = \"agentscope\"\n  tag = \"v0.27.0\"\n"
	if !strings.Contains(src, first) {
		t.Fatal("the first release entry of hugo.toml is not the one this test damages")
	}
	hostileEntry := "  repo = \"zz\\n::error title=forged::x ##[warning]y\"\n  tag = \"v1 ##[add-mask]sec\\n::stop-commands::tok\"\n"
	cfg := filepath.Join(t.TempDir(), "hugo.toml")
	if err := writeConfig(cfg, strings.Replace(src, first, hostileEntry, 1)); err != nil {
		t.Fatal(err)
	}
	status, out, err := hugoRunner(hugo)("../..", cfg, filepath.Join(t.TempDir(), "public"))
	if err != nil || status == 0 {
		t.Fatalf("hugo accepted a release naming no module: status %d, %v", status, err)
	}
	if !strings.Contains(out, "names a repo that is in no [[params.modules]]") {
		t.Fatalf("the sink under test was not reached:\n%s", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if readsAsCommand(l) {
			t.Errorf("hugo printed a line that reads as a workflow command: %q", l)
		}
	}
}

// The property the name claims: whatever hugo's output says, NO line keyguard
// prints or returns reads as a workflow command, anywhere in the line. Both
// sinks are driven: the report line of every damaged build, and the error of a
// control that fails.
func TestHugoOutputCannotInjectAWorkflowCommand(t *testing.T) {
	s := site(t)
	for _, evil := range hostile {
		// The control's output reaches the error.
		failing := func(string, string, string) (int, string, error) {
			return 2, "ERROR tag " + evil + "\n", nil
		}
		err := Run(failing, s, t.TempDir(), &bytes.Buffer{})
		if err == nil || strings.Contains(err.Error(), "\n") || readsAsCommand(err.Error()) {
			t.Errorf("the control's output %q reached the error as: %v", evil, err)
		}
		// The guard's line reaches the report, with the data in its middle.
		var out bytes.Buffer
		sneaky := func(_, config, _ string) (int, string, error) {
			b, _ := os.ReadFile(config)
			if string(b) == sample {
				return 0, "", nil
			}
			return 1, "ERROR [[params.releases]] entry number 1 (" + evil + ") \"what\" key " + evil + "\n", nil
		}
		_ = Run(sneaky, s, t.TempDir(), &out)
		for _, l := range strings.Split(out.String(), "\n") {
			if readsAsCommand(l) {
				t.Fatalf("hugo output %q put a workflow command in the report: %q", evil, l)
			}
		}
	}
}
