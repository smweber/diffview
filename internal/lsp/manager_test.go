//go:build unix

package lsp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeManager returns a manager whose only server, for *.fk files, is the
// test binary in the given mode (fake_test.go), and the file its pids are
// written to.
func fakeManager(t *testing.T, mode string, opts Options) (*Manager, string) {
	t.Helper()
	root := t.TempDir()
	pids := filepath.Join(t.TempDir(), "pids")
	opts.Specs = []Spec{{Name: "fake-ls", Commands: [][]string{{"no-such-binary-anywhere"}, {os.Args[0]}}, Langs: map[string]string{".fk": "fake"}}}
	opts.Env = append(os.Environ(), fakeEnv+"="+mode, "DIFFVIEW_FAKE_PIDS="+pids)
	m := NewManager(root, opts)
	t.Cleanup(m.Close)
	return m, pids
}

func readPids(t *testing.T, file string) []int {
	t.Helper()
	var data []byte
	for i := 0; i < 100; i++ {
		if data, _ = os.ReadFile(file); len(data) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	var out []int
	for _, f := range strings.Fields(string(data)) {
		n, _ := strconv.Atoi(f)
		out = append(out, n)
	}
	if len(out) == 0 {
		t.Fatal("the fake server never wrote its pid")
	}
	return out
}

// gone waits for a process to disappear (a zombie counts as gone only once
// reaped, which is what Close promises for the server itself).
func gone(pid int) bool {
	for i := 0; i < 150; i++ {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		}
		// A child of the fake, reparented to init and not reaped yet,
		// still answers signal 0: look at its state.
		if stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
			if i := strings.LastIndexByte(string(stat), ')'); i >= 0 && strings.HasPrefix(string(stat[i+1:]), " Z") {
				return true
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestManagerRoundTrip(t *testing.T) {
	m, pids := fakeManager(t, "ok", Options{})
	if got := m.ServerFor("a/b.fk"); got != "fake-ls" {
		t.Errorf("ServerFor = %q", got)
	}
	if got := m.ServerFor("a/b.txt"); got != "" {
		t.Errorf("ServerFor(txt) = %q", got)
	}
	req := Request{Path: "dir/sp ace.fk", Content: []byte("one\ntwo\n"), Line: 4, Col: 7}

	// Nothing runs until a request may start it.
	if _, name, err := m.Definition(bg, req); !errors.Is(err, ErrNotStarted) || name != "fake-ls" {
		t.Fatalf("passive request: %v (%q)", err, name)
	}
	if _, _, err := m.Definition(bg, Request{Path: "x.txt", Start: true}); !errors.Is(err, ErrNoServer) {
		t.Fatalf("unknown language: %v", err)
	}

	req.Start = true
	locs, name, err := m.Definition(bg, req)
	if err != nil || name != "fake-ls" {
		t.Fatalf("Definition: %v (%q)", err, name)
	}
	want := []Location{
		{Path: "dir/sp ace.fk", Line: 4, Col: 7, EndLine: 4, EndCol: 10},
		{Path: "/usr/lib/fake sdk/x.fk", External: true, Line: 41, Col: 2, EndLine: 41, EndCol: 5},
	}
	if !reflect.DeepEqual(locs, want) {
		t.Errorf("locations = %+v\nwant %+v", locs, want)
	}

	// Duplicates are dropped.
	refs, _, err := m.References(bg, req)
	if err != nil || len(refs) != 1 || refs[0].Line != 1 {
		t.Errorf("References = %+v, %v", refs, err)
	}

	// Hover comes back as text, fences dropped; and it shows the document
	// as the server has it — the content of the request, also after a change.
	text, _, err := m.Hover(bg, req)
	if err != nil || text != "one\ntwo\ndocs *here*" {
		t.Errorf("Hover = %q, %v", text, err)
	}
	req.Content = []byte("three\n")
	req.Start = false // a running server answers passive requests too
	if text, _, _ := m.Hover(bg, req); text != "three\ndocs *here*" {
		t.Errorf("Hover after a change = %q", text)
	}

	// One process for all of it, and none after Close.
	pid := readPids(t, pids)[0]
	m.Close()
	if !gone(pid) {
		t.Errorf("server process %d is still there after Close", pid)
	}
	if _, _, err := m.Definition(bg, Request{Path: "a.fk", Start: true}); !errors.Is(err, ErrClosed) {
		t.Errorf("request after Close: %v", err)
	}
}

func TestSlowStartFallsBackThenAnswers(t *testing.T) {
	m, _ := fakeManager(t, "slow", Options{StartWait: 100 * time.Millisecond})
	req := Request{Path: "a.fk", Start: true}
	begin := time.Now()
	if _, _, err := m.Definition(bg, req); !errors.Is(err, ErrStarting) {
		t.Fatalf("first request: %v", err)
	}
	if took := time.Since(begin); took > 900*time.Millisecond {
		t.Errorf("waited %v for a starting server", took)
	}
	// The start went on in the background.
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, _, err := m.Definition(bg, req)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrStarting) || time.Now().After(deadline) {
			t.Fatalf("still no answer: %v", err)
		}
	}
}

func TestCrashMidRequestIsAnErrorNotAHang(t *testing.T) {
	m, pids := fakeManager(t, "crash", Options{RetryAfter: time.Hour})
	req := Request{Path: "a.fk", Start: true}
	done := make(chan error, 1)
	go func() {
		_, _, err := m.Definition(bg, req)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) {
			t.Errorf("err = %v, want ErrClosed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the request hangs after the server crashed")
	}
	if !gone(readPids(t, pids)[0]) {
		t.Error("the crashed server was not reaped")
	}
	// It is not restarted at once (no crash loop), and says so quickly.
	if _, _, err := m.Hover(bg, req); !errors.Is(err, ErrClosed) {
		t.Errorf("after the crash: %v", err)
	}
}

func TestCrashedServerIsRestartedLater(t *testing.T) {
	m, pids := fakeManager(t, "crash", Options{RetryAfter: time.Millisecond})
	req := Request{Path: "a.fk", Start: true}
	m.Definition(bg, req)
	first := readPids(t, pids)[0]
	if !gone(first) {
		t.Fatal("not reaped")
	}
	time.Sleep(5 * time.Millisecond)
	if text, _, err := m.Hover(bg, req); err != nil || text != "docs *here*" {
		t.Errorf("after a restart: %q, %v", text, err)
	}
	if all := readPids(t, pids); all[len(all)-1] == first {
		t.Error("no new process")
	}
}

// A server that writes something that is not the protocol has its
// connection dropped — and must not live on: nothing would stop it later,
// and in its own process group not even a Ctrl-C reaches it.
func TestProtocolErrorKillsTheServer(t *testing.T) {
	m, pids := fakeManager(t, "stray", Options{RetryAfter: 50 * time.Millisecond})
	req := Request{Path: "a.fk", Content: []byte("x\n"), Start: true}
	if _, _, err := m.Hover(bg, req); err != nil {
		t.Fatalf("first hover: %v", err)
	}
	first := readPids(t, pids)[0]
	if !gone(first) {
		t.Errorf("server %d lives on after its connection broke", first)
	}
	time.Sleep(100 * time.Millisecond) // past RetryAfter: the next request starts another
	if text, _, err := m.Hover(bg, req); err != nil || !strings.Contains(text, "docs *here*") {
		t.Fatalf("second hover: %q, %v", text, err)
	}
	all := readPids(t, pids)
	if len(all) != 2 {
		t.Fatalf("pids = %v, want two servers", all)
	}
	m.Close()
	for _, pid := range all {
		if !gone(pid) {
			t.Errorf("process %d survived", pid)
		}
	}
}

// Documents are open in the server only while a request needs them: a file
// opened for one lookup must not stay behind as the server's copy, which
// it would answer from after the file changed on disk.
func TestDocumentsAreClosedAfterEachRequest(t *testing.T) {
	m, _ := fakeManager(t, "docs", Options{})
	a := Request{Path: "a.fk", Content: []byte("one"), Start: true}
	b := Request{Path: "sub/b.fk", Content: []byte("two"), Start: true}
	open := func(req Request) string {
		t.Helper()
		text, _, err := m.Hover(bg, req)
		if err != nil {
			t.Fatalf("hover: %v", err)
		}
		return text
	}
	if got := open(a); got != "a.fk=one" {
		t.Errorf("open during the first request: %q", got)
	}
	// a.fk was closed: the server reads it from disk again.
	if got := open(b); got != "b.fk=two" {
		t.Errorf("open during a request in another file: %q", got)
	}
	// While a request is in flight its document stays open for the others
	// (the page asks definition, references and hover at once), and new
	// content for it is sent as a change.
	done := make(chan error, 1)
	go func() {
		_, _, err := m.Definition(bg, a)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	if got := open(Request{Path: "a.fk", Content: []byte("one, edited")}); got != "a.fk=one, edited" {
		t.Errorf("during a definition: %q", got)
	}
	if err := <-done; err != nil {
		t.Fatalf("definition: %v", err)
	}
	if got := open(b); got != "b.fk=two" {
		t.Errorf("after both: %q", got)
	}
	s := m.servers["fake-ls"]
	s.docMu.Lock()
	left := len(s.docs)
	s.docMu.Unlock()
	if left != 0 {
		t.Errorf("%d documents still open", left)
	}
}

func TestProjectMarkers(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"svc/go.mod":     "module x\n",
		"svc/a/b/c.fk":   "",
		"loose/d.fk":     "",
		"svc/go.mod.d/e": "", // a directory named like a marker is not one
		"other/go.mod/f": "",
		"top.fk":         "",
		"work/go.work":   "",
		"work/mod/g.fk":  "",
	})
	m := NewManager(root, Options{Specs: []Spec{{Name: "fake-ls", Commands: [][]string{{os.Args[0]}}, Langs: map[string]string{".fk": "fake"}, Markers: []string{"go.mod", "go.work"}}}})
	defer m.Close()
	for file, want := range map[string]string{
		"svc/a/b/c.fk": "fake-ls", "svc/x.fk": "fake-ls", "work/mod/g.fk": "fake-ls",
		"loose/d.fk": "", "top.fk": "", "other/go.mod/h.fk": "", "../svc/x.fk": "",
	} {
		if got := m.ServerFor(file); got != want {
			t.Errorf("ServerFor(%s) = %q, want %q", file, got, want)
		}
	}
	// Nothing is started for a file outside every project.
	if _, _, err := m.Definition(bg, Request{Path: "loose/d.fk", Start: true}); !errors.Is(err, ErrNoServer) {
		t.Errorf("outside a project: %v", err)
	}
	// A marker at the workspace root covers everything.
	writeFiles(t, root, map[string]string{"go.work": ""})
	if got := m.ServerFor("loose/d.fk"); got != "fake-ls" {
		t.Errorf("with a marker at the root: %q", got)
	}
}

