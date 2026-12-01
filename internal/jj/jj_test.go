package jj

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/smweber/diffview/internal/jjtest"
)

var ctx = context.Background()

func newRepo(t *testing.T) *Repo {
	t.Helper()
	dir := jjtest.NewRepo(t)
	repo, err := Open(filepath.Join(dir, "sub"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return repo
}

func TestOpenOutsideRepo(t *testing.T) {
	if _, err := exec.LookPath("jj"); err != nil {
		t.Skip("jj not installed")
	}
	if _, err := Open(t.TempDir()); !errors.Is(err, ErrNotRepo) {
		t.Errorf("err = %v, want ErrNotRepo", err)
	}
}

func TestOpenFindsRootFromSubdir(t *testing.T) {
	repo := newRepo(t)
	if _, err := os.Stat(filepath.Join(repo.Root, ".jj")); err != nil {
		t.Errorf("Root %q has no .jj: %v", repo.Root, err)
	}
}

func TestLog(t *testing.T) {
	repo := newRepo(t)
	changes, err := repo.Log(ctx, "::@", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 4 {
		t.Fatalf("got %d changes, want 4", len(changes))
	}
	wc, second, first, root := changes[0], changes[1], changes[2], changes[3]
	if !wc.WorkingCopy || second.WorkingCopy {
		t.Errorf("working copy flags wrong: %+v", changes)
	}
	if second.Description != "second" || first.Description != "first\n\nbody text" {
		t.Errorf("descriptions = %q, %q", second.Description, first.Description)
	}
	if !reflect.DeepEqual(second.Bookmarks, []string{"mark"}) || len(first.Bookmarks) != 0 || first.Bookmarks == nil {
		t.Errorf("bookmarks = %#v, %#v", second.Bookmarks, first.Bookmarks)
	}
	if first.Author.Name != "Test User" || first.Author.Email != "test@example.com" || first.Timestamp == "" {
		t.Errorf("author = %+v at %q", first.Author, first.Timestamp)
	}
	if len(first.ChangeID) != 32 || len(first.CommitID) != 40 || !strings.HasPrefix(first.ChangeID, first.ChangePrefix) || first.ChangePrefix == "" {
		t.Errorf("ids = %+v", first)
	}
	if !reflect.DeepEqual(second.Parents, []string{first.CommitID}) {
		t.Errorf("parents = %v", second.Parents)
	}
	if !root.Immutable || !root.Empty || first.Empty || first.Conflict {
		t.Errorf("flags: root=%+v first=%+v", root, first)
	}

	limited, err := repo.Log(ctx, "::@", 2)
	if err != nil || len(limited) != 2 {
		t.Errorf("limit: %d changes, err %v", len(limited), err)
	}
	if def, err := repo.Log(ctx, "", 0); err != nil || len(def) == 0 {
		t.Errorf("default revset: %d changes, err %v", len(def), err)
	}
	if _, err := repo.Log(ctx, "nope(", 0); err == nil || !strings.Contains(err.Error(), "revset") {
		t.Errorf("bad revset err = %v", err)
	}
}

func TestSnapshotMakesWorkingCopyVisible(t *testing.T) {
	repo := newRepo(t)
	before, err := repo.OpID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Reads ignore the working copy, so the uncommitted edit is invisible...
	out, err := repo.Diff(ctx, "@", DiffOptions{Context: -1})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Errorf("diff before snapshot = %q, want empty", out)
	}
	if id, _ := repo.OpID(ctx); id != before {
		t.Error("a read created an operation")
	}
	// ...until one explicit snapshot.
	if err := repo.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	out, err = repo.Diff(ctx, "@", DiffOptions{Context: -1})
	if err != nil || !strings.Contains(string(out), "+b changed") {
		t.Errorf("diff after snapshot = %q, err %v", out, err)
	}
	if id, _ := repo.OpID(ctx); id == before {
		t.Error("snapshot did not create an operation")
	}
}

func TestDiffRangeAndPaths(t *testing.T) {
	repo := newRepo(t)
	out, err := repo.Diff(ctx, Range("@--", "@-"), DiffOptions{Context: -1})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"diff --git a/a.txt b/a.txt", "diff --git a/c.go b/c.go", "diff --git a/sp ace.txt b/sp ace.txt", "+2"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("range diff lacks %q:\n%s", want, out)
		}
	}
	out, err = repo.Diff(ctx, "@-", DiffOptions{Paths: []string{"a.txt"}, Context: FullContext})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(out), "diff --git") != 1 || !strings.Contains(string(out), "@@ -1,3 +1,3 @@") {
		t.Errorf("single-file diff:\n%s", out)
	}
	out, err = repo.Diff(ctx, "@--", DiffOptions{Paths: []string{"sp ace.txt"}, Context: 0})
	if err != nil || !strings.Contains(string(out), "+space") {
		t.Errorf("path with space: %q, err %v", out, err)
	}
	if _, err := repo.Diff(ctx, "@ | @--", DiffOptions{Context: -1}); err == nil {
		t.Error("diff of a gapped revset succeeded")
	}
}

