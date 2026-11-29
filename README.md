# diffview

A local web viewer for reviewing [jj](https://jj-vcs.dev) diffs: syntax-highlighted, with expandable
context, unified and split layouts, and word-level highlights. One Go binary, no JS build step.

## Install

    go install ./cmd/diffview        # or: go build -o diffview ./cmd/diffview

Needs `jj` on `PATH`.

## Use

Run it inside a jj workspace:

    diffview                 # the working-copy change (@)
    diffview @-              # one change
    diffview main..@         # a contiguous range of changes, shown as one diff
    diffview @-- @- @        # several revsets: combined, must be contiguous

Flags: `--port N` (default: any free port) and `--no-open` (just print the URL). The server binds to
127.0.0.1 only and runs until Ctrl-C. The browser is opened with `open` (or `xdg-open`).

The working copy is snapshotted once at start and once per page load / **Reload**; browsing never
adds to the op log.

## Develop

    go vet ./... && go test ./...
    node --test 'web/test/*.test.js'
    testdata/mkrepo.sh /tmp/fixture && (cd /tmp/fixture && diffview '@---::@')

See `docs/design.md` for the architecture and API.
