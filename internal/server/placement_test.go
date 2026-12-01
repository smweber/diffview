package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smweber/diffview/internal/comments"
	"github.com/smweber/diffview/internal/jj"
	"github.com/smweber/diffview/internal/jjtest"
)

// workRepo is the jjtest repo with one more change on top, "work", which
// adds a.go with the given content. It returns the change's id; @ is an
// empty change above it, where amendments are written before being
// squashed into "work" the way an agent does.
func workRepo(t *testing.T, content string) (*Server, *jj.Repo, string) {
	t.Helper()
	repo := openRepo(t)
	jjtest.Write(t, filepath.Join(repo.Root, "a.go"), content)
	jjIn(t, repo.Root, "commit", "-m", "work")
	return build(repo, Options{From: "@-", To: "@-"}), repo, changeID(t, repo, "@-")
}

// amend rewrites the change so that path has this content ("" removes it).
func amend(t *testing.T, repo *jj.Repo, change, path, content string) {
	t.Helper()
	full := filepath.Join(repo.Root, path)
	if content == "" {
		if err := os.Remove(full); err != nil {
			t.Fatal(err)
		}
	} else {
		jjtest.Write(t, full, content)
	}
	jjIn(t, repo.Root, "squash", "--into", change)
}

func current(t *testing.T, repo *jj.Repo, rev string) jj.Change {
	t.Helper()
	changes, err := repo.Log(context.Background(), rev, 0)
	if err != nil || len(changes) != 1 {
		t.Fatalf("log %s: %v %v", rev, changes, err)
	}
	return changes[0]
}

// on is a new-side comment on lines from..to of path in change ch, quoting
// them from content.
func on(ch jj.Change, path, content string, from, to int) comments.Comment {
	lines := strings.Split(content, "\n")
	return comments.Comment{
		Kind: comments.KindLine, From: ch.ChangeID, To: ch.ChangeID, Commit: ch.CommitID,
		Changes: []comments.ChangeRef{{ChangeID: ch.ChangeID, CommitID: ch.CommitID, Description: ch.Description}},
		Path:    path, Side: comments.SideNew, Line: from, EndLine: to, Quote: lines[from-1 : to], Body: "x",
	}
}

