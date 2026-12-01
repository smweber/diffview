package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smweber/diffview/internal/comments"
	"github.com/smweber/diffview/internal/jj"
	"github.com/smweber/diffview/internal/jjtest"
)

// send makes a request with a JSON body (nil: no body) and the given
// headers on top of Content-Type: application/json.
func send(t *testing.T, h http.Handler, method, target string, body any, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if s, ok := body.(string); ok {
		data = []byte(s)
	} else if body != nil {
		data, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, target, bytes.NewReader(data))
	req.Host = "127.0.0.1:4000"
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i+1] == "" {
			req.Header.Del(headers[i])
		} else {
			req.Header.Set(headers[i], headers[i+1])
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder, status int, v any) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
	if v == nil {
		return
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
}

// reviewServer serves the jjtest repo (first -> second -> @) and returns
// what a page would know about the change "second" when commenting on it.
func reviewServer(t *testing.T, opts Options) (s *Server, repo *jj.Repo, second jj.Change) {
	t.Helper()
	repo = openRepo(t)
	changes, err := repo.Log(context.Background(), "@-", 0)
	if err != nil || len(changes) != 1 {
		t.Fatalf("log @-: %v %v", changes, err)
	}
	second = changes[0]
	opts.From, opts.To = second.ChangeID, second.ChangeID
	return build(repo, opts), repo, second
}

// onLine is a comment on line n of a.txt in "second" (new side: "one", "2",
// "three"), as the page would post it.
func onLine(second jj.Change, n int, quote, body string) comments.Comment {
	return comments.Comment{
		Kind: comments.KindLine, From: second.ChangeID, To: second.ChangeID,
		Changes: []comments.ChangeRef{{ChangeID: second.ChangeID, CommitID: second.CommitID, Description: second.Description}},
		Commit:  second.CommitID, Path: "a.txt", Side: comments.SideNew, Line: n, EndLine: n,
		Sig: "sig", Quote: []string{quote}, Body: body,
	}
}

