# diffview design notes

Handoff document: what exists after phase 4 and the contracts later work builds on. The overall
plan (phases, UX) lives outside the repo; this file describes the code as it is.

Contents: Layout · Selection · Row model · API · Live refresh · Review (comments, anchoring,
export, `--wait`) · Symbol navigation (text search, language servers) · Security · jj conventions ·
Frontend (modules, DOM contract, keyboard) · Build, test, run · Known gaps.

## Layout

    cmd/diffview/        flags + revset args, snapshot, resolve the initial selection, listen, open
                         browser; --help text; --wait (print the review, exit)
    internal/jj/         shells out to jj: Open, Snapshot, OpID, Log, LogGraph, Resolve, Diff, FileShow, FileList;
                         search.go: Search (`jj file search` at a revision, streamed and capped)
    internal/diff/       parse.go: git-format diff -> []File; rows.go: File -> []Row
    internal/highlight/  Chroma -> one HTML string per line; css.go generates /chroma.css
    internal/server/     server.go: routes, Host/Origin guard, JSON helpers; handlers.go: endpoints;
                         events.go: repo watcher + SSE; comments.go: review routes, the hub that
                         announces comment changes; placement.go: where each comment is now
                         (line maps through `jj diff --from --to`), for the page and the export
                         nav.go: symbol navigation routes — language server or text search
    internal/symbols/    pure: what a name is, whole-word occurrences, per-language definition
                         patterns, ranking
    internal/lsp/        conn.go: JSON-RPC 2.0 over stdio; manager.go: one language server per
                         language, started on demand, stopped on exit; servers.go: the table;
                         position.go: UTF-16 columns
    internal/comments/   store.go: .jj/diffview/comments.json (schema, validation, locking, atomic
                         writes, archive); export.go: the review as markdown. No jj in here.
    internal/jjtest/     NewRepo(t): small temp jj repo shared by the jj and server tests
    web/                 embedded frontend (embed.go); js/ = ES modules, test/ = node tests
    skill/               SKILL.md: the agent skill (embedded; `diffview --install-skill` writes
                         it to ~/.claude/skills/diffview/ or --skill-dir; also in release archives)
    testdata/mkrepo.sh   deterministic fixture repo (its header comment lists the changes)
    testdata/mklsprepo.sh  small fixture with a Go module and a dependency-free Gleam package,
                         for symbol navigation with gopls / gleam lsp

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
Comments are anchored the same way: each stores the commit its side's text came from (see Review).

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

`GET /api/info` — `{"root","path","name","quit"}`: the workspace root (absolute; `path` with the
home directory as `~`; `name` its last element), shown in the top bar and first in the tab title so
several diffviews can be told apart; `quit` says whether `POST /api/quit` is allowed.

`POST /api/quit` (JSON body, like every route that changes something) — answers `{}`, then
`Options.OnQuit` runs once; `main` closes the server and exits 0 ("stopped from the page"). The
page's **Stop** button asks first, then shows the "diffview has stopped" overlay. 404 without
`OnQuit`, and always under `--wait`: there **Finish review** ends the session, and a bare stop
would leave the waiting agent with no review.

`POST /api/nav/definition`, `/api/nav/references`, `/api/nav/hover` — see Symbol navigation.

Review routes (shapes under Review, below): `GET /api/comments[?path=&change=]`, `POST
/api/comments`, `PUT` / `DELETE /api/comments/{id}`, `GET` / `PUT /api/review`, `GET
/api/review/export` (the one non-JSON answer: `text/markdown`), `POST /api/review/finish`, `POST
/api/review/discard`. Extra statuses there: 415 (a mutating request without `Content-Type:
application/json` — `POST /api/refresh` included), 413 (body over 1 MB), 409 (the `--wait` review
was already sent, or the review is not the one the page was about to finish).

Also served: `/` (embedded `web/`), `/chroma.css` (generated; ends with a small override layer, see
`highlight/css.go`). Every response has `Cache-Control: no-store` and anti-framing headers.
`highlight.Language` gives display names: "" for plain text, "SQL" for `.sql` (PostgreSQL lexer);
`go.mod` / `go.sum` / `go.work` are plain text named "Go module" / "Go checksums" / "Go workspace"
(Chroma has no lexer for them and matches `.mod` to AMPL).

