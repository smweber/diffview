package server

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smweber/diffview/internal/jj"
	"github.com/smweber/diffview/internal/jjtest"
	"github.com/smweber/diffview/internal/lsp"
)

// navRepo is the jjtest repo plus one committed change with code in
// several languages, and — on disk only, never snapshotted — a later edit.
//
//	@-- "second" (jjtest)       @- "code": the files below        @: empty
//
// Returned: the repo, and the commit ids of "code" and of "second".
func navRepo(t *testing.T, files map[string]string) (repo *jj.Repo, code, before string) {
	t.Helper()
	dir := jjtest.NewRepo(t)
	for name, content := range files {
		jjtest.Write(t, filepath.Join(dir, filepath.FromSlash(name)), content)
	}
	jjIn(t, dir, "commit", "-m", "code")
	repo, err := jj.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	commit := func(rev string) string {
		return strings.TrimSpace(jjIn(t, dir, "log", "--ignore-working-copy", "--no-graph", "-r", rev, "-T", "commit_id"))
	}
	return repo, commit("@-"), commit("@--")
}

var navFiles = map[string]string{
	"lib/retry.py":   "import time\n\ndef retry(fn, attempts=3):\n    for _ in range(attempts):\n        fn()\n\nretry_count = 0\n",
	"lib/use.py":     "from retry import retry\n\nrows = retry(lambda: 1)  # retry once\n",
	"app/main.go":    "package main\n\nfunc main() {\n\tretry := 3\n\tprintln(retry)\n}\n",
	"web/app.js":     "// münze 😀: größe + retry(1);\nconst größe = 2; /* 😀 */ function f() { return größe; }\n",
	"docs/notes.txt": "we retry here\nretrying is not a match, nor is xretry\n",
	"long.js":        "const x = '" + strings.Repeat("a", 5000) + "'; function retry() {} // " + strings.Repeat("b", 5000) + "\n",
}

func nav(t *testing.T, h http.Handler, op string, req navRequest) navResponse {
	t.Helper()
	var resp navResponse
	decode(t, send(t, h, "POST", "/api/nav/"+op, req), http.StatusOK, &resp)
	return resp
}