func TestFileShowAndList(t *testing.T) {
	repo := newRepo(t)
	out, err := repo.FileShow(ctx, "@--", "a.txt")
	if err != nil || string(out) != "one\ntwo\nthree\n" {
		t.Errorf("FileShow old = %q, err %v", out, err)
	}
	out, err = repo.FileShow(ctx, "@-", "a.txt")
	if err != nil || string(out) != "one\n2\nthree\n" {
		t.Errorf("FileShow new = %q, err %v", out, err)
	}
	if out, err := repo.FileShow(ctx, "@-", "sp ace.txt"); err != nil || string(out) != "space\n" {
		t.Errorf("FileShow space = %q, err %v", out, err)
	}
	var jjErr *Error
	if _, err := repo.FileShow(ctx, "@-", "missing.txt"); !errors.As(err, &jjErr) || !strings.Contains(err.Error(), "No such path") {
		t.Errorf("missing file err = %v", err)
	}
	files, err := repo.FileList(ctx, "@-")
	if err != nil || !reflect.DeepEqual(files, []string{"a.txt", "bin.dat", "c.go", "sp ace.txt", "sub/b.txt"}) {
		t.Errorf("FileList = %v, err %v", files, err)
	}
	if files, err := repo.FileList(ctx, "root()"); err != nil || files == nil || len(files) != 0 {
		t.Errorf("FileList root = %#v, err %v", files, err)
	}
}

func TestResolve(t *testing.T) {
	repo := newRepo(t)
	ids := func(revset string) []string {
		t.Helper()
		changes, err := repo.Log(ctx, revset, 0)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range changes {
			out = append(out, c.ChangeID)
		}
		return out
	}
	wc, second, first := ids("@")[0], ids("@-")[0], ids("@--")[0]

	if from, to, err := repo.Resolve(ctx, []string{"@-"}); err != nil || from != second || to != second {
		t.Errorf("single: %q %q %v", from, to, err)
	}
	if from, to, err := repo.Resolve(ctx, []string{"@", "@--", "@-"}); err != nil || from != first || to != wc {
		t.Errorf("several args: %q %q %v", from, to, err)
	}
	if from, to, err := repo.Resolve(ctx, []string{"@--::@"}); err != nil || from != first || to != wc {
		t.Errorf("range arg: %q %q %v", from, to, err)
	}
	if _, _, err := repo.Resolve(ctx, []string{"@", "@--"}); err == nil || !strings.Contains(err.Error(), "contiguous") {
		t.Errorf("gap err = %v", err)
	}
	if _, _, err := repo.Resolve(ctx, []string{"none()"}); err == nil {
		t.Error("empty revset resolved")
	}
	if _, _, err := repo.Resolve(ctx, []string{"bad("}); err == nil {
		t.Error("bad revset resolved")
	}
}

func jjIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("jj", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("jj %v: %v\n%s", args, err, out)
	}
}

// A side branch must not be silently swapped for the change in the middle:
// first -> second -> @ with "side" branching off first has as many changes
// in first::@ as in {first, @, side}.
func TestResolveRejectsSideBranch(t *testing.T) {
	repo := newRepo(t)
	jjIn(t, repo.Root, "new", "--no-edit", "@--", "-m", "side")
	for _, args := range [][]string{
		{"@--", "@", `description(substring:"side")`},
		{`description(substring:"side")`, "@", "@--"},
	} {
		if from, to, err := repo.Resolve(ctx, args); err == nil || !strings.Contains(err.Error(), "contiguous") {
			t.Errorf("Resolve(%v) = %q %q %v, want contiguity error", args, from, to, err)
		}
	}
	if _, _, err := repo.Resolve(ctx, []string{"@--", `description(substring:"side")`}); err != nil {
		t.Errorf("first + side is contiguous: %v", err)
	}
}

