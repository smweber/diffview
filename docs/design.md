# diffview design notes

Handoff document: what exists after phase 2 and the contracts later phases build on. The overall
plan (phases, UX) lives outside the repo; this file describes the code as it is.

## Layout

    cmd/diffview/        flags + revset args, snapshot, resolve the initial selection, listen, open browser
    internal/jj/         shells out to jj: Open, Snapshot, OpID, Log, LogGraph, Resolve, Diff, FileShow, FileList
    internal/diff/       parse.go: git-format diff -> []File; rows.go: File -> []Row
    internal/highlight/  Chroma -> one HTML string per line; css.go generates /chroma.css
    internal/server/     server.go: routes, Host/Origin guard, JSON helpers; handlers.go: endpoints;
                         events.go: repo watcher + SSE
    internal/jjtest/     NewRepo(t): small temp jj repo shared by the jj and server tests
    web/                 embedded frontend (embed.go); js/ = ES modules, test/ = node tests
    testdata/mkrepo.sh   deterministic fixture repo (its header comment lists the changes)

## Selection

A selection is `from`..`to`: the oldest and newest change of a contiguous run (`from == to` for one
change). The diff is `jj diff -r '(from)::(to)'`; jj decides what is contiguous (a whole diamond is
fine; a merge whose other parent is outside the range is not).

The server holds no current selection. The CLI arguments are resolved once (`jj.Resolve`) into the
*initial* selection, which `/api/diff` returns when called without `from`/`to`. From then on each
page owns its selection: it keeps the two ends in the URL hash and passes them on every request, so
several tabs can show different selections and a reload after an amend follows the change.

**How an end is named ("ref").** Normally by change id, so the selection survives rewrites. A
*divergent* change (several visible commits sharing one change id) cannot be named that way — jj
0.47 rejects the bare id ("use x/0, x/1") — so it is named by the commit id of that version:
`jj.Change.Ref()` in Go, `changeRef` in `format.js`. Everything that produces or consumes a
selection end uses the ref: `Resolve` (so starting on a divergent `@` works), `selectionOf`, the
hash, `rangeBetween` / `step`, the list rows' `data-id`, viewed keys. A divergent row carries a
"divergent <commit>" tag. (A selection made by commit id does not follow a later rewrite of that
commit; and a change id from an old link that has since become divergent is a 400 with jj's text.)

`/api/diff` returns the selection's changes; the page takes its canonical refs from the ends of
that list (`selectionOf` in `range.js`), whatever revsets were asked for.

**Rows are fetched by commit id.** `/api/diff` also returns `fromCommit` / `toCommit`, the commits
the ends were when the file list was made, and the page calls `/api/diff/file` (and `/api/tree`,
`/api/file`) with those. A change amended after the list was loaded therefore cannot give rows that
disagree with the list's counts and `sig` (commits are immutable, and stay readable by id after
being rewritten). As a second line of defence the file view compares the fetched `sig` with the
list's: on a mismatch it drops remembered expansions and the viewed mark, opens the file, says so
in a note and raises the reload pill. A viewed mark is stored with the `sig` of the rows shown.
**Phase 3: store with each comment the commit id (`toCommit`/`fromCommit` by side) and the file
`sig` it was made against** — the change id alone does not say which content was commented on.

In the change list: click = that one change; shift-click = from the anchor (the last plainly clicked
change) to the clicked one, older end = the one listed later (`rangeBetween`). The server validates;
a rejected range leaves the view alone and explains in a box floating over the bottom of the list
(it must not shift the rows). `[` / `]` follow the first listed parent / nearest listed child (`step`).

If the selected change no longer exists (`/api/diff` answers 404) — also when it is the initial one
and the URL names none — the page says so in a notice and falls back to `@`.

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

All JSON. Errors: `{"error": "..."}` with 400 (jj rejected it: bad revset, empty or reversed
selection, range with a gap), 404 (a revision that does not exist — e.g. an abandoned change —, no
such path, path is a directory, file not in the diff), 403 (non-local Host or Origin, or a
cross-site browser request — see Security), 504 (jj
exceeded `jj.Timeout`), 500. jj's own message is passed through as the error text.

