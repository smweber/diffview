package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smweber/diffview/internal/diff"
	"github.com/smweber/diffview/internal/jj"
	"github.com/smweber/diffview/internal/jjtest"
)

// testHandler serves the jjtest repo with the working copy snapshotted and
// "@-" (the change described "second") as the command-line selection.
func testHandler(t *testing.T) http.Handler {
	t.Helper()
	dir := jjtest.NewRepo(t)
	jjtest.Write(t, filepath.Join(dir, "latin1.txt"), "caf\xe9\n")
	jjtest.Write(t, filepath.Join(dir, "crlf.txt"), "one\r\ntwo\r\n")
	repo, err := jj.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	from, to, err := repo.Resolve(context.Background(), []string{"@-"})
	if err != nil {
		t.Fatal(err)
	}
	return New(repo, Options{From: from, To: to})
}

func do(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	req.Host = "127.0.0.1:4000"
	if method != "GET" {
		req.Header.Set("Content-Type", "application/json") // what api.js sends
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// get decodes a JSON response into v after checking the status.
func get(t *testing.T, h http.Handler, target string, status int, v any) {
	t.Helper()
	rec := do(t, h, "GET", target)
	if rec.Code != status {
		t.Fatalf("GET %s = %d, want %d: %s", target, rec.Code, status, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("GET %s content type = %q", target, ct)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("GET %s: %v: %s", target, err, rec.Body)
	}
}

type errBody struct {
	Error string `json:"error"`
}

func TestHostCheck(t *testing.T) {
	h := New(nil, Options{})
	for host, want := range map[string]int{
		"127.0.0.1:4000": http.StatusOK, "localhost:4000": http.StatusOK, "localhost": http.StatusOK,
		"[::1]:4000": http.StatusOK, "evil.example:4000": http.StatusForbidden,
		"127.0.0.1.evil.example": http.StatusForbidden, "": http.StatusForbidden,
	} {
		req := httptest.NewRequest("GET", "/style.css", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %q: status %d, want %d", host, rec.Code, want)
		}
	}
	req := httptest.NewRequest("GET", "/style.css", nil)
	req.Host = "127.0.0.1:4000"
	req.Header.Set("Origin", "http://evil.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("foreign Origin: status %d", rec.Code)
	}
}

func TestStaticFiles(t *testing.T) {
	h := New(nil, Options{})
	for target, want := range map[string]string{
		"/": "<!doctype html>", "/js/main.js": "import", "/style.css": "--", "/chroma.css": ".code .k{",
	} {
		rec := do(t, h, "GET", target)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("GET %s = %d, body lacks %q", target, rec.Code, want)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("GET %s Cache-Control = %q", target, cc)
		}
		if rec.Header().Get("Content-Security-Policy") != "frame-ancestors 'none'" || rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("GET %s lacks anti-framing headers: %v", target, rec.Header())
		}
	}
	var e errBody
	get(t, h, "/api/nope", http.StatusNotFound, &e)
	if e.Error == "" {
		t.Error("unknown endpoint: no error message")
	}
}

func TestLog(t *testing.T) {
	h := testHandler(t)
	var resp logResponse
	get(t, h, "/api/log?revset="+url.QueryEscape("::@"), http.StatusOK, &resp)
	if len(resp.Changes) != 4 || resp.Revset != "::@" || !resp.Changes[0].WorkingCopy || resp.Changes[1].Description != "second" {
		t.Errorf("log = %+v", resp)
	}
	get(t, h, "/api/log?limit=1&revset="+url.QueryEscape("::@"), http.StatusOK, &resp)
	if len(resp.Changes) != 1 {
		t.Errorf("limit=1 gave %d changes", len(resp.Changes))
	}
	get(t, h, "/api/log", http.StatusOK, &resp)
	if len(resp.Changes) == 0 {
		t.Error("default revset gave no changes")
	}
	var e errBody
	get(t, h, "/api/log?revset=bad(", http.StatusBadRequest, &e)
	if !strings.Contains(e.Error, "revset") {
		t.Errorf("bad revset error = %q", e.Error)
	}
	get(t, h, "/api/log?limit=x", http.StatusBadRequest, &e)
}

func TestDiffDefaultSelection(t *testing.T) {
	h := testHandler(t)
	var resp diffResponse
	get(t, h, "/api/diff", http.StatusOK, &resp)
	if resp.From != resp.To || len(resp.From) != 32 {
		t.Errorf("selection = %q..%q", resp.From, resp.To)
	}
	if len(resp.Changes) != 1 || resp.Changes[0].Description != "second" {
		t.Errorf("changes = %+v", resp.Changes)
	}
	want := []fileInfo{
		{Path: "a.txt", Status: "M", Added: 1, Removed: 1},
		{Path: "bin.dat", Status: "M", Binary: true},
		{Path: "c.go", Status: "A", Added: 1, NewMode: "100644"},
	}
	if len(resp.Files) != len(want) {
		t.Fatalf("files = %+v", resp.Files)
	}
	for i, f := range resp.Files {
		if f.Sig == "" {
			t.Errorf("file %d has no sig", i)
		}
		f.Sig = ""
		if f != want[i] {
			t.Errorf("file %d = %+v, want %+v", i, f, want[i])
		}
	}
	if resp.Added != 2 || resp.Removed != 1 {
		t.Errorf("totals = +%d -%d", resp.Added, resp.Removed)
	}
}

func TestDiffExplicitRange(t *testing.T) {
	h := testHandler(t)
	var resp diffResponse
	get(t, h, "/api/diff?from=@--&to=@", http.StatusOK, &resp)
	if len(resp.Changes) != 3 || resp.From != "@--" || resp.To != "@" {
		t.Errorf("range = %q..%q, %d changes", resp.From, resp.To, len(resp.Changes))
	}
	var paths []string
	for _, f := range resp.Files {
		paths = append(paths, f.Path+":"+f.Status)
	}
	if got := strings.Join(paths, " "); got != "a.txt:A bin.dat:A c.go:A crlf.txt:A latin1.txt:A sp ace.txt:A sub/b.txt:A" {
		t.Errorf("files = %s", got)
	}
	// One of from/to alone selects that single change.
	get(t, h, "/api/diff?to=@", http.StatusOK, &resp)
	if len(resp.Files) != 3 || resp.Files[2].Path != "sub/b.txt" || resp.From != "@" {
		t.Errorf("to=@ gave %+v", resp)
	}
	var e errBody
	get(t, h, "/api/diff?from=nope(", http.StatusBadRequest, &e)
}

func TestDiffFile(t *testing.T) {
	h := testHandler(t)
	var resp fileDiffResponse
	get(t, h, "/api/diff/file?path=a.txt", http.StatusOK, &resp)
	if resp.Path != "a.txt" || resp.Status != "M" || resp.Added != 1 || resp.Removed != 1 || resp.Binary {
		t.Errorf("header = %+v", resp.fileInfo)
	}
	want := []diff.Row{
		{Type: "eq", OldNo: 1, NewNo: 1, NewHTML: "one"},
		{Type: "del", OldNo: 2, OldHTML: "two"},
		{Type: "add", NewNo: 2, NewHTML: "2"},
		{Type: "eq", OldNo: 3, NewNo: 3, NewHTML: "three"},
	}
	if len(resp.Rows) != len(want) {
		t.Fatalf("rows = %+v", resp.Rows)
	}
	for i, r := range resp.Rows {
		if r != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, r, want[i])
		}
	}

	get(t, h, "/api/diff/file?path=c.go", http.StatusOK, &resp)
	if resp.Lang != "Go" || resp.Status != "A" || len(resp.Rows) != 1 || !strings.Contains(resp.Rows[0].NewHTML, `<span class="kn">package</span>`) {
		t.Errorf("c.go = %+v", resp)
	}

	get(t, h, "/api/diff/file?path=bin.dat", http.StatusOK, &resp)
	if !resp.Binary || len(resp.Rows) != 0 {
		t.Errorf("bin.dat = %+v", resp)
	}

	get(t, h, "/api/diff/file?from=@--&to=@&path="+url.QueryEscape("sp ace.txt"), http.StatusOK, &resp)
	if resp.Path != "sp ace.txt" || len(resp.Rows) != 1 {
		t.Errorf("sp ace.txt = %+v", resp)
	}

	var e errBody
	get(t, h, "/api/diff/file?path=sub/b.txt", http.StatusNotFound, &e) // exists, unchanged in @-
	get(t, h, "/api/diff/file", http.StatusBadRequest, &e)
}

