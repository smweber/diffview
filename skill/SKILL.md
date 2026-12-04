---
name: diffview
description: Hand code changes in a jj (Jujutsu) repository to the human for review in diffview, a local web page with line comments, and get their review back as markdown. Use when the user asks to review, look over, check or approve changes ("let me review", "show me the diff", "wait for my review"), or when you have finished a piece of work in a jj repo and the user has asked to review before you go on.
---

# Reviewing changes with diffview

`diffview` shows jj diffs in the browser. The human reads the diff, comments
on lines, and clicks **Finish review**. With `--wait`, diffview then prints
the review as markdown on stdout and exits; you act on it.

## Before you start

- It needs a jj repository: `jj root` must succeed. In a git-only repo, say
  so and stop; do not run `jj git init` without asking.
- `diffview --help` is one screen and describes every flag.
- Finish your edits first. While the page is open the human sees the files as
  they are; changing them mid-review makes the page ask them to reload.

## Pick what to show

Arguments are jj revsets, not git refs:

- `@`: the working-copy change, where uncommitted edits are. Usually right.
- `trunk()..@`: everything since trunk, as one diff, if you made several
  commits. Any contiguous range works (`@--::@`). `jj log` shows the changes.

The human can pick other changes in the page; the argument is only the start.

## Run it and wait

    diffview --wait @

It blocks until the human finishes, which can take many minutes, often longer
than a tool-call timeout:

- **Claude Code:** run it as a background command (`run_in_background`).
  Read its output file once, right away, for the URL line; after that do not
  poll: you are notified when it exits, then read the file again. Do not use
  a short foreground timeout: a timeout kills diffview and loses the
  hand-over (comments already saved stay on disk for the next run). The
  output file holds stderr too: the review is everything between the line
  `diffview: waiting for the review; …` and the final `diffview: review
  sent …` line.
- **Other agents:** run it in the foreground with no timeout, or in the
  background with stdout sent to a file you read once the process has exited.

A browser opens on its own. The URL is on **stderr**
(`http://127.0.0.1:<port>/`). Tell the human the review is open and give them
the URL, in case the browser did not come up (remote machine, no `$BROWSER`).
Then wait. Do not start other edits in the meantime.

## Read the result

Exit code 0: stdout is the review and nothing else. Either it is exactly

    # Code review

    No comments — the changes look good.

or it is a document like this:

    # Code review

    Fenced code blocks are the code under discussion; block-quoted text (`>`) is the reviewer's comment on it.

    Reviewed: `kkmpptxz` "Add retry logic"

    ## Overall comment

    > Two things before this lands.

    ## src/retry.go

    ### src/retry.go:42-44 (new side, change kkmpptxz)

    ```go
    for i := 0; i < n; i++ {
    ```

    > No backoff between attempts.

- Each `###` heading is one comment: file, lines (now), side (`new side` =
  the code as it is now; `deleted line` / `old side` = code that was removed),
  and the change. `(whole file …)` is about the file as a whole.
- Comments under `## Outdated comments` were made on code that has changed
  since (the heading says why and where it was). Work out what they meant
  from the quoted code.
- The quoted code is what the human saw; the `>` text is what they want.
  Treat every comment as a request unless it is plainly just a remark; answer
  questions in your reply rather than in code.

Other outcomes:

- **Exit 130**: diffview was interrupted (Ctrl-C) before the review was
  finished. There is no review; ask the human what they want.
- **Exit 1 / 2**: an error, explained on stderr (not a jj repo, a bad revset,
  …). Fix the cause or report it.

## Afterwards

Make the requested changes, then summarize what you did per comment. Offer
another round (`diffview --wait @` again). The finished review is archived
under `.jj/diffview/reviews/`, so the next round starts empty.

## Just showing a diff

To show changes without waiting for a review, start `diffview @` (no
`--wait`) in the background and give the human the URL it prints on stdout.
It runs until they press Stop in the page or Ctrl-C.