`GET /api/log?revset=&limit=&immutable=` — `revset` empty = the user's `revsets.log`; `limit`
default 500. Order and graph are those of `jj log` (not `--no-graph`, which interleaves branches).

    {"revset":"", "changes":[Change], "truncated": bool,     truncated: more than `limit` matched
     "immutable": {"depth":N, "available":bool, "more":bool}}     only when `revset` is empty

`immutable=N` (integer 0–5000, anything else is 400; ignored when a revset is given) adds N
generations of immutable history to the default list: the revset becomes
`(<revsets.log>) | ancestors(immutable_heads(), N)`, where `<revsets.log>` is what `jj config get
revsets.log` reports (`builtin_log()` when unset). Counting generations from the immutable heads
keeps the added rows connected to the graph. `available`: some ancestor of an immutable head is
missing from the default list, i.e. there is something to unfold. `more`: some is still missing
from this response. Both are one `jj log --limit=1` over `::immutable_heads() ~ (<listed>)`, which
stops at the first hit — nothing ever asks jj for unbounded history. With N = 0, or nothing
available, the list is plain `jj log`.
    Change = {"changeId", "changePrefix" (shortest unique prefix), "commitId", "parents":[commitId],
              "description" (full, no trailing newline), "author":{"name","email"},
              "timestamp" (committer, RFC 3339), "bookmarks":[name], "empty", "conflict",
              "workingCopy", "immutable", "divergent",
              "graph":[line]}      /api/log only: jj's graph drawing for this change

`graph[0]` is the prefix of the change's own line (`"│ ○  "`); the following entries are the lines
down to the next change (edges such as `"├─╯"`, or `"~  (elided revisions)"`). The page prints them
through `graph.js` (below) and draws them.

`GET /api/diff?from=&to=` — both empty = the initial selection; only one given = that single change.

    {"repo" (workspace root), "from", "to" (as asked), "fromCommit", "toCommit" (commit ids of the
     ends), "changes":[Change] (newest first, no graph), "files":[FileInfo], "added":N, "removed":N}
    FileInfo = {"path", "oldPath"? (renames/copies only), "status":"A|M|D|R|C", "binary",
                "added", "removed", "oldMode"?, "newMode"?, "sig"}