func places(items []navItem) string {
	var out []string
	for _, it := range items {
		s := fmt.Sprintf("%s:%d", it.Path, it.Line)
		if it.Def {
			s += " def"
		}
		if it.Weak {
			s += " weak"
		}
		if it.External {
			s += " ext"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func TestNavTextSearch(t *testing.T) {
	repo, code, before := navRepo(t, navFiles)
	// The disk moves on; the search is of the commit.
	jjtest.Write(t, filepath.Join(repo.Root, "lib", "retry.py"), "def retry_renamed():\n    pass\n")
	h := New(repo, Options{From: "@", To: "@"})
	ops := opCount(t, repo, repo.Root)

	req := navRequest{Rev: code, Path: "lib/use.py", Line: 3, Col: 7, Name: "retry"}
	refs := nav(t, h, "references", req)
	if refs.Engine != "text search" || refs.LSP || refs.Name != "retry" || refs.Truncated {
		t.Errorf("response = %+v", refs)
	}
	// Definitions first — strong shapes, then weak ones such as Go's
	// `retry := 3` — (same directory before others), then the file the
	// lookup came from, its directory, the rest by path.
	want := "lib/retry.py:3 def, long.js:1 def, app/main.go:4 def weak, " +
		"lib/use.py:1, lib/use.py:3, app/main.go:5, docs/notes.txt:1, web/app.js:1"
	if got := places(refs.Items); got != want {
		t.Errorf("references:\n got %s\nwant %s", got, want)
	}
	if refs.Items[0].Text != "def retry(fn, attempts=3):" || refs.Items[0].Col != 4 {
		t.Errorf("first item = %+v", refs.Items[0])
	}

	defs := nav(t, h, "definition", req)
	if got := places(defs.Items); got != "lib/retry.py:3 def, long.js:1 def, app/main.go:4 def weak" {
		t.Errorf("definitions = %s", got)
	}
	// A very long line is cut around the name.
	long := defs.Items[1].Text
	if len(long) > maxSnippet+8 || !strings.Contains(long, "function retry() {}") || !strings.HasPrefix(long, "…") || !strings.HasSuffix(long, "…") {
		t.Errorf("long line: %d bytes: %q", len(long), long)
	}

	// Hover has no text of its own: the likeliest definition lines.
	hover := nav(t, h, "hover", navRequest{Rev: code, Path: "lib/use.py", Line: 3, Col: 7, Name: "retry", Passive: true})
	if hover.Hover != "" || len(hover.Items) != 3 || hover.Items[0].Path != "lib/retry.py" || hover.Truncated {
		t.Errorf("hover = %+v", hover)
	}

	// Columns are UTF-16: "const größe" on a line with an astral character.
	uni := nav(t, h, "references", navRequest{Rev: code, Path: "web/app.js", Line: 2, Col: 6, Name: "größe"})
	if got := places(uni.Items); got != "web/app.js:2 def, web/app.js:1" {
		t.Errorf("non-ASCII name: %s", got)
	}
	// "// münze 😀: " is 13 UTF-16 units: 12 characters, one of them a pair.
	if uni.Items[0].Col != 6 || uni.Items[1].Col != 13 {
		t.Errorf("columns = %d, %d", uni.Items[0].Col, uni.Items[1].Col)
	}

	// The revision before has none of these files.
	old := nav(t, h, "references", navRequest{Rev: before, Path: "lib/use.py", Line: 3, Col: 7, Name: "retry"})
	if len(old.Items) != 0 || old.Items == nil {
		t.Errorf("older revision: %+v", old)
	}
	// A revision that does not exist is a 404, as everywhere.
	if rec := send(t, h, "POST", "/api/nav/references", navRequest{Rev: "kkkkkkkkkkkk", Path: "a", Line: 1, Name: "x"}); rec.Code != http.StatusNotFound {
		t.Errorf("missing revision: %d %s", rec.Code, rec.Body)
	}

	if got := opCount(t, repo, repo.Root); got != ops {
		t.Errorf("navigation added %d operation(s) to the repo", got-ops)
	}
}

func TestNavSearchIsCappedAndStillFindsTheDefinition(t *testing.T) {
	files := map[string]string{"zz/def.go": "package zz\n\nfunc common(x int) int { return x }\n"}
	var b strings.Builder
	for i := 0; i < jj.DefaultSearchLimits.Hits+50; i++ {
		b.WriteString("\tcommon(1)\n")
	}
	files["aa/use.go"] = "package aa\n\nfunc f() {\n" + b.String() + "}\n"
	repo, code, _ := navRepo(t, files)
	h := New(repo, Options{From: "@", To: "@"})
	req := navRequest{Rev: code, Path: "aa/use.go", Line: 4, Col: 1, Name: "common"}
	refs := nav(t, h, "references", req)
	if !refs.Truncated || len(refs.Items) != maxNavItems {
		t.Errorf("references: %d items, truncated %v", len(refs.Items), refs.Truncated)
	}
	// The defining file sorts after everything the cap let through.
	if refs.Items[0].Path != "zz/def.go" || !refs.Items[0].Def {
		t.Errorf("first item = %+v", refs.Items[0])
	}
	defs := nav(t, h, "definition", req)
	if got := places(defs.Items); got != "zz/def.go:3 def" || !defs.Truncated {
		t.Errorf("definition = %s (truncated %v)", got, defs.Truncated)
	}
}

func TestNavRequestsAreValidated(t *testing.T) {
	repo, code, _ := navRepo(t, navFiles)
	h := New(repo, Options{From: "@", To: "@"})
	good := navRequest{Rev: code, Path: "lib/use.py", Line: 3, Col: 7, Name: "retry"}
	for _, op := range []string{"definition", "references", "hover"} {
		target := "/api/nav/" + op
		// Starts processes, so: POST, JSON, same-origin — like the review routes.
		if rec := do(t, h, "GET", target); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s = %d", target, rec.Code)
		}
		if rec := send(t, h, "POST", target, good, "Content-Type", "text/plain"); rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("%s as text/plain = %d", target, rec.Code)
		}
		if rec := send(t, h, "POST", target, good, "Sec-Fetch-Site", "cross-site"); rec.Code != http.StatusForbidden {
			t.Errorf("%s cross-site = %d", target, rec.Code)
		}
		if rec := send(t, h, "POST", target, strings.Repeat(" ", maxBody+1)); rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s with a huge body = %d", target, rec.Code)
		}
		for name, bad := range map[string]navRequest{
			"revset as rev":  {Rev: "all()", Path: "a", Line: 1, Name: "x"},
			"flag as rev":    {Rev: "--help", Path: "a", Line: 1, Name: "x"},
			"no rev":         {Path: "a", Line: 1, Name: "x"},
			"path escapes":   {Rev: code, Path: "../etc/passwd", Line: 1, Name: "x"},
			"absolute path":  {Rev: code, Path: "/etc/passwd", Line: 1, Name: "x"},
			"dot segment":    {Rev: code, Path: "a/./b", Line: 1, Name: "x"},
			"regex as name":  {Rev: code, Path: "a", Line: 1, Name: ".*"},
			"spaces in name": {Rev: code, Path: "a", Line: 1, Name: "a b"},
			"empty name":     {Rev: code, Path: "a", Line: 1},
			"long name":      {Rev: code, Path: "a", Line: 1, Name: strings.Repeat("a", 101)},
			"line zero":      {Rev: code, Path: "a", Name: "x"},
			"negative col":   {Rev: code, Path: "a", Line: 1, Col: -1, Name: "x"},
		} {
			if rec := send(t, h, "POST", target, bad); rec.Code != http.StatusBadRequest {
				t.Errorf("%s, %s: %d %s", op, name, rec.Code, rec.Body)
			}
		}
	}
	if rec := send(t, h, "POST", "/api/nav/rename", good); rec.Code != http.StatusNotFound {
		t.Errorf("unknown operation = %d", rec.Code)
	}
}

