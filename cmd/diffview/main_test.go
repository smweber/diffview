package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/smweber/diffview/internal/comments"
	"github.com/smweber/diffview/internal/jjtest"
	"github.com/smweber/diffview/skill"
)

func TestParseArgsMixesFlagsAndRevsets(t *testing.T) {
	fs := flag.NewFlagSet("diffview", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	port := fs.Int("port", 0, "")
	noOpen := fs.Bool("no-open", false, "")
	got, err := parseArgs(fs, []string{"@-", "--no-open", "main..@", "--port", "8123"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"@-", "main..@"}) || *port != 8123 || !*noOpen {
		t.Errorf("revsets = %v, port = %d, noOpen = %v", got, *port, *noOpen)
	}
	if _, err := parseArgs(fs, []string{"--bogus"}); err == nil {
		t.Error("unknown flag accepted")
	}
	if got, err := parseArgs(fs, nil); err != nil || len(got) != 0 {
		t.Errorf("no args: %v %v", got, err)
	}
}

func TestDefaultPortIsStablePerRepo(t *testing.T) {
	a, b := defaultPort("/home/u/src/one"), defaultPort("/home/u/src/two")
	if a != defaultPort("/home/u/src/one") || a == b {
		t.Errorf("ports %d, %d", a, b)
	}
	for _, p := range []int{a, b, defaultPort(""), defaultPort("/")} {
		if p < 20000 || p >= 60000 {
			t.Errorf("port %d out of range", p)
		}
	}
}

func TestListenFallsBackWhenTheDefaultPortIsTaken(t *testing.T) {
	first, err := listen(0, "/some/repo", io.Discard)
	if err != nil {
		t.Skipf("default port unavailable here: %v", err)
	}
	defer first.Close()
	var said bytes.Buffer
	second, err := listen(0, "/some/repo", &said)
	if err != nil {
		t.Fatalf("no fallback: %v", err)
	}
	defer second.Close()
	if first.Addr().String() == second.Addr().String() {
		t.Error("two listeners on one address")
	}
	if !strings.Contains(said.String(), "in use") {
		t.Errorf("the fallback was not explained: %q", said.String())
	}
}

// --help is what an agent told to "show the diff with diffview" reads, once.
// It has to say enough on one screen, on stdout, and exit 0.
func TestHelpFitsOneScreen(t *testing.T) {
	for _, flag := range []string{"--help", "-h", "-help"} {
		var stdout, stderr bytes.Buffer
		if code := run([]string{flag}, &stdout, &stderr); code != 0 {
			t.Errorf("%s: exit code %d", flag, code)
		}
		if stdout.String() != help || stderr.Len() != 0 {
			t.Errorf("%s: stdout %q, stderr %q", flag, stdout.String(), stderr.String())
		}
	}
	// Also in the middle of other arguments.
	var stdout, stderr bytes.Buffer
	if code := run([]string{"@-", "--wait", "--help"}, &stdout, &stderr); code != 0 || stdout.String() != help {
		t.Errorf("help among other arguments: exit %d, stdout %q", code, stdout.String())
	}

	lines := strings.Split(strings.TrimSuffix(help, "\n"), "\n")
	if len(lines) > 25 {
		t.Errorf("help is %d lines; the budget is 25", len(lines))
	}
	for i, l := range lines {
		if n := len([]rune(l)); n > 80 {
			t.Errorf("help line %d is %d columns wide: %q", i+1, n, l)
		}
		if strings.TrimRight(l, " \t") != l || strings.Contains(l, "\t") {
			t.Errorf("help line %d has trailing space or a tab: %q", i+1, l)
		}
	}
	if !strings.HasSuffix(help, "\n") || strings.HasSuffix(help, "\n\n") {
		t.Error("help must end with exactly one newline")
	}
	for _, want := range []string{
		"jj (Jujutsu)", "jj workspace", "revsets, not git refs", "usage: diffview [flags] [revset...]",
		"\n  diffview  ", "diffview @-", "'trunk()..@'", "contiguous", "diffview --wait @",
		"--wait ", "--port N", "--no-open", "--scan-interval D", "--no-lsp", "language server",
		"--install-skill", "--skill-dir D",
		"For coding agents", "Finish review", "markdown on stdout", "exits 0", "stderr", "timeout", "background",
		"open/xdg-open", "prints the URL", ".jj/diffview/",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("help does not mention %q", want)
		}
	}
	// Flags are shown the way people type them.
	if m := regexp.MustCompile(`(?m)^\s+-[a-z]`).FindString(help); m != "" {
		t.Errorf("a flag is listed with a single dash: %q", m)
	}
}

