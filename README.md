# diffview

A local web viewer for reviewing [jj](https://jj-vcs.dev) diffs: syntax-highlighted, with expandable
context, unified and split layouts, word-level highlights, a change list for picking one change or a
range, a file tree, keyboard navigation, go-to-definition and live refresh — and line comments that are handed back
to whoever wrote the code, as markdown a coding agent can act on. One Go binary, no JS build step.

## Install

With [mise](https://mise.jdx.dev):

    mise use -g github:smweber/diffview      # later: mise up

Or download the archive for your system from the
[latest release](https://github.com/smweber/diffview/releases/latest) (Linux and macOS, amd64 and
arm64), unpack it and put `diffview` somewhere on your `PATH`.

Or build it yourself (needs Go):

    go install github.com/smweber/diffview/cmd/diffview@latest
    go install ./cmd/diffview        # from a clone; or: go build -o diffview ./cmd/diffview

`diffview --version` says which build you have.

Needs `jj` on `PATH` (developed against 0.47.1; symbol search uses `jj file search`). Language servers are
optional; see *Going to a definition*.

## Use

Run it inside a jj workspace:

    diffview                 # the working-copy change (@)
    diffview @-              # one change
    diffview 'trunk()..@'    # a contiguous range of changes, shown as one diff
    diffview @-- @- @        # several revsets: combined, must be contiguous
    diffview --wait @        # block until the review is finished, then print it (see below)

The arguments only choose what is shown first; the page can select any other change or range.

The arguments are jj revsets, not git refs. `diffview --help` is a one-screen summary.

Flags: `--wait` (below), `--port N`, `--no-open` (just print the URL), `--scan-interval D`
(default `2s`; `0` = never) and `--no-lsp` (never start a language server; see below). The server binds to 127.0.0.1 only and runs until Ctrl-C, or until **Stop** in the page's top bar (not offered with `--wait`, where **Finish review** ends the session). The top bar and the tab title show which repository this is. The browser is opened with `$BROWSER`
if set, else `open` or `xdg-open`. Without `--port`, each repo gets its own port derived from its path, the same on
every run, so the preferences and "viewed" marks the browser keeps per origin survive restarts; if
that port is in use a free one is taken and diffview says so.

### Agent skill

diffview carries a skill (`skill/SKILL.md`, in the Agent Skills format) that teaches a coding agent
when and how to hand its changes over with `--wait` and what to do with the review:

    diffview --install-skill                  # into ~/.claude/skills/diffview/ (Claude Code)
    diffview --install-skill --skill-dir D    # into D/diffview/, for another agent or a project's .claude/skills

The skill is embedded in the binary, so this installs the version that matches it; run it again
after upgrading. Release archives also contain `SKILL.md` on its own.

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
  `x` collapse, `e` whole file, `d` definition, `c` comment, `m` review, `u`/`s` unified/split,
  `w` wrap, `b` sidebar, `r` reload, `?` help.

### Going to a definition

While reading a diff: what is this function, where is it defined, who else calls it?

- **Ctrl+click** a name (**Cmd+click** on a Mac) — in a diff, on either side, or in a plain file.
  Or select the name (or just point at it) and press `d`.
- If there is exactly one definition, the page goes there; **Back** returns to where you were.
  A panel under the code lists the definition(s) and every use, grouped by file; click a line to
  go to it. Lines that the diff shows are shown in the diff; anything else opens as a plain file
  at the revision you were looking at. `Esc` closes the panel.
- Hold Ctrl/Cmd over a name without clicking: it is underlined, and after a moment a small box
  shows what is known about it (signature and documentation, or the line that defines it).

Each answer says who gave it:

- **text search** — works for every language and every revision. It searches the files *of the
  revision you are looking at* (not the disk) for the name as a whole word, and ranks lines that
  look like a definition first (`fn name`, `def name`, `func name`, `class name`,
  `CREATE TABLE name`, …; patterns for Gleam, Elixir, Go, Python, JavaScript/TypeScript, SQL,
  bash, fish, TOML and Rust). It knows nothing of scopes or types: "likely definition" is a guess.
- **a language server** (`gopls`, `gleam lsp`, …) — exact, with types and documentation. Used when
  one is installed for the file's language, the file is in a project of that language (a `go.mod`
  or `go.work`, `gleam.toml`, `package.json`/`tsconfig.json`, `pyproject.toml`/`setup.py`/…,
  `Cargo.toml` or `mix.exs` in its directory or above, up to the repository root — shell scripts
  need none), *and* the file you are looking at is byte for byte the file on disk (language servers read the disk, not revisions): typically the newest change of a
  selection that ends at `@`. Otherwise — an older revision, the old side of a diff, a server
  that is still starting or has nothing to say — the text search answers, and the panel says why.

Language servers diffview knows how to start, when their binary is on `PATH` (nothing is ever
installed or downloaded): `gopls`, `gleam lsp` and, for TypeScript and JavaScript, TypeScript 7's
own `tsc --lsp --stdio` or `typescript-language-server --stdio` (which needs TypeScript 6 or older:
`npm i -g typescript-language-server typescript@6`) — all tested; `tsgo --lsp --stdio`
(the native preview) is tried last. Untested, by their documented command lines:
`pyright-langserver --stdio` (or
`basedpyright-langserver`, `pylsp`), `rust-analyzer`, `elixir-ls` (or `expert --stdio`,
`nextls --stdio`) and `bash-language-server start`. A file outside any project of its language
gets the text search, and no server is started for it.

**Side effects.** diffview itself never edits your files, but a language server is someone
else's program running in your repository, and may write there: `gleam lsp` compiles into
`build/` (and creates `manifest.toml` if the project has none); `gopls` fills Go's caches in your
home directory. So a server is started only when you first ask for a definition in a file of its
language — never by merely opening the page or hovering — and all of them are stopped when
diffview exits. Make sure build output is ignored (`build/` in `.gitignore`), or it becomes part
of the working-copy change at the next Reload. `diffview --no-lsp` never starts one: text search
only.

Results outside the repository (the Go standard library, dependencies) are listed with their
path and line, but cannot be opened: diffview serves no files from outside the repository.

### Commenting

- Click a line number to comment on that line; drag over several numbers (or shift-click a second
  one) for a range. Works on added, deleted and unchanged lines, on either side of the split view,
  and in unchanged files. `c` comments on the line under the pointer. **Comment** in a file's
  header is for the file as a whole. In the editor, Ctrl/Cmd+Enter saves and Esc cancels; text you
  have not saved yet survives a reload of the page.
- **Review** (top bar, or `m`) lists every comment — click one to go to it — and holds the overall
  comment and the actions:
  - **Copy review** copies the whole review as markdown, to paste to your agent. Nothing is cleared.
  - **Copy & finish** copies it and archives the comments, so the next review starts empty.
    (Started with `--wait`, this button is **Finish review**: see below.)
  - **Discard all** removes the comments (they are kept in the archive, not deleted).
- Comments live in `.jj/diffview/comments.json` of the workspace — not in your history, not in the
  working copy — and survive restarts; finished reviews are kept under `.jj/diffview/reviews/`.
- When the author amends a change you commented on, each comment follows its own lines through
  the rewrite (by diffing the commit you commented on against the new one, not by looking for
  similar text): unchanged lines keep their comment wherever they moved ("moved"); if a commented
  line was edited or removed, the comment is shown as **outdated** at the top of its file, with
  the code as it was, instead of on a wrong line.
- Deleting a comment takes effect at once and can be undone for a few seconds.

The review, as copied or printed:

    # Code review

    Fenced code blocks are the code under discussion; block-quoted text (`>`) is the reviewer's comment on it.

    Reviewed: `zsuskuln` "Tune schema and scripts"

    ## Overall comment

    > Looks good overall.

    ## db/schema.sql

    ### db/schema.sql:12 (new side, change zsuskuln)

    ```sql
        status      TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'paid')),
    ```

    > Use an enum type instead of a CHECK constraint.

`path:line` refers to the file as it is now; comments on deleted lines say so ("deleted line, old
line N"); comments whose code has changed since come last under "Outdated comments". Your words
are always block-quoted, the code always fenced.

## Using diffview from a coding agent

`diffview --wait <revsets>` turns a review into a function call: it opens the page, blocks until
you click **Finish review** (the top bar shows that an agent is waiting), prints your review as
markdown on stdout and exits 0. The URL and all logging go to stderr, so stdout is the review and
nothing else; stderr also names the file under `.jj/diffview/reviews/` that keeps a copy. Closing the tab does not end it
(reopen the URL); Ctrl-C exits non-zero with nothing on stdout and keeps your comments for next
time. A review with no comments prints "No comments — the changes look good."

A paragraph for your agent's instructions (CLAUDE.md, AGENTS.md, …):

> When I ask you to show me a diff or to get my review, use `diffview`, a local web diff viewer for
> jj repositories (run `diffview --help` once for the details). To get a review of your work, run
> `diffview --wait <revsets>` — for example `diffview --wait @` for the working-copy change or
> `diffview --wait 'trunk()..@'` for everything not yet on trunk; the arguments are jj revsets.
> The command blocks until I have finished reviewing in my browser, which can take many minutes:
> run it in the foreground with no timeout (or the longest one you can set), do not background it
> and do not kill it. When it exits 0, its stdout is my review as markdown, with `path:line`
> references; fenced blocks are the code I am talking about and block-quoted text is what I say
> about it: address every comment, then tell me what you changed. If it
> prints "No comments — the changes look good.", carry on. If I only want to look at a diff, start
> `diffview <revsets>` in the background instead and give me the URL it prints.

Without `--wait`, the same review reaches the agent by **Copy review** and a paste.

### Live refresh

diffview snapshots only when you load or reload the page; background polling is read-only. That
is: the working copy is snapshotted at start and on every page load / **Reload** — as any jj
command of yours would — and at no other time. While a page is open, diffview only *reads*: the operation log every second, and the size and
modification time of tracked files every couple of seconds. When either changes, the page offers a
"Repository changed — Reload" pill instead of changing under you. Nothing is written to the repo in
the background, so diffview cannot collide with a jj command you or an agent are running. (Newly
created files that jj does not track yet are picked up by the next Reload, not by the pill.)

## Develop

    go vet ./... && go test -race -count=1 ./...
    node --test 'web/test/*.test.js'
    testdata/mkrepo.sh /tmp/fixture && (cd /tmp/fixture && diffview '@---::@')
    testdata/mklsprepo.sh /tmp/lspfixture && (cd /tmp/lspfixture && diffview @)   # gopls, gleam lsp

The tests that talk to `gopls`, `gleam lsp` and the TypeScript servers skip when the binary is missing.

See `docs/design.md` for the architecture and API.
