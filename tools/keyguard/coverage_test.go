package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const layoutPath = "../../layouts/index.html"

func readLayout(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(layoutPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var (
	actionRe   = regexp.MustCompile(`(?s)\{\{(.*?)\}\}`)
	bareField  = regexp.MustCompile(`(?:^|[\s(|])\.([a-z]\w*)`)
	varField   = regexp.MustCompile(`\$\w*\.([a-z]\w*)`)
	requiredRe = regexp.MustCompile(`\(dict "table" "(\w+)" "entries" [^()]*? "keys" \(slice((?: "\w+")+)\)\)`)
)

// What holds the typed `guarded` table to the layout (the promise in the
// comment above it): the keys the card markup renders, read from the layout
// itself, are all in `guarded`, and so is every key the layout's own table
// requires, and no other. A 7th key rendered on a card, or a key dropped from
// one side, fails here.
func TestGuardedCoversEveryKeyTheCardsRender(t *testing.T) {
	layout := readLayout(t)

	guardedKeys := map[string][]string{}
	for _, g := range guarded {
		guardedKeys[g.Table] = slices.Sorted(slices.Values(g.Keys))
	}

	// 1. The layout's own table of required keys equals guarded, both ways.
	required := map[string][]string{}
	for _, m := range requiredRe.FindAllStringSubmatch(layout, -1) {
		keys := strings.Fields(strings.ReplaceAll(m[2], `"`, ""))
		required[m[1]] = slices.Sorted(slices.Values(keys))
	}
	if len(required) == 0 {
		t.Fatal("no table of required keys found in the layout: the pattern no longer matches it")
	}
	if len(required) != len(guardedKeys) {
		t.Errorf("the layout requires tables %v, keyguard guards %v", required, guardedKeys)
	}
	for table, keys := range guardedKeys {
		if !slices.Equal(required[table], keys) {
			t.Errorf("[[params.%s]]: the layout requires %v, keyguard guards %v", table, required[table], keys)
		}
	}

	// 2. Every key a card line renders is guarded, for one table at least.
	cards, keysSeen := 0, map[string]bool{}
	for n, line := range strings.Split(layout, "\n") {
		if !strings.Contains(line, `class="card"`) {
			continue
		}
		fields := map[string]bool{}
		for _, a := range actionRe.FindAllStringSubmatch(line, -1) {
			for _, re := range []*regexp.Regexp{bareField, varField} {
				for _, f := range re.FindAllStringSubmatch(a[1], -1) {
					fields[f[1]] = true
				}
			}
		}
		if len(fields) == 0 {
			continue
		}
		cards++
		covered := false
		for _, keys := range guardedKeys {
			all := true
			for f := range fields {
				all = all && slices.Contains(keys, f)
			}
			covered = covered || all
		}
		if !covered {
			t.Errorf("layouts/index.html:%d renders %v on a card, and no table of keyguard's guarded list holds them all", n+1, slices.Sorted(mapKeys(fields)))
		}
		for f := range fields {
			keysSeen[f] = true
		}
	}
	// A reader that found nothing proves nothing.
	if cards < 2 {
		t.Fatalf("only %d card line(s) with fields found: the pattern no longer reads the layout", cards)
	}
	for _, g := range guarded {
		for _, k := range g.Keys {
			if !keysSeen[k] {
				t.Errorf("keyguard guards %s.%s but no card renders it (or the reader missed it)", g.Table, k)
			}
		}
	}
}

func mapKeys(m map[string]bool) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// dataVar is a variable of the layout that holds a value from hugo.toml.
var dataVar = regexp.MustCompile(`\$(?:r|m|e)\b`)

// unquotedData returns the data variables of one action that are not inside a
// (partial "inert.html" ...) group. Text in "..." or `...` is skipped.
func unquotedData(action string) []string {
	var bad []string
	var stack []int // positions of the open parentheses
	for i := 0; i < len(action); i++ {
		switch c := action[i]; c {
		case '"':
			for i++; i < len(action) && action[i] != '"'; i++ {
				if action[i] == '\\' {
					i++
				}
			}
		case '`':
			for i++; i < len(action) && action[i] != '`'; i++ {
			}
		case '(':
			stack = append(stack, i)
		case ')':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case '$':
			loc := dataVar.FindStringIndex(action[i:])
			if loc == nil || loc[0] != 0 {
				continue
			}
			ok := false
			for _, p := range stack {
				ok = ok || strings.HasPrefix(action[p:], `(partial "inert.html"`)
			}
			if !ok {
				bad = append(bad, action[i:i+loc[1]])
			}
			i += loc[1] - 1
		}
	}
	return bad
}

// Every errorf of the layout that names a value from hugo.toml does it through
// the inert partial, which the partial's comment promises.
func TestEveryErrorfNamesDataThroughInert(t *testing.T) {
	layout := readLayout(t)
	n := 0
	for _, a := range actionRe.FindAllStringSubmatch(layout, -1) {
		if !strings.Contains(a[1], "errorf") || strings.HasPrefix(strings.TrimSpace(a[1]), "/*") {
			continue
		}
		n++
		if bad := unquotedData(a[1]); len(bad) > 0 {
			t.Errorf("an errorf names %v outside (partial \"inert.html\" ...): %.120s", bad, strings.TrimSpace(a[1]))
		}
		if strings.Contains(a[1], "%v") {
			t.Errorf("an errorf formats with %%v, which is how an unquoted value got in: %.120s", strings.TrimSpace(a[1]))
		}
	}
	if n < 5 {
		t.Fatalf("%d errorf action(s) found: the pattern no longer reads the layout", n)
	}
	// The checker itself: it flags what it should.
	for _, c := range []struct {
		action string
		bad    int
	}{
		{`errorf "x %s" $r.repo`, 1},
		{`errorf "x %s" (partial "inert.html" $r.repo)`, 0},
		{`errorf "(x) %s" (printf "%q" $m.name)`, 1},
		{`errorf "x %s %s" (partial "inert.html" $e) $m`, 1},
		{`errorf "x %d" (add $i 1)`, 0},
	} {
		if got := unquotedData(c.action); len(got) != c.bad {
			t.Errorf("unquotedData(%s) = %v, want %d", c.action, got, c.bad)
		}
	}
}