// What opens the browser: $BROWSER first (with its arguments, the URL in
// place of %s or at the end), then open, then xdg-open.
func TestBrowserCommand(t *testing.T) {
	const url = "http://127.0.0.1:1234/"
	have := func(names ...string) func(string) (string, error) {
		return func(name string) (string, error) {
			for _, n := range names {
				if n == name {
					return "/bin/" + name, nil
				}
			}
			return "", exec.ErrNotFound
		}
	}
	for _, c := range []struct {
		browser string
		onPath  []string
		want    string // argv joined by spaces; "" = nothing to run
	}{
		{"", []string{"open", "xdg-open"}, "/bin/open " + url},
		{"", []string{"xdg-open"}, "/bin/xdg-open " + url},
		{"", nil, ""},
		{"firefox", []string{"firefox", "open"}, "/bin/firefox " + url},
		{"firefox --new-tab", []string{"firefox"}, "/bin/firefox --new-tab " + url},
		{"w3m %s -o x", []string{"w3m"}, "/bin/w3m " + url + " -o x"},
		{"lynx:firefox", []string{"lynx", "firefox"}, "/bin/lynx " + url},
		{"gone", []string{"xdg-open"}, "/bin/xdg-open " + url}, // $BROWSER not installed
	} {
		getenv := func(string) string { return c.browser }
		_, argv, ok := browserCommand(url, getenv, have(c.onPath...))
		if got := strings.Join(argv, " "); got != c.want || ok != (c.want != "") {
			t.Errorf("BROWSER=%q, PATH has %v: %q (ok=%v), want %q", c.browser, c.onPath, got, ok, c.want)
		}
	}
}

// --version works anywhere (no jj repo needed) and prints one line: the
// release build's tag when there is one.
func TestVersion(t *testing.T) {
	check := func(want string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := run([]string{"--version"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
			t.Errorf("exit %d, stderr %q", code, stderr.String())
		}
		got := stdout.String()
		if !strings.HasPrefix(got, "diffview "+want) || strings.Count(got, "\n") != 1 {
			t.Errorf("stdout = %q, want one line starting %q", got, "diffview "+want)
		}
	}
	check("") // whatever this build is: a version, or "dev"
	old := version
	defer func() { version = old }()
	version = "v1.2.3"
	check("v1.2.3\n")
}

func TestInstallSkill(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--install-skill", "--skill-dir", dir}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	path := filepath.Join(dir, "diffview", "SKILL.md")
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, skill.Content) {
		t.Errorf("SKILL.md not installed: %v", err)
	}
	if want := "installed the diffview skill: " + path + "\n"; stdout.String() != want {
		t.Errorf("stdout %q, want %q", stdout.String(), want)
	}
	stdout.Reset()
	run([]string{"--install-skill", "--skill-dir", dir}, &stdout, &stderr)
	if !strings.HasPrefix(stdout.String(), "the diffview skill is up to date") {
		t.Errorf("second run: %q", stdout.String())
	}
	// The default is ~/.claude/skills.
	home := t.TempDir()
	t.Setenv("HOME", home)
	stdout.Reset()
	if code := run([]string{"--install-skill"}, &stdout, &stderr); code != 0 {
		t.Fatalf("default dir: exit %d, %s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "diffview", "SKILL.md")); err != nil {
		t.Errorf("default dir: %v", err)
	}
	for _, args := range [][]string{{"--skill-dir", dir}, {"--install-skill", "@-"}} {
		stderr.Reset()
		if code := run(args, &stdout, &stderr); code != exitUsage || !strings.Contains(stderr.String(), "see diffview --help") {
			t.Errorf("%v: exit %d, stderr %q", args, code, stderr.String())
		}
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"--bogus"}, {"--port", "abc"}, {"@", "--scan-interval", "soon"}, {"--port"}} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Errorf("%v: exit code %d, want 2", args, code)
		}
		if stdout.Len() != 0 {
			t.Errorf("%v: wrote to stdout: %q", args, stdout.String())
		}
		lines := strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n")
		if len(lines) != 2 || !strings.HasPrefix(lines[0], "diffview: ") || lines[1] != "see diffview --help" {
			t.Errorf("%v: stderr = %q", args, stderr.String())
		}
	}
}