func TestDiffFileRowsAreJSONArray(t *testing.T) {
	h := testHandler(t)
	rec := do(t, h, "GET", "/api/diff/file?path=bin.dat")
	if !strings.Contains(rec.Body.String(), `"rows":[]`) {
		t.Errorf("rows not an empty array: %s", rec.Body)
	}
}

func TestFile(t *testing.T) {
	h := testHandler(t)
	var resp fileResponse
	get(t, h, "/api/file?rev=@-&path=c.go", http.StatusOK, &resp)
	if resp.Lang != "Go" || resp.Binary || resp.NoEOL || len(resp.Lines) != 1 || !strings.Contains(resp.Lines[0], "package") {
		t.Errorf("c.go = %+v", resp)
	}
	get(t, h, "/api/file?path=sub/b.txt", http.StatusOK, &resp) // rev defaults to @
	if resp.Rev != "@" || len(resp.Lines) != 1 || resp.Lines[0] != "b changed" {
		t.Errorf("sub/b.txt = %+v", resp)
	}
	get(t, h, "/api/file?rev=@-&path=bin.dat", http.StatusOK, &resp)
	if !resp.Binary || len(resp.Lines) != 0 {
		t.Errorf("bin.dat = %+v", resp)
	}
	var e errBody
	get(t, h, "/api/file?rev=@-&path=missing.txt", http.StatusNotFound, &e)
	get(t, h, "/api/file?rev=@-", http.StatusBadRequest, &e)
	get(t, h, "/api/file?rev=nope(&path=c.go", http.StatusBadRequest, &e)
}