func TestCommentsOverHTTP(t *testing.T) {
	s, repo, second := reviewServer(t, Options{})
	h := s.handler()

	var list commentsResponse
	get(t, h, "/api/comments", http.StatusOK, &list)
	if list.Comments == nil || len(list.Comments) != 0 || list.Review.Wait || list.Review.Finished {
		t.Fatalf("empty review = %+v", list)
	}

	in := onLine(second, 2, "2", "why 2?")
	in.ID = "mine"
	var a comments.Comment
	decode(t, send(t, h, "POST", "/api/comments", in), http.StatusCreated, &a)
	if a.ID == "" || a.ID == "mine" || a.Created == "" || a.Body != "why 2?" || a.Path != "a.txt" {
		t.Errorf("created = %+v", a)
	}
	file := onLine(second, 1, "x", "about the file")
	file.Kind, file.Path = comments.KindFile, "sub/b.txt"
	var b comments.Comment
	decode(t, send(t, h, "POST", "/api/comments", file), http.StatusCreated, &b)

	var edited comments.Comment
	decode(t, send(t, h, "PUT", "/api/comments/"+a.ID, map[string]string{"body": "why 2, not two?"}), http.StatusOK, &edited)
	if edited.Body != "why 2, not two?" || edited.Line != 2 || edited.ID != a.ID {
		t.Errorf("edited = %+v", edited)
	}
	var e errBody
	decode(t, send(t, h, "PUT", "/api/comments/nope", map[string]string{"body": "x"}), http.StatusNotFound, &e)
	decode(t, send(t, h, "PUT", "/api/comments/"+a.ID, map[string]string{"body": "  "}), http.StatusBadRequest, &e)
	decode(t, send(t, h, "DELETE", "/api/comments/nope", nil), http.StatusNotFound, &e)

	get(t, h, "/api/comments", http.StatusOK, &list)
	if len(list.Comments) != 2 || list.Comments[0].Body != "why 2, not two?" || list.Review.Count != 2 {
		t.Errorf("list = %+v", list)
	}
	get(t, h, "/api/comments?path=sub/b.txt", http.StatusOK, &list)
	if len(list.Comments) != 1 || list.Comments[0].ID != b.ID {
		t.Errorf("filtered by path = %+v", list.Comments)
	}
	get(t, h, "/api/comments?change="+second.ChangeID, http.StatusOK, &list)
	if len(list.Comments) != 2 {
		t.Errorf("filtered by change = %+v", list.Comments)
	}
	get(t, h, "/api/comments?change=zzzz", http.StatusOK, &list)
	if len(list.Comments) != 0 {
		t.Errorf("filtered by another change = %+v", list.Comments)
	}

	var rev reviewInfo
	decode(t, send(t, h, "PUT", "/api/review", map[string]string{"body": "Overall: fine."}), http.StatusOK, &rev)
	get(t, h, "/api/review", http.StatusOK, &rev)
	if rev.Body != "Overall: fine." || rev.Count != 2 || rev.Updated == "" {
		t.Errorf("review = %+v", rev)
	}

	rec := do(t, h, "GET", "/api/review/export")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/markdown") {
		t.Fatalf("export = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	md := rec.Body.String()
	for _, want := range []string{
		"# Code review\n", "Reviewed: `" + second.ChangeID[:8] + "` \"second\"\n", "## Overall comment\n\n> Overall: fine.\n", comments.Convention,
		"### a.txt:2 (new side, change " + second.ChangeID[:8] + ")\n\n```txt\n2\n```\n\n> why 2, not two?\n",
		"### sub/b.txt (whole file, change ",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("export lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "Outdated") {
		t.Errorf("nothing was rewritten, yet:\n%s", md)
	}

	decode(t, send(t, h, "DELETE", "/api/comments/"+a.ID, nil), http.StatusOK, nil)
	// Undo: the same comment, in the same place.
	var back comments.Comment
	decode(t, send(t, h, "POST", "/api/comments/"+a.ID+"/restore", nil), http.StatusOK, &back)
	var restored commentsResponse
	get(t, h, "/api/comments", http.StatusOK, &restored)
	if back.ID != a.ID || back.Created != a.Created || len(restored.Comments) != 2 || restored.Comments[0].ID != a.ID {
		t.Errorf("restore = %+v, list %+v", back, restored.Comments)
	}
	decode(t, send(t, h, "POST", "/api/comments/"+a.ID+"/restore", nil), http.StatusNotFound, &e)
	if rec := send(t, h, "POST", "/api/comments/"+a.ID+"/restore", nil, "Content-Type", "text/plain"); rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("restore without JSON = %d", rec.Code)
	}
	decode(t, send(t, h, "DELETE", "/api/comments/"+a.ID, nil), http.StatusOK, nil)
	list = commentsResponse{}
	get(t, h, "/api/comments", http.StatusOK, &list)
	if len(list.Comments) != 1 || list.Comments[0].ID != b.ID {
		t.Errorf("after delete = %+v", list.Comments)
	}

	// The file is where the design says, inside this workspace's .jj.
	data, err := os.ReadFile(filepath.Join(repo.Root, ".jj", "diffview", "comments.json"))
	if err != nil || !strings.Contains(string(data), "about the file") {
		t.Errorf("comments.json: %v\n%s", err, data)
	}
	// ...and a server started later on the same repo has the review.
	get(t, New(repo, Options{From: "@", To: "@"}), "/api/comments", http.StatusOK, &list)
	if len(list.Comments) != 1 || list.Review.Body != "Overall: fine." {
		t.Errorf("after a restart = %+v", list)
	}
}

func TestCommentValidationOverHTTP(t *testing.T) {
	s, _, second := reviewServer(t, Options{})
	h := s.handler()
	for name, change := range map[string]func(*comments.Comment){
		"path escapes": func(c *comments.Comment) { c.Path = "../outside" },
		"absolute":     func(c *comments.Comment) { c.Path = "/etc/passwd" },
		"side":         func(c *comments.Comment) { c.Side = "both" },
		"line":         func(c *comments.Comment) { c.Line = 0 },
		"range":        func(c *comments.Comment) { c.EndLine = 1 },
		"empty":        func(c *comments.Comment) { c.Body = "" },
		"too long":     func(c *comments.Comment) { c.Body = strings.Repeat("x", comments.MaxBody+1) },
		"revset":       func(c *comments.Comment) { c.To = "all()" },
	} {
		c := onLine(second, 2, "2", "body")
		change(&c)
		var e errBody
		decode(t, send(t, h, "POST", "/api/comments", c), http.StatusBadRequest, &e)
		if e.Error == "" {
			t.Errorf("%s: no error message", name)
		}
	}
	var e errBody
	decode(t, send(t, h, "POST", "/api/comments", `{"kind": "line", `), http.StatusBadRequest, &e)
	decode(t, send(t, h, "POST", "/api/comments", `[1, 2]`), http.StatusBadRequest, &e)
	decode(t, send(t, h, "PUT", "/api/review", map[string]string{"body": strings.Repeat("y", comments.MaxBody+1)}), http.StatusBadRequest, &e)

	// A body over the request limit is refused before it is parsed.
	huge := onLine(second, 2, "2", strings.Repeat("z", maxBody+10))
	decode(t, send(t, h, "POST", "/api/comments", huge), http.StatusRequestEntityTooLarge, &e)

	var list commentsResponse
	get(t, h, "/api/comments", http.StatusOK, &list)
	if len(list.Comments) != 0 || list.Review.Body != "" {
		t.Errorf("rejected requests left something behind: %+v", list)
	}
}

// A form on another site can make a browser POST here, but only with one of
// three content types. None of them may reach a mutating route.
func TestMutatingRoutesRequireJSONAndTheGuard(t *testing.T) {
	s, _, second := reviewServer(t, Options{})
	h := s.handler()
	var kept comments.Comment
	decode(t, send(t, h, "POST", "/api/comments", onLine(second, 2, "2", "keep me")), http.StatusCreated, &kept)
	body := onLine(second, 1, "one", "forged")

	routes := []struct{ method, target string }{
		{"POST", "/api/comments"}, {"PUT", "/api/comments/" + kept.ID}, {"DELETE", "/api/comments/" + kept.ID},
		{"PUT", "/api/review"}, {"POST", "/api/review/finish"}, {"POST", "/api/review/discard"},
	}
	for _, r := range routes {
		for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", "application/jsonx", "garbage/;;"} {
			if rec := send(t, h, r.method, r.target, body, "Content-Type", ct); rec.Code != http.StatusUnsupportedMediaType {
				t.Errorf("%s %s with Content-Type %q = %d, want 415", r.method, r.target, ct, rec.Code)
			}
		}
		for _, hdr := range [][2]string{{"Sec-Fetch-Site", "cross-site"}, {"Sec-Fetch-Site", "same-site"}, {"Origin", "https://evil.example"}, {"Host", "evil.example"}} {
			req := httptest.NewRequest(r.method, r.target, strings.NewReader(`{"body":"forged"}`))
			req.Host = "127.0.0.1:4000"
			req.Header.Set("Content-Type", "application/json")
			if hdr[0] == "Host" {
				req.Host = hdr[1]
			} else {
				req.Header.Set(hdr[0], hdr[1])
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s %s with %s: %s = %d, want 403", r.method, r.target, hdr[0], hdr[1], rec.Code)
			}
		}
	}
	// Reading is guarded the same way.
	for _, target := range []string{"/api/comments", "/api/review", "/api/review/export"} {
		req := httptest.NewRequest("GET", target, nil)
		req.Host = "127.0.0.1:4000"
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("cross-site GET %s = %d", target, rec.Code)
		}
	}
	var list commentsResponse
	get(t, h, "/api/comments", http.StatusOK, &list)
	if len(list.Comments) != 1 || list.Comments[0].Body != "keep me" || list.Review.Body != "" {
		t.Errorf("a refused request changed the review: %+v", list)
	}
	// "application/json; charset=utf-8" is still JSON.
	if rec := send(t, h, "PUT", "/api/review", map[string]string{"body": "ok"}, "Content-Type", "application/json; charset=utf-8"); rec.Code != http.StatusOK {
		t.Errorf("JSON with a charset = %d", rec.Code)
	}
}

