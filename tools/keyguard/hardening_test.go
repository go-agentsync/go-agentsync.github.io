package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// killedRun lays out what a killed run leaves in a work directory: the marker
// and the copied configuration.
func killedRun(t *testing.T) string {
	t.Helper()
	w := t.TempDir()
	for _, f := range []string{workMarker, "hugo.toml"} {
		if err := os.WriteFile(filepath.Join(w, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func readAll(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A forged marker with a symlink under public used to carry the victim from 8
// to 37262 bytes (a symlinked index.html) and put logo.svg into a symlinked
// img directory. The EFFECT is asserted: the victim keeps its 8 bytes, the
// directory behind the link stays empty, hugo never starts.
func TestForgedDebrisWithASymlinkUnderPublicIsRefusedAndNothingIsWritten(t *testing.T) {
	victim := filepath.Join(t.TempDir(), "victim.txt")
	if err := os.WriteFile(victim, []byte("8 bytes!"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	for _, c := range []struct{ name, link, target string }{
		{"file", "index.html", victim},
		{"dir", "img", outside},
		{"nested", filepath.Join("a", "img"), outside},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := killedRun(t)
			link := filepath.Join(w, "public", c.link)
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(c.target, link); err != nil {
				t.Skip("no symlinks here:", err)
			}
			err := Run(never(t), site(t), w, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), "symlink") || !strings.Contains(err.Error(), link) {
				t.Fatalf("a symlink under public was not refused by name: %v", err)
			}
			if got := readAll(t, victim); string(got) != "8 bytes!" {
				t.Errorf("the victim is now %d bytes: %q", len(got), got)
			}
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Errorf("something was written behind the link: %v, %v", entries, err)
			}
			if _, err := os.Lstat(link); err != nil {
				t.Errorf("the refused directory lost the link: %v", err)
			}
		})
	}
}

// A non-empty public is refused even without a symlink in it, and left intact.
func TestDebrisWithAFilledPublicIsRefusedAndKept(t *testing.T) {
	w := killedRun(t)
	f := filepath.Join(w, "public", "index.html")
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Run(never(t), site(t), w, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("a filled public was taken over: %v", err)
	}
	if got := readAll(t, f); string(got) != "keep" {
		t.Errorf("public/index.html is now %q", got)
	}
}

// A symlinked PARENT used to be followed: the configuration was written
// through it. Nothing may appear behind the link, however the path is spelled
// (a ".." after the link is the case where the two halves of a check can
// disagree, so the spelling is settled once).
func TestASymlinkedParentOfWorkIsRefusedAndNothingIsWrittenThroughIt(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	for _, w := range []string{
		filepath.Join(link, "w"),
		filepath.Join(link, "deep", "er", "w"),
		link + "//w",
		link + "/./w",
	} {
		err := Run(never(t), site(t), w, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "symlink") || !strings.Contains(err.Error(), link) ||
			!strings.HasPrefix(err.Error(), "refused before any write: ") {
			t.Errorf("--work %q: a symlinked parent was not refused by name: %v", w, err)
		}
		if entries, err := os.ReadDir(real); err != nil || len(entries) != 0 {
			t.Errorf("--work %q: written through the link: %v, %v", w, entries, err)
		}
	}
	// link/../w is spelled by the one canonical form: base/w, no link followed.
	w := filepath.Join(link, "..", "w")
	if got, err := canonical(w); err != nil || got != filepath.Join(base, "w") {
		t.Errorf("canonical(%q) = %q, %v", w, got, err)
	}
}

// The report is bounded: a hostile guard line of 4 MiB and a control failure
// of 4 MiB both come out short, and say they were cut.
func TestTheReportIsBoundedAndSaysItWasTruncated(t *testing.T) {
	huge := strings.Repeat("A", 4<<20)
	m := Message("ERROR [[params.releases]] entry number 1 "+huge+"\n", "releases")
	if len(m) > maxMessage+100 || !strings.Contains(m, "truncated") {
		t.Errorf("Message of a 4 MiB line: %d bytes, %.60q...", len(m), m[max(0, len(m)-60):])
	}
	failing := func(string, string, string) (int, string, error) { return 2, huge, nil }
	err := Run(failing, site(t), t.TempDir(), &bytes.Buffer{})
	if err == nil || len(err.Error()) > 4*maxExcerpt || !strings.Contains(err.Error(), "truncated") {
		n := 0
		if err != nil {
			n = len(err.Error())
		}
		t.Errorf("a 4 MiB control failure gave a %d-byte error: %v", n, err != nil)
	}
	// 1 MiB of output on every one of the 42 damaged builds: the report stays small.
	var out bytes.Buffer
	flood := func(_, config string, _ string) (int, string, error) {
		b, _ := os.ReadFile(config)
		if string(b) == sample {
			return 0, "", nil
		}
		return 1, "ERROR [[params.releases]] entry number 1 " + strings.Repeat("x", 1<<20) + "\n", nil
	}
	_ = Run(flood, site(t), t.TempDir(), &out)
	if out.Len() > 256<<10 {
		t.Errorf("the report of 42 hostile builds is %d bytes", out.Len())
	}
	t.Logf("report of 42 builds with 1 MiB each: %d bytes", out.Len())
}

// A cut never leaves a broken rune: the head round-trips through Quote.
func TestTruncateCutsOnARuneBoundary(t *testing.T) {
	s := strings.Repeat("é", 10)
	got := truncate(s, 5) // 5 bytes = 2 runes and half of a third
	if !strings.HasPrefix(got, "éé [truncated: 4 of 20 bytes shown]") {
		t.Errorf("truncate: %q", got)
	}
	if truncate("abc", 3) != "abc" {
		t.Error("a text within the bound was changed")
	}
}
