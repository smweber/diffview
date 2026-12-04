package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smweber/diffview/internal/jjtest"
	"github.com/smweber/diffview/internal/lsp"
)

// sseClient reads the event stream of a real listener.
type sseClient struct {
	t      *testing.T
	events chan [2]string // event name, data
	cancel context.CancelFunc
}

func listen(t *testing.T, url string) *sseClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", url+"/api/events", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("GET /api/events = %d %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	c := &sseClient{t: t, events: make(chan [2]string, 16), cancel: cancel}
	go func() {
		defer res.Body.Close()
		defer close(c.events)
		sc := bufio.NewScanner(res.Body)
		var name string
		for sc.Scan() {
			line := sc.Text()
			if v, ok := strings.CutPrefix(line, "event: "); ok {
				name = v
			} else if v, ok := strings.CutPrefix(line, "data: "); ok {
				c.events <- [2]string{name, v}
			}
		}
	}()
	return c
}

func (c *sseClient) next(want string) string {
	c.t.Helper()
	select {
	case ev, ok := <-c.events:
		if !ok {
			c.t.Fatalf("stream closed while waiting for %q", want)
		}
		if ev[0] != want {
			c.t.Fatalf("event %q (%s), want %q", ev[0], ev[1], want)
		}
		return ev[1]
	case <-time.After(10 * time.Second):
		c.t.Fatalf("no %q event within 10s", want)
	}
	return ""
}

func opCount(t *testing.T, repo interface {
	OpID(context.Context) (string, error)
}, dir string) int {
	t.Helper()
	out := jjIn(t, dir, "op", "log", "--ignore-working-copy", "--no-graph", "-T", `id.short() ++ "\n"`)
	return len(strings.Fields(out))
}

// The watcher must never write: an edit on disk is noticed by stat'ing the
// tracked files, not by snapshotting (which collides with jj commands the
// user or an agent has running).
func TestEventsReportRepoChanges(t *testing.T) {
	repo := openRepo(t)
	s := build(repo, Options{From: "@", To: "@", PollInterval: 30 * time.Millisecond, ScanInterval: 60 * time.Millisecond})
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close) // runs after the listener below is cancelled

	c := listen(t, srv.URL)
	op, _ := repo.OpID(context.Background())
	ops := opCount(t, repo, repo.Root)
	var hello repoState
	json.Unmarshal([]byte(c.next("hello")), &hello)
	if hello.OpID != op || hello.WC == "" {
		t.Errorf("hello = %+v, want op %s and a fingerprint", hello, op)
	}
	// Nothing changed: no events, no operations.
	select {
	case ev := <-c.events:
		t.Fatalf("event with nothing changed: %v", ev)
	case <-time.After(500 * time.Millisecond):
	}

	// An edit to a tracked file: an event with a new fingerprint, the same
	// operation id, and nothing added to the op log.
	jjtest.Write(t, filepath.Join(repo.Root, "a.txt"), "edited on disk by an agent\n")
	var edited repoState
	json.Unmarshal([]byte(c.next("change")), &edited)
	if edited.OpID != op || edited.WC == hello.WC || edited.WC == "" {
		t.Errorf("after edit: %+v, hello was %+v", edited, hello)
	}
	// The same pending edit is reported once, not on every scan.
	select {
	case ev := <-c.events:
		t.Fatalf("repeated event for the same edit: %v", ev)
	case <-time.After(400 * time.Millisecond):
	}
	if now, _ := repo.OpID(context.Background()); now != op || opCount(t, repo, repo.Root) != ops {
		t.Errorf("watching wrote to the repo: op %s -> %s, %d -> %d operations", op, now, ops, opCount(t, repo, repo.Root))
	}
	// A deleted tracked file is an edit too.
	if err := os.Remove(filepath.Join(repo.Root, "sp ace.txt")); err != nil {
		t.Fatal(err)
	}
	var removed repoState
	json.Unmarshal([]byte(c.next("change")), &removed)
	if removed.WC == edited.WC || removed.OpID != op {
		t.Errorf("after delete: %+v", removed)
	}

	// Reload is what snapshots; its answer is the state the stream settles on.
	var refreshed repoState
	rec := do(t, s.handler(), "POST", "/api/refresh")
	if err := json.Unmarshal(rec.Body.Bytes(), &refreshed); err != nil || refreshed.OpID == op || refreshed.WC == "" {
		t.Fatalf("refresh = %s (%v)", rec.Body, err)
	}
	var after repoState
	json.Unmarshal([]byte(c.next("change")), &after)
	if after != refreshed {
		t.Errorf("stream says %+v after a refresh that returned %+v", after, refreshed)
	}

	// A jj command is an operation.
	jjIn(t, repo.Root, "describe", "-m", "described")
	var described repoState
	json.Unmarshal([]byte(c.next("change")), &described)
	if op2, _ := repo.OpID(context.Background()); described.OpID != op2 || op2 == refreshed.OpID {
		t.Errorf("change = %+v, want op %s", described, op2)
	}

	// The loop stops once nobody listens.
	c.cancel()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.watch.mu.Lock()
		running, subs := s.watch.running, len(s.watch.subs)
		s.watch.mu.Unlock()
		if !running && subs == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("watcher still running=%v with %d subscribers", running, subs)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestEventsWithScanOff(t *testing.T) {
	repo := openRepo(t)
	srv := httptest.NewServer(New(repo, Options{From: "@", To: "@", PollInterval: 30 * time.Millisecond, ScanInterval: -1}))
	t.Cleanup(srv.Close) // runs after the listener below is cancelled
	c := listen(t, srv.URL)
	if hello := c.next("hello"); !strings.Contains(hello, `"wc":""`) {
		t.Errorf("hello with scanning off = %s", hello)
	}
	jjtest.Write(t, filepath.Join(repo.Root, "a.txt"), "x\n")
	select {
	case ev := <-c.events:
		t.Fatalf("event although scanning is off: %v", ev)
	case <-time.After(400 * time.Millisecond):
	}
	jjIn(t, repo.Root, "describe", "-m", "x")
	c.next("change")
}

