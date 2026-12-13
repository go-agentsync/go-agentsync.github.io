// Command keyguard proves, by its effect, that layouts/index.html refuses a
// card whose data is incomplete.
//
// For every key a card renders it damages that key in the first entry of its
// table (deleted, set to "", to blanks, to an array, a boolean, a number, a
// table) in a copy of hugo.toml. The site itself is not copied: it runs hugo
// on the site, in place, with that copy as its configuration, and asserts two things:
// hugo exits non-zero, and its output names the table, the entry number and
// the key. It first builds with the untouched configuration and asserts exit
// 0, so a refusal is never a build that was broken anyway.
//
// Usage: keyguard [-site DIR] [-hugo PATH] [-work DIR]
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
)

// guarded lists, per [[params.TABLE]], the keys a card renders. It is typed
// here on purpose, apart from the layout's own table of required keys: a check
// that read that table would agree with the layout whatever it left out. What
// holds the two together is TestGuardedCoversEveryKeyTheCardsRender
// (coverage_test.go): it reads the keys the card markup in layouts/index.html
// renders, and the layout's table, and fails unless guarded holds them all.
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
	Array   Damage = "array"
	Bool    Damage = "boolean"
	Number  Damage = "number"
	Table   Damage = "table"
)

var damages = []Damage{Deleted, Empty, Blank, Array, Bool, Number, Table}

// replacement is the TOML value a damage puts in place of the key's own.
var replacement = map[Damage]string{
	Empty:  `""`,
	Blank:  `"   "`,
	Array:  `[]`,
	Bool:   `false`,
	Number: `0`,
	Table:  `{}`,
}

// maxConfig bounds a configuration file on both sides: the one read from the
// site and the damaged copy written for hugo.
const maxConfig = 1 << 20

// maxOutput bounds the hugo output kept per build.
const maxOutput = 1 << 20

// buildTimeout bounds one hugo run.
var buildTimeout = 2 * time.Minute

// inert renders untrusted text (hugo's output, which carries the site's own
// data) as ONE quoted line that the Actions runner cannot read as a command.
// The runner finds a V1 command (`##[name]`) anywhere in a line and a V2
// command (`::name::`) after leading blanks, and acts on add-mask and
// stop-commands without any opt-in, so %q alone is not enough: it leaves both
// sequences intact in the middle of a line. Both are broken here with a Go
// escape, so strconv.Unquote still returns the original text.
func inert(s string) string {
	q := strconv.Quote(s)
	q = strings.ReplaceAll(q, "##[", `##\x5b`)
	return strings.ReplaceAll(q, "::", `:\x3a`)
}

// regular refuses, by name, anything that is not a regular file: a FIFO would
// block the open forever and a symlink would be followed out of the tree.
func regular(path string) error {
	fi, err := os.Lstat(path)
	if err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file (mode %v): refused", path, fi.Mode().Type())
	}
	return err
}