func TestOutsideARepository(t *testing.T) {
	if _, err := exec.LookPath("jj"); err != nil {
		t.Skip("jj not installed")
	}
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--no-open", "--wait"}, &stdout, &stderr); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "not inside a jj repository") {
		t.Errorf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}
}

// buildBinary compiles the command once per test that needs the real thing.
func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "diffview")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// waiting is a running `diffview --wait`.
type waiting struct {
	cmd    *exec.Cmd
	dir    string // the repository
	url    string
	stdout syncBuffer
	stderr *lockedBuffer
	done   chan error
}

// syncBuffer is a buffer the test may read while the process still writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Len() int { return len(b.String()) }

// lockedBuffer collects stderr, and hands its lines to whoever waits.
type lockedBuffer struct {
	lines chan string
	all   syncBuffer
}

// startWaiting runs `diffview --wait --no-open <args>` in a fresh jjtest
// repo and waits for the URL on stderr.
func startWaiting(t *testing.T, args ...string) *waiting {
	t.Helper()
	bin := buildBinary(t)
	dir := jjtest.NewRepo(t) // also points JJ_CONFIG at a test config
	w := &waiting{dir: dir, done: make(chan error, 1), stderr: &lockedBuffer{lines: make(chan string, 64)}}
	w.cmd = exec.Command(bin, append([]string{"--wait", "--no-open"}, args...)...)
	w.cmd.Dir = dir
	w.cmd.Stdout = &w.stdout
	pipe, err := w.cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.cmd.Process.Kill() })
	read := make(chan struct{})
	go func() {
		defer close(read)
		sc := bufio.NewScanner(pipe)
		for sc.Scan() {
			w.stderr.all.Write([]byte(sc.Text() + "\n"))
			select {
			case w.stderr.lines <- sc.Text():
			default:
			}
		}
	}()
	go func() {
		<-read // Wait closes the pipe; read it dry first
		w.done <- w.cmd.Wait()
	}()
	deadline := time.After(30 * time.Second)
	for w.url == "" {
		select {
		case l := <-w.stderr.lines:
			if strings.HasPrefix(l, "http://127.0.0.1:") {
				w.url = strings.TrimSuffix(l, "/")
			}
		case err := <-w.done:
			t.Fatalf("diffview exited early: %v\n%s", err, w.stderr.all.String())
		case <-deadline:
			t.Fatal("no URL on stderr within 30s")
		}
	}
	return w
}

// exit waits for the process and returns its exit code.
func (w *waiting) exit(t *testing.T) int {
	t.Helper()
	select {
	case err := <-w.done:
		if err == nil {
			return 0
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		t.Fatal(err)
	case <-time.After(20 * time.Second):
		t.Fatalf("diffview --wait did not exit\nstderr:\n%s", w.stderr.all.String())
	}
	return -1
}

func (w *waiting) request(t *testing.T, method, path string, body any, out any) int {
	t.Helper()
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	req, _ := http.NewRequest(method, w.url+path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil {
		if s, ok := out.(*string); ok {
			*s = string(raw)
		} else if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, raw)
		}
	}
	return res.StatusCode
}