// Browsers send Sec-Fetch-Site; a request another site caused (an <img>, a
// <script>, a link) must not reach the API even though it has no Origin.
func TestCrossSiteRequestsAreRejected(t *testing.T) {
	h := testHandler(t)
	for site, want := range map[string]int{
		"": http.StatusOK, "same-origin": http.StatusOK, "none": http.StatusOK,
		"cross-site": http.StatusForbidden, "same-site": http.StatusForbidden, "bogus": http.StatusForbidden,
	} {
		for _, target := range []string{"/api/tree", "/api/log", "/api/diff"} {
			req := httptest.NewRequest("GET", target, nil)
			req.Host = "127.0.0.1:4000"
			if site != "" {
				req.Header.Set("Sec-Fetch-Site", site)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != want {
				t.Errorf("Sec-Fetch-Site %q on %s = %d, want %d", site, target, rec.Code, want)
			}
		}
	}
	for _, target := range []string{"/api/events", "/api/refresh"} {
		req := httptest.NewRequest("GET", target, nil)
		if target == "/api/refresh" {
			req.Method = "POST"
		}
		req.Host = "127.0.0.1:4000"
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Sec-Fetch-Mode", "no-cors")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("cross-site %s = %d", target, rec.Code)
		}
	}
	// The page itself may be opened from a link elsewhere.
	req := httptest.NewRequest("GET", "/", nil)
	req.Host = "127.0.0.1:4000"
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("cross-site navigation to / = %d", rec.Code)
	}
}

func TestEventsAreGuarded(t *testing.T) {
	h := New(nil, Options{})
	req := httptest.NewRequest("GET", "/api/events", nil)
	req.Host = "evil.example"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("foreign Host on /api/events = %d", rec.Code)
	}
	req = httptest.NewRequest("GET", "/api/events", nil)
	req.Host = "127.0.0.1:4000"
	req.Header.Set("Origin", "http://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("foreign Origin on /api/events = %d", rec.Code)
	}
	if rec := do(t, h, "POST", "/api/events"); rec.Code == http.StatusOK {
		t.Errorf("POST /api/events = %d", rec.Code)
	}
}