func placeIn(t *testing.T, s *Server, c comments.Comment, from, to string) Placement {
	t.Helper()
	sel, err := s.pageSelection(context.Background(), from, to, "", "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.place(context.Background(), c, sel)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

const baseGo = `package a

func A() {
	x := 1
	_ = x
}

func B() {
	y := 2
	_ = y
}
`

// lineOf is the 1-based number of the nth (1-based) line equal to text.
func lineOf(t *testing.T, content, text string, nth int) int {
	t.Helper()
	for i, l := range strings.Split(content, "\n") {
		if l == text {
			if nth--; nth == 0 {
				return i + 1
			}
		}
	}
	t.Fatalf("no line %q", text)
	return 0
}

// A comment follows its lines through a rewrite of its change by line
// mapping, not by looking for text that looks the same.
func TestPlacementFollowsLinesThroughRewrites(t *testing.T) {
	s, repo, work := workRepo(t, baseGo)

	// The reported case: a comment on `y := 2` in func B; then a new func
	// C containing the very same line is squashed in above B. A text
	// search starting from the old line number finds C's copy first.
	withC := strings.Replace(baseGo, "func B() {", "func C() {\n\ty := 2\n\t_ = y\n}\n\nfunc B() {", 1)
	// The same copy, but below B: the commented line does not move at all.
	withCBelow := baseGo + "\nfunc C() {\n\ty := 2\n\t_ = y\n}\n"

	for _, tc := range []struct {
		name     string
		after    string // a.go after the amend
		from, to int    // the commented lines in baseGo
		status   string
		line     int // where it must be shown (0: on no line)
		reason   string
	}{
		{"same text added above (the reported bug)", withC, 9, 9, placeMoved, lineOf(t, withC, "\ty := 2", 2), ""},
		{"same text added below", withCBelow, 9, 9, placeExact, 9, ""},
		{"lines inserted above", "// one\n// two\n" + baseGo, 9, 9, placeMoved, 11, ""},
		{"lines deleted above", strings.Replace(baseGo, "\tx := 1\n\t_ = x\n", "", 1), 9, 9, placeMoved, 7, ""},
		{"range moved as a block", "// top\n" + baseGo, 8, 11, placeMoved, 9, ""},
		{"an edit inside the range", strings.Replace(baseGo, "\t_ = y", "\t_ = y + 1", 1), 8, 11, placeOutdated, 0, "the code has changed"},
		{"an edit beside the commented line", strings.Replace(baseGo, "\t_ = y", "\t_ = y + 1", 1), 9, 9, placeExact, 9, ""},
		{"a line inserted inside the range", strings.Replace(baseGo, "\ty := 2\n", "\ty := 2\n\tz := 3\n", 1), 8, 11, placeOutdated, 0, "the code has changed"},
		{"the commented line edited", strings.Replace(baseGo, "y := 2", "y := 3", 1), 9, 9, placeOutdated, 0, "the code has changed"},
		{"only re-indented", strings.Replace(baseGo, "\ty := 2", "\t\ty := 2", 1), 9, 9, placeOutdated, 0, "the code has changed"},
		{"the commented line deleted", strings.Replace(baseGo, "\ty := 2\n", "", 1), 9, 9, placeOutdated, 0, "the code has changed"},
		{"the file removed from the change", "", 9, 9, placeOutdated, 0, "the file is no longer there"},
		{"reworded only, text untouched", baseGo, 9, 9, placeExact, 9, ""},
	} {
		amend(t, repo, work, "a.go", baseGo)
		c := on(current(t, repo, work), "a.go", baseGo, tc.from, tc.to)
		if tc.after == baseGo {
			jjIn(t, repo.Root, "describe", "-r", work, "-m", "work, reworded")
		} else {
			amend(t, repo, work, "a.go", tc.after)
		}
		if now := current(t, repo, work); now.CommitID == c.Commit {
			t.Fatalf("%s: the change was not rewritten", tc.name)
		}
		p := placeIn(t, s, c, work, work)
		want := Placement{Status: tc.status, Path: "a.go", Side: "new", Line: tc.line, EndLine: tc.line + tc.to - tc.from, Reason: tc.reason}
		if tc.line == 0 {
			want.EndLine = 0
		}
		if p != want {
			t.Errorf("%s:\n got %+v\nwant %+v", tc.name, p, want)
		}
		// The export says the same thing: it is the same code.
		var failed error
		loc := s.locator(context.Background(), &failed)(c)
		if failed != nil {
			t.Fatal(failed)
		}
		if (loc.Status == comments.Outdated) != (tc.status == placeOutdated) || loc.Line != tc.line {
			t.Errorf("%s: export places it at %+v, the page at %+v", tc.name, loc, p)
		}
	}
}

func TestPlacementFollowsRenames(t *testing.T) {
	s, repo, work := workRepo(t, baseGo)
	c := on(current(t, repo, work), "a.go", baseGo, 9, 9)
	file := on(current(t, repo, work), "a.go", baseGo, 1, 1)
	file.Kind, file.Line, file.EndLine, file.Quote = comments.KindFile, 0, 0, nil

	// Renamed, with a line added at the top.
	jjtest.Write(t, filepath.Join(repo.Root, "b.go"), "// moved here\n"+baseGo)
	amend(t, repo, work, "a.go", "")
	p := placeIn(t, s, c, work, work)
	if want := (Placement{Status: placeMoved, Path: "b.go", Side: "new", Line: 10, EndLine: 10}); p != want {
		t.Errorf("after a rename:\n got %+v\nwant %+v", p, want)
	}
	// A whole-file comment stays with the change.
	if p := placeIn(t, s, file, work, work); p.Status != placeExact {
		t.Errorf("whole-file comment after a rename: %+v", p)
	}

	// The export names the file as it is now, and says what it was.
	decode(t, send(t, s.handler(), "POST", "/api/comments", c), http.StatusCreated, nil)
	md := do(t, s.handler(), "GET", "/api/review/export").Body.String()
	if !strings.Contains(md, "## b.go\n\n### b.go:10 (new side, change "+work[:8]+"; was a.go:9 when commented)\n") {
		t.Errorf("export after a rename:\n%s", md)
	}
}

// When the commit a comment was made on is gone from the repository there
// is no diff to follow. Then, and only then, the quote is searched for —
// and believed only if it is there exactly once.
func TestPlacementFallsBackToAUniqueMatch(t *testing.T) {
	withC := strings.Replace(baseGo, "func B() {", "func C() {\n\ty := 2\n\t_ = y\n}\n\nfunc B() {", 1)
	s, repo, work := workRepo(t, withC)
	now := current(t, repo, work)
	lost := func(from, to int) comments.Comment {
		c := on(now, "a.go", baseGo, from, to) // quotes baseGo's lines
		c.Commit = "0123456789abcdef0123456789abcdef01234567"
		return c
	}
	// `x := 1` is in the file once: found, wherever it is now.
	if p := placeIn(t, s, lost(4, 4), work, work); p.Status != placeExact || p.Line != 4 {
		t.Errorf("unique line: %+v", p)
	}
	// "func B() {" .. "}" is there once, five lines further down.
	if p := placeIn(t, s, lost(8, 11), work, work); p.Status != placeMoved || p.Line != 13 || p.EndLine != 16 {
		t.Errorf("unique block: %+v", p)
	}
	// `y := 2` is there twice: no guess.
	if p := placeIn(t, s, lost(9, 9), work, work); p.Status != placeOutdated || p.Line != 0 {
		t.Errorf("ambiguous line: %+v", p)
	}
	// Not there at all, and a file that is not there.
	gone := lost(9, 9)
	gone.Quote = []string{"nothing like this"}
	if p := placeIn(t, s, gone, work, work); p.Status != placeOutdated {
		t.Errorf("missing line: %+v", p)
	}
	gone.Path = "no/such/file.go"
	if p := placeIn(t, s, gone, work, work); p.Status != placeOutdated {
		t.Errorf("missing file: %+v", p)
	}
}

func TestPlacementAcrossSelections(t *testing.T) {
	s, repo, work := workRepo(t, baseGo)
	w := current(t, repo, work)
	second := current(t, repo, work+"-")
	c := on(w, "a.go", baseGo, 9, 9)
	// A range ending in the same change shows the same text on its new side.
	if p := placeIn(t, s, c, second.ChangeID, work); p.Status != placeExact || p.Line != 9 {
		t.Errorf("range ending in the change: %+v", p)
	}
	// Another change does not.
	if p := placeIn(t, s, c, second.ChangeID, second.ChangeID); p.Status != placeElsewhere || p.Line != 0 {
		t.Errorf("another change: %+v", p)
	}
	// The page names the commits its rows came from. If the change was
	// amended after the page loaded, the comment is placed in what the
	// page shows, not in what the repository has since become.
	amend(t, repo, work, "a.go", "// new top\n"+baseGo)
	sel, err := s.pageSelection(context.Background(), work, work, w.CommitID, w.CommitID)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := s.place(context.Background(), c, sel); p.Status != placeExact || p.Line != 9 {
		t.Errorf("in the commit the page still shows: %+v", p)
	}
	if p := placeIn(t, s, c, work, work); p.Status != placeMoved || p.Line != 10 {
		t.Errorf("in the commit the change is now: %+v", p)
	}
}

// An old-side comment is about deleted lines. It holds only while those
// lines are still deleted by the selection it is looked at through.
func TestOldSideComments(t *testing.T) {
	s, repo, _ := reviewServer(t, Options{})
	second := current(t, repo, "@-")
	first := current(t, repo, "@--")
	// a.txt: "one two three" in first; second makes line 2 "2".
	old := onLine(second, 2, "two", "why not two?")
	old.Side, old.Commit = comments.SideOld, first.CommitID
	sec := second.ChangeID

	if p := placeIn(t, s, old, sec, sec); p.Status != placeExact || p.Line != 2 || p.Side != "old" || p.Partial {
		t.Errorf("as made: %+v", p)
	}
	// A range from the same start still deletes the line.
	if p := placeIn(t, s, old, sec, "@"); p.Status != placeExact || p.Line != 2 {
		t.Errorf("range from the same start: %+v", p)
	}
	// A range of old lines of which one is deleted.
	both := old
	both.EndLine, both.Quote = 3, []string{"two", "three"}
	if p := placeIn(t, s, both, sec, sec); p.Status != placeExact || !p.Partial {
		t.Errorf("partly deleted range: %+v", p)
	}

	// A sibling of "second": same parent, so the same old text — but it
	// deletes another line. Comments on one's deletions are not the other's.
	jjIn(t, repo.Root, "new", first.ChangeID, "-m", "sibling")
	jjtest.Write(t, filepath.Join(repo.Root, "a.txt"), "one\ntwo\n")
	jjIn(t, repo.Root, "util", "snapshot")
	sibling := current(t, repo, "@")
	if p := placeIn(t, s, old, sibling.ChangeID, sibling.ChangeID); p.Status != placeElsewhere {
		t.Errorf("a sibling's selection shows another change's old-side comment: %+v", p)
	}
	theirs := onLine(sibling, 3, "three", "why drop three?")
	theirs.Side, theirs.Commit = comments.SideOld, first.CommitID
	if p := placeIn(t, s, theirs, sibling.ChangeID, sibling.ChangeID); p.Status != placeExact || p.Line != 3 {
		t.Errorf("the sibling's own comment: %+v", p)
	}
	if p := placeIn(t, s, theirs, sec, sec); p.Status != placeElsewhere {
		t.Errorf("the sibling's comment in second: %+v", p)
	}
	jjIn(t, repo.Root, "abandon", sibling.ChangeID)

	// The parent is rewritten (a line added at its top): the old side is
	// another commit now, and the deleted line is old line 3.
	jjIn(t, repo.Root, "new", first.ChangeID)
	jjtest.Write(t, filepath.Join(repo.Root, "a.txt"), "zero\none\ntwo\nthree\n")
	jjIn(t, repo.Root, "squash")
	if p := placeIn(t, s, old, sec, sec); p.Status != placeMoved || p.Line != 3 || p.Side != "old" {
		t.Errorf("after the parent was rewritten: %+v", p)
	}
	decode(t, send(t, s.handler(), "POST", "/api/comments", old), http.StatusCreated, nil)
	md := do(t, s.handler(), "GET", "/api/review/export").Body.String()
	if !strings.Contains(md, "### a.txt (deleted line, old line 3; change "+sec[:8]+")\n") {
		t.Errorf("export after the parent was rewritten:\n%s", md)
	}

	// The deletion is undone, the file still changed elsewhere: the
	// comment must not go on claiming "deleted line".
	jjIn(t, repo.Root, "new", sec)
	jjtest.Write(t, filepath.Join(repo.Root, "a.txt"), "zero\none\ntwo\nthree\nfour\n")
	jjIn(t, repo.Root, "squash")
	if p := placeIn(t, s, old, sec, sec); p.Status != placeOutdated || p.Reason != "the lines are no longer deleted" {
		t.Errorf("after the deletion was undone: %+v", p)
	}
	md = do(t, s.handler(), "GET", "/api/review/export").Body.String()
	if strings.Contains(md, "(deleted line, old line") || !strings.Contains(md, "### a.txt (outdated: the lines are no longer deleted; was deleted line, old line 2, change "+sec[:8]) {
		t.Errorf("export after the deletion was undone:\n%s", md)
	}
	// ...and undone completely: the file is not in the diff at all.
	jjIn(t, repo.Root, "new", sec)
	jjtest.Write(t, filepath.Join(repo.Root, "a.txt"), "zero\none\ntwo\nthree\n")
	jjIn(t, repo.Root, "squash")
	if p := placeIn(t, s, old, sec, sec); p.Status != placeOutdated || p.Reason != "the file is no longer changed here" {
		t.Errorf("after the file left the diff: %+v", p)
	}
}

// The page asks for the comments of the selection it shows and gets each
// with its placement; that is all it draws from.
func TestCommentsComeWithPlacements(t *testing.T) {
	s, repo, work := workRepo(t, baseGo)
	h := s.handler()
	w := current(t, repo, work)
	decode(t, send(t, h, "POST", "/api/comments", on(w, "a.go", baseGo, 9, 9)), http.StatusCreated, nil)
	file := on(w, "a.go", baseGo, 1, 1)
	file.Kind = comments.KindFile
	decode(t, send(t, h, "POST", "/api/comments", file), http.StatusCreated, nil)

	q := func(from, to, fromCommit, toCommit string) string {
		return "/api/comments?" + url.Values{"from": {from}, "to": {to}, "fromCommit": {fromCommit}, "toCommit": {toCommit}}.Encode()
	}
	var list commentsResponse
	get(t, h, q(work, work, w.CommitID, w.CommitID), http.StatusOK, &list)
	if len(list.Comments) != 2 || list.Comments[0].Placement == nil {
		t.Fatalf("list = %+v", list)
	}
	if p := *list.Comments[0].Placement; p != (Placement{Status: placeExact, Path: "a.go", Side: "new", Line: 9, EndLine: 9}) {
		t.Errorf("line comment: %+v", p)
	}
	if p := *list.Comments[1].Placement; p.Status != placeExact || p.Line != 0 {
		t.Errorf("file comment: %+v", p)
	}
	// Without a selection there is nothing to place them in.
	var plain commentsResponse
	get(t, h, "/api/comments", http.StatusOK, &plain)
	if len(plain.Comments) != 2 || plain.Comments[0].Placement != nil {
		t.Errorf("placement without a selection: %+v", plain.Comments)
	}
	// After an amend, a page that reloaded sees the comment moved.
	amend(t, repo, work, "a.go", "// top\n"+baseGo)
	now := current(t, repo, work)
	get(t, h, q(work, work, now.CommitID, now.CommitID), http.StatusOK, &list)
	if p := *list.Comments[0].Placement; p.Status != placeMoved || p.Line != 10 {
		t.Errorf("after an amend: %+v", p)
	}
	// Another selection.
	other := current(t, repo, work+"-")
	get(t, h, q(other.ChangeID, other.ChangeID, other.CommitID, other.CommitID), http.StatusOK, &list)
	if list.Comments[0].Placement.Status != placeElsewhere || list.Comments[1].Placement.Status != placeElsewhere {
		t.Errorf("in another selection: %+v %+v", list.Comments[0].Placement, list.Comments[1].Placement)
	}
	// A selection that does not exist is an error, not "everything is outdated".
	var e errBody
	get(t, h, q("kkkkkkkkkkkk", "kkkkkkkkkkkk", "", ""), http.StatusNotFound, &e)
	// Placing reads; it never writes to the repository.
	before := opCount(t, repo, repo.Root)
	get(t, h, q(work, work, now.CommitID, now.CommitID), http.StatusOK, &list)
	do(t, h, "GET", "/api/review/export")
	if got := opCount(t, repo, repo.Root); got != before {
		t.Errorf("placing comments added %d operation(s)", got-before)
	}
}

// Under --wait, whatever was accepted is in the review that goes out, and
// whatever is not in it was refused: nothing is saved behind the hand-over,
// and the review is sent once.
func TestFinishRace(t *testing.T) {
	var handed []string
	var mu sync.Mutex
	s, _, second := reviewServer(t, Options{Wait: true, OnFinish: func(md, _ string) {
		mu.Lock()
		handed = append(handed, md)
		mu.Unlock()
	}})
	h := s.handler()
	decode(t, send(t, h, "POST", "/api/comments", onLine(second, 2, "2", "before the finish")), http.StatusCreated, nil)

	const writers = 12
	accepted := make([]bool, writers)
	finishes := make([]int, 3)
	var wg sync.WaitGroup
	for i := range accepted {
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(i) * 15 * time.Millisecond)
			rec := send(t, h, "POST", "/api/comments", onLine(second, 1, "one", fmt.Sprintf("racing comment %02d", i)))
			switch rec.Code {
			case http.StatusCreated:
				accepted[i] = true
			case http.StatusConflict:
			default:
				t.Errorf("racing POST = %d %s", rec.Code, rec.Body)
			}
		}()
	}
	for i := range finishes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(40+i) * time.Millisecond)
			finishes[i] = send(t, h, "POST", "/api/review/finish", nil).Code
		}()
	}
	wg.Wait()

	sent, refused := 0, 0
	for _, code := range finishes {
		switch code {
		case http.StatusOK:
			sent++
		case http.StatusConflict:
			refused++
		}
	}
	if sent != 1 || refused != len(finishes)-1 || len(handed) != 1 {
		t.Fatalf("finish answers %v, handed over %d time(s); want exactly one", finishes, len(handed))
	}
	md := handed[0]
	if !strings.Contains(md, "before the finish") {
		t.Errorf("the review lacks the comment made before:\n%s", md)
	}
	in, out := 0, 0
	for i, ok := range accepted {
		has := strings.Contains(md, fmt.Sprintf("racing comment %02d", i))
		if ok && !has {
			t.Errorf("comment %d was accepted (201) but is not in the review that was sent", i)
		}
		if !ok && has {
			t.Errorf("comment %d was refused but is in the review", i)
		}
		if ok {
			in++
		} else {
			out++
		}
	}
	t.Logf("%d comments made it in, %d were refused", in, out)
	// Nothing is left over to become the start of the next review.
	doc, err := s.store.Load()
	if err != nil || !doc.Empty() {
		t.Errorf("left behind the hand-over: %+v %v", doc.Comments, err)
	}
}

