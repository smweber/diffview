// Package jj is a thin wrapper that shells out to the jj CLI.
package jj

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Timeout bounds every jj invocation, so a hung jj (lock contention, a huge
// snapshot) cannot pin a request forever.
const Timeout = 2 * time.Minute

// ErrNotRepo is returned by Open when the directory is not inside a jj repo.
var ErrNotRepo = errors.New("not inside a jj repository")

// Error is a failed jj invocation; Stderr holds jj's own message.
type Error struct {
	Args   []string
	Stderr string
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = "jj " + strings.Join(e.Args, " ") + " failed"
	}
	return msg
}

// NoSuchRevision reports whether jj failed because a revision named in a
// revset does not exist (for instance a change that has been abandoned).
func (e *Error) NoSuchRevision() bool {
	return strings.Contains(e.Stderr, "doesn't exist")
}

type Repo struct {
	Root string
}

// Open finds the jj workspace containing dir.
func Open(dir string) (*Repo, error) {
	if _, err := exec.LookPath("jj"); err != nil {
		return nil, errors.New("jj not found on PATH")
	}
	cmd := exec.Command("jj", "--no-pager", "--color=never", "root")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrNotRepo, dir)
	}
	return &Repo{Root: strings.TrimRight(string(out), "\r\n")}, nil
}

func (r *Repo) run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	full := append([]string{"--no-pager", "--color=never", "-R", r.Root}, args...)
	cmd := exec.CommandContext(ctx, "jj", full...)
	cmd.Dir = r.Root // jj prints paths relative to the working directory
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("jj %s: %w", args[0], ctx.Err())
	}
	if err != nil {
		return nil, &Error{Args: args, Stderr: stderr.String()}
	}
	return out, nil
}

// read runs a command that must not snapshot the working copy, so browsing
// never adds operations to the op log.
func (r *Repo) read(ctx context.Context, args ...string) ([]byte, error) {
	return r.run(ctx, append([]string{"--ignore-working-copy"}, args...)...)
}

// Snapshot records the working copy once so later reads see uncommitted edits.
func (r *Repo) Snapshot(ctx context.Context) error {
	_, err := r.run(ctx, "util", "snapshot")
	return err
}

// OpID is the id of the latest operation; it changes whenever the repo does.
func (r *Repo) OpID(ctx context.Context) (string, error) {
	out, err := r.read(ctx, "op", "log", "--no-graph", "-n", "1", "-T", "id")
	return strings.TrimSpace(string(out)), err
}

// Range is the revset for the contiguous changes from..to.
func Range(from, to string) string {
	if from == to {
		return from
	}
	return "(" + from + ")::(" + to + ")"
}

// DiffOptions narrows or widens a diff. Context < 0 keeps jj's default.
type DiffOptions struct {
	Paths   []string
	Context int
}

// FullContext asks for every unchanged line of each changed file.
const FullContext = 1 << 30

// Diff returns the git-format diff of the changes in revset.
func (r *Repo) Diff(ctx context.Context, revset string, opts DiffOptions) ([]byte, error) {
	args := []string{"diff", "--git", "--revisions=" + revset}
	if opts.Context >= 0 {
		args = append(args, "--context="+strconv.Itoa(opts.Context))
	}
	if len(opts.Paths) > 0 {
		args = append(args, "--")
		for _, p := range opts.Paths {
			args = append(args, fileset(p))
		}
	}
	return r.read(ctx, args...)
}

// DiffBetween returns the git-format diff from one revision's tree to
// another's (`jj diff --from --to`): how the files at `from` became the
// files at `to`, whatever lies between them in history.
func (r *Repo) DiffBetween(ctx context.Context, from, to string, opts DiffOptions) ([]byte, error) {
	args := []string{"diff", "--git", "--from=" + from, "--to=" + to}
	if opts.Context >= 0 {
		args = append(args, "--context="+strconv.Itoa(opts.Context))
	}
	if len(opts.Paths) > 0 {
		args = append(args, "--")
		for _, p := range opts.Paths {
			args = append(args, fileset(p))
		}
	}
	return r.read(ctx, args...)
}

// FileShow returns the content of the file at path in rev. A path that is
// not a file there (missing, or a directory) is an *Error saying so.
func (r *Repo) FileShow(ctx context.Context, rev, path string) ([]byte, error) {
	out, err := r.read(ctx, "file", "show", "--revision="+rev, "--", fileset(path))
	if err != nil || len(out) > 0 {
		return out, err
	}
	// jj prints nothing, successfully, for a directory; only an empty file
	// is a real result.
	listed, err := r.read(ctx, "file", "list", "--revision="+rev, "--", fileset(path))
	if err != nil {
		return nil, err
	}
	if len(listed) == 0 {
		return nil, &Error{Stderr: "No such path: " + path}
	}
	return out, nil
}

// FileList returns every file path at rev, sorted as jj prints them.
func (r *Repo) FileList(ctx context.Context, rev string) ([]string, error) {
	out, err := r.read(ctx, "file", "list", "--revision="+rev)
	if err != nil {
		return nil, err
	}
	text := strings.TrimRight(string(out), "\n")
	if text == "" {
		return []string{}, nil
	}
	return strings.Split(text, "\n"), nil
}

// fileset matches exactly one repo-relative path, whatever characters it has.
// The string literal is built by hand because jj's grammar knows only a few
// escapes: strconv.Quote would emit \u202f and the like, which jj rejects.
func fileset(path string) string {
	var b strings.Builder
	b.WriteString(`root-file:"`)
	for i := 0; i < len(path); i++ {
		switch c := path[i]; {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == 0:
			b.WriteString(`\0`)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, c)
		default:
			b.WriteByte(c) // includes all non-ASCII UTF-8, passed through raw
		}
	}
	b.WriteByte('"')
	return b.String()
}