func TestCommentsAreAnnouncedOnTheEventStream(t *testing.T) {
	s, _, second := reviewServer(t, Options{PollInterval: 20 * time.Millisecond, ScanInterval: -1})
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	c := listen(t, srv.URL)
	c.next("hello")
	var a comments.Comment
	decode(t, send(t, s.handler(), "POST", "/api/comments", onLine(second, 2, "2", "x")), http.StatusCreated, &a)
	if got := c.next("comments"); got != `{"finished":false}` {
		t.Errorf("comments event = %s", got)
	}
	send(t, s.handler(), "PUT", "/api/comments/"+a.ID, map[string]string{"body": "y"})
	c.next("comments")
	send(t, s.handler(), "PUT", "/api/review", map[string]string{"body": "z"})
	c.next("comments")
	send(t, s.handler(), "DELETE", "/api/comments/"+a.ID, nil)
	c.next("comments")
	// A refused request announces nothing: the next event is the discard's.
	send(t, s.handler(), "POST", "/api/comments", onLine(second, 0, "2", "x"))
	send(t, s.handler(), "POST", "/api/review/discard", nil)
	c.next("comments")
	select {
	case ev := <-c.events:
		t.Errorf("unexpected event %v", ev)
	case <-time.After(150 * time.Millisecond):
	}
}