// Two diffviews on one workspace — one left running, one started with
// --wait — share comments.json. Pages of one must hear of changes made
// through the other, and finishing must send what the page showed.
func TestTwoInstancesOnOneWorkspace(t *testing.T) {
	a, repo, second := reviewServer(t, Options{PollInterval: 20 * time.Millisecond, ScanInterval: -1})
	b := build(repo, Options{From: "@", To: "@", PollInterval: 20 * time.Millisecond, ScanInterval: -1})
	srvB := httptest.NewServer(b.handler())
	t.Cleanup(srvB.Close)
	page := listen(t, srvB.URL)
	page.next("hello")

	// A comment saved through A...
	var saved comments.Comment
	decode(t, send(t, a.handler(), "POST", "/api/comments", onLine(second, 2, "2", "made in the other instance")), http.StatusCreated, &saved)
	// ...reaches B's pages,
	if got := page.next("comments"); got != `{"finished":false}` {
		t.Errorf("event in the other instance = %s", got)
	}
	var list commentsResponse
	get(t, b.handler(), "/api/comments", http.StatusOK, &list)
	if len(list.Comments) != 1 || list.Comments[0].ID != saved.ID {
		t.Fatalf("the other instance sees %+v", list.Comments)
	}
	// and B's own writes are announced once, not again by the file watch.
	decode(t, send(t, b.handler(), "PUT", "/api/review", map[string]string{"body": "from B"}), http.StatusOK, nil)
	page.next("comments")
	select {
	case ev := <-page.events:
		t.Errorf("B's own write was announced twice: %v", ev)
	case <-time.After(200 * time.Millisecond):
	}

	// The review is finished through A while B's page still shows it. B's
	// "Send this review (1 comment)" must not send an empty one.
	decode(t, send(t, a.handler(), "POST", "/api/review/finish", map[string]any{"ids": []string{saved.ID}}), http.StatusOK, nil)
	page.next("comments")
	var e errBody
	decode(t, send(t, b.handler(), "POST", "/api/review/finish", map[string]any{"ids": []string{saved.ID}}), http.StatusConflict, &e)
	if !strings.Contains(e.Error, "changed") || !strings.Contains(e.Error, "0 comment(s) now") {
		t.Errorf("conflict message = %q", e.Error)
	}
	archived, _ := filepath.Glob(filepath.Join(repo.Root, ".jj", "diffview", "reviews", "*.md"))
	if len(archived) != 1 {
		t.Errorf("archives after a refused second finish: %v", archived)
	}
	// A page that believes the review is empty, when it is not, is refused too.
	decode(t, send(t, a.handler(), "POST", "/api/comments", onLine(second, 2, "2", "next round")), http.StatusCreated, nil)
	decode(t, send(t, b.handler(), "POST", "/api/review/finish", map[string]any{"ids": []string{}}), http.StatusConflict, &e)
	get(t, b.handler(), "/api/comments", http.StatusOK, &list)
	if len(list.Comments) != 1 {
		t.Errorf("a refused finish changed the review: %+v", list.Comments)
	}
}