`path` is the new path, or the old one for deleted files; it is the key for `/api/diff/file`.
`sig` is a short hash of status, paths, modes and the two blob ids (the diff's `index` line): it
changes exactly when that file's diff does. "Viewed" marks are keyed on it.

`GET /api/diff/file?from=&to=&path=` — FileInfo fields plus:

    {"lang" (Chroma lexer name or ""), "oldNoEol", "newNoEol", "rows":[Row]}

`GET /api/file?rev=&path=` (`rev` default `@`) — `{"rev","path","lang","binary","noEol","lines":[html]}`;
`lines` is empty for binary files. Binary = contains a NUL byte (the rule jj's diff uses); other
non-UTF-8 bytes become U+FFFD, as in the diff. CRLF is stripped from `lines`.

`GET /api/tree?rev=` — `{"rev","files":[path]}`, every file at `rev`, sorted. The page asks with the
commit id of the selection's newest change and caches per commit.

`POST /api/refresh` — snapshots the working copy; `{"opId","wc"}`, the same state object the event
stream sends. The page calls it once per load and per Reload, before reading anything. **It is the
only thing in the server that writes to the repo**, and only on that explicit user action.

`GET /api/events` — server-sent events, see below.

Also served: `/` (embedded `web/`), `/chroma.css` (generated; ends with a small override layer, see
`highlight/css.go`). Every response has `Cache-Control: no-store` and anti-framing headers.
`highlight.Language` gives display names: "" for plain text, "SQL" for `.sql` (PostgreSQL lexer).

## Live refresh

    event: hello    data: {"opId":"…","wc":"…"}    once per connection
    event: change   data: {"opId":"…","wc":"…"}    whenever either value changes
    : ping                                         comment line every 20 s

`opId` is the latest jj operation; `wc` is a fingerprint (hash of path, size, mtime) of the files
tracked in `@` as they are on disk, or "" when not scanned. The page remembers the state its data
was loaded at (`/api/refresh`'s answer) and shows the "Repository changed — Reload" pill while the
stream's latest state differs. One pending edit therefore raises the pill once; it stays until
Reload and nothing re-fires. Nothing re-renders by itself. Reload (`r`) = snapshot, then re-read
log, diff and tree for the same refs; the row under the header, collapsed files and (for files
whose `sig` is unchanged) expansions are restored. Operation ids seen before a reload's snapshot are
ignored afterwards, so a late event cannot flash the pill for the reload just done.

**Design rule, for every later phase: diffview snapshots only when the user loads or reloads the
page; background polling is read-only.** Concretely: one `jj util snapshot` at startup and one per
`POST /api/refresh` (page load, Reload); every other jj invocation — the watcher's, selecting a
change, lazy file fetches, tree, file, log — carries `--ignore-working-copy`, so an open or idle
page adds nothing to the operation log (`TestOnlyRefreshWritesToTheRepo`). Anything new that needs
fresh working-copy content must go through the same explicit reload, not snapshot on its own.

**The watcher is read-only, and has to be.** diffview watches repos in which agents and people are
running jj. A background `jj util snapshot` that overlaps an editor-based or slow jj command
(`describe` with an editor, `commit`/`squash` without `-m`, `split`, `diffedit`, a slow `fix`) makes
that command fail with "Concurrent checkout", records "reconcile divergent operations" and can
leave `@` divergent. So the watcher (`events.go`), which runs only while a page is connected:

- every 1 s reads the op id (`jj op log -n1 --ignore-working-copy`, about 10 ms) — catches every jj
  command;
- every 2 s (`--scan-interval`, 0 = off) `lstat`s the files tracked in `@` (list from `jj file list
  --ignore-working-copy`, re-read when the op id moves) and hashes size + mtime — catches
  uncommitted edits to, and deletions of, tracked files without recording anything.

Limits of the scan: **new, still-untracked files are not noticed** until something snapshots them
(Reload does); working copies with more than 20,000 tracked files (`MaxScanFiles`) are not scanned
at all (`wc` stays ""), so there only jj commands raise the pill; an edit that keeps size and mtime
is missed. A slow scan pushes the next one out (at most a tenth of the time is spent scanning).

The page holds its event stream only while the tab is visible (`visibilitychange`): browsers allow
six HTTP/1.1 connections per host, and background tabs each keeping one would hang the tab in
front. On return it reconnects and the `hello` state says whether anything changed meanwhile.

## Security

- Binds 127.0.0.1 only. Default port: derived from the repo root (`defaultPort`: FNV hash into
  20000–59999) so the origin — and with it localStorage — is the same on every run; if that port is
  taken a free one is used and stderr says so. `--port` overrides.
- `localOnly` (every route, the event stream included) rejects a `Host` that is not
  localhost/127.0.0.1/::1 (DNS rebinding), an `Origin` that is not local, and — for `/api/*` — a
  `Sec-Fetch-Site` other than `same-origin` or `none`. The last one is what stops no-cors requests
  from other sites (`<img src=…/api/events>`, `<script src>`), which carry no `Origin`. Requests
  without the header (curl, tests) are not browsers and pass.
- Anti-framing headers and `Cache-Control: no-store` on everything.
- User-controlled text reaches the DOM as text nodes / attributes only; revsets and paths reach jj
  as single argv entries (see below).

## jj conventions

- Reads go through `Repo.read`, which adds `--ignore-working-copy`. Only `Snapshot` (`jj util
  snapshot`) touches the working copy: at startup and in `/api/refresh` — never in the background.
- Revsets and paths are never interpolated into a shell or a larger argument: `--revisions=<revset>`
  and `root-file:"<path>"` filesets as separate argv entries, so the revset box cannot inject flags
  (`TestRevsetInputCannotInjectFlags`). Commands run with cwd = repo root. `fileset` writes the
  string literal by hand (jj has no `\u` escapes; UTF-8 goes through raw).
- Every method takes a `context.Context` (handlers pass the request's) and is capped by `jj.Timeout`.
- `Resolve` checks the matched commits equal `from::to` as a set; `FileShow` turns jj's silent
  empty output for a directory into a "No such path" error. `Error.NoSuchRevision` recognises
  jj's "doesn't exist" (mapped to 404).
- The fixture's immutable history comes from a tag (built-in `immutable_heads()` includes
  `tags()`), not from a repo-level alias: jj 0.47 keeps per-repo config under the user's config
  directory (`~/.config/jj/repos/<id>/`), so `jj config set --repo` writes outside the repo.
- `LogGraph` parses graph output by finding the JSON start (`{"commit":`) in each line; everything
  else is graph. In jj 0.47 `description("x")` is an exact match — tests use `substring:"x"`.
- jj does not quote paths in `--git` output; `diff.headerPaths` explains how headers are split.
- Hunks are parsed by their header line counts, so content resembling diff headers is safe.

## Frontend

No framework, no build. Page skeleton (`index.html`): `#topbar`; `#layout` = `aside#sidebar`
(`#changes-panel`, `#panel-divider`, `#files-panel`) + `#sidebar-resizer` + `main#main` (the scroll
container: `#notice`, `#files` = the diff, `#codeview` = an unchanged file); `footer#hints`; `#pill`.

    js/main.js       wiring: selection, URL, reload, shortcut actions
    js/diffpane.js   the stacked file views: lazy loading, current file, position, j/k/n/p
    js/fileview.js   one file: header, table (unified or split), gap bars, viewed, anchor/scroll API
    js/codeview.js   an unchanged file as a plain highlighted table
    js/changes.js    Changes panel (revset box, list, drawn graph)   js/treeview.js  Files panel
    js/finder.js     `t` overlay                           js/help.js      keydown handler, `?` overlay, hint bar
    js/sidebar.js    show/hide, resize, panel collapse     js/events.js    EventSource wrapper
    js/router.js     hash <-> history                      js/prefs.js     localStorage wrapper
    js/api.js, dom.js  fetch wrappers (errors carry `.status`); h() element builder
    pure, tested with node --test:
    js/collapse.js   gaps, split pairing, changeBlocks     js/worddiff.js  word-level ranges
    js/tree.js       buildTree (roll-up, chain folding), flatten
    js/fuzzy.js      fuzzyMatch, rank                      js/hash.js      parseHash, formatHash
    js/range.js      rangeBetween, step, selectionOf       js/viewed.js    viewed-mark store
    js/fold.js       immutable-history fold: depth to request, row state
    js/shortcuts.js  the key map as data, typing guard     js/format.js    relativeAge, changeRef
    js/graph.js      jj's text graph -> cells with edge connections; SVG path data

All user-controlled text (descriptions, paths, bookmarks, jj errors, revsets) goes into the DOM as
text nodes or attributes via `h()`; `innerHTML` is used only for the server's highlighted lines.

### Change graph

`graph.js` reads jj's box-drawing characters as what they mean — which edges of its character cell
each connects — over one grid for the whole list, and `changes.js` draws an inline SVG per row on
an 8 × 17 px cell grid. A row is exactly `lines × 17px` tall (17px is also the row text's line
height), so rails run unbroken from row to row at any zoom. Nodes: working copy (accent, the only
accent in the graph), normal, immutable (diamond), conflict (×), elided (~, with jj's "(elided
revisions)" text on that line). Rails that jj leaves open towards a neighbouring rail are joined.
Both unicode styles are understood; for the ascii style `layoutGraph` returns null and the row
prints jj's text as it came.

### Immutable history fold

Under the default change list sits a sticky row "Immutable history" (`fold.js` for the logic,
`changes.js` for the row), shown only when `immutable.available`. Folded by default; nothing is
requested until it is opened. Open = `immutable=50`; "Show more" adds 50 generations per click
while `immutable.more` (and not once the 500-row cap is hit). The added rows are ordinary rows —
same graph, selectable, shift-click ranges across the boundary, `[`/`]` — because the server
returns one list. Open/closed is a preference; the page count starts at one with every page load
and is kept across an in-page Reload. A typed revset has no fold row. A selection that is not
among the listed rows (e.g. an immutable change from a link, with the fold closed) still shows its
diff; the fold is not opened for it. Where jj elides revisions between two listed rows it still
says so; the fold row is at the very end of the list, also below a listed root.

### Current file

The current file is explicit state in `diffpane.js`, not derived from the scroll position each
time (in a diff too short to scroll, or at the end of a long one, the file just navigated to
cannot reach the top). It is set by `j`/`k`, `n`/`p`, a tree click, the finder and the URL, and by
scrolling only when the reader scrolls (wheel, touch, scroll keys, scrollbar drag — not scrolls the
page caused, nor the browser's adjustment when content loads above). `v`, `x`, `e` act on it; it
carries `section.file.current` (accent edge on the header) and the tree highlight.

### URL hash

    #from=<ref>&to=<ref>&open=<path>&file=<path>&line=n42&log=<revset>

A ref is a change id, or a commit id for a divergent change. `to` is omitted for a single change. `open` = unchanged file shown in the code view (at `to`).
`file` + `line` = the diff file under the sticky header and the first row showing there (`n` = new
side, `o` = old side); with `open`, `line` is the code view's top line. `log` = the revset typed in
the change list (omitted for the default). Values are percent-encoded, `/` left readable.
`log` is written from the revset that was *asked for* (`logRevset` in main.js), not from what the
list shows, since the list may still be loading when the URL is rewritten. A route without `file`
means the top with the first file current.
Selecting a change, opening or closing a file pushes a history entry; scrolling replaces the current
one, 300 ms after the last scroll event. Back/forward and pasted URLs go through `onNavigate`.

### localStorage (all prefixed `diffview.`)

`view` (unified|split), `wrap` (0|1), `sidebar.width` (px), `sidebar.collapsed` (0|1),
`sidebar.split` (Changes panel's share, percent), `panel.changes.collapsed`, `panel.files.collapsed`,
`tree.mode` (changed|all), `hints` (0 hides the hint bar), `changes.immutable` (1 = the immutable
history fold is open; per repo in effect, since each repo has its own port), `viewed` (JSON object
`{"<repo root>\n<from ref>..<to ref>\n<path>": "<sig>"}`, capped at 4000 marks, oldest dropped).
A file is viewed while its stored sig equals the current one; a stored sig that differs means
"changed since viewed" (`viewedState`): the file is shown open with that tag. The repo root is in
the key because two repos can collide on a port. Directory expand state is in memory only (kept across
selections, lost on page reload).

### Keyboard (`shortcuts.js` is the single source; the `?` overlay and the hint bar are generated from it)

    j / k   next / previous file              n / p   next / previous change block ("hunk")
    [ / ]   select the older / newer change   t       file finder (arrows, Enter, Esc)
    v       toggle viewed (collapses)         x       collapse / expand the current file
    e       whole file / changes only         u / s   unified / split
    w       wrap                              b       sidebar
    r       reload                            ?       help
    Esc     close an overlay; leave the code view; dismiss the notice

Shortcuts are ignored while focus is in a text input, with Meta, and with Ctrl alone. Alt (with or
without Ctrl, i.e. AltGr / macOS Option) is accepted when the key it produced is punctuation in
the map, so `[` `]` `?` work on layouts that need it; letters with Alt stay with the browser. The hint bar (`footer#hints`, 23 px) shows
the most useful keys; its list wraps inside a one-line box so hints drop from the right when narrow,
and the `?` button outside the list always stays. The `?` overlay has the checkbox that hides it.
Buttons with a shortcut name the key in their tooltip (`withKey`).

### DOM contract (for comments, links)

- `section.file[data-path][data-status][data-lang]` > `.file-header` + `.file-body` > `table.diff.unified|split`.
  The code view is `section.file.plain` > the same, with `table.diff.unified.plain` (one number column).
- `.file-header` children: toggle, badge, path, stats, lang, spacer, `.actions` (Whole file, Viewed).
  **Add per-file actions (e.g. a comment button) inside `.actions`.**
- Line-number cells: `td.ln.old|new[data-side][data-line]` (number drawn by CSS from `data-line`).
  This is the gutter a comment affordance can attach to; a line is addressable as (path, side, line).
- Code cells: `td.code.old|new[data-row][data-side]` (+ `.add`/`.del`/`.noeol`); `data-row` indexes
  `rows`. Unified rows are `tr.row[data-row]`; `tr.hunk-focus` is on every row of the change block
  `n`/`p` last jumped to.
- Collapsed runs: `tr.gap` with the gap object on `tr.gap`; buttons carry `data-dir=down|up|all`.
- Split view rows hold both sides in one `<tr>` so wrapped lines stay aligned. Files that are all
  additions or all deletions use the unified table even in split mode (`layout()` in fileview.js).
- A file view's API (returned by `createFileView`): `load()`, `render()`, `anchor()` → `{row, side,
  line, offset}` of the first row under the header, `placeRow(row, offset)`, `scrollToLine(side,
  line, offset)` (opens a ±20-line window if the line is inside a collapsed run), `hunks()` →
  `[{top, rows}]`, `setCollapsed`, `setViewed`, `sig()`, `toggleWhole`, `getState()` (handed to the
  replacing view on reload).
  `diffpane.goTo({path, side, line, offset})` loads the file and scrolls there.
- Changes list: `#change-list > div.chg[data-id=<ref>][aria-selected]`; tree:
  `#tree > div.tree-row.tree-file|tree-dir[data-path]` (+ `[data-dir]` for directories, `.current`,
  `.viewed`, `.unchanged`). Diff-pane rules are scoped to `section.file`; do not reuse the bare class
  `file` elsewhere.
- The path in a file header is `.path > .dir + .name`. `.file-header` is a CSS container (`fh`);
  container queries on its own width shed, in order: language label, directory (cut at its left
  end), a rename's old path (≤500px), the "Viewed" text (≤430px), the whole-file button's text
  and the rest of the directory (≤370px; an icon stays), the counts (≤300px). The file name does
  not shrink at all above 370px — a shrinkable name gets a sliver of every squeeze and an ellipsis
  with it — so between 370px and roughly 450px a very long name is clipped without an ellipsis.
  New header items need a place in that order, and their base rules must stand above the queries.
- The tree gives an unchanged file opened by name (link, finder) a row even in Changed mode, and
  scrolls to the current row after the render that first contains it (`pendingReveal`).
- A row anchor (`anchor()`) carries `into`: the share of the row above the header line. Layout
  changes that alter row heights (wrap, unified/split) keep that share rather than the pixel offset.
- Markers are CSS only: `+`/`−` (`td.code::before`), `.noeol`, and `.cr`. In the unified table line
  numbers and markers are `position: sticky`, with offsets derived from `--ln-digits`.

Colours are CSS variables in `style.css` with a `prefers-color-scheme: dark` override; token colours
come from Chroma's `github` / `github-dark` styles, scoped under `.code`.

## Build, test, run

    go build -o diffview ./cmd/diffview
    go vet ./... && go test ./...             # jj-backed tests skip if jj is missing
    node --test 'web/test/*.test.js'
    testdata/mkrepo.sh <new-dir> && cd <new-dir> && diffview --no-open '@---::@'

Go code: standard library + Chroma only, gofmt, small files, comments explain why.

## Known gaps

- The frontend's DOM code has no automated tests in the repo (pure helpers do); it is verified in a
  browser. Scroll restoration after loads relies on the browser's scroll anchoring for files that
  load above the reader (Chrome and Firefox have it; Safari does not).
- The op-id pill appears for any repository operation, including ones that do not touch the
  selection; the working-copy scan has the limits listed under Live refresh (untracked files,
  20,000-file cap).
- The change list is capped at 500 changes (the list says so and the count shows "500+"); there is
  no paging — narrow the revset.
- `[`/`]` and shift-click work on the listed changes only; a selection outside the list has no row.
- The finder shows the best 50 matches. `fuzzy.test.js` times 100,000 paths: 10–65 ms per
  keystroke on the development machine (input is debounced 50 ms; a query that extends the previous
  one only rescans its matches).
- Wrap applies to the unified view only; split view always wraps (the checkbox is disabled there).
  Selecting text in split view selects both sides (one table).
- With wrap off, each file body scrolls sideways on its own and its scrollbar is at the bottom of
  the file — far away in a tall file (shift+wheel / trackpad still work anywhere).
- TOML keys and table names get one shared colour (Chroma tags both `nx`).
- Whole-file responses are large for big files (about 1.2 MB / 0.8 s for the 2400-line fixture
  file); no gzip, no caching, no size cap beyond "skip highlighting over 1 MB or 5000-char lines".
- The old side of a pure mode change / pure rename shows a note only, not the file content.
- Word diff pairs the i-th removed line with the i-th added line of a block; no similarity matching
  across lines.
- Conflicted files are shown as jj materialises them, with no special rendering.
- No comments, `--wait`, "finish review", symbol navigation (later phases).
