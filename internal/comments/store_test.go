package comments

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// line returns a valid line comment; tests change what they are about.
func line(path string, n int, body string) Comment {
	return Comment{
		Kind: KindLine, From: "kkmpptxz", To: "kkmpptxz",
		Changes: []ChangeRef{{ChangeID: "kkmpptxzrspx", CommitID: "0123abcd", Description: "Add retry logic"}},
		Commit:  "0123abcd", Path: path, Side: SideNew, Line: n, EndLine: n,
		Sig: "abc", Quote: []string{"x := 1"}, Body: body,
	}
}

func newStore(t *testing.T) *Store {
	t.Helper()
	return Open(filepath.Join(t.TempDir(), ".jj"))
}

func mustAdd(t *testing.T, s *Store, c Comment) Comment {
	t.Helper()
	saved, err := s.Add(c)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestStoreCRUD(t *testing.T) {
	s := newStore(t)
	doc, err := s.Load()
	if err != nil || len(doc.Comments) != 0 || doc.Comments == nil || doc.Version != Version {
		t.Fatalf("missing file: %+v %v", doc, err)
	}

	in := line("src/a.go", 3, "why?\r\nsecond line  \n\n")
	in.ID, in.Created = "chosen-by-client", "1999-01-01T00:00:00Z"
	a := mustAdd(t, s, in)
	if a.ID == "" || a.ID == "chosen-by-client" || a.Created == in.Created || a.Created != a.Updated {
		t.Errorf("id and times must be the store's: %+v", a)
	}
	if a.Body != "why?\nsecond line" {
		t.Errorf("body = %q", a.Body)
	}
	b := mustAdd(t, s, line("src/b.go", 9, "second"))
	if a.ID == b.ID {
		t.Error("duplicate id")
	}

	s.now = func() time.Time { return time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC) }
	edited, err := s.Edit(a.ID, "better")
	if err != nil || edited.Body != "better" || edited.Updated != "2030-01-02T03:04:05Z" || edited.Created != a.Created || edited.Line != 3 {
		t.Errorf("edit = %+v, %v", edited, err)
	}
	if _, err := s.Edit("nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("edit of unknown id: %v", err)
	}
	if _, err := s.Edit(a.ID, "  \n"); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty edit: %v", err)
	}
	if rev, err := s.SetReview("overall\n"); err != nil || rev.Body != "overall" {
		t.Errorf("review = %+v, %v", rev, err)
	}

	// A second store on the same directory — a restart, another port —
	// sees it all.
	again := Open(filepath.Dir(s.Dir()))
	doc, err = again.Load()
	if err != nil || len(doc.Comments) != 2 || doc.Comments[0].Body != "better" || doc.Review.Body != "overall" {
		t.Fatalf("reloaded: %+v %v", doc, err)
	}
	if err := again.Delete(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := again.Delete(a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
	doc, _ = s.Load()
	if len(doc.Comments) != 1 || doc.Comments[0].ID != b.ID {
		t.Errorf("after delete: %+v", doc.Comments)
	}
}

func TestStoreFileIsVersionedJSONWithoutLeftovers(t *testing.T) {
	s := newStore(t)
	for i := 0; i < 5; i++ {
		mustAdd(t, s, line("a.go", i+1, "c"))
		data, err := os.ReadFile(s.file())
		if err != nil {
			t.Fatal(err)
		}
		var doc Document
		if err := json.Unmarshal(data, &doc); err != nil || doc.Version != Version || len(doc.Comments) != i+1 {
			t.Fatalf("after %d adds the file is %v / %+v", i+1, err, doc)
		}
	}
	// Beside the file itself only the lock file (see lockDir).
	entries, _ := os.ReadDir(s.Dir())
	if len(entries) != 2 || entries[0].Name() != "comments.json" || entries[1].Name() != "lock" {
		t.Errorf("temp files left behind: %v", entries)
	}
}

func TestValidation(t *testing.T) {
	s := newStore(t)
	for name, change := range map[string]func(*Comment){
		"empty body":        func(c *Comment) { c.Body = " \n " },
		"long body":         func(c *Comment) { c.Body = strings.Repeat("x", MaxBody+1) },
		"no path":           func(c *Comment) { c.Path = "" },
		"absolute path":     func(c *Comment) { c.Path = "/etc/passwd" },
		"dotdot path":       func(c *Comment) { c.Path = "a/../../b" },
		"dot segment":       func(c *Comment) { c.Path = "./a" },
		"nul in path":       func(c *Comment) { c.Path = "a\x00b" },
		"trailing slash":    func(c *Comment) { c.Path = "dir/" },
		"bad side":          func(c *Comment) { c.Side = "left" },
		"bad kind":          func(c *Comment) { c.Kind = "thread" },
		"line zero":         func(c *Comment) { c.Line = 0 },
		"negative line":     func(c *Comment) { c.Line, c.EndLine = -1, 4 },
		"reversed range":    func(c *Comment) { c.Line, c.EndLine = 5, 4 },
		"no quote":          func(c *Comment) { c.Quote = nil },
		"quote too long":    func(c *Comment) { c.Quote = []string{"a", "b"} },
		"multi-line quote":  func(c *Comment) { c.Quote = []string{"a\nb"} },
		"revset as ref":     func(c *Comment) { c.To = "all()" },
		"flag as ref":       func(c *Comment) { c.From = "--help" },
		"no commit":         func(c *Comment) { c.Commit = "" },
		"commit expression": func(c *Comment) { c.Commit = "@-" },
		"no changes":        func(c *Comment) { c.Changes = nil },
		"bad change id":     func(c *Comment) { c.Changes[0].ChangeID = "x y" },
		"too many changes":  func(c *Comment) { c.Changes = make([]ChangeRef, MaxChanges+1) },
		"long sig":          func(c *Comment) { c.Sig = strings.Repeat("s", 65) },
	} {
		c := line("a.go", 1, "body")
		change(&c)
		if _, err := s.Add(c); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	if doc, _ := s.Load(); len(doc.Comments) != 0 {
		t.Errorf("invalid comments were stored: %+v", doc.Comments)
	}

	// What is allowed, and how it is tidied.
	file := line("dir with space/ünï.go", 7, "whole file")
	file.Kind, file.Side, file.Quote = KindFile, "", []string{"ignored"}
	saved := mustAdd(t, s, file)
	if saved.Line != 0 || saved.EndLine != 0 || len(saved.Quote) != 0 || saved.Side != SideNew {
		t.Errorf("file comment = %+v", saved)
	}
	old := line("a.go", 2, "deleted")
	old.Side, old.Commit = SideOld, "aaaa1111,bbbb2222"
	old.Changes[0].Description = "  subject\nbody  "
	old.Line, old.EndLine, old.Quote = 2, 4, []string{strings.Repeat("é", MaxQuoteLine+50), "", "x"}
	saved = mustAdd(t, s, old)
	if saved.Changes[0].Description != "subject" || len([]rune(saved.Quote[0])) != MaxQuoteLine || !strings.HasSuffix(saved.Quote[0], CutMark) || saved.Quote[1] != "" {
		t.Errorf("old-side comment = %+v", saved)
	}
}

func TestCorruptFileIsSetAsideNotLost(t *testing.T) {
	s := newStore(t)
	os.MkdirAll(s.Dir(), 0o755)
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(s.file(), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"version": 1, "comments": [{"id": "c1", "body": "half a`)
	doc, err := s.Load()
	if err != nil || len(doc.Comments) != 0 {
		t.Fatalf("corrupt file: %+v, %v", doc, err)
	}
	bak, err := os.ReadFile(s.file() + ".bak")
	if err != nil || !strings.Contains(string(bak), "half a") {
		t.Fatalf("no backup of the corrupt file: %v", err)
	}
	if w := s.Warning(); !strings.Contains(w, "comments.json.bak") || !strings.Contains(w, "not valid JSON") {
		t.Errorf("warning = %q", w)
	}
	// Work goes on, and the backup is left alone.
	mustAdd(t, s, line("a.go", 1, "fresh"))
	if again, _ := os.ReadFile(s.file() + ".bak"); string(again) != string(bak) {
		t.Error("the backup was overwritten")
	}

	// A file from a newer diffview is not understood either — and must not
	// replace the first backup.
	write(`{"version": 99, "comments": []}`)
	if _, err := s.Add(line("a.go", 1, "after")); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(s.file() + ".bak"); string(again) != string(bak) {
		t.Error("the first backup was replaced by the second")
	}
	baks, _ := filepath.Glob(s.file() + ".bak.*")
	if len(baks) != 1 {
		t.Fatalf("second backup: %v", baks)
	}
	if data, _ := os.ReadFile(baks[0]); !strings.Contains(string(data), `"version": 99`) {
		t.Errorf("second backup holds %s", data)
	}
	if w := s.Warning(); !strings.Contains(w, "version 99") {
		t.Errorf("warning = %q", w)
	}
	if doc, _ := s.Load(); len(doc.Comments) != 1 || doc.Comments[0].Body != "after" {
		t.Errorf("after recovery: %+v", doc.Comments)
	}
}

func TestUnreadableFileIsAnErrorNotAnEmptyReview(t *testing.T) {
	s := newStore(t)
	// A directory where the file should be: reading fails, and nothing may
	// be written over it.
	if err := os.MkdirAll(s.file(), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err == nil {
		t.Error("Load succeeded on an unreadable file")
	}
	if _, err := s.Add(line("a.go", 1, "x")); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("Add: %v", err)
	}
}

func TestArchiveOnFinishAndDiscard(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	render := func(doc Document) (string, error) {
		return fmt.Sprintf("review with %d comments\n", len(doc.Comments)), nil
	}

	// Nothing to archive: no file is written.
	md, archive, err := s.Archive("finished", ArchiveOptions{}, render)
	if err != nil || archive != "" || md != "review with 0 comments\n" {
		t.Fatalf("empty archive: %q %q %v", md, archive, err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir(), "reviews")); !os.IsNotExist(err) {
		t.Error("an empty review left an archive")
	}

	mustAdd(t, s, line("a.go", 1, "one"))
	mustAdd(t, s, line("b.go", 2, "two"))
	s.SetReview("overall")
	md, archive, err = s.Archive("finished", ArchiveOptions{}, render)
	if err != nil || md != "review with 2 comments\n" {
		t.Fatalf("archive: %q %v", md, err)
	}
	if want := filepath.Join(s.Dir(), "reviews", "20261130T120000Z.json"); archive != want {
		t.Errorf("archive = %s, want %s", archive, want)
	}
	var kept Document
	data, _ := os.ReadFile(archive)
	if err := json.Unmarshal(data, &kept); err != nil || len(kept.Comments) != 2 || kept.Review.Body != "overall" || kept.Outcome != "finished" || kept.Archived != "2026-11-30T12:00:00Z" {
		t.Errorf("archived document: %+v %v", kept, err)
	}
	if text, _ := os.ReadFile(strings.TrimSuffix(archive, ".json") + ".md"); string(text) != md {
		t.Errorf("archived markdown = %q", text)
	}
	// The next review starts clean.
	if doc, _ := s.Load(); !doc.Empty() {
		t.Errorf("after finish: %+v", doc)
	}

	// Same second: a second archive must not overwrite the first.
	mustAdd(t, s, line("c.go", 3, "three"))
	_, second, err := s.Archive("discarded", ArchiveOptions{}, render)
	if err != nil || second == archive || !strings.HasSuffix(second, "20261130T120000Z-2.json") {
		t.Fatalf("second archive = %s, %v", second, err)
	}
	data, _ = os.ReadFile(second)
	json.Unmarshal(data, &kept)
	if kept.Outcome != "discarded" || len(kept.Comments) != 1 {
		t.Errorf("discarded document: %+v", kept)
	}
	if doc, _ := s.Load(); !doc.Empty() {
		t.Errorf("after discard: %+v", doc)
	}
}

// Run with -race: every writer goes through the store's lock, and no
// update is lost.
func TestConcurrentWriters(t *testing.T) {
	s := newStore(t)
	const writers, each = 8, 12
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				c, err := s.Add(line(fmt.Sprintf("w%d.go", w), i+1, "body"))
				if err != nil {
					t.Error(err)
					return
				}
				switch i % 3 {
				case 0:
					if _, err := s.Edit(c.ID, "edited"); err != nil {
						t.Error(err)
					}
				case 1:
					if err := s.Delete(c.ID); err != nil {
						t.Error(err)
					}
				}
				s.Load()
				s.SetReview(fmt.Sprintf("by %d", w))
			}
		}()
	}
	wg.Wait()
	doc, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	// A third of the comments were deleted again.
	if want := writers * each * 2 / 3; len(doc.Comments) != want {
		t.Errorf("%d comments, want %d", len(doc.Comments), want)
	}
	seen := map[string]bool{}
	for _, c := range doc.Comments {
		if seen[c.ID] {
			t.Errorf("duplicate id %s", c.ID)
		}
		seen[c.ID] = true
	}
	if leftovers, _ := filepath.Glob(filepath.Join(s.Dir(), ".tmp-*")); len(leftovers) != 0 {
		t.Errorf("temp files left: %v", leftovers)
	}
}

func TestValidPath(t *testing.T) {
	for p, want := range map[string]bool{
		"a.go": true, "dir/sub/a b.txt": true, "ünï/ça.go": true, "weird`name`.md": true, "..a/b..": true,
		"": false, "/abs": false, "a//b": false, "a/./b": false, "../x": false, "a/..": false, "a\x00": false,
		"bad\xffutf8": false,
	} {
		if got := ValidPath(p); got != want {
			t.Errorf("ValidPath(%q) = %v, want %v", p, got, want)
		}
	}
}

// A line of a file may contain a carriage return that is not a line ending
// ("a\rb": only "\n" ends a line in a diff). It must be commentable, and
// what is typed is tidied to "\n" line endings whatever it was typed with.
func TestCarriageReturns(t *testing.T) {
	s := newStore(t)
	c := line("a.txt", 1, "typed on\r\nWindows\rand an old Mac\n")
	c.Quote = []string{"a\rb"}
	c.Changes[0].Description = "subject\rrest"
	saved, err := s.Add(c)
	if err != nil {
		t.Fatalf("a quote with a mid-line carriage return was refused: %v", err)
	}
	if saved.Quote[0] != "a\rb" || saved.Body != "typed on\nWindows\nand an old Mac" || saved.Changes[0].Description != "subject" {
		t.Errorf("saved = %+v", saved)
	}
	if rev, _ := s.SetReview("one\rtwo\r\n"); rev.Body != "one\ntwo" {
		t.Errorf("overall = %q", rev.Body)
	}
	if edited, _ := s.Edit(saved.ID, "x\ry"); edited.Body != "x\ny" {
		t.Errorf("edited = %q", edited.Body)
	}
}

// A handed-over review takes nothing more: the flag is set and checked in
// the same critical section that reads the review for the export.
func TestCloseOnArchive(t *testing.T) {
	s := newStore(t)
	a := mustAdd(t, s, line("a.go", 1, "one"))
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan string, 1)
	go func() {
		md, _, err := s.Archive("finished", ArchiveOptions{Close: true}, func(doc Document) (string, error) {
			close(entered)
			<-release // the export is slow: it asks jj where things are
			return fmt.Sprintf("%d", len(doc.Comments)), nil
		})
		if err != nil {
			t.Error(err)
		}
		done <- md
	}()
	<-entered
	// Requests that arrive while the review is being rendered.
	results := make(chan error, 5)
	go func() { _, err := s.Add(line("late.go", 1, "too late")); results <- err }()
	go func() { _, err := s.Edit(a.ID, "changed"); results <- err }()
	go func() { results <- s.Delete(a.ID) }()
	go func() { _, err := s.SetReview("late"); results <- err }()
	go func() {
		_, _, err := s.Archive("finished", ArchiveOptions{Close: true}, func(Document) (string, error) { return "second", nil })
		results <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	if md := <-done; md != "1" {
		t.Errorf("the review that was sent has %s comments, want 1", md)
	}
	for i := 0; i < 5; i++ {
		if err := <-results; !errors.Is(err, ErrClosed) {
			t.Errorf("a change behind the hand-over: err = %v, want ErrClosed", err)
		}
	}
	// Reading still works, and nothing was started behind the review.
	if doc, err := s.Load(); err != nil || !doc.Empty() {
		t.Errorf("after the hand-over: %+v %v", doc, err)
	}

	// A hand-over that fails leaves the review open.
	s2 := newStore(t)
	mustAdd(t, s2, line("a.go", 1, "one"))
	if _, _, err := s2.Archive("finished", ArchiveOptions{Close: true}, func(Document) (string, error) { return "", errors.New("jj timed out") }); err == nil {
		t.Fatal("render error swallowed")
	}
	if _, err := s2.Add(line("a.go", 2, "still open")); err != nil {
		t.Errorf("after a failed hand-over: %v", err)
	}
	if doc, _ := s2.Load(); len(doc.Comments) != 2 {
		t.Errorf("after a failed hand-over the review has %d comments", len(doc.Comments))
	}
}

func TestArchiveExpectsTheReviewThePageSaw(t *testing.T) {
	s := newStore(t)
	a := mustAdd(t, s, line("a.go", 1, "one"))
	b := mustAdd(t, s, line("a.go", 2, "two"))
	render := func(doc Document) (string, error) { return "md", nil }
	for name, ids := range map[string][]string{
		"none (finished elsewhere, as the page thinks)": {},
		"one missing":       {a.ID},
		"one too many":      {a.ID, b.ID, "c0000000000000000"},
		"another":           {a.ID, "c0000000000000000"},
		"the same id twice": {a.ID, a.ID},
	} {
		if _, _, err := s.Archive("finished", ArchiveOptions{Expect: ids}, render); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: err = %v, want ErrConflict", name, err)
		}
	}
	if doc, _ := s.Load(); len(doc.Comments) != 2 {
		t.Fatalf("a refused finish archived something: %+v", doc.Comments)
	}
	if _, _, err := s.Archive("finished", ArchiveOptions{Expect: []string{b.ID, a.ID}}, render); err != nil {
		t.Errorf("matching ids: %v", err)
	}
	// "Send this review (2 comments)" after it was already sent elsewhere
	// must not turn into "No comments".
	if _, _, err := s.Archive("finished", ArchiveOptions{Expect: []string{a.ID, b.ID}}, render); !errors.Is(err, ErrConflict) {
		t.Errorf("finishing a review that is gone: %v", err)
	}
	// Without Expect (curl, --wait with nothing open) nothing is checked.
	if md, _, err := s.Archive("finished", ArchiveOptions{}, render); err != nil || md != "md" {
		t.Errorf("unchecked finish: %q %v", md, err)
	}
}

// Two stores on one directory are two diffview processes on one workspace
// (each has its own mutex; only the file lock is shared). No update of
// either may be lost.
func TestTwoProcessesShareTheFile(t *testing.T) {
	a := newStore(t)
	b := Open(filepath.Dir(a.Dir()))
	const each = 25
	var wg sync.WaitGroup
	for i, s := range []*Store{a, b, a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < each; n++ {
				if _, err := s.Add(line(fmt.Sprintf("p%d.go", i), n+1, "body")); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	doc, err := b.Load()
	if err != nil || len(doc.Comments) != 4*each {
		t.Errorf("%d comments survived, want %d (%v)", len(doc.Comments), 4*each, err)
	}
	if a.Stamp() == "" || a.Stamp() != b.Stamp() {
		t.Errorf("stamps: %q %q", a.Stamp(), b.Stamp())
	}
}

// Undo of a delete puts the very same comment back: id, times, position.
func TestRestore(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	a := mustAdd(t, s, line("a.go", 1, "one"))
	b := mustAdd(t, s, line("a.go", 2, "two"))
	c := mustAdd(t, s, line("a.go", 3, "three"))
	ids := func() string {
		doc, _ := s.Load()
		var out []string
		for _, c := range doc.Comments {
			out = append(out, c.Body)
		}
		return strings.Join(out, " ")
	}
	if err := s.Delete(b.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second)
	back, err := s.Restore(b.ID)
	if err != nil || back.ID != b.ID || back.Created != b.Created || back.Body != "two" {
		t.Fatalf("restore = %+v, %v", back, err)
	}
	if got := ids(); got != "one two three" {
		t.Errorf("order after restore: %s", got)
	}
	// Only once, only what was deleted, only for a while.
	if _, err := s.Restore(b.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second restore: %v", err)
	}
	if _, err := s.Restore("c0000000000000000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("restore of an unknown id: %v", err)
	}
	s.Delete(a.ID)
	s.Delete(c.ID)
	if _, err := s.Restore(a.ID); err != nil || ids() != "one two" {
		t.Errorf("restore of the first comment: %v, %s", err, ids())
	}
	now = now.Add(UndoWindow + time.Second)
	if _, err := s.Restore(c.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("restore after the window: %v", err)
	}
	// The comment it followed is gone: it goes to the end rather than nowhere.
	now = now.Add(time.Second)
	s.Delete(b.ID)
	s.Delete(a.ID)
	mustAdd(t, s, line("a.go", 9, "nine"))
	if _, err := s.Restore(b.ID); err != nil || ids() != "nine two" {
		t.Errorf("restore after its neighbour went: %v, %s", err, ids())
	}
}
