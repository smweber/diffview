package server

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smweber/diffview/internal/jj"
	"github.com/smweber/diffview/internal/jjtest"
)

func jjIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("jj", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("jj %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// openRepo is the jjtest repo, snapshotted: first -> second -> @.
func openRepo(t *testing.T) *jj.Repo {
	t.Helper()
	repo, err := jj.Open(jjtest.NewRepo(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	return repo
}

func changeID(t *testing.T, repo *jj.Repo, rev string) string {
	t.Helper()
	return jjIn(t, repo.Root, "log", "--no-graph", "-r", rev, "-T", "change_id")
}

// The command-line selection is only the default: any page may ask for any
// other change or range, by change id.
func TestSelectionIsPerRequest(t *testing.T) {
	repo := openRepo(t)
	first, second, wc := changeID(t, repo, "@--"), changeID(t, repo, "@-"), changeID(t, repo, "@")
	h := New(repo, Options{From: second, To: second})

	var resp diffResponse
	get(t, h, "/api/diff?from="+wc, http.StatusOK, &resp)
	if resp.From != wc || resp.To != wc || len(resp.Changes) != 1 || len(resp.Files) != 1 || resp.Files[0].Path != "sub/b.txt" {
		t.Errorf("single change: %+v", resp)
	}
	get(t, h, "/api/diff?from="+first+"&to="+wc, http.StatusOK, &resp)
	if len(resp.Changes) != 3 || resp.Changes[0].ChangeID != wc || resp.Changes[2].ChangeID != first {
		t.Errorf("range changes = %+v", resp.Changes)
	}
	get(t, h, "/api/diff", http.StatusOK, &resp)
	if resp.From != second || len(resp.Changes) != 1 {
		t.Errorf("default selection = %+v", resp)
	}
}

func TestSelectionWithGapOrSiblingsIsRejected(t *testing.T) {
	repo := openRepo(t)
	// first -> second -> @ becomes first -> second -> merge(second, side),
	// with side branching off first.
	jjIn(t, repo.Root, "new", "--no-edit", "@--", "-m", "side")
	jjIn(t, repo.Root, "new", "@-", `description(substring:"side")`, "-m", "merge")
	h := New(repo, Options{From: "@", To: "@"})
	var e errBody
	// second::merge lacks side, a parent of merge.
	get(t, h, "/api/diff?from="+url.QueryEscape(`description(substring:"second")`)+"&to=@", http.StatusBadRequest, &e)
	if !strings.Contains(e.Error, "missing in between") {
		t.Errorf("gap error = %q", e.Error)
	}
	// Siblings: neither is an ancestor of the other.
	get(t, h, "/api/diff?from="+url.QueryEscape(`description(substring:"side")`)+"&to="+url.QueryEscape(`description(substring:"second")`), http.StatusBadRequest, &e)
	if !strings.Contains(e.Error, "one line of history") {
		t.Errorf("sibling error = %q", e.Error)
	}
	// The whole diamond is contiguous and diffs fine.
	var resp diffResponse
	get(t, h, "/api/diff?from="+url.QueryEscape(`description(substring:"first")`)+"&to=@", http.StatusOK, &resp)
	if len(resp.Changes) != 4 {
		t.Errorf("diamond has %d changes", len(resp.Changes))
	}
}

func TestMissingRevisionIs404(t *testing.T) {
	repo := openRepo(t)
	jjIn(t, repo.Root, "new", "--no-edit", "@--", "-m", "doomed")
	doomed := changeID(t, repo, `description(substring:"doomed")`)
	h := New(repo, Options{From: "@", To: "@"})
	var resp diffResponse
	get(t, h, "/api/diff?from="+doomed, http.StatusOK, &resp)
	jjIn(t, repo.Root, "abandon", doomed)
	var e errBody
	for _, target := range []string{
		"/api/diff?from=" + doomed, "/api/diff/file?path=a.txt&from=" + doomed,
		"/api/tree?rev=" + doomed, "/api/file?path=a.txt&rev=" + doomed, "/api/log?revset=" + doomed,
	} {
		get(t, h, target, http.StatusNotFound, &e)
		if !strings.Contains(e.Error, "doesn't exist") {
			t.Errorf("%s: error = %q", target, e.Error)
		}
	}
}

// Whatever is typed in the revset box reaches jj as one --revisions=<text>
// argument: it can fail, but it cannot become a flag or a second argument.
func TestRevsetInputCannotInjectFlags(t *testing.T) {
	repo := openRepo(t)
	h := New(repo, Options{From: "@", To: "@"})
	for _, revset := range []string{
		"--help", "-T builtin_log_detailed", "@ --limit=1", "--config=ui.pager=false", "@\n--help",
		"<script>alert(1)</script>", "all() -- a.txt", "'; touch pwned; '",
	} {
		rec := do(t, h, "GET", "/api/log?revset="+url.QueryEscape(revset))
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
			t.Errorf("revset %q: status %d: %s", revset, rec.Code, rec.Body)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("revset %q: content type %q", revset, ct)
		}
		if !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("revset %q: body %s", revset, rec.Body)
		}
	}
	var resp logResponse
	get(t, h, "/api/log?revset="+url.QueryEscape("@ | @-"), http.StatusOK, &resp)
	if len(resp.Changes) != 2 {
		t.Errorf("valid revset after bad ones: %+v", resp.Changes)
	}
}

// A file's sig moves exactly when its diff does.
func TestSigTracksFileDiff(t *testing.T) {
	repo := openRepo(t)
	h := New(repo, Options{From: "@-", To: "@-"})
	sigs := func() map[string]string {
		var resp diffResponse
		get(t, h, "/api/diff", http.StatusOK, &resp)
		m := map[string]string{}
		for _, f := range resp.Files {
			m[f.Path] = f.Sig
		}
		return m
	}
	before := sigs()
	jjIn(t, repo.Root, "describe", "@-", "-m", "second, reworded")
	if after := sigs(); after["a.txt"] != before["a.txt"] || after["c.go"] != before["c.go"] {
		t.Errorf("rewording changed sigs: %v -> %v", before, after)
	}
	// Amend c.go inside "second" (the working copy is its child).
	jjtest.Write(t, filepath.Join(repo.Root, "c.go"), "package c\n\nvar X = 1\n")
	jjIn(t, repo.Root, "squash", "--into", "@-", "c.go")
	after := sigs()
	if after["c.go"] == before["c.go"] || after["c.go"] == "" {
		t.Errorf("c.go sig did not change: %q", after["c.go"])
	}
	if after["a.txt"] != before["a.txt"] || after["bin.dat"] != before["bin.dat"] {
		t.Errorf("untouched files changed sig: %v -> %v", before, after)
	}
}

// divergentRepo is the jjtest repo with its working-copy change made
// divergent: two operations rewrote it from the same starting point.
func divergentRepo(t *testing.T) *jj.Repo {
	t.Helper()
	repo := openRepo(t)
	base := jjIn(t, repo.Root, "op", "log", "--no-graph", "-n", "1", "-T", "id")
	jjIn(t, repo.Root, "describe", "-m", "one side")
	jjIn(t, repo.Root, "--at-op="+base, "describe", "-m", "other side")
	jjIn(t, repo.Root, "status") // reconciles the two operations
	return repo
}

// A divergent change cannot be named by its change id (jj: "use x/0, x/1"),
// so selections name it by commit id — from startup on.
func TestDivergentChangesAreAddressedByCommit(t *testing.T) {
	repo := divergentRepo(t)
	ctx := context.Background()
	wcID := changeID(t, repo, "@")
	if _, err := repo.Log(ctx, wcID, 0); err == nil {
		t.Fatal("the bare change id still resolves; the repo is not divergent")
	}
	from, to, err := repo.Resolve(ctx, []string{"@"})
	if err != nil {
		t.Fatalf("Resolve(@) with a divergent working copy: %v", err)
	}
	if from != to || len(from) != 40 {
		t.Fatalf("selection = %q..%q, want a commit id", from, to)
	}
	h := New(repo, Options{From: from, To: to})
	var resp diffResponse
	get(t, h, "/api/diff", http.StatusOK, &resp)
	if len(resp.Changes) != 1 || !resp.Changes[0].Divergent || resp.Changes[0].CommitID != from || resp.ToCommit != from {
		t.Errorf("default diff = %+v", resp)
	}
	// Both versions are listed, flagged, and each selectable by its commit.
	var log logResponse
	get(t, h, "/api/log?revset=all()", http.StatusOK, &log)
	n := 0
	for _, c := range log.Changes {
		if !c.Divergent {
			continue
		}
		n++
		if c.ChangeID != wcID {
			t.Errorf("divergent change id %s, want %s", c.ChangeID, wcID)
		}
		get(t, h, "/api/diff?from="+c.CommitID, http.StatusOK, &resp)
		if resp.Changes[0].Description != c.Description {
			t.Errorf("selected %q, got %q", c.Description, resp.Changes[0].Description)
		}
	}
	if n != 2 {
		t.Errorf("%d divergent rows, want 2", n)
	}
	// A range ending in a divergent change.
	get(t, h, "/api/diff?from="+changeID(t, repo, "@--")+"&to="+from, http.StatusOK, &resp)
	if len(resp.Changes) != 3 {
		t.Errorf("range to a divergent change has %d changes", len(resp.Changes))
	}
}

// Rows are fetched by the commit ids the file list was made from, so a
// change amended in between cannot hand back rows the list does not match.
func TestRowsFetchedByCommitMatchTheList(t *testing.T) {
	repo := openRepo(t)
	second := changeID(t, repo, "@-")
	h := New(repo, Options{From: second, To: second})
	var list diffResponse
	get(t, h, "/api/diff", http.StatusOK, &list)
	if len(list.FromCommit) != 40 || list.FromCommit != list.ToCommit || list.ToCommit != list.Changes[0].CommitID || list.Repo != repo.Root {
		t.Fatalf("commit ids / repo missing: %+v", list)
	}
	var listed fileInfo
	for _, f := range list.Files {
		if f.Path == "c.go" {
			listed = f
		}
	}
	// The change is amended after the list was made.
	jjtest.Write(t, filepath.Join(repo.Root, "c.go"), "package c\n\nvar X = 1\nvar Y = 2\n")
	jjIn(t, repo.Root, "squash", "--into", "@-", "c.go")

	q := "&path=c.go"
	var byChange, byCommit fileDiffResponse
	get(t, h, "/api/diff/file?from="+second+"&to="+second+q, http.StatusOK, &byChange)
	get(t, h, "/api/diff/file?from="+list.FromCommit+"&to="+list.ToCommit+q, http.StatusOK, &byCommit)
	if byChange.Sig == listed.Sig || byChange.Added == listed.Added {
		t.Fatalf("the amend is not visible by change id: %+v", byChange.fileInfo)
	}
	if byCommit.Sig != listed.Sig || byCommit.Added != listed.Added || len(byCommit.Rows) != listed.Added {
		t.Errorf("rows by commit id = %+v (%d rows), list said %+v", byCommit.fileInfo, len(byCommit.Rows), listed)
	}
	// A two-change range by commit ids, too.
	get(t, h, "/api/diff?from=@--&to=@-", http.StatusOK, &list)
	get(t, h, "/api/diff/file?from="+list.FromCommit+"&to="+list.ToCommit+"&path=a.txt", http.StatusOK, &byCommit)
	if byCommit.Status != "A" {
		t.Errorf("range by commit ids: a.txt = %+v", byCommit.fileInfo)
	}
}

func TestLogSaysWhenItIsTruncated(t *testing.T) {
	repo := openRepo(t)
	h := New(repo, Options{From: "@", To: "@"})
	var resp logResponse
	get(t, h, "/api/log?limit=2&revset="+url.QueryEscape("::@"), http.StatusOK, &resp)
	if len(resp.Changes) != 2 || !resp.Truncated {
		t.Errorf("limit 2 of 4: %d changes, truncated=%v", len(resp.Changes), resp.Truncated)
	}
	get(t, h, "/api/log?limit=4&revset="+url.QueryEscape("::@"), http.StatusOK, &resp)
	if len(resp.Changes) != 4 || resp.Truncated {
		t.Errorf("limit 4 of 4: %d changes, truncated=%v", len(resp.Changes), resp.Truncated)
	}
}

// immutableRepo is the jjtest repo with six more changes on top and a tag
// on the newest of them: with jj's built-in configuration a tagged change
// and its ancestors are immutable. History, newest first:
//
//	@ (mutable, empty), e6 (tagged), e5 .. e1, wc, second, first, root
func immutableRepo(t *testing.T) *jj.Repo {
	t.Helper()
	repo := openRepo(t)
	jjIn(t, repo.Root, "describe", "-m", "wc")
	for _, name := range []string{"e1", "e2", "e3", "e4", "e5", "e6"} {
		jjIn(t, repo.Root, "new", "-m", name)
	}
	jjIn(t, repo.Root, "new")
	jjIn(t, repo.Root, "tag", "set", "v1", "-r", "@-")
	return repo
}

func logNames(resp logResponse) string {
	var names []string
	for _, c := range resp.Changes {
		name := strings.SplitN(c.Description, "\n", 2)[0]
		if name == "" {
			name = "-"
		}
		names = append(names, name)
	}
	return strings.Join(names, " ")
}

func TestLogImmutableHistoryIsPaged(t *testing.T) {
	repo := immutableRepo(t)
	h := New(repo, Options{From: "@", To: "@"})
	var resp logResponse

	// Folded: exactly what `jj log` lists, and the fold is on offer.
	get(t, h, "/api/log", http.StatusOK, &resp)
	if got := logNames(resp); got != "- e6 -" {
		t.Errorf("default list = %q", got)
	}
	if resp.Immutable == nil || !resp.Immutable.Available || !resp.Immutable.More || resp.Immutable.Depth != 0 {
		t.Errorf("folded: immutable = %+v", resp.Immutable)
	}
	if !resp.Changes[1].Immutable || resp.Changes[0].Immutable {
		t.Errorf("immutable flags: %+v", resp.Changes)
	}

	// One page of depth 3: the head and two more, joined to the list.
	get(t, h, "/api/log?immutable=3", http.StatusOK, &resp)
	if got := logNames(resp); got != "- e6 e5 e4 -" {
		t.Errorf("depth 3 = %q", got)
	}
	if !resp.Immutable.More || resp.Immutable.Depth != 3 {
		t.Errorf("depth 3: immutable = %+v", resp.Immutable)
	}
	// The added rows continue the same graph: each is the parent of the
	// row above it.
	if resp.Changes[2].CommitID != resp.Changes[1].Parents[0] || resp.Changes[3].CommitID != resp.Changes[2].Parents[0] {
		t.Errorf("depth 3 rows are not a connected run")
	}
	for _, c := range resp.Changes {
		if len(c.Graph) == 0 {
			t.Errorf("%q has no graph", c.Description)
		}
	}

	// The next page; then everything: nothing more beyond.
	get(t, h, "/api/log?immutable=6", http.StatusOK, &resp)
	if got := logNames(resp); got != "- e6 e5 e4 e3 e2 e1 -" || !resp.Immutable.More {
		t.Errorf("depth 6 = %q, more=%v", got, resp.Immutable.More)
	}
	get(t, h, "/api/log?immutable=50", http.StatusOK, &resp)
	if got := logNames(resp); got != "- e6 e5 e4 e3 e2 e1 wc second first -" {
		t.Errorf("depth 50 = %q", got)
	}
	if resp.Immutable.More || !resp.Immutable.Available {
		t.Errorf("all listed: immutable = %+v", resp.Immutable)
	}
	// Exactly at the boundary: depth 10 reaches the root's child's parent.
	get(t, h, "/api/log?immutable=9", http.StatusOK, &resp)
	if got := logNames(resp); got != "- e6 e5 e4 e3 e2 e1 wc second first -" || resp.Immutable.More {
		t.Errorf("depth 9 = %q, more=%v", got, resp.Immutable.More)
	}

	// The row limit applies to the total and is reported.
	get(t, h, "/api/log?immutable=50&limit=4", http.StatusOK, &resp)
	if len(resp.Changes) != 4 || !resp.Truncated {
		t.Errorf("limit 4: %d changes, truncated=%v", len(resp.Changes), resp.Truncated)
	}

	// A typed revset is listed as typed: no fold, parameter ignored.
	var typed logResponse
	get(t, h, "/api/log?immutable=5&revset="+url.QueryEscape("@ | @-"), http.StatusOK, &typed)
	if got := logNames(typed); got != "- e6" || typed.Immutable != nil {
		t.Errorf("typed revset: %q, immutable = %+v", got, typed.Immutable)
	}
}

func TestLogImmutableParameterIsValidated(t *testing.T) {
	repo := immutableRepo(t)
	h := New(repo, Options{From: "@", To: "@"})
	var e errBody
	for _, bad := range []string{"x", "-1", "1.5", "5001", "99999999999999999999", "3) | all(", "3 --help", "0x10", " 3"} {
		get(t, h, "/api/log?immutable="+url.QueryEscape(bad), http.StatusBadRequest, &e)
		if !strings.Contains(e.Error, "immutable must be") {
			t.Errorf("immutable=%q: error %q", bad, e.Error)
		}
	}
	var resp logResponse
	get(t, h, "/api/log?immutable=0", http.StatusOK, &resp)
	get(t, h, "/api/log?immutable=5000", http.StatusOK, &resp)
	if len(resp.Changes) != 11 {
		t.Errorf("immutable=5000 listed %d changes", len(resp.Changes))
	}
}

// With nothing immutable but the root (a fresh local repo, the fixture
// before it is tagged), there is no fold to offer.
func TestLogWithoutImmutableHistory(t *testing.T) {
	repo := openRepo(t)
	h := New(repo, Options{From: "@", To: "@"})
	var resp logResponse
	get(t, h, "/api/log", http.StatusOK, &resp)
	if resp.Immutable == nil || resp.Immutable.Available || resp.Immutable.More {
		t.Errorf("immutable = %+v", resp.Immutable)
	}
	n := len(resp.Changes)
	get(t, h, "/api/log?immutable=50", http.StatusOK, &resp)
	if len(resp.Changes) != n || resp.Immutable.Available || resp.Immutable.More {
		t.Errorf("immutable=50 with no immutable history: %d changes (was %d), %+v", len(resp.Changes), n, resp.Immutable)
	}
}

// The fold extends the user's own default list, whatever it is configured to.
func TestLogImmutableUsesTheConfiguredDefault(t *testing.T) {
	repo := immutableRepo(t)
	ctx := context.Background()
	if got := repo.DefaultLogRevset(ctx); got != "builtin_log()" {
		t.Errorf("unset revsets.log reported as %q", got)
	}
	// jjtest points JJ_CONFIG at a file of its own; add a default to it.
	cfg := os.Getenv("JJ_CONFIG")
	old, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, append(old, []byte("\n[revsets]\nlog = \"@\"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := repo.DefaultLogRevset(ctx); got != "@" {
		t.Errorf("configured revsets.log reported as %q", got)
	}
	h := New(repo, Options{From: "@", To: "@"})
	var resp logResponse
	get(t, h, "/api/log", http.StatusOK, &resp)
	if got := logNames(resp); got != "-" || !resp.Immutable.Available {
		t.Errorf("default list = %q, %+v", got, resp.Immutable)
	}
	get(t, h, "/api/log?immutable=2", http.StatusOK, &resp)
	// (The root is an immutable head too — trunk() of a repo without a
	// remote — so it is within any depth.)
	if got := logNames(resp); got != "- e6 e5 -" || !resp.Immutable.More {
		t.Errorf("configured default + depth 2 = %q, %+v", got, resp.Immutable)
	}
}
