# go-agentsync.github.io

The landing page for [go-agentsync](https://github.com/go-agentsync), built with
Hugo on the shared [landingkit](https://github.com/go-fleettools/landingkit)
module and deployed by GitHub Actions to <https://go-agentsync.github.io/>.

The brand colours in `hugo.toml` are generated from `static/img/logo.svg`
(`landingkit brand static/img/logo.svg`), never chosen by hand. Cards stay short:
one line, one number, a link; the detail is in each repository's README.

Adding a repository means a `[[params.modules]]` block **and** its name in the
list in `.github/workflows/ci.yml`; a new agentscope release means a
`[[params.releases]]` block. Pages must build from the workflow, not from a branch.

Every key of a release or module card is mandatory and must be a non-blank
string: `repo`, `tag` and `what` in a `[[params.releases]]` block; `name`, `tag`
and `blurb` in a `[[params.modules]]` block. A key that is missing, empty,
blank or of another type (an array, a number, a boolean, a table) fails the
build with a message naming the block, its number and the key. The call-to-action
row (`[[params.cta]]`) is rendered by the landingkit module, which owns its keys;
they are not checked here. `go run ./tools/keyguard` proves the check: for each
of those keys it damages the key in the FIRST entry of its table, once per kind
of damage, builds the site, and asserts that Hugo refuses each one. Entry 2 and
later are held by the same loop in the layout, but are not damaged by the tool
(needs `hugo` on the PATH; `go test ./tools/...` covers the tool, and fails if
the keys the cards render and the keys the tool damages drift apart).

```sh
hugo server
```

BSD-3-Clause.
