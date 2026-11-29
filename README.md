# diffview

A local web viewer for reviewing [jj](https://jj-vcs.dev) diffs: syntax-highlighted, with expandable
context, unified and split layouts, word-level highlights, a change list for picking one change or a
range, a file tree, keyboard navigation and live refresh. One Go binary, no JS build step.

## Install

    go install ./cmd/diffview        # or: go build -o diffview ./cmd/diffview

Needs `jj` on `PATH`.

## Use

Run it inside a jj workspace:

    diffview                 # the working-copy change (@)
    diffview @-              # one change
    diffview main..@         # a contiguous range of changes, shown as one diff
    diffview @-- @- @        # several revsets: combined, must be contiguous

The arguments only choose what is shown first; the page can select any other change or range.

Flags: `--port N`, `--no-open` (just print the URL) and `--scan-interval D` (default `2s`; `0` =
never). The server binds to 127.0.0.1 only and runs until Ctrl-C. The browser is opened with `open`
(or `xdg-open`). Without `--port`, each repo gets its own port derived from its path, the same on
every run, so the preferences and "viewed" marks the browser keeps per origin survive restarts; if
that port is in use a free one is taken and diffview says so.

### In the page

- **Changes** (sidebar, top): the `jj log` list. Click a change to view it, shift-click another to
  view the range between them. The box above takes any revset (empty = your default log). Older
  immutable history (trunk, tagged releases) is folded under "Immutable history" at the end of the
  list; open it to browse and select those changes too, a page at a time.
- **Files** (sidebar, bottom): the changed files as a tree, or *All files* at the newest selected
  change. Clicking an unchanged file shows it as plain highlighted code.
- Each file has a **Viewed** box; a viewed file collapses and is dimmed in the tree until its diff
  changes.
- The URL holds the selection and position, so reload, back/forward and sharing a link work.
- Keys: `j`/`k` file, `n`/`p` hunk, `[`/`]` older/newer change, `t` find file, `v` viewed,
  `x` collapse, `e` whole file, `u`/`s` unified/split, `w` wrap, `b` sidebar, `r` reload, `?` help.

### Live refresh

diffview snapshots only when you load or reload the page; background polling is read-only. That
is: the working copy is snapshotted at start and on every page load / **Reload** — as any jj
command of yours would — and at no other time. While a page is open, diffview only *reads*: the operation log every second, and the size and
modification time of tracked files every couple of seconds. When either changes, the page offers a
"Repository changed — Reload" pill instead of changing under you. Nothing is written to the repo in
the background, so diffview cannot collide with a jj command you or an agent are running. (Newly
created files that jj does not track yet are picked up by the next Reload, not by the pill.)

## Develop

    go vet ./... && go test ./...
    node --test 'web/test/*.test.js'
    testdata/mkrepo.sh /tmp/fixture && (cd /tmp/fixture && diffview '@---::@')

See `docs/design.md` for the architecture and API.