func TestStubbornServerTimesOutAndIsKilledWithItsChildren(t *testing.T) {
	m, pids := fakeManager(t, "stubborn", Options{CallTimeout: 150 * time.Millisecond})
	begin := time.Now()
	_, _, err := m.Definition(bg, Request{Path: "a.fk", Start: true})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if took := time.Since(begin); took > 3*time.Second {
		t.Errorf("the timeout took %v", took)
	}
	all := readPids(t, pids)
	if len(all) != 2 {
		t.Fatalf("pids = %v, want the server and its child", all)
	}
	begin = time.Now()
	m.Close() // shutdown is ignored: after the grace period, the group is killed
	if took := time.Since(begin); took > 4*shutdownGrace {
		t.Errorf("Close took %v", took)
	}
	for _, pid := range all {
		if !gone(pid) {
			t.Errorf("process %d survived Close", pid)
		}
	}
}

func TestServerThatFailsToStart(t *testing.T) {
	m, pids := fakeManager(t, "utf8", Options{RetryAfter: time.Hour})
	_, name, err := m.Definition(bg, Request{Path: "a.fk", Start: true})
	if err == nil || !strings.Contains(err.Error(), "utf-8") || name != "fake-ls" {
		t.Fatalf("err = %v", err)
	}
	if !gone(readPids(t, pids)[0]) {
		t.Error("a server that failed its handshake is still running")
	}
	// A command that cannot be run at all.
	bad := NewManager(t.TempDir(), Options{Specs: []Spec{{Name: "x", Commands: [][]string{{"/dev/null"}}, Langs: map[string]string{".fk": "x"}}}})
	defer bad.Close()
	if _, _, err := bad.Definition(bg, Request{Path: "a.fk", Start: true}); err == nil {
		t.Error("no error from a command that cannot run")
	}
}