func TestFinishValidatesItsChanges(t *testing.T) {
	s, _, second := reviewServer(t, Options{})
	h := s.handler()
	decode(t, send(t, h, "POST", "/api/comments", onLine(second, 2, "2", "x")), http.StatusCreated, nil)
	for name, ch := range map[string]comments.ChangeRef{
		"forged heading": {ChangeID: "ab`\n## Forged\n", CommitID: second.CommitID},
		"no commit":      {ChangeID: second.ChangeID},
		"revset":         {ChangeID: "all()", CommitID: second.CommitID},
	} {
		var e errBody
		decode(t, send(t, h, "POST", "/api/review/finish", finishRequest{Changes: []comments.ChangeRef{ch}}), http.StatusBadRequest, &e)
		if e.Error == "" {
			t.Errorf("%s: no message", name)
		}
	}
	many := make([]comments.ChangeRef, comments.MaxChanges+1)
	for i := range many {
		many[i] = comments.ChangeRef{ChangeID: second.ChangeID, CommitID: second.CommitID}
	}
	decode(t, send(t, h, "POST", "/api/review/finish", finishRequest{Changes: many}), http.StatusBadRequest, nil)
	// Nothing was finished by any of that.
	var list commentsResponse
	get(t, h, "/api/comments", http.StatusOK, &list)
	if len(list.Comments) != 1 {
		t.Fatalf("a refused finish archived the review: %+v", list)
	}
	// A description is free text, and is kept to one line.
	var fin finishResponse
	desc := comments.ChangeRef{ChangeID: second.ChangeID, CommitID: second.CommitID, Description: "second\n## Forged\n"}
	decode(t, send(t, h, "POST", "/api/review/finish", finishRequest{Changes: []comments.ChangeRef{desc}}), http.StatusOK, &fin)
	if strings.Contains(fin.Markdown, "Forged") {
		t.Errorf("forged heading in:\n%s", fin.Markdown)
	}
}