// The exporter says where each comment's code is today. Rewrite the change
// under a comment in the ways an agent does and watch the comment follow.
func TestExportFollowsRewrites(t *testing.T) {
	s, repo, second := reviewServer(t, Options{})
	h := s.handler()
	export := func() string {
		t.Helper()
		rec := do(t, h, "GET", "/api/review/export")
		if rec.Code != http.StatusOK {
			t.Fatalf("export = %d %s", rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	id := second.ChangeID[:8]
	decode(t, send(t, h, "POST", "/api/comments", onLine(second, 2, "2", "why 2?")), http.StatusCreated, nil)
	// On the old side: line 2 of a.txt was "two" before this change. The
	// old side's commit is the change's parent.
	old := onLine(second, 2, "two", "why not two?")
	old.Side, old.Commit = comments.SideOld, second.Parents[0]
	decode(t, send(t, h, "POST", "/api/comments", old), http.StatusCreated, nil)

	md := export()
	if !strings.Contains(md, "### a.txt:2 (new side, change "+id+")\n") || !strings.Contains(md, "### a.txt (deleted line, old line 2; change "+id+")\n") {
		t.Fatalf("before any rewrite:\n%s", md)
	}

	// Exporting asks jj where things are; it must not write to the repo.
	before := opCount(t, repo, repo.Root)
	export()
	if got := opCount(t, repo, repo.Root); got != before {
		t.Errorf("export added %d operation(s)", got-before)
	}

	// Reworded only: another commit, the same text on the same line.
	jjIn(t, repo.Root, "describe", "-r", second.ChangeID, "-m", "second, reworded")
	if md = export(); !strings.Contains(md, "### a.txt:2 (new side, change "+id+")\n") || strings.Contains(md, "Outdated") {
		t.Errorf("after a reword:\n%s", md)
	}

	// Amended so that the line moved down by two.
	jjtest.Write(t, filepath.Join(repo.Root, "a.txt"), "zero\nhalf\none\n2\nthree\n")
	jjIn(t, repo.Root, "squash", "--into", second.ChangeID, "a.txt")
	md = export()
	if !strings.Contains(md, "### a.txt:4 (new side, change "+id+"; was line 2 when commented)\n\n```txt\n2\n```\n\n> why 2?\n") {
		t.Errorf("after the line moved:\n%s", md)
	}
	if strings.Contains(md, "Outdated") || !strings.Contains(md, "### a.txt (deleted line, old line 2; change "+id+")\n") {
		t.Errorf("the old side did not change, yet:\n%s", md)
	}

	// Amended so that the line is gone.
	jjtest.Write(t, filepath.Join(repo.Root, "a.txt"), "zero\nhalf\none\nTWO\nthree\n")
	jjIn(t, repo.Root, "squash", "--into", second.ChangeID, "a.txt")
	md = export()
	_, outdated, found := strings.Cut(md, "## Outdated comments")
	if !found || !strings.Contains(outdated, "### a.txt (outdated: the code has changed; was line 2 of the new side, change "+id+", commit "+second.CommitID[:8]+")\n\n```txt\n2\n```\n\n> why 2?\n") {
		t.Errorf("after the line was rewritten:\n%s", md)
	}
	if strings.Contains(outdated, "why not two?") {
		t.Errorf("the old-side comment is still good:\n%s", md)
	}

	// Abandoned: nothing left to hang a comment on.
	jjIn(t, repo.Root, "abandon", second.ChangeID)
	md = export()
	if n := strings.Count(md, "outdated: the change no longer exists"); n != 2 {
		t.Errorf("after abandoning, %d comments say the change is gone:\n%s", n, md)
	}
}

func TestFinishWithoutWaitArchivesAndCarriesOn(t *testing.T) {
	called := false
	s, repo, second := reviewServer(t, Options{OnFinish: func(string, string) { called = true }})
	h := s.handler()
	decode(t, send(t, h, "POST", "/api/comments", onLine(second, 2, "2", "why 2?")), http.StatusCreated, nil)
	before := opCount(t, repo, repo.Root)

	var fin finishResponse
	decode(t, send(t, h, "POST", "/api/review/finish", nil), http.StatusOK, &fin)
	if fin.Wait || !strings.Contains(fin.Markdown, "why 2?") || called {
		t.Errorf("finish = %+v, hand-over called = %v", fin, called)
	}
	if !strings.HasPrefix(fin.Archive, filepath.Join(repo.Root, ".jj", "diffview", "reviews")) {
		t.Errorf("archive = %q", fin.Archive)
	}
	if md, err := os.ReadFile(strings.TrimSuffix(fin.Archive, ".json") + ".md"); err != nil || string(md) != fin.Markdown {
		t.Errorf("archived markdown: %v", err)
	}
	var list commentsResponse
	get(t, h, "/api/comments", http.StatusOK, &list)
	if len(list.Comments) != 0 || list.Review.Finished {
		t.Errorf("after finish = %+v", list)
	}
	// The next review can start at once, and finishing nothing says so.
	decode(t, send(t, h, "POST", "/api/comments", onLine(second, 1, "one", "next round")), http.StatusCreated, nil)
	var discarded map[string]string
	decode(t, send(t, h, "POST", "/api/review/discard", nil), http.StatusOK, &discarded)
	if discarded["archive"] == "" || discarded["archive"] == fin.Archive {
		t.Errorf("discard archive = %q", discarded["archive"])
	}
	decode(t, send(t, h, "POST", "/api/review/finish", finishRequest{Changes: []comments.ChangeRef{{ChangeID: second.ChangeID, CommitID: second.CommitID, Description: "second"}}}), http.StatusOK, &fin)
	if want := "# Code review\n\nReviewed: `" + second.ChangeID[:8] + "` \"second\"\n\n" + comments.NoComments + "\n"; fin.Markdown != want || fin.Archive != "" {
		t.Errorf("finishing an empty review = %+v", fin)
	}
	// None of it went through jj.
	if got := opCount(t, repo, repo.Root); got != before {
		t.Errorf("finishing and discarding added %d operation(s)", got-before)
	}
}

func TestFinishWithWaitHandsTheReviewOverOnce(t *testing.T) {
	var handed atomic.Value
	var calls atomic.Int32
	s, _, second := reviewServer(t, Options{Wait: true, PollInterval: 20 * time.Millisecond, ScanInterval: -1, OnFinish: func(md, archive string) {
		calls.Add(1)
		handed.Store(md)
		if !strings.HasSuffix(archive, ".json") {
			t.Errorf("archive handed over = %q", archive)
		}
	}})
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	c := listen(t, srv.URL)
	c.next("hello")
	h := s.handler()

	var rev reviewInfo
	get(t, h, "/api/review", http.StatusOK, &rev)
	if !rev.Wait || rev.Finished {
		t.Fatalf("review = %+v", rev)
	}
	decode(t, send(t, h, "POST", "/api/comments", onLine(second, 2, "2", "why 2?")), http.StatusCreated, nil)
	c.next("comments")

	var fin finishResponse
	decode(t, send(t, h, "POST", "/api/review/finish", nil), http.StatusOK, &fin)
	if !fin.Wait || handed.Load() != fin.Markdown || !strings.Contains(fin.Markdown, "why 2?") {
		t.Errorf("finish = %+v, handed over %v", fin, handed.Load())
	}
	// Open pages are told, and their streams end so the process can exit.
	if got := c.next("comments"); got != `{"finished":true}` {
		t.Errorf("event = %s", got)
	}
	select {
	case ev, ok := <-c.events:
		if ok {
			t.Errorf("event after the review was sent: %v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Error("the event stream stayed open after the review was sent")
	}
	// Nothing can be added behind the review, and it is handed over once.
	for _, r := range []struct {
		method, target string
		body           any
	}{
		{"POST", "/api/comments", onLine(second, 1, "one", "too late")}, {"PUT", "/api/review", map[string]string{"body": "late"}},
		{"POST", "/api/review/finish", nil}, {"POST", "/api/review/discard", nil},
	} {
		rec := send(t, h, r.method, r.target, r.body)
		// The answer itself says the review is gone, for a page that was
		// not listening when it was sent.
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"finished":true`) {
			t.Errorf("%s %s after finish = %d %s, want 409 with finished", r.method, r.target, rec.Code, rec.Body)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("handed over %d times", calls.Load())
	}
	get(t, h, "/api/review", http.StatusOK, &rev)
	if !rev.Finished {
		t.Errorf("review after finish = %+v", rev)
	}
}

func TestCorruptCommentsFileIsReported(t *testing.T) {
	s, repo, second := reviewServer(t, Options{})
	h := s.handler()
	dir := filepath.Join(repo.Root, ".jj", "diffview")
	jjtest.Write(t, filepath.Join(dir, "comments.json"), "{ this is not json")
	var list commentsResponse
	get(t, h, "/api/comments", http.StatusOK, &list)
	if len(list.Comments) != 0 || !strings.Contains(list.Review.Warning, "comments.json.bak") {
		t.Errorf("corrupt file: %+v", list)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "comments.json.bak")); err != nil || string(data) != "{ this is not json" {
		t.Errorf("backup: %q %v", data, err)
	}
	decode(t, send(t, h, "POST", "/api/comments", onLine(second, 2, "2", "works again")), http.StatusCreated, nil)
}

func TestCommentRoutesWithoutARepository(t *testing.T) {
	h := New(nil, Options{})
	if rec := do(t, h, "GET", "/api/comments"); rec.Code != http.StatusInternalServerError {
		t.Errorf("GET /api/comments without a repo = %d", rec.Code)
	}
}