// The whole hand-over, as an agent experiences it: run the command, a human
// comments and clicks Finish (here: the same HTTP requests), the review is
// what comes out of stdout — all of it, and nothing else.
func TestWaitPrintsTheReviewAndExits(t *testing.T) {
	w := startWaiting(t, "@-")

	// What the page does: read the selection, comment on it, finish.
	var diff struct {
		ToCommit string `json:"toCommit"`
		Changes  []struct {
			ChangeID    string `json:"changeId"`
			CommitID    string `json:"commitId"`
			Description string `json:"description"`
		} `json:"changes"`
	}
	if code := w.request(t, "GET", "/api/diff", nil, &diff); code != 200 || len(diff.Changes) != 1 {
		t.Fatalf("GET /api/diff = %d %+v", code, diff)
	}
	ch := diff.Changes[0]
	changes := []map[string]string{{"changeId": ch.ChangeID, "commitId": ch.CommitID, "description": ch.Description}}
	comment := map[string]any{
		"kind": "line", "from": ch.ChangeID, "to": ch.ChangeID, "changes": changes, "commit": diff.ToCommit,
		"path": "a.txt", "side": "new", "line": 2, "endLine": 2, "sig": "", "quote": []string{"2"},
		"body": "Spell it out: two.",
	}
	var saved struct {
		ID string `json:"id"`
	}
	if code := w.request(t, "POST", "/api/comments", comment, &saved); code != 201 || saved.ID == "" {
		t.Fatalf("POST /api/comments = %d", code)
	}
	if code := w.request(t, "PUT", "/api/review", map[string]string{"body": "One nit."}, nil); code != 200 {
		t.Fatalf("PUT /api/review = %d", code)
	}
	var review struct {
		Wait     bool `json:"wait"`
		Finished bool `json:"finished"`
	}
	if w.request(t, "GET", "/api/review", nil, &review); !review.Wait || review.Finished {
		t.Errorf("review before finishing = %+v", review)
	}
	var exported string
	w.request(t, "GET", "/api/review/export", nil, &exported)
	if w.stdout.Len() != 0 {
		t.Fatalf("stdout before the review was finished: %q", w.stdout.String())
	}

	var fin struct {
		Markdown string `json:"markdown"`
		Wait     bool   `json:"wait"`
	}
	if code := w.request(t, "POST", "/api/review/finish", map[string]any{"changes": changes}, &fin); code != 200 || !fin.Wait {
		t.Fatalf("POST /api/review/finish = %d %+v", code, fin)
	}
	if code := w.exit(t); code != 0 {
		t.Errorf("exit code %d, want 0\nstderr:\n%s", code, w.stderr.all.String())
	}
	want := "# Code review\n\n" + comments.Convention + "\n\nReviewed: `" + ch.ChangeID[:8] + "` \"second\"\n\n" +
		"## Overall comment\n\n> One nit.\n\n## a.txt\n\n" +
		"### a.txt:2 (new side, change " + ch.ChangeID[:8] + ")\n\n```txt\n2\n```\n\n> Spell it out: two.\n"
	if got := w.stdout.String(); got != want {
		t.Errorf("stdout:\n%q\nwant:\n%q", got, want)
	}
	if fin.Markdown != want || exported != want {
		t.Errorf("the page's copy, the export and stdout differ:\nfinish %q\nexport %q", fin.Markdown, exported)
	}
	stderr := w.stderr.all.String()
	if !strings.Contains(stderr, w.url+"/\n") || !strings.Contains(stderr, "review sent") {
		t.Errorf("stderr = %q", stderr)
	}
	// The comments moved to the archive; the next run starts clean.
	root := w.cmd.Dir
	// stderr says where the copy is, for the human and for the agent.
	if m := regexp.MustCompile(`a copy is in (\S+\.md)`).FindStringSubmatch(stderr); m == nil {
		t.Errorf("no archive path on stderr: %q", stderr)
	} else if data, err := os.ReadFile(m[1]); err != nil || string(data) != want {
		t.Errorf("the copy named on stderr (%s): %v\n%s", m[1], err, data)
	}
	if data, err := os.ReadFile(filepath.Join(root, ".jj", "diffview", "comments.json")); err != nil || strings.Contains(string(data), "Spell it out") {
		t.Errorf("comments.json after finishing: %v\n%s", err, data)
	}
	archived, _ := filepath.Glob(filepath.Join(root, ".jj", "diffview", "reviews", "*.md"))
	if len(archived) != 1 {
		t.Fatalf("archived reviews: %v", archived)
	}
	if data, _ := os.ReadFile(archived[0]); string(data) != want {
		t.Errorf("archived markdown = %q", data)
	}
}

// Under --wait the session ends with "Finish review": the page cannot stop
// diffview and leave the agent without a review.
func TestWaitCannotBeQuit(t *testing.T) {
	w := startWaiting(t)
	var info struct {
		Quit bool `json:"quit"`
	}
	if w.request(t, "GET", "/api/info", nil, &info); info.Quit {
		t.Error("info offers quit under --wait")
	}
	if code := w.request(t, "POST", "/api/quit", struct{}{}, nil); code != http.StatusNotFound {
		t.Errorf("quit under --wait = %d, want 404", code)
	}
	if code := w.request(t, "GET", "/api/review", nil, nil); code != http.StatusOK {
		t.Errorf("the server is gone after a refused quit: %d", code)
	}
}