func TestAwkwardPathsRoundTrip(t *testing.T) {
	repo := newRepo(t)
	names := []string{
		"Screenshot 2026-01-02 at 9.41.07\u202fAM.txt", // narrow no-break space, as macOS writes
		"nb\u00a0sp.txt",
		"zero\u200bwidth.txt",
		`quo"te\back.txt`,
		"tab\there.txt",
		"ünï/日本語.txt",
	}
	for _, name := range names {
		jjtest.Write(t, filepath.Join(repo.Root, name), "content of "+name+"\n")
	}
	if err := repo.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		out, err := repo.FileShow(ctx, "@", name)
		if err != nil || string(out) != "content of "+name+"\n" {
			t.Errorf("FileShow(%q) = %q, err %v", name, out, err)
		}
		diff, err := repo.Diff(ctx, "@", DiffOptions{Paths: []string{name}, Context: 3})
		if err != nil || strings.Count(string(diff), "diff --git") != 1 {
			t.Errorf("Diff(%q) = %q, err %v", name, diff, err)
		}
	}
}

func TestFileShowDirectoryAndEmptyFile(t *testing.T) {
	repo := newRepo(t)
	jjtest.Write(t, filepath.Join(repo.Root, "empty.txt"), "")
	if err := repo.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	if out, err := repo.FileShow(ctx, "@", "empty.txt"); err != nil || len(out) != 0 {
		t.Errorf("empty file: %q, %v", out, err)
	}
	if _, err := repo.FileShow(ctx, "@", "sub"); err == nil || !strings.Contains(err.Error(), "No such path") {
		t.Errorf("directory: err = %v", err)
	}
}

func TestCancelledContext(t *testing.T) {
	repo := newRepo(t)
	dead, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := repo.Log(dead, "@", 0); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

// LogGraph lists in `jj log` order — a side branch stays together instead of
// being interleaved by commit age — and each change carries its graph lines.
func TestLogGraph(t *testing.T) {
	repo := newRepo(t)
	// first -> second -> @, plus first -> side1 -> side2 created afterwards.
	jjIn(t, repo.Root, "new", "--no-edit", "@--", "-m", "side1")
	jjIn(t, repo.Root, "new", "--no-edit", `description(substring:"side1")`, "-m", "side2")
	changes, err := repo.LogGraph(ctx, "all()", 0)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, c := range changes {
		order = append(order, strings.SplitN(c.Description, "\n", 2)[0])
		if len(c.Graph) == 0 || strings.TrimSpace(c.Graph[0]) == "" {
			t.Errorf("%q has no graph node: %q", c.Description, c.Graph)
		}
		for _, g := range c.Graph {
			if strings.Contains(g, "{") {
				t.Errorf("graph line holds template text: %q", g)
			}
		}
	}
	got := strings.Join(order, ",")
	if got != ",second,side2,side1,first," && got != "side2,side1,,second,first," {
		t.Errorf("order = %q, want each branch contiguous", got)
	}
	if changes[0].ChangeID == "" || len(changes[len(changes)-1].CommitID) != 40 {
		t.Errorf("fields not parsed: %+v", changes[0])
	}
	// The second branch listed is drawn beside the first, so its node line
	// is longer than a first-column one.
	if len(changes[2].Graph[0]) <= len(changes[0].Graph[0]) {
		t.Errorf("side branch not indented: %q vs %q", changes[2].Graph[0], changes[0].Graph[0])
	}

	plain, err := repo.Log(ctx, "all()", 0)
	if err != nil || len(plain) != len(changes) || plain[0].Graph != nil {
		t.Errorf("Log: %d changes (graph %q), err %v", len(plain), plain[0].Graph, err)
	}
	if limited, err := repo.LogGraph(ctx, "all()", 2); err != nil || len(limited) != 2 {
		t.Errorf("limit: %d changes, err %v", len(limited), err)
	}
	if def, err := repo.LogGraph(ctx, "", 0); err != nil || len(def) == 0 {
		t.Errorf("default revset: %d changes, err %v", len(def), err)
	}
	// Elided history is drawn, and stays out of the JSON.
	sparse, err := repo.LogGraph(ctx, "@ | root()", 0)
	if err != nil || len(sparse) != 2 || !strings.Contains(strings.Join(sparse[0].Graph, "\n"), "elided") {
		t.Errorf("sparse log = %+v, err %v", sparse, err)
	}
}

func TestNoSuchRevision(t *testing.T) {
	repo := newRepo(t)
	_, err := repo.Log(ctx, "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzy", 0)
	var jjErr *Error
	if !errors.As(err, &jjErr) || !jjErr.NoSuchRevision() {
		t.Errorf("missing change id: err = %v", err)
	}
	_, err = repo.Log(ctx, "nope(", 0)
	if !errors.As(err, &jjErr) || jjErr.NoSuchRevision() {
		t.Errorf("syntax error counted as a missing revision: %v", err)
	}
}