func TestDiskFileStaysInsideTheRepo(t *testing.T) {
	repo, _, _ := navRepo(t, navFiles)
	s := build(repo, Options{From: "@", To: "@"})
	outside := t.TempDir()
	jjtest.Write(t, filepath.Join(outside, "secret.go"), "package secret\n")
	if err := os.Symlink(outside, filepath.Join(repo.Root, "link")); err != nil {
		t.Skip("no symlinks here")
	}
	if err := os.Symlink(filepath.Join(outside, "secret.go"), filepath.Join(repo.Root, "lib", "alias.go")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"link/secret.go", "lib/alias.go", "../x", "lib/../../x", "/etc/passwd", "lib", "nope.go", ""} {
		if data, ok := s.diskFile(p); ok {
			t.Errorf("diskFile(%q) read %d bytes", p, len(data))
		}
	}
	if data, ok := s.diskFile("lib/use.py"); !ok || !strings.Contains(string(data), "retry") {
		t.Errorf("diskFile of a plain file: %q, %v", data, ok)
	}
}

func TestLineAt(t *testing.T) {
	data := []byte("one\r\ntwo\n\nlast")
	for n, want := range map[int]string{0: "one", 1: "two", 2: "", 3: "last"} {
		if got, ok := lineAt(data, n); !ok || got != want {
			t.Errorf("lineAt(%d) = %q, %v", n, got, ok)
		}
	}
	if _, ok := lineAt(data, 4); ok {
		t.Error("line past the end")
	}
	if _, ok := lineAt([]byte("a\n"), 1); ok {
		t.Error("the empty piece after the final newline is not a line")
	}
}

