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

func parseLog(out []byte) ([]Change, error) {
	changes := []Change{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var l logLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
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
		})
	}
	return changes, sc.Err()
}

// Resolve turns the revsets given on the command line into a selection: the
// oldest and newest change ids of one contiguous, linear run of changes.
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
	to, from = changes[0].ChangeID, changes[len(changes)-1].ChangeID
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