func TestWaitWithNoCommentsSaysSo(t *testing.T) {
	w := startWaiting(t)
	if code := w.request(t, "POST", "/api/review/finish", nil, nil); code != 200 {
		t.Fatalf("finish = %d", code)
	}
	if code := w.exit(t); code != 0 {
		t.Errorf("exit code %d", code)
	}
	if got := w.stdout.String(); got != "# Code review\n\nNo comments — the changes look good.\n" {
		t.Errorf("stdout = %q", got)
	}
}

// Ctrl-C is not a review: nothing on stdout, a non-zero exit, and the
// comments made so far are still there for the next run.
func TestWaitInterrupted(t *testing.T) {
	w := startWaiting(t)
	var diff struct {
		ToCommit string `json:"toCommit"`
		Changes  []struct {
			ChangeID string `json:"changeId"`
			CommitID string `json:"commitId"`
		} `json:"changes"`
	}
	w.request(t, "GET", "/api/diff", nil, &diff)
	ch := diff.Changes[0]
	comment := map[string]any{
		"kind": "file", "from": ch.ChangeID, "to": ch.ChangeID, "commit": diff.ToCommit, "path": "sub/b.txt",
		"changes": []map[string]string{{"changeId": ch.ChangeID, "commitId": ch.CommitID}}, "body": "half a review",
	}
	if code := w.request(t, "POST", "/api/comments", comment, nil); code != 201 {
		t.Fatalf("POST /api/comments = %d", code)
	}
	// An open page: its event stream must not hold the exit up.
	res, err := http.Get(w.url + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	if err := w.cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if code := w.exit(t); code != 130 {
		t.Errorf("exit code %d, want 130", code)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("exit took %v", took)
	}
	if w.stdout.Len() != 0 {
		t.Errorf("stdout after Ctrl-C: %q", w.stdout.String())
	}
	if !strings.Contains(w.stderr.all.String(), "interrupted") {
		t.Errorf("stderr = %q", w.stderr.all.String())
	}
	data, err := os.ReadFile(filepath.Join(w.cmd.Dir, ".jj", "diffview", "comments.json"))
	if err != nil || !strings.Contains(string(data), "half a review") {
		t.Errorf("comments.json after Ctrl-C: %v\n%s", err, data)
	}
}

// Without --wait the URL is the one thing on stdout, as before.
func TestWithoutWaitTheURLGoesToStdout(t *testing.T) {
	bin := buildBinary(t)
	dir := jjtest.NewRepo(t)
	cmd := exec.Command(bin, "--no-open")
	cmd.Dir = dir
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	line := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(pipe)
		if sc.Scan() {
			line <- sc.Text()
		}
	}()
	select {
	case l := <-line:
		if !regexp.MustCompile(`^http://127\.0\.0\.1:\d+/$`).MatchString(l) {
			t.Errorf("first line of stdout = %q", l)
		}
		// "Finish" here archives and the server carries on.
		res, err := http.Post(strings.TrimSuffix(l, "/")+"/api/review/finish", "application/json", strings.NewReader("{}"))
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("finish without --wait: %v %v", res, err)
		}
		res.Body.Close()
		if res, err := http.Get(l + "api/review"); err != nil || res.StatusCode != 200 {
			t.Errorf("the server stopped after finish without --wait: %v", err)
		}
		// The page says which repository this is, and may stop diffview.
		res, err = http.Get(l + "api/info")
		if err != nil {
			t.Fatal(err)
		}
		var info struct {
			Root string `json:"root"`
			Quit bool   `json:"quit"`
		}
		json.NewDecoder(res.Body).Decode(&info)
		res.Body.Close()
		if real, _ := filepath.EvalSymlinks(dir); (info.Root != dir && info.Root != real) || !info.Quit {
			t.Errorf("info = %+v, want root %s and quit", info, dir)
		}
		res, err = http.Post(l+"api/quit", "application/json", strings.NewReader("{}"))
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("quit: %v %v", res, err)
		}
		res.Body.Close()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("after quit: %v, want exit 0", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("diffview did not exit after quit")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no URL on stdout within 30s")
	}
}