// The rule later phases must keep: diffview snapshots only when the user
// loads or reloads the page (POST /api/refresh). Everything else — the
// background watcher, selecting, lazy file fetches, the tree, the log — is
// read-only and adds nothing to the operation log, even with edits pending.
func TestOnlyRefreshWritesToTheRepo(t *testing.T) {
	repo := openRepo(t)
	s := build(repo, Options{From: "@", To: "@", PollInterval: 20 * time.Millisecond, ScanInterval: 40 * time.Millisecond})
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close) // runs after the listener below is cancelled
	c := listen(t, srv.URL)
	c.next("hello")
	// (Looked up first: this helper is a plain jj command, which snapshots.)
	second := changeID(t, repo, "@-")
	before := opCount(t, repo, repo.Root)

	// An agent edits a tracked file; the watcher notices...
	jjtest.Write(t, filepath.Join(repo.Root, "a.txt"), "pending edit\n")
	c.next("change")
	// ...and the page does everything except reload.
	for _, target := range []string{
		"/api/log", "/api/log?revset=all()", "/api/diff", "/api/diff?from=" + second,
		"/api/diff?from=@--&to=@", "/api/diff/file?path=a.txt&from=" + second, "/api/diff/file?path=sub/b.txt",
		"/api/tree", "/api/tree?rev=" + second, "/api/file?path=a.txt", "/api/file?path=c.go&rev=" + second,
		"/", "/js/main.js", "/chroma.css",
	} {
		if rec := do(t, s.handler(), "GET", target); rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d: %s", target, rec.Code, rec.Body)
		}
	}
	// Symbol navigation reads revisions (jj file search, jj file show) and
	// the disk; with a language server configured it also compares the two.
	mgr := lsp.NewManager(repo.Root, lsp.Options{Specs: []lsp.Spec{
		{Name: "none", Commands: [][]string{{"false"}}, Langs: map[string]string{".txt": "plaintext", ".go": "go"}},
	}})
	defer mgr.Close()
	withLSP := build(repo, Options{From: "@", To: "@", LSP: mgr}).handler()
	for _, h := range []http.Handler{s.handler(), withLSP} {
		for _, op := range []string{"definition", "references", "hover"} {
			for _, req := range []navRequest{
				{Rev: second, Path: "a.txt", Line: 1, Col: 0, Name: "one"},
				{Rev: second, Path: "c.go", Line: 1, Col: 8, Name: "c"},
			} {
				if rec := send(t, h, "POST", "/api/nav/"+op, req); rec.Code != http.StatusOK {
					t.Errorf("POST /api/nav/%s %+v = %d: %s", op, req, rec.Code, rec.Body)
				}
			}
		}
	}
	time.Sleep(300 * time.Millisecond) // several polls and scans
	if got := opCount(t, repo, repo.Root); got != before {
		t.Fatalf("reading and watching added %d operation(s)", got-before)
	}
	var file fileResponse
	get(t, s.handler(), "/api/file?path=a.txt", http.StatusOK, &file)
	if strings.Contains(strings.Join(file.Lines, "\n"), "pending edit") {
		t.Error("the edit is visible without a reload: something snapshotted")
	}

	// Reload is the one thing that snapshots: exactly one operation.
	if rec := do(t, s.handler(), "POST", "/api/refresh"); rec.Code != http.StatusOK {
		t.Fatalf("POST /api/refresh = %d %s", rec.Code, rec.Body)
	}
	if got := opCount(t, repo, repo.Root); got != before+1 {
		t.Errorf("reload added %d operations, want exactly 1", got-before)
	}
	get(t, s.handler(), "/api/file?path=a.txt", http.StatusOK, &file)
	if !strings.Contains(strings.Join(file.Lines, "\n"), "pending edit") {
		t.Error("the edit is not visible after a reload")
	}
	// A second reload with nothing new records nothing.
	do(t, s.handler(), "POST", "/api/refresh")
	if got := opCount(t, repo, repo.Root); got != before+1 {
		t.Errorf("an idle reload added an operation (%d total new)", got-before)
	}
}

// The scan hands what changed on disk to the language servers' manager:
// each edit once, a deleted file as deleted.
func TestScanReportsChangedFiles(t *testing.T) {
	repo := openRepo(t)
	s := build(repo, Options{PollInterval: 30 * time.Millisecond, ScanInterval: 60 * time.Millisecond})
	got := make(chan []lsp.FileChange, 16)
	s.watch.onFiles = func(c []lsp.FileChange) { got <- c }
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	c := listen(t, srv.URL)
	c.next("hello")

	expect := func(want lsp.FileChange) {
		t.Helper()
		select {
		case changes := <-got:
			if len(changes) != 1 || changes[0] != want {
				t.Fatalf("changes = %+v, want %+v", changes, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no change reported, want %+v", want)
		}
	}
	jjtest.Write(t, filepath.Join(repo.Root, "a.txt"), "edited on disk by an agent\n")
	expect(lsp.FileChange{Path: "a.txt", Kind: lsp.Changed})
	if err := os.Remove(filepath.Join(repo.Root, "sp ace.txt")); err != nil {
		t.Fatal(err)
	}
	expect(lsp.FileChange{Path: "sp ace.txt", Kind: lsp.Deleted})
	select {
	case c := <-got:
		t.Fatalf("reported again: %+v", c)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestFileChanges(t *testing.T) {
	root := t.TempDir()
	jjtest.Write(t, filepath.Join(root, "untracked-now.txt"), "x")
	before := map[string]fileStamp{
		"same": {size: 1, mtime: 1}, "edited": {size: 1, mtime: 1}, "deleted": {size: 1, mtime: 1},
		"back": {gone: true}, "untracked-now.txt": {size: 1, mtime: 1}, "removed": {size: 1, mtime: 1},
	}
	after := map[string]fileStamp{
		"same": {size: 1, mtime: 1}, "edited": {size: 1, mtime: 2}, "deleted": {gone: true},
		"back": {size: 3, mtime: 3}, "new": {size: 1, mtime: 1},
	}
	got := map[string]lsp.ChangeKind{}
	for _, c := range fileChanges(root, before, after) {
		got[c.Path] = c.Kind
	}
	want := map[string]lsp.ChangeKind{"edited": lsp.Changed, "deleted": lsp.Deleted, "back": lsp.Created, "new": lsp.Created, "removed": lsp.Deleted}
	if len(got) != len(want) {
		t.Errorf("changes = %v, want %v", got, want)
	}
	for p, k := range want {
		if got[p] != k {
			t.Errorf("%s: %v, want %v", p, got[p], k)
		}
	}
}
