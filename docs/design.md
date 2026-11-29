# diffview design notes

Handoff document: what exists after phase 1 and the contracts later phases build on. The overall
plan (phases, UX) lives outside the repo; this file describes the code as it is.

## Layout

    cmd/diffview/        flags + revset args, snapshot, resolve selection, listen, open browser
    internal/jj/         shells out to jj: Open, Snapshot, OpID, Log, Resolve, Diff, FileShow, FileList
    internal/diff/       parse.go: git-format diff -> []File; rows.go: File -> []Row
    internal/highlight/  Chroma -> one HTML string per line; css.go generates /chroma.css
    internal/server/     server.go: routes, Host/Origin guard, JSON helpers; handlers.go: endpoints
    internal/jjtest/     NewRepo(t): small temp jj repo shared by the jj and server tests
    web/                 embedded frontend (embed.go); js/ = ES modules, test/ = node tests
    testdata/mkrepo.sh   deterministic fixture repo (its header comment lists the changes)

## Selection

A selection is `from`..`to`: two revsets naming the oldest and newest change of a contiguous, linear
run (`from == to` for one change). The diff is `jj diff -r '(from)::(to)'`. The CLI resolves its
arguments to full change ids once at startup (`jj.Resolve`); the API accepts any revset.

## Row model

`/api/diff/file` runs `jj diff --git --context=<huge>` for one path, so the hunks span the whole
file and both sides are rebuilt from the diff itself (no `jj file show`; nothing can disagree with
the diff, and merges/conflicts need no special case). Each side is highlighted as one document, then
flattened to rows covering the entire file:

    {"type":"eq",  "oldNo":12, "newNo":14, "newHtml":"…"}      oldHtml only if it differs from newHtml
    {"type":"del", "oldNo":13, "oldHtml":"…"}
    {"type":"add", "newNo":15, "newHtml":"…"}

- `oldCr` / `newCr` (omitted when false): that side's line ends in CRLF. The `\r` is never in the
  HTML, so a line-ending-only change is a del/add pair with equal HTML and different flags.
- Within a change, `del` rows come before the `add` rows that replace them.
- An HTML field is omitted when the line is empty. HTML is escaped text plus
  `<span class="k">`-style Chroma classes (never nested); it is safe to assign to `innerHTML`.
- Binary, mode-only, empty and pure-rename files have `rows: []`.
- Collapsing, expansion and word diff are client-side; expansion never hits the server.

## API

All JSON. Errors: `{"error": "..."}` with 400 (jj rejected it, e.g. bad revset; empty or reversed
selection), 404 (no such path, path is a directory, file not in the diff), 403 (non-local Host or
Origin), 504 (jj exceeded `jj.Timeout`), 500.

`GET /api/log?revset=&limit=` — `revset` empty = the user's `revsets.log`; `limit` default 500.

    {"revset":"", "changes":[Change]}        newest first
    Change = {"changeId", "changePrefix" (shortest unique prefix), "commitId", "parents":[commitId],
              "description" (full, no trailing newline), "author":{"name","email"},
              "timestamp" (committer, RFC 3339), "bookmarks":[name], "empty", "conflict",
              "workingCopy", "immutable", "divergent"}

`GET /api/diff?from=&to=` — both empty = the CLI selection; only one given = that single change.

    {"from", "to", "changes":[Change], "files":[FileInfo], "added":N, "removed":N}
    FileInfo = {"path", "oldPath"? (renames/copies only), "status":"A|M|D|R|C", "binary",
                "added", "removed", "oldMode"?, "newMode"?}

`path` is the new path, or the old one for deleted files; it is the key for `/api/diff/file`.

`GET /api/diff/file?from=&to=&path=` — FileInfo fields plus:

    {"lang" (Chroma lexer name or ""), "oldNoEol", "newNoEol", "rows":[Row]}