// The reader of stdout is gone by the time the review is finished (the
// agent's tool call timed out, say). diffview must not die of SIGPIPE with
// the page saying "sent": it reports the failure, says where the review
// is, and exits 1.
func TestWaitWithStdoutClosed(t *testing.T) {
	bin := buildBinary(t)
	dir := jjtest.NewRepo(t)
	r, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "--wait", "--no-open", "@-")
	cmd.Dir = dir
	cmd.Stdout = wr
	var stderr syncBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	wr.Close()
	r.Close() // nobody will ever read the review
	url := ""
	for deadline := time.Now().Add(30 * time.Second); url == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if m := regexp.MustCompile(`http://127\.0\.0\.1:\d+`).FindString(stderr.String()); m != "" && strings.Contains(stderr.String(), "waiting") {
			url = m
		}
	}
	if url == "" {
		t.Fatalf("no URL on stderr: %q", stderr.String())
	}
	post := func(path, body string) int {
		res, err := http.Post(url+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	req, _ := http.NewRequest("PUT", url+"/api/review", strings.NewReader(`{"body":"only an overall comment"}`))
	req.Header.Set("Content-Type", "application/json")
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 200 {
		t.Fatalf("PUT /api/review: %v %v", res, err)
	}
	if code := post("/api/review/finish", "{}"); code != 200 {
		t.Fatalf("finish = %d", code)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		ee, ok := err.(*exec.ExitError)
		if !ok || ee.ExitCode() != 1 {
			t.Errorf("exit: %v, want exit status 1 (not a signal)", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("diffview did not exit")
	}
	out := stderr.String()
	m := regexp.MustCompile(`it is saved in (\S+\.md)`).FindStringSubmatch(out)
	if !strings.Contains(out, "could not be written to stdout") || m == nil {
		t.Fatalf("stderr = %q", out)
	}
	if data, err := os.ReadFile(m[1]); err != nil || !strings.Contains(string(data), "> only an overall comment") {
		t.Errorf("the saved review (%s): %v\n%s", m[1], err, data)
	}
}

// childrenOf lists the pids of a process's children (Linux /proc). The
// kernel files them under the thread that forked them.
func childrenOf(pid int) []int {
	files, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", pid))
	var out []int
	for _, file := range files {
		data, _ := os.ReadFile(file)
		for _, f := range strings.Fields(string(data)) {
			if n, err := strconv.Atoi(f); err == nil {
				out = append(out, n)
			}
		}
	}
	return out
}

// A language server started by a lookup must not outlive diffview, however
// it ends; and --no-lsp must start none at all.
func TestLanguageServersAreStoppedOnExit(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	if _, err := os.Stat("/proc/self/task"); err != nil {
		t.Skip("no /proc to look for child processes in")
	}
	for _, c := range []struct {
		name string
		args []string
		want bool // a server is started
	}{{"default", nil, true}, {"--no-lsp", []string{"--no-lsp"}, false}} {
		t.Run(c.name, func(t *testing.T) {
			w := startWaiting(t, c.args...)
			var diff struct {
				Changes []struct {
					Parents []string `json:"parents"`
				} `json:"changes"`
			}
			w.request(t, "GET", "/api/diff", nil, &diff)
			// gopls is used only inside a Go module: one on disk (not
			// snapshotted — only the disk is looked at for it).
			if err := os.WriteFile(filepath.Join(w.dir, "go.mod"), []byte("module example.com/c\n\ngo 1.21\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			// c.go is in the parent commit and unchanged on disk.
			lookup := map[string]any{"rev": diff.Changes[0].Parents[0], "path": "c.go", "line": 1, "col": 8, "name": "c"}
			var resp struct {
				Engine string `json:"engine"`
			}
			if code := w.request(t, "POST", "/api/nav/definition", lookup, &resp); code != 200 || resp.Engine == "" {
				t.Fatalf("POST /api/nav/definition = %d %+v\n%s", code, resp, w.stderr.all.String())
			}
			var kids []int
			for i := 0; i < 100 && c.want && len(kids) == 0; i++ {
				time.Sleep(50 * time.Millisecond)
				kids = childrenOf(w.cmd.Process.Pid)
			}
			if !c.want {
				time.Sleep(300 * time.Millisecond)
				kids = childrenOf(w.cmd.Process.Pid)
			}
			if (len(kids) > 0) != c.want {
				t.Fatalf("child processes = %v, want a language server: %v", kids, c.want)
			}
			if err := w.cmd.Process.Signal(syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			if code := w.exit(t); code != 130 {
				t.Errorf("exit code %d, want 130", code)
			}
			if took := time.Since(start); took > 8*time.Second {
				t.Errorf("exit took %v", took)
			}
			for _, pid := range kids {
				// Reaped by diffview before it exited: the pid is free.
				if err := syscall.Kill(pid, 0); err == nil {
					t.Errorf("language server process %d outlived diffview", pid)
				}
			}
		})
	}
}
