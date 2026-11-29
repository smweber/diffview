package jj

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Change is one revision as shown in the change list.
type Change struct {
	ChangeID     string   `json:"changeId"`
	ChangePrefix string   `json:"changePrefix"` // shortest unique prefix of ChangeID
	CommitID     string   `json:"commitId"`
	Parents      []string `json:"parents"` // commit ids
	Description  string   `json:"description"`
	Author       Person   `json:"author"`
	Timestamp    string   `json:"timestamp"` // committer time, RFC 3339
	Bookmarks    []string `json:"bookmarks"`
	Empty        bool     `json:"empty"`
	Conflict     bool     `json:"conflict"`
	WorkingCopy  bool     `json:"workingCopy"`
	Immutable    bool     `json:"immutable"`
	Divergent    bool     `json:"divergent"`
	// Graph is set by LogGraph only: jj's graph drawing for this change. The
	// first entry is the prefix of the change's own line (its node), the
	// rest are the lines up to the next change (edges, "~ (elided revisions)").
	Graph []string `json:"graph,omitempty"`
}

// Ref is the revset that names this change: its change id, or — when the
// change is divergent and the bare id is therefore an error in jj — the
// commit id of this particular version.
func (c *Change) Ref() string {
	if c.Divergent {
		return c.CommitID
	}
	return c.ChangeID
}

type Person struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// One JSON object per line: jj's own commit JSON plus the fields it lacks.
const logTemplate = `'{"commit":' ++ json(self)` +
	` ++ ',"prefix":' ++ json(change_id.shortest().prefix())` +
	` ++ ',"bookmarks":' ++ json(local_bookmarks.map(|b| b.name()))` +
	` ++ ',"empty":' ++ json(empty)` +
	` ++ ',"conflict":' ++ json(conflict)` +
	` ++ ',"workingCopy":' ++ json(current_working_copy)` +
	` ++ ',"immutable":' ++ json(immutable)` +
	` ++ ',"divergent":' ++ json(divergent)` +
	` ++ "}\n"`

type logLine struct {
	Commit struct {
		CommitID    string   `json:"commit_id"`
		Parents     []string `json:"parents"`
		ChangeID    string   `json:"change_id"`
		Description string   `json:"description"`
		Author      Person   `json:"author"`
		Committer   struct {
			Timestamp string `json:"timestamp"`
		} `json:"committer"`
	} `json:"commit"`
	Prefix      string   `json:"prefix"`
	Bookmarks   []string `json:"bookmarks"`
	Empty       bool     `json:"empty"`
	Conflict    bool     `json:"conflict"`
	WorkingCopy bool     `json:"workingCopy"`
	Immutable   bool     `json:"immutable"`
	Divergent   bool     `json:"divergent"`
}

// Log lists the changes in revset, newest first. An empty revset means the
// user's configured default (revsets.log); limit <= 0 means no limit.
func (r *Repo) Log(ctx context.Context, revset string, limit int) ([]Change, error) {
	args := []string{"log", "--no-graph", "-T", logTemplate}
	if revset != "" {
		args = append(args, "--revisions="+revset)
	}
	if limit > 0 {
		args = append(args, "--limit="+strconv.Itoa(limit))
	}
	out, err := r.read(ctx, args...)
	if err != nil {
		return nil, err
	}
	return parseLog(out)
}

// LogGraph is Log in the order and with the graph `jj log` itself shows
// (which groups branches; --no-graph order interleaves them). Each change
// carries its slice of the drawing in Graph.
func (r *Repo) LogGraph(ctx context.Context, revset string, limit int) ([]Change, error) {
	// The extra blank line gives every change a second row, as in jj's own
	// two-line log, so edges have somewhere to be drawn.
	args := []string{"log", "-T", logTemplate + ` ++ "\n"`}
	if revset != "" {
		args = append(args, "--revisions="+revset)
	}
	if limit > 0 {
		args = append(args, "--limit="+strconv.Itoa(limit))
	}
	out, err := r.read(ctx, args...)
	if err != nil {
		return nil, err
	}
	return parseLog(out)
}