`GET /api/file?rev=&path=` (`rev` default `@`) — `{"rev","path","lang","binary","noEol","lines":[html]}`;
`lines` is empty for binary files. Binary = contains a NUL byte (the rule jj's diff uses); other
non-UTF-8 bytes become U+FFFD, as in the diff. CRLF is stripped from `lines`.

`GET /api/tree?rev=` — `{"rev","files":[path]}`, every file at `rev`, sorted.

`POST /api/refresh` — snapshots the working copy; `{"opId"}`. Not in the original plan: it is how
"one snapshot on load/refresh" is done (the page calls it before `/api/diff`). `jj.OpID` is there
for the phase 2 change poller.

Also served: `/` (embedded `web/`), `/chroma.css` (generated; ends with a small override layer, see
`highlight/css.go`). Every response has `Cache-Control: no-store` and anti-framing headers.
`highlight.Language` gives display names: "" for plain text, "SQL" for `.sql` (PostgreSQL lexer).

## jj conventions

- Reads go through `Repo.read`, which adds `--ignore-working-copy`. Only `Snapshot` (`jj util
  snapshot`) touches the working copy: at startup and in `/api/refresh`.
- Revsets and paths are never interpolated into a shell: `--revisions=<revset>` and
  `root-file:"<path>"` filesets as separate argv entries. Commands run with cwd = repo root.
  `fileset` writes the string literal by hand (jj has no `\u` escapes; UTF-8 goes through raw).
- Every method takes a `context.Context` (handlers pass the request's) and is capped by `jj.Timeout`.
- `Resolve` checks the matched commits equal `from::to` as a set; `FileShow` turns jj's silent
  empty output for a directory into a "No such path" error.
- jj does not quote paths in `--git` output; `diff.headerPaths` explains how headers are split.
- Hunks are parsed by their header line counts, so content resembling diff headers is safe.

## Frontend

No framework, no build. `index.html` has `#topbar`, and `#layout` = `aside#sidebar` (hidden, empty —
phase 2's panels go here; grid column 1) + `main#main` (the scroll container, column 2).

    js/main.js       load (refresh -> /api/diff), top bar, view/wrap prefs, lazy-load observer
    js/fileview.js   one file: header, table (unified or split), gap bars, whole-file toggle
    js/collapse.js   pure: initialGaps, expandGap, segments, splitPairs, changePairs
    js/worddiff.js   pure: tokenize, wordDiff -> changed character ranges per side
    js/intraline.js  applies wordDiff ranges to cells (splits text nodes, wraps in span.wd)
    js/api.js, dom.js  fetch wrappers; h() element builder

DOM contract (for comments, keyboard nav, links):

- `section.file[data-path][data-status][data-lang]` > `.file-header` + `.file-body` > `table.diff.unified|split`.
- Line-number cells: `td.ln.old|new[data-side][data-line]` (number drawn by CSS from `data-line`).
- Code cells: `td.code.old|new[data-row][data-side]` (+ `.add`/`.del`/`.noeol`); `data-row` indexes
  `rows`. Unified rows are `tr.row[data-row]`. A line is addressable as (path, side, line).
- Collapsed runs: `tr.gap` with the gap object on `tr.gap`; buttons carry `data-dir=down|up|all`.
- Split view rows hold both sides in one `<tr>` so wrapped lines stay aligned. Files that are all
  additions or all deletions use the unified table even in split mode (`layout()` in fileview.js).
- `state.cells` maps `"row:side"` to the rendered code cell (word diff, scroll anchoring).
- Markers are CSS only: `+`/`−` (`td.code::before`), `.noeol`, and `.cr` (a dim ␍, shown on changed
  lines of files that mix CRLF and LF). In the unified table line numbers and markers are
  `position: sticky`, with offsets derived from `--ln-digits`; keep those in step with `td.ln`.
- Toggling "Whole file" restores the earlier gap state and re-anchors the scroll (`keepPosition`).

Per-file state (gaps, whole-file, collapsed) lives in the `createFileView` closure. View mode and
wrap are stored in `localStorage` (`diffview.view`, `diffview.wrap`); nothing is in the URL yet.
Colours are CSS variables in `style.css` with a `prefers-color-scheme: dark` override; token colours
come from Chroma's `github` / `github-dark` styles, scoped under `.code`.

## Build, test, run

    go build -o diffview ./cmd/diffview
    go vet ./... && go test ./...             # jj-backed tests skip if jj is missing
    node --test 'web/test/*.test.js'
    testdata/mkrepo.sh <new-dir> && cd <new-dir> && diffview --no-open '@---::@'

Go code: standard library + Chroma only, gofmt, small files, comments explain why.

## Known gaps

- The frontend's DOM code has no automated tests (pure helpers do); it is verified in a browser.
- Wrap applies to the unified view only; split view always wraps (the checkbox is disabled there).
  Selecting text in split view selects both sides (one table).
- With wrap off, each file body scrolls sideways on its own and its scrollbar is at the bottom of
  the file — far away in a tall file (shift+wheel / trackpad still work anywhere).
- Switching Unified/Split re-renders loaded files without re-anchoring the scroll position.
- TOML keys and table names get one shared colour (Chroma tags both `nx`).
- The selection is fixed at startup as change ids: Reload picks up amended content, but not a new
  `@` after `jj new`. Divergent change ids make the selection ambiguous (jj error is shown).
- `Resolve` assumes a linear run; a selection containing a merge with both parents is rejected.
- Whole-file responses are large for big files (about 1.2 MB / 0.8 s for the 2400-line fixture
  file); no gzip, no caching, no size cap beyond "skip highlighting over 1 MB or 5000-char lines".
- The old side of a pure mode change / pure rename shows a note only, not the file content.
- Word diff pairs the i-th removed line with the i-th added line of a block; no similarity matching
  across lines.
- Conflicted files are shown as jj materialises them, with no special rendering.
- No sidebar, file tree UI, keyboard shortcuts, URL state, SSE, comments, `--wait` (later phases).