func TestCloseDuringStart(t *testing.T) {
	m, pids := fakeManager(t, "slow", Options{StartWait: 10 * time.Millisecond})
	m.Definition(bg, Request{Path: "a.fk", Start: true}) // ErrStarting; the start is under way
	pid := readPids(t, pids)[0]
	begin := time.Now()
	m.Close()
	if took := time.Since(begin); took > 3*time.Second {
		t.Errorf("Close took %v", took)
	}
	if !gone(pid) {
		t.Errorf("process %d survived a Close during its start", pid)
	}
}

func TestHoverText(t *testing.T) {
	for in, want := range map[string]string{
		`null`:                 "",
		`{"contents":"plain"}`: "plain",
		`{"contents":{"kind":"plaintext","value":"a\r\nb  "}}`:                                        "a\nb",
		`{"contents":{"language":"go","value":"func F()"}}`:                                           "func F()",
		`{"contents":["one",{"language":"go","value":"two"}]}`:                                        "one\n\ntwo",
		"{\"contents\":{\"kind\":\"markdown\",\"value\":\"```go\\nfunc F()\\n```\\n\\n<b>doc</b>\"}}": "func F()\n\n<b>doc</b>",
		`{"contents":42}`: "",
		// gleam passes doc comments on with the space after "///".
		"{\"contents\":{\"kind\":\"markdown\",\"value\":\"```gleam\\nfn(Int, Int) -> Int\\n```\\n Takes `percent` off an amount.\\n More here.\\n\"}}": "fn(Int, Int) -> Int\nTakes `percent` off an amount.\nMore here.",
		// Code keeps its indentation: inside a fence, and as an indented
		// block within the prose.
		"{\"contents\":\"```go\\nfunc F() {\\n\\tx()\\n}\\n```\\n Doc:\\n\\n     indented code\\n back\"}": "func F() {\n\tx()\n}\nDoc:\n\n    indented code\nback",
	} {
		if got := hoverText([]byte(in)); got != want {
			t.Errorf("hoverText(%s) = %q, want %q", in, got, want)
		}
	}
	long := hoverText([]byte(`{"contents":"` + strings.Repeat("é", maxHover) + `"}`))
	if len(long) > maxHover+3 || !strings.HasSuffix(long, "…") {
		t.Errorf("long hover: %d bytes", len(long))
	}
}

func TestURIs(t *testing.T) {
	uri := fileURI("/tmp/a b/münze#1.go")
	if uri != "file:///tmp/a%20b/m%C3%BCnze%231.go" {
		t.Errorf("fileURI = %s", uri)
	}
	if p, ok := uriPath(uri); !ok || p != "/tmp/a b/münze#1.go" {
		t.Errorf("uriPath = %q, %v", p, ok)
	}
	for _, bad := range []string{"https://example.com/x.go", "untitled:Untitled-1", "", "file://"} {
		if _, ok := uriPath(bad); ok {
			t.Errorf("uriPath(%q) accepted", bad)
		}
	}
	m := NewManager("/work/repo", Options{})
	for in, want := range map[string]string{
		"/work/repo/a/b.go": "a/b.go", "/work/repo": "", "/work/repo2/x.go": "", "/work/x.go": "", "/work/repo/../x.go": "",
	} {
		got, ok := m.relative(filepath.Clean(in))
		if got != want || ok != (want != "") {
			t.Errorf("relative(%q) = %q, %v", in, got, ok)
		}
	}
}