// builtinLogRevset is jj's own default for revsets.log, used only if jj
// will not say what the setting is.
const builtinLogRevset = "present(@) | ancestors(immutable_heads().., 2) | trunk()"

// DefaultLogRevset is the revset plain `jj log` lists: the user's
// revsets.log, which jj reports as its built-in default when unset.
func (r *Repo) DefaultLogRevset(ctx context.Context) string {
	out, err := r.read(ctx, "config", "get", "revsets.log")
	if revset := strings.TrimSpace(string(out)); err == nil && revset != "" {
		return revset
	}
	return builtinLogRevset
}

// Any reports whether revset matches at least one change, without listing
// more than that one.
func (r *Repo) Any(ctx context.Context, revset string) (bool, error) {
	out, err := r.read(ctx, "log", "--no-graph", "--limit=1", "-T", `"x"`, "--revisions="+revset)
	return len(out) > 0, err
}

// jsonStart is how every templated line begins; graph glyphs never contain it.
const jsonStart = `{"commit":`

// parseLog reads logTemplate output, with or without a graph around it.
func parseLog(out []byte) ([]Change, error) {
	changes := []Change{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		line := sc.Text()
		at := strings.Index(line, jsonStart)
		if at < 0 {
			// A graph-only line belongs to the change above it.
			if rest := strings.TrimRight(line, " "); rest != "" && len(changes) > 0 && changes[len(changes)-1].Graph != nil {
				last := &changes[len(changes)-1]
				last.Graph = append(last.Graph, rest)
			}
			continue
		}
		var graph []string
		if at > 0 {
			graph = []string{line[:at]}
		}
		var l logLine
		if err := json.Unmarshal([]byte(line[at:]), &l); err != nil {
			return nil, fmt.Errorf("parsing jj log output: %w", err)
		}
		if l.Bookmarks == nil {
			l.Bookmarks = []string{}
		}
		changes = append(changes, Change{
			ChangeID:     l.Commit.ChangeID,
			ChangePrefix: l.Prefix,
			CommitID:     l.Commit.CommitID,
			Parents:      l.Commit.Parents,
			Description:  strings.TrimRight(l.Commit.Description, "\n"),
			Author:       l.Commit.Author,
			Timestamp:    l.Commit.Committer.Timestamp,
			Bookmarks:    l.Bookmarks,
			Empty:        l.Empty,
			Conflict:     l.Conflict,
			WorkingCopy:  l.WorkingCopy,
			Immutable:    l.Immutable,
			Divergent:    l.Divergent,
			Graph:        graph,
		})
	}
	return changes, sc.Err()
}

// Resolve turns the revsets given on the command line into a selection: the
// oldest and newest change of one contiguous run, each named by its Ref.
func (r *Repo) Resolve(ctx context.Context, revsets []string) (from, to string, err error) {
	parts := make([]string, len(revsets))
	for i, rs := range revsets {
		parts[i] = "(" + rs + ")"
	}
	changes, err := r.Log(ctx, strings.Join(parts, " | "), 0)
	if err != nil {
		return "", "", err
	}
	if len(changes) == 0 {
		return "", "", errors.New("revset matched no changes")
	}
	to, from = changes[0].Ref(), changes[len(changes)-1].Ref()
	span, err := r.Log(ctx, Range(from, to), 0)
	if err != nil {
		return "", "", err
	}
	// The diff shown is from::to, so that must be exactly what was asked
	// for: same commits, not merely the same number of them.
	want := make(map[string]bool, len(changes))
	for _, c := range changes {
		want[c.CommitID] = true
	}
	same := len(span) == len(changes)
	for _, c := range span {
		same = same && want[c.CommitID]
	}
	if !same {
		return "", "", errors.New("the selected changes are not one contiguous range")
	}
	return from, to, nil
}
