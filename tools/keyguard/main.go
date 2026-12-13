// Command keyguard proves, by its effect, that layouts/index.html refuses a
// card whose data is incomplete.
//
// For every key a card renders it damages that key in the first entry of its
// table (deleted, set to "", set to blanks) in a copy of hugo.toml, runs hugo
// on the site with that copy as its configuration, and asserts two things:
// hugo exits non-zero, and its output names the table, the entry number and
// the key. It first builds with the untouched configuration and asserts exit
// 0, so a refusal is never a build that was broken anyway.
//
// Usage: keyguard [-site DIR] [-hugo PATH] [-work DIR]
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// guarded lists, per [[params.TABLE]], the keys a card renders. It is typed
// here on purpose, apart from layouts/index.html: a check that read the
// layout's own table would agree with the layout whatever it left out.
var guarded = []struct {
	Table string
	Keys  []string
}{
	{"releases", []string{"repo", "tag", "what"}},
	{"modules", []string{"name", "tag", "blurb"}},
}

// Damage is one way to break a key.
type Damage string

const (
	Deleted Damage = "deleted"
	Empty   Damage = "empty"
	Blank   Damage = "blank"
)

var damages = []Damage{Deleted, Empty, Blank}

// Damaged returns toml with key damaged in the first [[params.table]] entry.
// It fails if the entry or the key is not there, so a typo cannot pass as a
// refusal.
func Damaged(toml, table, key string, d Damage) (string, error) {
	lines := strings.Split(toml, "\n")
	header := "[[params." + table + "]]"
	in := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if !in {
			in = t == header
			continue
		}
		if strings.HasPrefix(t, "[") {
			break
		}
		if !strings.HasPrefix(t, key) || !strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(t, key)), "=") {
			continue
		}
		switch d {
		case Deleted:
			lines = append(lines[:i], lines[i+1:]...)
		case Empty:
			lines[i] = "  " + key + ` = ""`
		case Blank:
			lines[i] = "  " + key + ` = "   "`
		default:
			return "", fmt.Errorf("unknown damage %q", d)
		}
		return strings.Join(lines, "\n"), nil
	}
	return "", fmt.Errorf("no key %q in the first %s entry", key, header)
}

// Runner builds the site in site with config as its configuration file,
// publishing under dest. It returns hugo's exit status and combined output; a
// failure to start hugo is an error, never a status.
type Runner func(site, config, dest string) (status int, out string, err error)

func hugoRunner(hugo string) Runner {
	return func(site, config, dest string) (int, string, error) {
		cmd := exec.Command(hugo, "--minify", "--source", site, "--config", config, "--destination", dest)
		var buf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &buf, &buf
		err := cmd.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), buf.String(), nil
		}
		if err != nil {
			return -1, "", err
		}
		return 0, buf.String(), nil
	}
}

// Result is one measured refusal.
type Result struct {
	Table, Key string
	Damage     Damage
	Status     int
	Message    string
	OK         bool
	Why        string
}

// Message extracts the guard's own line from hugo's output.
func Message(out, table string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "[[params."+table+"]] entry number 1 ") {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// build runs the site with toml as its configuration, written under work.
func build(run Runner, site, work, toml string) (int, string, error) {
	config := filepath.Join(work, "hugo.toml")
	if err := os.WriteFile(config, []byte(toml), 0o644); err != nil {
		return 0, "", err
	}
	return run(site, config, filepath.Join(work, "public"))
}

// Check applies one damage to the site's configuration and judges the build.
func Check(run Runner, site, work, table, key string, d Damage) (Result, error) {
	r := Result{Table: table, Key: key, Damage: d}
	src, err := os.ReadFile(filepath.Join(site, "hugo.toml"))
	if err != nil {
		return r, err
	}
	broken, err := Damaged(string(src), table, key, d)
	if err != nil {
		return r, err
	}
	status, out, err := build(run, site, work, broken)
	if err != nil {
		return r, err
	}
	r.Status, r.Message = status, Message(out, table)
	switch {
	case status == 0:
		r.Why = "hugo exited 0: the damaged card was accepted"
	case !strings.Contains(r.Message, fmt.Sprintf("%q key", key)):
		r.Why = "hugo failed, but not with the guard's message naming the table, entry 1 and the key"
	default:
		r.OK = true
	}
	return r, nil
}

// Run does the whole check and reports on out; it returns an error if any
// refusal was not observed. work is a scratch directory the caller owns.
func Run(run Runner, site, work string, out io.Writer) error {
	if err := os.MkdirAll(work, 0o755); err != nil {
		return err
	}
	src, err := os.ReadFile(filepath.Join(site, "hugo.toml"))
	if err != nil {
		return err
	}
	status, o, err := build(run, site, work, string(src))
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "control (undamaged configuration): exit %d\n", status)
	if status != 0 {
		return fmt.Errorf("the undamaged site does not build (exit %d): %s", status, o)
	}
	bad := 0
	for _, g := range guarded {
		for _, k := range g.Keys {
			for _, d := range damages {
				r, err := Check(run, site, work, g.Table, k, d)
				if err != nil {
					return err
				}
				verdict := "refused"
				if !r.OK {
					verdict, bad = "NOT REFUSED: "+r.Why, bad+1
				}
				fmt.Fprintf(out, "%s.%s %s: exit %d, %s\n    %s\n", g.Table, k, d, r.Status, verdict, r.Message)
			}
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d damaged card(s) were not refused", bad)
	}
	return nil
}

var osExit = os.Exit

// RootCmd is the command; tests drive it with SetArgs/SetOut/SetErr.
func RootCmd() *cobra.Command {
	var site, hugo, work string
	cmd := &cobra.Command{
		Use:           "keyguard",
		Short:         "assert that the site build refuses a card with a missing, empty or blank key",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if work == "" {
				work = filepath.Join(site, ".keyguard")
			}
			defer os.RemoveAll(work)
			return Run(hugoRunner(hugo), site, work, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&site, "site", ".", "the site directory")
	cmd.Flags().StringVar(&hugo, "hugo", "hugo", "the hugo binary")
	cmd.Flags().StringVar(&work, "work", "", "scratch directory, removed afterwards (default: SITE/.keyguard)")
	return cmd
}

func main() {
	if err := RootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "keyguard:", err)
		osExit(1)
	}
}