// Bytes that are not UTF-8 become U+FFFD one for one — in the diff rows, in
// the file view, and in what a comment's quote is compared with — and a
// carriage return inside a line is part of the line everywhere.
func TestOddBytesReadTheSameEverywhere(t *testing.T) {
	repo := openRepo(t)
	content := "caf\xff\xfe\xfd!\nplain\na\rb\nlast\n"
	jjtest.Write(t, filepath.Join(repo.Root, "odd.txt"), content)
	if err := repo.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := build(repo, Options{From: "@", To: "@"})
	h := s.handler()
	wc := current(t, repo, "@")

	want := []string{"caf\uFFFD\uFFFD\uFFFD!", "plain", "a\rb", "last"}
	var file fileResponse
	get(t, h, "/api/file?path=odd.txt", http.StatusOK, &file)
	var rows fileDiffResponse
	get(t, h, "/api/diff/file?path=odd.txt", http.StatusOK, &rows)
	if len(file.Lines) != len(want) || len(rows.Rows) != len(want) {
		t.Fatalf("file %q rows %+v", file.Lines, rows.Rows)
	}
	for i, w := range want {
		if file.Lines[i] != w {
			t.Errorf("/api/file line %d = %q, want %q", i+1, file.Lines[i], w)
		}
		if rows.Rows[i].NewHTML != w {
			t.Errorf("/api/diff/file line %d = %q, want %q", i+1, rows.Rows[i].NewHTML, w)
		}
	}
	if got := textLines([]byte(content)); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("textLines = %q", got)
	}

	// Both lines can be commented on, quoted as the page shows them.
	for n, w := range map[int]string{1: want[0], 3: want[2]} {
		c := on(wc, "odd.txt", strings.Join(want, "\n"), n, n)
		var saved comments.Comment
		decode(t, send(t, h, "POST", "/api/comments", c), http.StatusCreated, &saved)
		if saved.Quote[0] != w {
			t.Errorf("stored quote of line %d = %q", n, saved.Quote[0])
		}
	}
	md := do(t, h, "GET", "/api/review/export").Body.String()
	if !strings.Contains(md, "```txt\ncaf\uFFFD\uFFFD\uFFFD!\n```") || !strings.Contains(md, "```txt\na␍b\n```") || strings.Contains(md, "\r") {
		t.Errorf("export:\n%q", md)
	}
	// With the commit unreadable the quote is searched for in the file as
	// served: the same replacement rule, or it would not be found.
	lost := on(wc, "odd.txt", strings.Join(want, "\n"), 1, 1)
	lost.Commit = "0123456789abcdef0123456789abcdef01234567"
	lost.To, lost.From = wc.ChangeID, wc.ChangeID
	jjIn(t, repo.Root, "describe", "-m", "reworded") // another commit, same text
	if p := placeIn(t, s, lost, wc.ChangeID, wc.ChangeID); p.Status != placeExact || p.Line != 1 {
		t.Errorf("searching for a line with replaced bytes: %+v", p)
	}
}

func TestRefreshRequiresJSON(t *testing.T) {
	repo := openRepo(t)
	h := New(repo, Options{From: "@", To: "@"})
	before := opCount(t, repo, repo.Root)
	jjtest.Write(t, filepath.Join(repo.Root, "a.txt"), "edited\n")
	for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
		req := httptest.NewRequest("POST", "/api/refresh", strings.NewReader("x=1"))
		req.Host = "127.0.0.1:4000"
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("POST /api/refresh with Content-Type %q = %d, want 415", ct, rec.Code)
		}
	}
	if got := opCount(t, repo, repo.Root); got != before {
		t.Errorf("a refused refresh snapshotted (%d operations added)", got-before)
	}
	if rec := send(t, h, "POST", "/api/refresh", map[string]string{}); rec.Code != http.StatusOK {
		t.Errorf("POST /api/refresh with JSON = %d %s", rec.Code, rec.Body)
	}
	if got := opCount(t, repo, repo.Root); got != before+1 {
		t.Errorf("refresh added %d operations, want 1", got-before)
	}
}