func TestTree(t *testing.T) {
	h := testHandler(t)
	var resp treeResponse
	get(t, h, "/api/tree?rev=@-", http.StatusOK, &resp)
	if got := strings.Join(resp.Files, ","); got != "a.txt,bin.dat,c.go,sp ace.txt,sub/b.txt" {
		t.Errorf("tree = %s", got)
	}
	var e errBody
	get(t, h, "/api/tree?rev=nope(", http.StatusBadRequest, &e)
}

func TestRefreshSnapshots(t *testing.T) {
	repoDir := jjtest.NewRepo(t)
	repo, err := jj.Open(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	h := New(repo, Options{From: "@", To: "@"})
	var before diffResponse
	get(t, h, "/api/diff", http.StatusOK, &before)
	if len(before.Files) != 0 {
		t.Fatalf("working copy visible before refresh: %+v", before.Files)
	}
	if rec := do(t, h, "GET", "/api/refresh"); rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
		t.Errorf("GET /api/refresh = %d", rec.Code)
	}
	rec := do(t, h, "POST", "/api/refresh")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"opId"`) {
		t.Fatalf("POST /api/refresh = %d %s", rec.Code, rec.Body)
	}
	var after diffResponse
	get(t, h, "/api/diff", http.StatusOK, &after)
	if len(after.Files) != 1 || after.Files[0].Path != "sub/b.txt" {
		t.Errorf("after refresh: %+v", after.Files)
	}
}

func TestDiffEmptyOrReversedRange(t *testing.T) {
	h := testHandler(t)
	var e errBody
	for _, q := range []string{"from=@&to=@--", "from=" + url.QueryEscape("none()")} {
		get(t, h, "/api/diff?"+q, http.StatusBadRequest, &e)
		if !strings.Contains(e.Error, "one line of history") {
			t.Errorf("%s: error = %q", q, e.Error)
		}
	}
}

func TestFileOnDirectory(t *testing.T) {
	h := testHandler(t)
	var e errBody
	get(t, h, "/api/file?rev=@&path=sub", http.StatusNotFound, &e)
	if !strings.Contains(e.Error, "No such path") {
		t.Errorf("error = %q", e.Error)
	}
}

// Non-UTF-8 text is text in both views, with U+FFFD for the stray bytes.
func TestNonUTF8IsTextEverywhere(t *testing.T) {
	h := testHandler(t)
	var file fileResponse
	get(t, h, "/api/file?rev=@&path=latin1.txt", http.StatusOK, &file)
	if file.Binary || len(file.Lines) != 1 || file.Lines[0] != "caf\uFFFD" {
		t.Errorf("/api/file = %+v", file)
	}
	var d fileDiffResponse
	get(t, h, "/api/diff/file?from=@&path=latin1.txt", http.StatusOK, &d)
	if d.Binary || len(d.Rows) != 1 || d.Rows[0].NewHTML != "caf\uFFFD" {
		t.Errorf("/api/diff/file = %+v", d)
	}
}

func TestCRLFFlags(t *testing.T) {
	h := testHandler(t)
	var d fileDiffResponse
	get(t, h, "/api/diff/file?from=@&path=crlf.txt", http.StatusOK, &d)
	if len(d.Rows) != 2 || d.Rows[0] != (diff.Row{Type: "add", NewNo: 1, NewHTML: "one", NewCR: true}) {
		t.Errorf("rows = %+v", d.Rows)
	}
	var file fileResponse
	get(t, h, "/api/file?rev=@&path=crlf.txt", http.StatusOK, &file)
	if strings.Join(file.Lines, "|") != "one|two" {
		t.Errorf("lines = %q", file.Lines)
	}
}

func TestTildePath(t *testing.T) {
	for _, c := range [][3]string{
		{"/home/u/src/x", "/home/u", "~/src/x"},
		{"/home/u", "/home/u", "~"},
		{"/home/user2/x", "/home/u", "/home/user2/x"},
		{"/srv/x", "/home/u", "/srv/x"},
		{"/srv/x", "", "/srv/x"},
		{"/srv/x", "/", "/srv/x"},
	} {
		if got := tildePath(c[0], c[1]); got != c[2] {
			t.Errorf("tildePath(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestQuit(t *testing.T) {
	repo := openRepo(t)
	quits := 0
	h := New(repo, Options{OnQuit: func() { quits++ }})
	var info infoResponse
	get(t, h, "/api/info", http.StatusOK, &info)
	if info.Root != repo.Root || info.Name != filepath.Base(repo.Root) || !info.Quit {
		t.Errorf("info = %+v", info)
	}
	// Not without JSON: a form on another site cannot stop diffview.
	req := httptest.NewRequest("POST", "/api/quit", strings.NewReader("x=1"))
	req.Host = "127.0.0.1:4000"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType || quits != 0 {
		t.Errorf("form post = %d, %d quits", rec.Code, quits)
	}
	if rec := do(t, h, "GET", "/api/quit"); rec.Code == http.StatusOK || quits != 0 {
		t.Errorf("GET /api/quit = %d, %d quits", rec.Code, quits)
	}
	req = httptest.NewRequest("POST", "/api/quit", strings.NewReader("{}"))
	req.Host = "127.0.0.1:4000"
	req.Header.Set("Content-Type", "application/json")
	for range 2 {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req.Clone(req.Context()))
	}
	if rec.Code != http.StatusOK || quits != 1 {
		t.Errorf("quit = %d, %d quits (want once)", rec.Code, quits)
	}

	// Without OnQuit (or with --wait) there is no stopping from the page.
	for _, opts := range []Options{{}, {Wait: true, OnQuit: func() { quits++ }}} {
		h := New(repo, opts)
		get(t, h, "/api/info", http.StatusOK, &info)
		if rec := do(t, h, "POST", "/api/quit"); info.Quit || rec.Code != http.StatusNotFound {
			t.Errorf("%+v: info.quit %v, POST = %d", opts, info.Quit, rec.Code)
		}
	}
	if quits != 1 {
		t.Errorf("%d quits", quits)
	}
}