// A language server that cannot even start must cost the reader nothing
// but a note: the text search answers.
func TestNavFallsBackWhenTheServerFails(t *testing.T) {
	repo, code, _ := navRepo(t, navFiles)
	mgr := lsp.NewManager(repo.Root, lsp.Options{Specs: []lsp.Spec{
		{Name: "broken-ls", Commands: [][]string{{"false"}}, Langs: map[string]string{".py": "python"}},
	}})
	defer mgr.Close()
	if mgr.ServerFor("x.py") == "" {
		t.Skip("no `false` binary")
	}
	h := New(repo, Options{From: "@", To: "@", LSP: mgr})
	req := navRequest{Rev: code, Path: "lib/use.py", Line: 3, Col: 7, Name: "retry"}

	// Resting the pointer never starts a server, and says nothing about one.
	hover := nav(t, h, "hover", navRequest{Rev: code, Path: "lib/use.py", Line: 3, Col: 7, Name: "retry", Passive: true})
	if hover.Engine != "text search" || hover.Note != "" || len(hover.Items) == 0 {
		t.Errorf("passive hover = %+v", hover)
	}

	done := make(chan navResponse, 1)
	go func() { done <- nav(t, h, "definition", req) }()
	select {
	case defs := <-done:
		if defs.Engine != "text search" || defs.LSP || !strings.Contains(defs.Note, "broken-ls") || places(defs.Items) != "lib/retry.py:3 def, long.js:1 def, app/main.go:4 def weak" {
			t.Errorf("definition = %+v", defs)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the request hangs on a broken language server")
	}
}

// An answer that points at a line without the name is a server answering
// from an old copy of a file: it is not used. A position at the very start
// of a file stands for the whole file (a module) and is fine.
func TestNavRejectsAnswersOnLinesWithoutTheName(t *testing.T) {
	repo, code, _ := navRepo(t, navFiles)
	mgr := lsp.NewManager(repo.Root, lsp.Options{
		Specs: []lsp.Spec{{Name: "liar-ls", Commands: [][]string{{os.Args[0]}}, Langs: map[string]string{".py": "python"}}},
		Env:   append(os.Environ(), fakeLSPEnv+"=1"),
	})
	defer mgr.Close()
	h := New(repo, Options{From: "@", To: "@", LSP: mgr})
	req := navRequest{Rev: code, Path: "lib/use.py", Line: 3, Col: 7, Name: "retry"}

	defs := nav(t, h, "definition", req)
	if defs.LSP || defs.Engine != "text search" || !strings.Contains(defs.Note, "lib/use.py line 2, which does not mention retry") || defs.Retry || len(defs.Items) == 0 {
		t.Errorf("definition = %+v", defs)
	}
	refs := nav(t, h, "references", req)
	if !refs.LSP || places(refs.Items) != "lib/retry.py:1" {
		t.Errorf("references = %+v", refs)
	}
}

// The review's reproduction, through the HTTP routes: a lookup in
// svc/cart/cart.go (gopls opens it), three lines added at its top on disk,
// Reload (POST /api/refresh), then a lookup from svc/main.go at the new
// commit must point at the definition's new line — not at the old line
// number in the new file.
func TestNavGoplsAfterAnEditAndReload(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	cart := "package cart\n\n// Total sums.\nfunc Total(lines []int) int {\n\treturn len(lines)\n}\n"
	repo, code, _ := navRepo(t, map[string]string{
		"svc/go.mod":       "module example.com/shop\n\ngo 1.21\n",
		"svc/cart/cart.go": cart,
		"svc/main.go":      "package main\n\nimport \"example.com/shop/cart\"\n\nfunc main() {\n\tprintln(cart.Total(nil))\n}\n",
	})
	for k, v := range map[string]string{"GOPROXY": "off", "GOFLAGS": "-mod=mod", "GOTOOLCHAIN": "local", "GOWORK": "off"} {
		t.Setenv(k, v)
	}
	mgr := lsp.NewManager(repo.Root, lsp.Options{})
	defer mgr.Close()
	h := New(repo, Options{From: "@", To: "@", LSP: mgr})
	ask := func(req navRequest) navResponse {
		t.Helper()
		deadline := time.Now().Add(90 * time.Second)
		for {
			res := nav(t, h, "definition", req)
			if res.LSP || time.Now().After(deadline) {
				return res
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	first := ask(navRequest{Rev: code, Path: "svc/cart/cart.go", Line: 4, Col: 5, Name: "Total"})
	if !first.LSP || places(first.Items) != "svc/cart/cart.go:4 def" {
		t.Fatalf("first lookup = %+v", first)
	}
	jjtest.Write(t, filepath.Join(repo.Root, "svc", "cart", "cart.go"), "// one\n// two\n// three\n"+cart)
	if rec := send(t, h, "POST", "/api/refresh", map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("refresh: %d %s", rec.Code, rec.Body)
	}
	now := strings.TrimSpace(jjIn(t, repo.Root, "log", "--ignore-working-copy", "--no-graph", "-r", "@", "-T", "commit_id"))
	second := ask(navRequest{Rev: now, Path: "svc/main.go", Line: 6, Col: 14, Name: "Total"})
	if !second.LSP || places(second.Items) != "svc/cart/cart.go:7 def" || second.Items[0].Text != "func Total(lines []int) int {" {
		t.Errorf("after the edit and a reload = %+v", second)
	}
}

func TestNavThroughGopls(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	repo, code, before := navRepo(t, map[string]string{
		"svc/go.mod":       "module example.com/fx\n\ngo 1.21\n",
		"svc/util/util.go": "package util\n\n// Double returns twice n.\nfunc Double(n int) int { return n * 2 }\n",
		"svc/main.go":      "package main\n\nimport (\n\t\"strings\"\n\n\t\"example.com/fx/util\"\n)\n\nfunc main() {\n\tprintln(\"héllo 😀\", util.Double(21), strings.ToUpper(\"x\"))\n}\n",
		"svc/notes.txt":    "Double is mentioned here too\n",
	})
	// Keep gopls off the network and the user's toolchain settings.
	for k, v := range map[string]string{"GOPROXY": "off", "GOFLAGS": "-mod=mod", "GOTOOLCHAIN": "local", "GOWORK": "off"} {
		t.Setenv(k, v)
	}
	mgr := lsp.NewManager(repo.Root, lsp.Options{})
	defer mgr.Close()
	h := New(repo, Options{From: "@", To: "@", LSP: mgr})
	ops := opCount(t, repo, repo.Root)

	line := "\tprintln(\"héllo 😀\", util.Double(21), strings.ToUpper(\"x\"))"
	col := lsp.UTF16Col(line, strings.Index(line, "Double"))
	req := navRequest{Rev: code, Path: "svc/main.go", Line: 10, Col: col + 3, Name: "Double"}

	// Resting the pointer on the name starts nothing.
	if hover := nav(t, h, "hover", navRequest{Rev: code, Path: "svc/main.go", Line: 10, Col: col, Name: "Double", Passive: true}); hover.LSP || hover.Note != "" {
		t.Errorf("passive hover before any click = %+v", hover)
	}

	// The first click may find the server still starting (a note, and the
	// text search's answer); it is there soon after.
	var defs navResponse
	deadline := time.Now().Add(90 * time.Second)
	for {
		defs = nav(t, h, "definition", req)
		if defs.LSP {
			break
		}
		if !strings.Contains(defs.Note, "gopls") || defs.Engine != "text search" || len(defs.Items) == 0 {
			t.Fatalf("fallback while starting = %+v", defs)
		}
		if time.Now().After(deadline) {
			t.Fatalf("gopls never answered: %+v", defs)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if defs.Engine != "gopls" || places(defs.Items) != "svc/util/util.go:4 def" || defs.Items[0].Text != "func Double(n int) int { return n * 2 }" || defs.Items[0].Col != 5 {
		t.Errorf("definition = %+v", defs)
	}

	hover := nav(t, h, "hover", req)
	if hover.Engine != "gopls" || !strings.Contains(hover.Hover, "Double(n int) int") || !strings.Contains(hover.Hover, "Double returns twice n.") {
		t.Errorf("hover = %+v", hover)
	}
	// Now that it runs, a passive hover is answered by it too.
	if passive := nav(t, h, "hover", navRequest{Rev: code, Path: "svc/main.go", Line: 10, Col: col, Name: "Double", Passive: true}); !passive.LSP {
		t.Errorf("passive hover with the server running = %+v", passive)
	}

	// References: the real ones only — not the mention in notes.txt.
	refs := nav(t, h, "references", req)
	if refs.Engine != "gopls" || places(refs.Items) != "svc/main.go:10, svc/util/util.go:4" {
		t.Errorf("references = %s (%+v)", places(refs.Items), refs)
	}

	// The standard library: shown, not served.
	ext := nav(t, h, "definition", navRequest{Rev: code, Path: "svc/main.go", Line: 10, Col: lsp.UTF16Col(line, strings.Index(line, "ToUpper")), Name: "ToUpper"})
	if !ext.LSP || len(ext.Items) != 1 || !ext.Items[0].External || !strings.HasSuffix(ext.Items[0].Path, "strings/strings.go") || ext.Items[0].Text != "" || ext.Items[0].Line < 1 {
		t.Errorf("stdlib definition = %+v", ext)
	}

	// A position that is not the name the page says: no server, text search.
	if off := nav(t, h, "definition", navRequest{Rev: code, Path: "svc/main.go", Line: 9, Col: 2, Name: "Double"}); off.LSP {
		t.Errorf("mismatched position was sent to gopls: %+v", off)
	}

	// A revision in which the file does not exist as on disk: text search, silently.
	if old := nav(t, h, "definition", navRequest{Rev: before, Path: "svc/main.go", Line: 10, Col: col, Name: "Double"}); old.LSP || old.Note != "" {
		t.Errorf("older revision = %+v", old)
	}

	// The target of the answer changes on disk (not snapshotted): the
	// server's line numbers are no longer the revision's.
	jjtest.Write(t, filepath.Join(repo.Root, "svc", "util", "util.go"), "package util\n\n\n\n// moved\nfunc Double(n int) int { return n * 2 }\n")
	moved := nav(t, h, "definition", req)
	if moved.LSP || moved.Engine != "text search" || !strings.Contains(moved.Note, "svc/util/util.go") || places(moved.Items) != "svc/util/util.go:4 def" {
		t.Errorf("after the target changed on disk = %+v", moved)
	}
	// The file itself changes on disk: the server is not asked at all.
	jjtest.Write(t, filepath.Join(repo.Root, "svc", "main.go"), "package main\n\nfunc main() {}\n")
	edited := nav(t, h, "definition", req)
	if edited.LSP || !strings.Contains(edited.Note, "not the one on disk") || places(edited.Items) != "svc/util/util.go:4 def" {
		t.Errorf("after the file changed on disk = %+v", edited)
	}

	if got := opCount(t, repo, repo.Root); got != ops {
		t.Errorf("navigation through gopls added %d operation(s)", got-ops)
	}
	// --no-lsp: the same request never reaches a server.
	plain := New(repo, Options{From: "@", To: "@"})
	if off := nav(t, plain, "definition", req); off.LSP || off.Note != "" || off.Engine != "text search" {
		t.Errorf("without a manager = %+v", off)
	}
}