// readConfig reads a configuration file of at most maxConfig bytes.
func readConfig(path string) (string, error) {
	if err := regular(path); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	s, err := readLimited(f)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// readLimited reads r, refusing more than maxConfig bytes.
func readLimited(r io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxConfig+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxConfig {
		return "", fmt.Errorf("larger than %d bytes: refused", maxConfig)
	}
	return string(b), nil
}

// writeConfig writes a configuration of at most maxConfig bytes to path,
// which is either absent or a regular file.
func writeConfig(path, toml string) error {
	if len(toml) > maxConfig {
		return fmt.Errorf("the damaged configuration is larger than %d bytes: refused", maxConfig)
	}
	if err := regular(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.WriteFile(path, []byte(toml), 0o644)
}

// capped keeps the first max bytes written to it and drops the rest, without
// ever failing a write.
type capped struct {
	buf bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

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
		if d == Deleted {
			lines = append(lines[:i], lines[i+1:]...)
			return strings.Join(lines, "\n"), nil
		}
		v, ok := replacement[d]
		if !ok {
			return "", fmt.Errorf("unknown damage %q", d)
		}
		lines[i] = "  " + key + " = " + v
		return strings.Join(lines, "\n"), nil
	}
	return "", fmt.Errorf("no key %q in the first %s entry", key, header)
}

// Runner builds the site in site with config as its configuration file,
// publishing under dest. It returns hugo's exit status and combined output; a
// failure to start hugo is an error, never a status.
type Runner func(site, config, dest string) (status int, out string, err error)

func hugoRunner(hugo string) Runner { return hugoRunnerCtx(context.Background(), hugo) }

// hugoRunnerCtx is hugoRunner under ctx: cancelling ctx (a SIGINT or SIGTERM
// to keyguard) kills hugo's whole process group, and later builds refuse to
// start.
func hugoRunnerCtx(parent context.Context, hugo string) Runner {
	return func(site, config, dest string) (int, string, error) {
		if err := parent.Err(); err != nil {
			return -1, "", fmt.Errorf("interrupted before hugo started: %w", err)
		}
		// hugo resolves a relative --config against the source, not the
		// working directory: pass absolute paths.
		for _, p := range []*string{&site, &config, &dest} {
			if abs, err := filepath.Abs(*p); err == nil {
				*p = abs
			}
		}
		ctx, cancel := context.WithTimeout(parent, buildTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, hugo, "--minify", "--source", site, "--config", config, "--destination", dest)
		buf := &capped{max: maxOutput}
		cmd.Stdout, cmd.Stderr = buf, buf
		// hugo starts children (the go command, for modules): on a timeout
		// the whole process group is killed, not only hugo.
		ownGroup(cmd)
		cmd.WaitDelay = 5 * time.Second
		// On EVERY way out - exit, timeout, signal - the group is killed:
		// a child that outlives hugo is not ours to leave running.
		defer killGroup(cmd)
		err := cmd.Run()
		if parent.Err() != nil {
			return -1, "", fmt.Errorf("interrupted by a signal: hugo's process group was killed")
		}
		if ctx.Err() != nil {
			return -1, "", fmt.Errorf("hugo did not finish within %v: killed", buildTimeout)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), buf.buf.String(), nil
		}
		if err != nil {
			return -1, "", err
		}
		return 0, buf.buf.String(), nil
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

// maxMessage bounds the guard's line kept in the report; maxExcerpt bounds
// the hugo output quoted when the control fails. Both are byte counts of the
// raw text, before quoting.
const (
	maxMessage = 2 << 10
	maxExcerpt = 4 << 10
)

// truncate keeps at most max bytes of s, cut on a rune boundary, and says so
// in the text when it cut.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s [truncated: %d of %d bytes shown]", s[:cut], cut, len(s))
}

// Message extracts the guard's own line from hugo's output, at most
// maxMessage bytes of it.
func Message(out, table string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "[[params."+table+"]] entry number 1 ") {
			return truncate(strings.TrimSpace(l), maxMessage)
		}
	}
	return ""
}

// build runs the site with toml as its configuration, written under work.
func build(run Runner, site, work, toml string) (int, string, error) {
	config := filepath.Join(work, "hugo.toml")
	if err := writeConfig(config, toml); err != nil {
		return 0, "", err
	}
	return run(site, config, filepath.Join(work, "public"))
}

// Check applies one damage to the site's configuration and judges the build.
func Check(run Runner, site, work, table, key string, d Damage) (Result, error) {
	r := Result{Table: table, Key: key, Damage: d}
	src, err := readConfig(filepath.Join(site, "hugo.toml"))
	if err != nil {
		return r, err
	}
	broken, err := Damaged(src, table, key, d)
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

// workMarker is the file prepare writes first in the work directory. A
// directory holding it, and nothing but what a run writes (hugo.toml, and an
// EMPTY public with no symlink anywhere under it), is the debris of a run that was killed: the next run may take it over. A
// directory without it (the site itself, say) is never touched.
const workMarker = ".keyguard-work"

// prepare makes work ready: absent (created, with any missing parent) or an
// existing EMPTY directory, or the leftovers of an earlier killed run (see
// workMarker). Anything else, and a symlink even with a trailing slash, is
// refused by name, so the run never deletes what it did not put there. The
// returned cleanup removes only what Run writes there, and the directories
// prepare itself created, deepest first.
func prepare(work string) (func(), error) {
	work, err := canonical(work)
	if err != nil {
		return func() {}, err
	}
	var made []string // directories created here, shallowest first
	undo := func() {
		for i := len(made) - 1; i >= 0; i-- {
			os.Remove(made[i])
		}
	}
	fi, err := os.Lstat(work)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		for p := work; ; p = filepath.Dir(p) {
			if _, err := os.Lstat(p); err == nil || !errors.Is(err, fs.ErrNotExist) || filepath.Dir(p) == p {
				break
			}
			made = append([]string{p}, made...)
		}
		if err := os.MkdirAll(work, 0o755); err != nil {
			undo()
			return func() {}, err
		}
	case err != nil:
		return func() {}, err
	case !fi.IsDir():
		return func() {}, fmt.Errorf("--work %s exists and is not a directory (mode %v): refused", work, fi.Mode().Type())
	default:
		entries, err := os.ReadDir(work)
		if err != nil {
			return func() {}, err
		}
		if len(entries) > 0 && !debris(entries) {
			return func() {}, fmt.Errorf("--work %s exists and is not empty: refused (keyguard deletes what it writes there)", work)
		}
		if len(entries) > 0 {
			if err := cleanPublic(filepath.Join(work, "public")); err != nil {
				return func() {}, err
			}
		}
	}
	remove := func() {
		os.Remove(filepath.Join(work, "hugo.toml"))
		os.RemoveAll(filepath.Join(work, "public"))
		os.Remove(filepath.Join(work, workMarker))
		undo()
	}
	if err := os.WriteFile(filepath.Join(work, workMarker), []byte("keyguard scratch directory\n"), 0o644); err != nil {
		remove()
		return func() {}, err
	}
	return remove, nil
}