## Live refresh

    event: hello    data: {"opId":"…","wc":"…"}    once per connection
    event: change   data: {"opId":"…","wc":"…"}    whenever either value changes
    event: comments data: {"finished":false}       the review was edited: by a mutating review route
                                                   here, or by another diffview on this workspace
                                                   (comments.json's size/mtime is checked each poll);
                                                   finished: a --wait review was sent, the stream ends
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

## Review: comments and handoff

One review is open per workspace: line comments, whole-file comments and one overall comment. The
page writes them through the API; the server keeps them in a file of its own and turns them into
markdown for the agent. Nothing in this section goes through jj except the export's read-only
lookups, so the snapshot rule is untouched (`TestFinishWithoutWaitArchivesAndCarriesOn`,
`TestExportFollowsRewrites` count operations).

### Storage

    <workspace root>/.jj/diffview/comments.json          the open review
    <workspace root>/.jj/diffview/comments.json.bak      an unreadable comments.json, set aside
    <workspace root>/.jj/diffview/reviews/<UTC time>.json  + .md   finished or discarded reviews

`.jj` is the workspace's own (`jj root` + `/.jj`): with several workspaces each has its own review.
jj never snapshots anything under `.jj`. The file does not depend on the port and survives restarts.

    {"version": 1,
     "review": {"body": "overall comment", "updated": "RFC 3339"},
     "comments": [Comment]}
    Comment = {"id" (server-made, "c" + 16 hex), "kind": "line"|"file",
               "from", "to"        the selection it was made in, as refs (see Selection)
               "changes": [{"changeId","commitId","description" (first line)}]   that selection, newest first
               "commit"            the commit its side's text came from: new side = the selection's
                                   newest commit; old side = the parents of its oldest commit,
                                   sorted and joined with "," (one id unless that change is a merge)
               "path"              repo-relative; the diff's key (new path; old path if deleted)
               "side": "new"|"old", "line", "endLine"   1-based on that side; 0 for kind "file"
               "sig"               the file's diff sig then ("" in the code view); informational
               "quote": [line]     the commented lines as they were (≤100 lines of ≤1000 chars)
               "body", "created", "updated"}

`comments.Store` does every operation as a locked read-modify-write of the whole file, written by
temp file + rename. Two locks: a mutex (this process's requests) and an `flock` on
`.jj/diffview/lock` (another diffview on the same workspace — one left running in the background
plus a `diffview --wait`; `lock_unix.go`, a no-op on platforms without flock). A server also
notices the other's writes: each poll of the watcher compares comments.json's size and mtime with
what it last wrote itself (`Server.checkStore`) and announces `comments` to its pages.

A file that is not JSON, or has another `version`, is renamed to `.bak` (a second one gets a
timestamp suffix — the first backup is never replaced), the review starts empty and
`review.warning` tells the page, which shows it in the review panel. An I/O error is a 500 and
overwrites nothing. Limits (`comments.Max*`): body 20,000 characters, 2,000 comments, 50 changes per
comment. Text is tidied on the way in: typed text gets `\n` line endings (a lone `\r` too); a
quoted line may contain a `\r` that is not a line ending (only `\n` ends a line, as in the diff)
and is stored as is; a quoted line over 1000 characters is cut to 999 + `…` (`comments.CutLine`,
`cutLine` in anchor.js).

An archive is the same document plus `"archived"` and `"outcome": "finished"|"discarded"`, with the
exported markdown beside it. It is written before `comments.json` is emptied. An empty review
leaves no archive.

### API

    GET  /api/comments?path=&change=&from=&to=&fromCommit=&toCommit=
                                       {"comments":[Comment + "placement"?] (oldest first), "review": Review}
    POST /api/comments                 Comment without id/created/updated -> 201 Comment
    PUT  /api/comments/{id}            {"body"} -> Comment        only the text can change
    DELETE /api/comments/{id}          -> {"deleted": true}
    POST /api/comments/{id}/restore    -> Comment   undo of a delete made in the last 2 minutes by
                                       this process: same id, times and place in the list; else 404
    GET  /api/review                   Review = {"body","updated","wait","finished","count","warning"?}
    PUT  /api/review                   {"body"} -> Review         "" clears the overall comment
    GET  /api/review/export            text/markdown, see Export
    POST /api/review/finish            {"changes": [ChangeRef]?, "ids": [id]?} -> {"markdown","archive","wait"}
    POST /api/review/discard           -> {"archive"}

With `from`/`to` (the selection's refs) — and `fromCommit`/`toCommit`, the commits the page loaded
its rows from — every comment carries

    "placement": {"status": "exact"|"moved"|"outdated"|"elsewhere", "path", "side",
                  "line", "endLine" (0 when it has no line), "partial"?, "reason"? (outdated)}

and **that is what the page draws from**; see Anchoring. The 409 for "this `--wait` review has been
sent" carries `"finished": true` beside `error`, so a page that was not listening when it happened
learns it from whatever it asks next. A selection that cannot be resolved is an
error (404/400), never "everything is outdated".

`wait`: started with `--wait`. `finished`: that review was sent. Validation on POST (400 with a
message): `path` relative with no empty, `.` or `..` segment; `side`; `line ≥ 1`, `endLine ≥ line`;
`quote` 1 to `endLine-line+1` single lines; `from`/`to`/`commit`/change ids `[a-z0-9]{1,64}` (so
none of them can be a revset expression or a flag); a non-blank body. Kind `file` drops line and
quote. Ids and timestamps are the server's. The `changes` of a finish request are validated the
same way (`comments.CleanChanges`). Every mutating route answers through `readJSON`, which requires
`Content-Type: application/json` and caps the body at 1 MB, and announces the change on the event
stream (`event: comments`).

### Anchoring — the server decides

A comment belongs to *content*, and content is a commit. Where a comment shows in a selection is
worked out in one place, `Server.place` (`internal/server/placement.go`), for the page
(`GET /api/comments?from=&to=…`) and for the export alike — so the page cannot draw a comment on
one line while the review tells the agent another. The page has no placing logic for saved
comments at all.

For a selection, the new side's text is the newest commit's; the old side's is that of the oldest
commit's parents, and its *deleted lines* are those of the selection's diff.

**New side** (and whole-file comments):

| the comment's `commit` vs the selection's newest commit | `to` ref | result |
|---|---|---|
| equal | — | **exact**. Also through another selection with the same newest change (a range ending in it). |
| different | same | the change was rewritten: **follow the lines** (below) → exact, moved or outdated |
| different | different | **elsewhere**: listed in the review panel under "On other changes" |

**Old side** (a comment on deleted lines) — stricter, because "deleted" is a property of a
selection, not of a commit:

- `from` must be the same ref, or it is **elsewhere** — even if the parent commit is the same: a
  sibling change deletes other lines of the same old text.
- the file must still be in the selection's diff, and if the parents changed, the lines are
  followed from the old parent commit to the new one (not possible across a merge's several
  parents: outdated);
- then at least one of the lines must still be a **deleted row** of the selection's diff
  (`Server.deletions`, read with the same request the page's rows come from), or the comment is
  **outdated** ("the lines are no longer deleted"). If only some are, `partial` is set and the
  export says "old lines N-M, some of them deleted".

**Following the lines.** No text search: `jj diff --git --from <comment commit> --to <current
commit> -- <path>` with full context is parsed by the ordinary diff parser, and every unchanged
line of it maps an old number to a new one (`Server.lineMap`). All commented lines unchanged and
still adjacent → **moved** (or exact, if the numbers and the path are the same). Any of them
edited, removed, or split apart by an insertion → **outdated** ("the code has changed"). The file
deleted → outdated; **renamed** (jj reports it when both paths are asked for) → moved, with
`placement.path` the new name, and the comment is drawn and exported under that. So a second
`y := 2` squashed in above the commented one cannot attract the comment
(`TestPlacementFollowsLinesThroughRewrites`). Line maps and deletions are cached per (commit,
commit, path): commits never change.

**Fallback.** Only if the commit commented on can no longer be read (jj says the revision does not
exist) is the quote searched for in the file as it is now — and accepted only if it occurs
**exactly once** (`comments.LocateUnique`); none or several → outdated.

**Errors are not answers.** A timeout or a cancelled jj call fails the request (or the export, and
with it Finish) instead of marking anything outdated; the page keeps what it shows and asks again
on the next event, selection or Reload. jj's own "no such revision" for the selection a comment
was made in is an answer: the export lists the comment (whole-file ones too) under Outdated with
"the change no longer exists".

- Whole-file comments are placed by ref only (exact or elsewhere); they do not follow a rename.
- A comment on unchanged lines is always a new-side comment, even when started on the old number
  in split view (`startLine` in `comments.js` converts it): the new file is what the author will
  edit. So an old-side comment covers at least one deleted line.
- Anchors are never rewritten. A moved comment keeps its original commit, line and quote and is
  placed again on every load; an edit changes only the body.
- **Drafts** are the one thing the page places itself (`placeDraft` in anchor.js), because the
  server does not know them: exact on the commit it was typed on; after a rewrite (a reload after
  an amend) it is looked for in the loaded rows by its quote, unique match only, and saved against
  the content it is then shown on. A draft that cannot be placed is listed in the drawer; a click
  shows its text to copy.

### Export (`comments.Export`; the same text for Copy, `/api/review/export`, `--wait` and the archive)

    # Code review

    Fenced code blocks are the code under discussion; block-quoted text (`>`) is the reviewer's comment on it.

    Reviewed: `zsuskuln` "Tune schema and scripts"        a "- " list when several changes

    ## Overall comment

    > <text>

    ## db/schema.sql

    ### db/schema.sql (whole file, change zsuskuln)

    > <comment>

    ### db/schema.sql (deleted line, old line 12; change zsuskuln)

    ```sql
    <the deleted line>
    ```

    > <comment>

    ### db/schema.sql:21-23 (new side, change zsuskuln; was line 19-21 when commented)

    ```sql
    <the lines, verbatim>
    ```

    > <comment>

    ## Outdated comments

    The code these comments were written on has changed since. …

    ### db/schema.sql (outdated: the code has changed; was line 12 of the new side, change zsuskuln, commit aacb3c2a)

- **Two kinds of text, two markups.** Code is fenced; everything the reviewer typed (line, file and
  overall comments) is a block quote, every line behind `> ` and otherwise verbatim. Inside a
  block quote an unclosed fence or a line like `## Outdated comments` cannot change the structure
  around it (`TestExportCommentTextCannotBreakOut` parses the result). The convention is stated in
  the review's second paragraph.
- `path:line` is always a line of the **new** file as it is at export time (moved comments get
  their new number; a renamed file its new path, with "was old/path:N when commented"). Anything
  about old lines is spelt out instead — "deleted line, old line N", and for outdated comments
  "was line N of the new side" / "was deleted line, old line N" — never as `path:N`.
- Quoted code has **no line-number prefix**: the heading carries the numbers and the lines stay
  searchable and copyable. The fence is one backtick longer than the longest run of backticks in
  the quote (at least three); the info string is the file's extension. Three visible departures
  from verbatim, each stated after the fence or self-evident: a range longer than the stored quote
  ("the first 100 of N commented lines"), a line cut at 1000 characters (ends in `…`, with a
  note), and a carriage return inside a line, shown as `␍` (raw, it could end the line for some
  markdown readers and let what follows close the fence).
- Order: files as jj orders a diff (path, compared component by component), in a file whole-file
  comments first, then by line (old side before new on the same line, then by age). Outdated
  comments come last under their own heading with why. A range selection is "changes a..b".
- `Reviewed:` lists the changes of the selections commented on, then — with `--wait` — the
  selection on screen at Finish (the `changes` of the finish request), so an empty review still
  says what was looked at. Ids are cut by character and reduced to id characters; descriptions are
  quoted on one line.
- Nothing at all to say: `No comments — the changes look good.` (`comments.NoComments`).

### Finish, discard, `--wait`

`POST /api/review/finish` renders the markdown (placing every comment; a jj failure fails the
finish), moves the review to the archive and returns the markdown. Two guards make "Send this
review (3 comments)" mean exactly that:

- **`ids`**: the page sends the ids of the comments it is showing. Under the store's lock they are
  compared with the review as it is (the page also asks before it copies or confirms anything, so
  a stale tab never puts an old review on the clipboard); any difference — a comment added in another tab, the review
  already finished by another diffview — is a 409 with a message, nothing is archived, and the
  page refreshes its list. (Without `ids`, e.g. from curl, nothing is checked.)
- **closing** (`--wait` only): `ArchiveOptions.Close` sets the store's `closed` flag in the same
  critical section that reads the review, before the export is worked out. A request arriving
  during those hundreds of milliseconds waits for the lock and is then refused (409), as is a
  second finish. So whatever got a 201 is in the review on stdout, and nothing is left behind as
  the start of the next review (`TestFinishRace`, `TestCloseOnArchive`).

Without `--wait` the page's button reads **Copy & finish**: the export is fetched, the reader
confirms, the text is written to the clipboard *in that click* (later the browser would refuse),
and only then is the review archived — if the copy fails, a dialog shows the text and nothing is
archived until the reader says so. The server carries on. Discard archives with outcome
`discarded` (its markdown is rendered without looking anything up) and the page drops its unsaved
drafts too, saying how many.

`diffview --wait [revs]` (`cmd/diffview/main.go`):

- stdout carries only the review; the URL, the "waiting" line and every warning go to stderr;
- the page says so: the top bar's Review button becomes a primary **Finish review** with the count
  and an "an agent is waiting" note; it opens the drawer, where the button of the same name asks
  for confirmation and sends;
- on finish the server (store closed, see above) announces `comments {"finished":true}` and ends
  its event streams, answers the request, and hands markdown and archive path to
  `Options.OnFinish`; main shuts the server down gracefully (3 s for stragglers), prints the
  markdown to stdout, says on stderr where the copy is (`review sent; a copy is in
  …/reviews/<time>.md`) and exits 0. The page shows "Review sent — you can close this tab";
- **stdout gone** (the reader of the pipe went away): SIGPIPE is ignored, the failed write is
  reported on stderr together with the path of the saved `.md`, exit 1;
- SIGINT/SIGTERM: exit 130, nothing on stdout; comments made so far stay in `comments.json`;
- closing the tab changes nothing — the process waits until Finish or a signal.

Exit codes: 0 finished (or `--help`), 1 error (not a jj workspace, bad revset, port, stdout
closed), 2 usage, 130 interrupted. `--help` is one screen written for an agent that has never
seen diffview (`TestHelpFitsOneScreen` pins ≤25 lines × 80 columns and what it must mention).

## Symbol navigation

"What is this name, where is it defined, who uses it" — answered by a language server when that
is sound, and by a text search of the revision otherwise. Three narrow routes with one request
and one response shape (`internal/server/nav.go`); there is no generic LSP pass-through.

    POST /api/nav/definition | references | hover
    {"rev": commit id, "path", "line" (1-based), "col", "name", "passive"?}
    -> {"name", "engine": "text search" | "gopls" | "gleam lsp" | …, "lsp": bool,
        "note"? (why a language server that exists for the file did not answer),
        "retry"? (the note is about something that passes — still starting, no answer in time),
        "hover"? (text), "items": [Item], "truncated"?}
    Item = {"path", "line", "col", "text" (the line; cut to ~300 bytes around the name, "…" at a
            cut; "" when external), "def"?, "weak"?, "external"?}

- `rev` is the commit whose content the name was clicked in: the selection's newest commit for
  the new side, **the first parent of its oldest change** for the old side, the code view's
  commit there. `[a-z0-9]{1,64}`; `path` passes `comments.ValidPath`; `name` passes
  `symbols.IsName` (letters, digits, `_` in any script; not digits alone; ≤100 bytes) — so
  neither needs escaping anywhere. 400 otherwise.
- `col` is the offset of the name in its line in **UTF-16 code units**. That is what a JavaScript
  string index is and what LSP counts, so the page's index goes to the language server unchanged
  and columns in answers come back in the same unit. Go converts only where it looks into a line
  (`lsp.UTF16Col`, `lsp.ByteOffset`; tested with two-, three- and four-byte characters). diffview
  offers `positionEncodings: ["utf-16"]` only; a server that answers with another is refused.
- `passive`: the pointer merely rests on the name (the Ctrl-hover popover). A language server that
  is not running is not started for that; one that runs is asked.
- `def`: a definition. From a language server that is a fact; from the text search it is a line
  matching a pattern, and the page labels it "likely definition".
- `weak` (text search only, with `def`): the line matches only a pattern that defines in some
  contexts — a struct field or a member of a `const (`/`var (`/`type (` block, a local binding
  (`x :=`, `let x`), a Gleam constructor. Ranked after the strong shapes; the automatic jump
  never goes to a weak one.
- `external`: not a file of the revision — outside the repository (Go's standard library, the
  module cache), or inside the directory but untracked (build output). Path and line are shown;
  the content is never read or served.
- Order of `items`: definitions first (strong, then weak); then the file the lookup came from,
  its directory, the rest by path; lines ascending (`symbols.Rank`). The page groups by file in
  that order.

### Tier 1: text search (any language, any revision)

`jj.Repo.Search` runs `jj --ignore-working-copy file search --revision=<rev> --line-number
--skip-binary --pattern='regex:\bNAME\b'` (verified with jj 0.47.1; an older jj without the subcommand makes the routes answer 400 with jj's message) — the files *of that commit*, so
the old side of a diff and older changes are searched as they were, and nothing is snapshotted.
Considered and not used: `git grep <commit>` on `jj git root` (same speed — about 0.6 s over
30,000 files here — but a second code path, needs git, and only for the git backend), and
scanning the disk (wrong for every revision but the working copy). The output is read as it
streams and jj is killed at a limit (`jj.DefaultSearchLimits`: 2,000 matching lines, 4 MB, 16 KB
kept of any one line, 15 s); `truncated` says so. When the cap was hit, a second search for
definition-shaped lines only (`symbols.DefinitionPattern`, ≤200 hits) makes sure a defining file
that sorts late is still found. That one regex covers the keyword forms of every language below,
shell `name() {` (brace on the same line) and `[export|local …] NAME=`, an assignment at column 0
(Python, TOML, shell), Go's `NAME :=` and one-tab block members with a value, TOML `[tables]` and
Elixir's `@attr`; it omits the shapes that would match half of every file — Go struct fields and
typed block members, Gleam constructors, JS method shorthand and function-valued properties,
indented TOML keys — so a definition of only those shapes can be missed in a capped search. A response carries at most 1,000 items (100 definitions).
Results are cached per (commit id, name) — a commit never changes — 32 entries, and concurrent
requests for the same search share one jj process: the page asks for definition, references and
hover at once.

jj prints `path:line:text` unquoted; `parseHit` splits at the first `:<digits>:`. A path that
itself contains such a run is split wrong (the item then names a path that does not exist).

Go re-checks every hit (`symbols.Occurrences`: the name not preceded or followed by a letter,
digit or `_`) and judges definitions per language by file extension (`symbols.Definition`:
none, weak or strong; weak shapes in *italics* below). A whole-line comment (`//`, `#`, `--`,
`/*`, a ` * ` line of a JS doc block, per language) is never a definition.

    Gleam    [pub] fn | type | const NAME; *let [assert] NAME*; *constructors* (upper-case NAME
             alone on its line, `NAME(` at the end of a line, or `NAME(` whose first field looks
             like a type: `Circle(radius: Float)`, `Pair(#(Int, Int))` — not `Circle(r)`)
    Elixir   def/defp/defmacro/defguard/defdelegate NAME, defmodule/defprotocol [A.B.]NAME, @NAME
    Go       func [(recv)] NAME, type/var/const NAME; *NAME TYPE indented* (struct fields, members
             of type/var blocks); *`\tNAME = …`* at one tab (const/var block members — and, the
             accepted false positive, an assignment at a function body's top level); *`\tNAME`*
             alone (iota members); *NAME :=*
    Python   [async] def NAME, class NAME, NAME = … at column 0
    JS/TS    function NAME, const/let/var NAME, [export] [default] [declare] [abstract] [const]
             class/interface/type/enum/namespace/module NAME at the start of the line (so not
             `import type NAME`), method shorthand `NAME(args) {`, `NAME = (…) =>` / `NAME: function`
    SQL      CREATE [OR REPLACE] [TEMP|UNIQUE|MATERIALIZED…] TABLE|VIEW|FUNCTION|INDEX|TYPE|… [schema.]NAME
    sh/bash  NAME() {, function NAME, [export|local|declare …] NAME=
    fish     function NAME, set [-flags] NAME
    TOML     [a.]NAME = …, [a.NAME], [[NAME]]
    Rust     [pub] [async|const|unsafe] fn NAME, struct/enum/trait/type/mod/const/static NAME,
             macro_rules! NAME, *let [mut] NAME*

Go's `\b` is ASCII-only, so the patterns are compiled once with a sentinel word in place of
`NAME` and each line has the name's whole-word occurrences replaced by it before matching.
Single-line heuristics: a definition inside a comment or string also matches, a multi-line
declaration may not, locals of several functions all count (`x :=`).

### Tier 2: language servers

`internal/lsp`. `Conn` is JSON-RPC 2.0 with `Content-Length` framing: calls matched to answers by
id, a writer goroutine fed by a queue (a server that stops reading its input cannot block a
caller past its timeout), `$/cancelRequest` when a call's context ends, every pending call failed
with `ErrClosed` when the server's stdout ends. Requests *from* the server are answered:
`workspace/configuration` with a null per item, `client/registerCapability`,
`window/workDoneProgress/create`, `window/showMessageRequest` with null, `workspace/applyEdit`
with `applied: false`, anything else with "method not found". Notifications are dropped.

`Manager` holds one server per `Spec` (`servers.go`), workspace root = repository root:

    gopls                        gopls serve                           go.mod, go.work          tested end to end
    gleam lsp                    gleam lsp                             gleam.toml               tested end to end
    typescript                   tsc --lsp --stdio (TypeScript ≥ 7) | typescript-language-server --stdio
                                 (TypeScript ≤ 6) | tsgo --lsp --stdio
                                 (.ts .tsx .js .jsx .mjs .cjs .mts .cts)
                                 package.json, tsconfig.json, jsconfig.json, deno.json[c]       tested end to end
    pyright                      pyright-langserver --stdio | basedpyright-langserver --stdio | pylsp
                                 pyproject.toml, setup.py, setup.cfg, requirements.txt, Pipfile,
                                 pyrightconfig.json                                             untested
    rust-analyzer                rust-analyzer                         Cargo.toml               untested
    elixir-ls                    elixir-ls | expert --stdio | nextls --stdio   mix.exs          untested
    bash-language-server         bash-language-server start            (none)                   untested

A spec is usable for a file when one of its binaries is on `PATH` and its `Accept` (if any) takes
it (looked up once; nothing is installed) and one of its **project markers** (third column) is a regular file in the file's
directory or a parent, up to the repository root (`Manager.inProject`, checked per request).
Without a marker there is no server for the file — `ServerFor` is "", so the text search answers
silently, as for a language with no server — and nothing is started: `gleam lsp` in a directory
without `gleam.toml` would otherwise start, find nothing and write `build/`.

**TypeScript.** TypeScript 7 (the native compiler) is its own server, `tsc --lsp --stdio`; a `tsc`
older than 7 has no such mode, so `acceptTypeScript` runs `tsc --version` once and turns it down
below 7. typescript-language-server drives `tsserver.js`, which TypeScript 7 no longer ships: it
works only with TypeScript ≤ 6 found in the workspace root (or above) or installed beside it, and
otherwise fails to start with "Could not find a valid TypeScript installation" (the e2e test skips
that case). It gets `initializationOptions: {"tsserver": {"useSyntaxServer": "never"}}` (`Spec.
InitOptions`): by default a syntax-only server answers while the project loads, and the first
definition of an imported name was its import line. Both are tested end to end
(`TestTypeScriptEndToEnd`, one subtest per command: a project in a subdirectory, `.js` importing
`.ts`, the lib's `.d.ts` as an external location) and in `TestStaleDocuments`.

- **Started on demand.** A server starts when the first non-passive request for a file of its
  language arrives — never at startup, on page load or on hover. `--no-lsp` gives the server no
  manager at all (`Options.LSP == nil`). The start (process + `initialize`/`initialized`) runs on
  its own goroutine, bounded by 60 s; a request waits `StartWait` (2.5 s) for it and otherwise
  returns `ErrStarting` — the handler falls back to text search with the note "… is still
  starting", and the panel's **Look up again** asks afresh. A server that failed to start or died
  is left alone for 30 s (`RetryAfter`) before another start is tried: no crash loops.
- **Documents** are open only for the length of a request (`server.open`, reference counted):
  `didOpen` with the bytes the handler verified (servers such as tsserver and pyright answer only
  for opened files), `didChange` if another request in flight has it open with other content,
  `didClose` when the last request using it is done — the page's three requests for one name
  share one open. A document left open would be the server's copy from then on: after the file
  changed on disk, lookups from other files got line numbers of the old copy, which the identity
  check (below, step 3) cannot see — it compares the disk with the revision, not with what the
  server holds. Closed, the file is the disk's again. Checked end to end for gopls, gleam lsp and TypeScript
  (`TestStaleDocuments`: a file opened by one lookup, or only ever read by the server itself, gets
  three lines added on disk; the next lookup from another file must point at the new line;
  `TestNavGoplsAfterAnEditAndReload` does the same through the routes and `POST /api/refresh`).
  gopls, gleam lsp and tsserver re-read files from disk when a document is opened or closed.
  TypeScript 7's server does not: a file it only ever read from disk keeps its old text until it
  is told, so **changes on disk are sent** as `workspace/didChangeWatchedFiles`
  (`Manager.FilesChanged`, each running server the files of its languages and its project
  markers). They come from the working-copy scan (`watcher.fingerprint` keeps every tracked file's
  size and mtime and hands the differences to `onFiles`), so they arrive within one scan interval
  (2 s) while a page is listening, and not at all with the scan off or past `MaxScanFiles`.
  The client capability `didChangeWatchedFiles.dynamicRegistration` is advertised; registrations
  are acknowledged and otherwise ignored — every change in a tracked file is sent regardless.
- **A broken connection kills the server.** The connection ends when the server exits — or when
  it writes something that is not the protocol (a stray line on stdout, a bad header, a message
  over 64 MB). Either way the process group is killed at once, then reaped (the reaper goroutine
  in `start`; `server.kill` kills a group at most once and never after the reap, when the id may
  belong to someone else). Without that, a server that lived on after a protocol error was
  replaced by a fresh one after `RetryAfter` and never stopped — not by `Close`, and in its own
  process group not by Ctrl-C either. `get` also kills an entry it replaces
  (`TestProtocolErrorKillsTheServer`).
- **Shutdown.** `Manager.Close` (deferred in `run`, so on finish, Ctrl-C and errors alike):
  `shutdown` request, `exit` notification, 2 s for the process to go, then SIGKILL to its process
  group (each server runs in its own, `Setpgid`, so compilers and `go` subprocesses it spawned go
  with it; non-Unix: the process only). Close returns when the processes are reaped. Servers also
  get `processId`, and exit on their own when their stdin closes if diffview is killed outright.
- **stderr** is drained into a 2 KB tail, quoted in the error when a start fails.

**When a language server may answer** (`navLSP`). Servers read the disk; the reader looks at a
revision. So, for every request:

1. the file at `rev` (`jj file show`) must be byte-identical to the file on disk — read through
   `diskFile`, which refuses anything but a regular file inside the repository (no `..`, not a
   symlink, no symlinked directory leading out), over 4 MB, binary or not UTF-8;
2. the name at (`line`, `col`) of that content must be the `name` the page sent
   (`symbols.WordAt`), or the page is showing something else;
3. after the answer, **every file it points into** is compared the same way; one that differs
   makes the whole answer unusable (its line numbers are the disk's) and the text search answers
   instead, with a note naming the file. A file that is not in the revision at all becomes an
   `external` item. At most 200 files are checked per answer.
4. every line an answer points to in the repository must **contain the name** (as a whole word) —
   a cheap guard against a server answering from a stale copy of a file, which then names a line
   that is now something else. A position at line 0, column 0 is exempt: that is a whole file (a
   module). Failing it, the text search answers, with a note ("… does not mention NAME: its view of
   the files is out of date"; `TestNavRejectsAnswersOnLinesWithoutTheName`).

Any failure — no server, still starting, timeout (8 s per call), crash, an empty answer, a
mismatch above — ends in the text search, with `note` set when there is something worth telling
("gopls was not asked: this version of the file is not the one on disk"), and `retry` when asking
again may help (still starting, no answer in time). Not when there is nothing to tell: no server
for the language, no project marker, `--no-lsp`, a passive request with no server running. `TestNavThroughGopls` walks through these; `internal/lsp/e2e_test.go` talks to gopls and
`gleam lsp` directly (module below the workspace root, non-ASCII text before the name);
`manager_test.go` uses the test binary as a fake server that is slow, crashes mid-request,
ignores `shutdown` and has a child process, insists on UTF-8, prints a stray line on stdout, or
reports which documents it has open; the server package's `fakels_test.go` makes its test binary
a server that answers with lines that do not mention the name.

**Hover** is flattened to plain text (`hoverText`: MarkupContent, MarkedString or a list; code
fence lines dropped, the code inside kept as is; prose dedented run by run — gleam passes doc
comments on with the space after `///` — by the indentation all its non-blank lines share, so an
indented code block in the docs keeps its shape; 16 KB at most) and the page puts it in a `<pre>`
as a text node. The server's markdown is never rendered.

**Side effects.** Language servers are other people's programs running in the user's
repository: `gleam lsp` compiles into `build/` and writes `manifest.toml` if there is none;
gopls writes Go's build and module caches under the home directory. diffview's own promise —
never rewrites history or edits files itself — is unchanged, the README and `--help` say what a
server may do, and the snapshot rule holds: nothing in navigation runs a jj command that
snapshots (`TestOnlyRefreshWritesToTheRepo` covers the routes with and without a manager;
`TestNavTextSearch` and `TestNavThroughGopls` count operations). Build output a server wrote is
picked up by the *next Reload's* snapshot like any other new file unless it is ignored.

### In the page (`nav.js`, pure parts in `symbols.js`)

- **Gestures.** Ctrl/Cmd+click on a name in any `td.code[data-row]` (diff, either side; code
  view), or `d` for the selected name / the name under the pointer / the caret a click left.
  With Ctrl/Cmd held over a name it is underlined (CSS Custom Highlight API, `::highlight(nav-link)`
  — no element is added to the cell, which the word diff and comments also work on; without the
  API only the cursor changes) and after 350 ms a popover shows the passive hover answer: the
  server's text, or the likeliest definition lines. Nothing happens in the line-number gutter
  (comments), on expand bars, or without the modifier; a Ctrl/Cmd press on a name cancels the
  text selection that press would start.
- **Finding the word.** `caretPositionFromPoint` / `caretRangeFromPoint` gives a DOM position;
  its offset into `cell.textContent` and `symbols.wordAt` give the name and its `col`. The pointer
  must be inside the word's own rectangles (the caret snaps to the nearest character, also from
  the empty space after a line).
- **Which revision.** `locateCell` in main.js: new-side and unchanged cells → the selection's
  newest commit and the file's path; old-side cells → the first parent of the oldest change and
  `oldPath || path`; the code view → its own commit.
- **A lookup** asks definition, references and hover at once and fills the panel as they arrive.
  **Jump rule** (`jumpTarget`): exactly one *strong* definition — weak ones never count, so
  `func Total` beside a field `Total int` still jumps, and a weak one alone (a local `lines :=`
  in some other function) only lists —, not external, and not the line the lookup started on →
  go there at once; otherwise only list. The panel stays open either way.
- **Where a result is shown** (`navTarget` + `goToPlace`): a line the diff on screen has — the
  file is in the selection and the commit is that side's — is shown *in the diff* (the row is
  dug out of a collapsed run), on that side; anything else in the code view at the commit of the
  lookup. One rule for definitions and list clicks. The target line flashes.
- **History.** Before leaving, the current entry is rewritten with the exact position; the
  target is a pushed entry that names the target line. Back returns to the origin with its top
  row under the header (the sub-row offset is not kept).
- **Panel**: `aside#nav`, a second grid row of `#layout` in the main column only, so the sidebar
  and the review drawer keep their full height beside it; `min(38vh, 340px)` tall, its list
  scrolls. Sections: *What it is* (hover), *Definition* / *Likely definitions*, *References* /
  *All occurrences*, each with the engine chip (`.nav-engine.lsp|.text`) and note of its own
  answer. Rows are buttons (`button.nav-row`, arrow keys move between them); external ones are
  not; a weak text-search definition carries a "member or local" tag. **Look up again** shows only
  when an answer has `retry` or a request failed — not for "not the one on disk" or "found
  nothing", which asking again cannot change. Snippets and hover use the code's tab size (4).
  Esc closes the popover, then the panel, then the code view. A new selection closes it.
- **Narrow windows** (≤900px, where the review drawer floats over the main column): while the
  panel is open the drawer ends where the panel begins (`bottom: var(--nav-height)`), so neither
  covers the other's controls.
- **Code view at another commit**: `open=<path>&rev=<commit>` in the hash. Its header shows
  "at <commit>" instead of "unchanged", and it takes no comments (a comment's anchor is the
  selection's newest commit).

## Security

- Binds 127.0.0.1 only. Default port: derived from the repo root (`defaultPort`: FNV hash into
  20000–59999) so the origin — and with it localStorage — is the same on every run; if that port is
  taken a free one is used and stderr says so. `--port` overrides.
- `localOnly` (every route, the event stream included) rejects a `Host` that is not
  localhost/127.0.0.1/::1 (DNS rebinding), an `Origin` that is not local, and — for `/api/*` — a
  `Sec-Fetch-Site` other than `same-origin` or `none`. The last one is what stops no-cors requests
  from other sites (`<img src=…/api/events>`, `<script src>`), which carry no `Origin`. Requests
  without the header (curl, tests) are not browsers and pass.
- Routes that change the review require `Content-Type: application/json` (`readJSON`): a form on
  another site can only post urlencoded, multipart or text/plain, and anything else needs a CORS
  preflight this server never answers. That includes `POST /api/refresh`. Bodies are capped at
  1 MB; ids are server-generated; refs and commits are restricted to `[a-z0-9]` before any of them
  reaches a revset.
- The navigation routes may start a process, so they are POST with `Content-Type:
  application/json` through `readJSON` too (1 MB cap). What they start is a fixed command line
  from the built-in table — nothing from the request reaches an argv except the commit id,
  the path as a fileset literal and the name inside a regex, each validated to a character set
  that needs no escaping. Files are read from disk only for paths inside the repository that are
  regular files and reach it through no symlink (`diskFile`), and only to compare them with a
  revision and quote one line; nothing outside the repository is read by diffview itself.
  Hover text, snippets, paths and notes reach the DOM as text nodes.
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
container: `#notice`, `#files` = the diff, `#codeview` = an unchanged file) + `aside#review` (the
review drawer, a fourth grid column; floats over the diff under 900px); `footer#hints`; `#pill`.

    js/main.js       wiring: selection, URL, reload, shortcut actions
    js/diffpane.js   the stacked file views: lazy loading, current file, position, j/k/n/p
    js/fileview.js   one file: header, table (unified or split), gap bars, viewed, anchor/scroll API
    js/codeview.js   an unchanged file as a plain highlighted table
    js/changes.js    Changes panel (revset box, list, drawn graph)   js/treeview.js  Files panel
    js/finder.js     `t` overlay                           js/help.js      keydown handler, `?` overlay, hint bar
    js/sidebar.js    show/hide, resize, panel collapse     js/events.js    EventSource wrapper
    js/router.js     hash <-> history                      js/prefs.js     localStorage wrapper
    js/api.js, dom.js  fetch wrappers (errors carry `.status`); h() element builder
    js/comments.js   the review's controller: comments, drafts, editors, everything drawn in a file
    js/reviewpanel.js  the drawer: list, overall comment, Copy / Finish / Discard
    js/toast.js      toast (with an action, e.g. Undo); the app's confirm / message dialog;
                     copy to clipboard with a select-it-yourself dialog as fallback
    js/nav.js        symbol navigation: the word under the pointer, Ctrl-hover popover, the
                     results panel (#nav)
    pure, tested with node --test:
    js/collapse.js   gaps, split pairing, changeBlocks     js/worddiff.js  word-level ranges
    js/tree.js       buildTree (roll-up, chain folding), flatten
    js/fuzzy.js      fuzzyMatch, rank                      js/hash.js      parseHash, formatHash
    js/range.js      rangeBetween, step, selectionOf       js/viewed.js    viewed-mark store
    js/fold.js       immutable-history fold: depth to request, row state
    js/shortcuts.js  the key map as data, typing guard     js/format.js    relativeAge, changeRef
    js/graph.js      jj's text graph -> cells with edge connections; SVG path data
    js/anchor.js     comment helpers: htmlText, quotes, placeDraft / locateUnique (drafts only —
                     saved comments are placed by the server), groupComments
    js/drafts.js     unsaved-draft store (collapse.js also has `uncover`, used for comments)
    js/symbols.js    isName, wordAt, firstWord, occurrences / markParts, groupByFile,
                     jumpTarget, navTarget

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
any scrolling (`track` in diffpane.js, once per frame): it becomes the file under the sticky
header. One exception: a file that was gone to but sits below the header because the pane is
scrolled to the bottom stays current unless the reader's own input (wheel, touch, scroll keys,
scrollbar drag, within 1.5 s) moved the pane. The browser's adjustment when content loads above
keeps the same file under the header and so changes nothing. `pane.position()` runs `track`
first and measures the live scroll position, so the history entry rewritten just before a jump
(`goToPlace`) names the file *and* the line under the header even if the last scroll frame has
not run yet. (Before, a scroll the pane did not attribute to the reader — a script's
`scrollIntoView`, setting `scrollTop` — left the current file behind; the entry then named that
file without a line, and Back went to the top of its section.) `v`, `x`, `e` act on it; it
carries `section.file.current` (accent edge on the header) and the tree highlight.

### Comments in the page

`comments.js` owns the list (fetched whole from `/api/comments` *with the selection*, so each
comment arrives placed; re-fetched on every new selection, every `comments` event and on
reconnect — fetches are numbered and only the newest answer is used), the drafts and the editors.
Until the server has answered for the selection on screen, saved comments are "pending" and not
drawn. A file view takes part by attaching a *host* (`comments.attach`, contract at the top of
comments.js) and calling `layer.hold()` before and `layer.decorate()` after it (re)builds its
body; decorate is idempotent — it removes and redraws every comment row. Editors are elements that
live as long as their draft and are moved, not rebuilt, so text, caret and undo survive view
toggles, wrap, expansion, Whole file and Reload.

- **Starting one**: pointer down on a line-number cell, drag over others (same side), release; or
  shift-click a second line to grow the newest draft (only one that is on screen and on the
  content shown); `c` = the line under the pointer, else the last line of the change block
  `n`/`p` went to. File header: "Comment" (whole file). The code view works the same (new side
  only).
- **Where it is drawn**: under the last line of its range, in a `tr.cmt-row`. A comment (or
  editor) whose own lines are hidden in a collapsed run has the run opened around it before the
  table is built (`uncoverComments` in fileview.js, `uncover` in collapse.js: ±3 lines); lines
  that are already on screen never cause anything to expand, so clicking a line does not move it.
  Whole-file and outdated comments go in `div.cmt-filebox` at the top of the file body. A
  just-opened editor and a just-saved card are scrolled clear of the sticky file header
  (`ensureVisible`).
- **Delete** is immediate, with an "Undo" toast for 6 s. Undo asks the server to restore the
  comment (it keeps deleted ones in memory for 2 minutes): same id, times and position; only if
  that fails is it posted again as a new comment.
- **Dialogs** (`confirmDialog` / `alertDialog` in toast.js, never `window.confirm`): Esc cancels,
  Tab stays inside, focus returns afterwards. Which button Enter presses is deliberate: an
  ordinary question (finish) starts on its confirm button; a **destructive** one (discard typed
  text, discard a draft, discard all) starts on **Cancel**, so a stray Enter keeps what there is,
  and its confirm button is styled as dangerous and must be clicked or tabbed to. The focused
  button always has a visible ring and the footer says "Enter to confirm · Esc to cancel" or just
  "Esc to cancel".
- **Server gone / review sent elsewhere.** Any request that gets no answer at all switches the page
  to one full-page notice ("diffview has exited" with `--wait`, "diffview is not running"
  otherwise; Try again reloads once the server answers) instead of per-button "Failed to fetch"
  errors; any 409 with `finished` switches it to "Review sent". It also comes by itself: when the
  event stream of a visible tab breaks (`onLost` in events.js — not when the page closes it for a
  hidden tab), `checkServer` in api.js waits 0.5 s, then probes `GET /api/review` and shows the
  notice only if nothing answers and the page is not being left (`leaving`, set on
  pagehide/beforeunload) — so a reload never flashes it, and a stopped server is reported within
  about a second while the tab is in front. The stream is stopped behind the notice. A tab asks
  `GET /api/review` when it becomes visible, since a hidden tab holds no event stream
  (`serverEvents` in api.js, `showGone` in main.js).
- **Drafts** (`localStorage diffview.drafts`, drafts.js): every editor with text, keyed by repo
  root + what it is on (so two repos that end up on one port do not see each other's); restored
  once per page load, so a reload brings the editors back. Tabs follow each other through the
  `storage` event (`syncDrafts`): a draft typed in one appears in the others, one saved or
  discarded closes there. Two tabs never type into the same draft: the tab whose editor has the
  focus writes a claim into the draft's record (`owner`, `seen`; renewed every 2 s while the tab is
  visible), and while a claim is fresh (6 s, `heldBy` in drafts.js) the other tabs show that
  editor read-only — "Being edited in another tab" — with the text as it grows. The claim ends on
  blur, when the tab goes to the background or closes; then any tab can take the draft up.
  The drawer's "Unsaved drafts" follows typing (debounced). localStorage is per
  origin, so drafts do not follow diffview to another port (comments do — they are on disk).
  The overall comment autosaves 600 ms after typing stops and on blur.
- **Review drawer** (`m`, or the top bar's Review button, which always shows the open-comment
  count): a drawer rather than a third sidebar panel — the sidebar's two panels share one divider
  and already compete for height, and the list has to stay visible while a click moves the diff,
  also with the sidebar hidden. Groups: per file (diff order, then line), Outdated, On other
  changes, Unsaved drafts. Click = `jumpToComment` in main.js; the URL then names the comment's
  line (`pinRoute`; `n`/`p` do the same with the change block's first line). Labels follow the
  export: `path:N` only for a line of the new file; otherwise words ("old line 12, deleted",
  "was line 12"), and the tags say "moved from 12" / "outdated: no longer deleted" in text.
- **Copy review**: `navigator.clipboard.writeText` (localhost is a secure context); if it is missing
  or refuses, a dialog shows the text selected. Nothing is cleared.

### URL hash

    #from=<ref>&to=<ref>&open=<path>&rev=<commit>&file=<path>&line=n42&log=<revset>

A ref is a change id, or a commit id for a divergent change. `to` is omitted for a single change. `open` = file shown in the code view: at `to`, or at `rev` (an id, `[a-z0-9]{1,64}`) when symbol navigation opened it at another commit.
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
`drafts` (unsaved comment text, see Comments in the page; at most 50), `review.open` (1 = the
review drawer is open).
A file is viewed while its stored sig equals the current one; a stored sig that differs means
"changed since viewed" (`viewedState`): the file is shown open with that tag. The repo root is in
the key because two repos can collide on a port. Directory expand state is in memory only (kept across
selections, lost on page reload).

### Keyboard (`shortcuts.js` is the single source; the `?` overlay and the hint bar are generated from it)

    j / k   next / previous file              n / p   next / previous change block ("hunk")
    [ / ]   select the older / newer change   t       file finder (arrows, Enter, Esc)
    v       toggle viewed (collapses)         x       collapse / expand the current file
    e       whole file / changes only         u / s   unified / split
    c       comment (pointer line / hunk end) m       review drawer
    d       definition / uses of the selected name, or the one under the pointer
            (Ctrl/Cmd+click a name does the same; Ctrl/Cmd held over one shows what it is)
    w       wrap                              b       sidebar
    r       reload                            ?       help
    Esc     close an overlay; close the symbol popover, then the panel; leave the code view;
            dismiss the notice
    in a comment editor: Ctrl/Cmd+Enter saves, Esc cancels (asks if there is unsaved text)

**Paging keys** (PageUp/PageDown, Space/Shift+Space, Home/End, ↑/↓) are not shortcuts; the
browser scrolls the focused scroller with them. With the focus on nothing (`<body>` — after Esc,
a closed panel or dialog) that would be nothing, since the code scrolls in `#main`; so then, and
only then (no overlay open, not `blocked()`), `help.js` scrolls `#main` itself (`pageKey` in
shortcuts.js; a page is 87.5% of the pane less 40px, a line 40px). Anything focused — a box, a
button, the finder, a dialog, the symbol list, the drawer — keeps its keys. The `?` overlay names
them in one line under the table (a row of five key caps widened the key column). End keeps
pinning to the bottom for up to a second while lazily loaded files below grow, and stops at the
reader's first input (wheel, touch, pointer, key).

Shortcuts are ignored while focus is in a text input, with Meta, and with Ctrl alone. Alt (with or
without Ctrl, i.e. AltGr / macOS Option) is accepted when the key it produced is punctuation in
the map, so `[` `]` `?` work on layouts that need it; letters with Alt stay with the browser. The hint bar (`footer#hints`, 23 px) shows
the most useful keys; its list wraps inside a one-line box so hints drop from the right when narrow,
and the `?` button outside the list always stays. The `?` overlay has the checkbox that hides it.
Buttons with a shortcut name the key in their tooltip (`withKey`).

### DOM contract (for comments, links)

- `section.file[data-path][data-status][data-lang]` > `.file-header` + `.file-body` > `table.diff.unified|split`.
  The code view is `section.file.plain` > the same, with `table.diff.unified.plain` (one number column).
- `.file-header` children: toggle, badge, path, stats, `span.cmt-count` (comments on the file,
  hidden at 0), lang, spacer, `.actions` (`button.cmt-file-btn`, Whole file, Viewed).
  **Add per-file actions inside `.actions`.**
- Line-number cells: `td.ln.old|new[data-side][data-line]` (number drawn by CSS from `data-line`,
  in `::before`). A line is addressable as (path, side, line). The cell is the comment gutter:
  the hover "+" is a background picture on it (`--cmt-plus`, an SVG that repeats the accent
  colour — change them together), and with `.cmt-mark` its `::after` is the dot of a line that has
  a comment under it. Number cells are not positioned (see "Scroll cost" under Known limits);
  only `.cmt-mark` cells are, to hold the dot.
  The "+" sits in 12px of extra left padding that the cells carrying it have (unified: the second
  number cell; split: both), so it never covers a digit or the +/− marker; the rules that pin or
  size things by the gutter's width (`td.code::before`'s sticky offset, split `col.ln`) are
  adjusted next to it in style.css — change them together.
  `td.ln.cmt-range` / `td.code.cmt-range` tint the commented lines; `td.ln.cmt-sel` a range being
  dragged.
- Comment rows: `tr.cmt-row` right after the `<tr>` of the range's last line, holding
  `td.cmt-cell[colspan]` (unified: one; split: `.old` and `.new` halves, so a comment sits under
  its own side) > `div.cmt-stack` > `div.cmt-card[data-id]` (saved) or `div.cmt-card.cmt-editor`
  (`textarea.cmt-input`). They have no `td.code[data-row]`, so `anchor()`, `hunks()` and the code
  view's `topLine` skip them. Cards: `.cmt-head` (`.cmt-where`, `.cmt-tag`, Edit, Delete),
  `pre.cmt-quote` (outdated only), `.cmt-text`. Everything is prefixed `cmt-` and styled under
  `section.file`; the drawer's classes are `rv-` under `#review`.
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
  `diffpane.goTo({path, side, line, offset})` loads the file and scrolls there;
  `diffpane.focusedLine()` → `{path, side, line}` of the focused change block's last line.
- Changes list: `#change-list > div.chg[data-id=<ref>][aria-selected]`; tree:
  `#tree > div.tree-row.tree-file|tree-dir[data-path]` (+ `[data-dir]` for directories, `.current`,
  `.viewed`, `.unchanged`; a file row with comments has a `span.cmt-count`). Diff-pane rules are scoped to `section.file`; do not reuse the bare class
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
  numbers and markers are `position: sticky` while the file body is scrolled sideways (`.sideways`),
  with offsets derived from `--ln-digits`.

Colours are CSS variables in `style.css` with a `prefers-color-scheme: dark` override; token colours
come from Chroma's `github` / `github-dark` styles, scoped under `.code`.

## Build, test, run

    go build -o diffview ./cmd/diffview
    go vet ./... && go test -race -count=1 ./...   # jj-backed tests skip if jj is missing
    node --test 'web/test/*.test.js'
    testdata/mkrepo.sh <new-dir> && cd <new-dir> && diffview --no-open '@---::@'
    testdata/mklsprepo.sh <new-dir> && cd <new-dir> && diffview --no-open @     # gopls, gleam lsp
    diffview --wait --no-open @-              # the agent flow; the review comes out of stdout

`cmd/diffview/main_test.go` builds the binary and runs `--wait` end to end against a temp repo
(finish over HTTP, stdout must be exactly the review; SIGINT must print nothing and exit 130).

`go test` needs a jj that has `jj file search` (0.47.1 does). The gopls and gleam tests skip without the binary
and use no network (`GOPROXY=off`, fixtures without dependencies); they do write to Go's and
Gleam's caches, and `gleam lsp` to `build/` inside the test's temp directory.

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
- Scroll cost. None of this was measured (no browser where it was written); each point is argued
  from how browsers render. Measure (DevTools Performance, or frame times while scrolling by
  script) before building on any of it.
  - Files off screen are skipped (`content-visibility: auto` on `section.file`). A file never yet
    on screen takes an estimated height (rows × line height), so with wrap on the scrollbar can
    shift a little as such files are first drawn.
  - Number cells and markers are positioned only where they must be: `position: sticky` while
    their body is scrolled sideways (`.sideways`, `trackSideways`), `relative` on a `.cmt-mark`
    cell. A positioned cell is a paint layer; three per row made every repaint and every hit
    test (one per scrolled frame under a resting pointer) walk tens of thousands of them. A big
    file that *is* scrolled sideways still pays this.
  - The hover "+" is a background, not a generated box: a box appearing under the pointer on
    every scrolled frame is a layout pass over the whole table, a background a repaint of a cell.
  - `#main` and `.file-body` paint an opaque background, so the compositor can scroll them.
  - Not done: a single huge table (a 10 000-line file, "Whole file") is still one live table.
    Splitting it into independently skippable chunks means several tables whose column widths,
    sideways scroll width and row addressing (`state.cells`, `anchor`, comment rows, gap bars)
    must agree; worth it only if measurement shows the table itself, not the above, is the cost.
- Memory. Every loaded file keeps its `/api/diff/file` response (all rows of the file, both sides'
  HTML; equal rows carry the HTML once) for as long as the selection is shown. The table built
  from it is the larger part per *drawn* row, and is bounded: once more than `MAX_DRAWN_ROWS`
  (20 000, diffpane.js) table rows are in the DOM and the pane has rested for a second, `sweep`
  releases the tables of the files furthest away (`release` in fileview.js; never the current
  file, one within 3000px, one holding a comment card or editor, or part of the text selection).
  A released file is a block of the same height and is redrawn from its rows when it comes
  within 1000px again, or when anything needs its rows (`load`, uncollapse, becoming current);
  gaps and whole-file are state, comments are redrawn from the review. Consequences:
  - The browser's find-in-page cannot find text in a released table. Ctrl/Cmd-F, Ctrl/Cmd-G and
    F3 bring every table back and switch releasing off for that diff; find started from the
    browser's menu is not seen.
  - A change of layout (wrap, unified/split) while a file is released leaves its block at the old
    height until it is redrawn — the same small scrollbar shift as for skipped files.
  - Scrolling fast through a big diff redraws released files as they pass (no fetch, but the
    table is built again); the `hunk-focus` edge of a released file is not redrawn.
  - Not released: the row data. Rows inside collapsed runs are fetched and kept though most are
    never shown; sending them on demand (per expanded gap) is the fix for that, and is a server
    API change.
- TOML keys and table names get one shared colour (Chroma tags both `nx`).
- Whole-file responses are large for big files (about 1.2 MB / 0.8 s for the 2400-line fixture
  file); no gzip, no caching, no size cap beyond "skip highlighting over 1 MB or 5000-char lines".
- The old side of a pure mode change / pure rename shows a note only, not the file content.
- Word diff pairs the i-th removed line with the i-th added line of a block; no similarity matching
  across lines.
- Conflicted files are shown as jj materialises them, with no special rendering.
- Comments: no threads, replies or resolving; one open review per workspace. Comment text is plain
  text in the page; in the export it is block-quoted verbatim.
- A comment follows its lines exactly: any edit to a commented line, re-indentation included,
  makes it outdated, as does a line inserted inside a commented range. Old-side comments do not
  follow a rewritten merge's parents. Whole-file comments do not follow a rename of their file
  (they stay listed under the old path). The export does not refresh change descriptions:
  `Reviewed:` shows them as they were when commented.
- A selection named by commit id (divergent change) does not follow rewrites, so its comments
  become "elsewhere" when that commit is rewritten, and the export calls them outdated once jj
  can no longer resolve the selection.
- Placing costs one `jj diff` per (rewritten comment's commit, file), cached for the life of the
  process; the first fetch after an amend of a heavily commented change takes a moment.
- Two diffviews on one workspace are safe (flock) and hear of each other's changes within a poll,
  but only while a page of theirs is open and visible; "closed after finish" is per process, so
  the other instance can start the next review at once.
- Undo of a delete restores the same comment only within 2 minutes and only through the process
  that deleted it (the page's toast lasts 6 s, so in practice always).
- Drafts are per browser origin: they are lost if diffview comes up on another port.
- Symbol navigation, text search: single-line pattern heuristics, no scopes (every `x :=` is a
  weak "likely definition" of `x`, as is a Go assignment at one tab; a name in a comment is an
  occurrence; a definition inside a string or a block comment's inner line can match); names are letters, digits
  and `_` only, so Elixir's `valid?`, a shell's `my-func` and TOML's `my-key` are looked up by
  their word parts; file types are told by extension only (a script without one has no
  definition patterns); a path containing `:<digits>:` is split wrong in the results.
- Symbol navigation, language servers: only gopls and `gleam lsp` are tested; the other table
  entries are command lines from documentation. There is no per-user configuration of servers,
  settings or initialization options. A server is used only when the viewed file *and* every
  file in its answer are identical on disk and in the revision — in practice the newest change
  of a selection ending at `@`, right after a Reload; an agent editing files in the background
  quietly turns answers into text search until the next Reload. The first lookup in a language
  often falls back ("still starting"); **Look up again** asks afresh. A server is used only
  inside a project of its language (marker file); a loose script gets the text search. Opening
  and closing the document on every request costs the server a re-check each time.
- Results outside the repository (standard library, dependencies; also untracked files such as
  build output) are listed with path and line but cannot be opened: diffview serves no file
  content from outside the revision.
- The old side of a merge change is searched at its *first* parent only.
- The code view at a commit other than the selection's newest (`rev=` in the URL) takes no
  comments, and the file tree does not show such a file.
- Back after a jump restores the top row, not the exact pixel offset. The panel has a fixed
  height and is not kept across a page reload.
- The Ctrl-hover underline needs the CSS Custom Highlight API (current Chrome, Safari and
  Firefox have it); a browser without it only shows the pointer cursor. On macOS use Cmd (Ctrl+click is the
  context menu).
- `gleam lsp` writes `build/` (and `manifest.toml` if missing) into the repository; if that is
  not ignored, the next Reload snapshots it into `@`.
- The page's navigation code (`nav.js`) is exercised only against a DOM stub outside the repo
  and by hand in a browser; its pure helpers are tested (`web/test/symbols.test.js`).