// debris reports whether entries are exactly what a killed run leaves: the
// marker, and optionally the copied configuration and hugo's public directory.
// canonical returns work spelled once, absolute and clean (Clean also drops a
// trailing slash, which would make Lstat follow a symlink), after checking
// that no directory ABOVE it is a symlink. The returned spelling is the one
// every later step uses, so the check and the writes name the same path. A
// symlink owned by root is a system alias (/var and /tmp on macOS) and is
// accepted; the leaf is judged by prepare, with its own message.
func canonical(work string) (string, error) {
	abs, err := absPath(work)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	vol := filepath.VolumeName(abs)
	rest := strings.TrimPrefix(abs, vol)
	p := vol + string(filepath.Separator)
	parts := strings.Split(strings.Trim(rest, string(filepath.Separator)), string(filepath.Separator))
	for i, part := range parts {
		if part == "" || i == len(parts)-1 {
			break
		}
		p = filepath.Join(p, part)
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink != 0 && !systemAlias(fi) {
			// abs is returned WITH the error: a caller that dropped the
			// error would write through the link, which a test then sees.
			return abs, fmt.Errorf("--work %s: its parent %s is a symlink: refused (the run would write through it)", abs, p)
		}
	}
	return abs, nil
}

// cleanPublic accepts the public directory of a killed run only if it is an
// empty real directory: a symlink anywhere under it is refused by name, and
// so is anything left in it, since removing it later must never reach outside.
func cleanPublic(public string) error {
	fi, err := os.Lstat(public)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory: refused", public)
	}
	var found error
	err = filepath.WalkDir(public, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink: refused", p)
		}
		if p != public && found == nil {
			found = fmt.Errorf("%s is not empty (%s): refused", public, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return found
}

// absPath is replaceable so a test can make the working directory unknown,
// which no portable test can arrange on a real system.
var absPath = filepath.Abs

func debris(entries []fs.DirEntry) bool {
	marked := false
	for _, e := range entries {
		switch {
		case e.Name() == workMarker && e.Type().IsRegular():
			marked = true
		case e.Name() == "hugo.toml" && e.Type().IsRegular():
		case e.Name() == "public" && e.IsDir():
		default:
			return false
		}
	}
	return marked
}

// Run does the whole check and reports on out; it returns an error if any
// refusal was not observed. work is absent or an empty directory.
func Run(run Runner, site, work string, out io.Writer) error {
	// The spelling settled here is the one prepare checks and the builds
	// write to.
	work, err := canonical(work)
	if err != nil {
		return fmt.Errorf("refused before any write: %w", err)
	}
	cleanup, err := prepare(work)
	if err != nil {
		return err
	}
	defer cleanup()
	src, err := readConfig(filepath.Join(site, "hugo.toml"))
	if err != nil {
		return err
	}
	status, o, err := build(run, site, work, src)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "control (undamaged configuration): exit %d\n", status)
	if status != 0 {
		return fmt.Errorf("the undamaged site does not build (exit %d): %s", status, inert(truncate(o, maxExcerpt)))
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
				fmt.Fprintf(out, "%s.%s %s: exit %d, %s\n    %s\n", g.Table, k, d, r.Status, verdict, inert(r.Message))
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
			// A signal kills hugo's group (see hugoRunnerCtx); Run then
			// returns and its deferred cleanup removes what it wrote.
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return Run(hugoRunnerCtx(ctx, hugo), site, work, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&site, "site", ".", "the site directory")
	cmd.Flags().StringVar(&hugo, "hugo", "hugo", "the hugo binary")
	cmd.Flags().StringVar(&work, "work", "", "scratch directory: absent or empty, else refused; what the run writes there is removed afterwards (default: SITE/.keyguard)")
	return cmd
}

func main() {
	if err := RootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "keyguard:", err)
		osExit(1)
	}
}
