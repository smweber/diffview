// Package comments keeps the review being written — line comments, file
// comments and one overall comment — in a JSON file of diffview's own, and
// turns it into the markdown handed back to the coding agent.
//
// Nothing in here talks to jj: the file lives under the workspace's .jj
// directory (which jj never snapshots) and is read and written directly.
package comments

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Version is the schema version written to comments.json.
const Version = 1

// Limits on what is stored. The page truncates quotes to the same numbers
// (web/js/anchor.js), so a long range is not rejected.
const (
	MaxBody       = 20000 // characters in a comment or the overall comment
	MaxQuoteLines = 100   // quoted source lines kept per comment
	MaxQuoteLine  = 1000  // characters kept per quoted line
	MaxPath       = 4096
	MaxChanges    = 50 // changes of the selection recorded per comment
	MaxComments   = 2000
)

const (
	KindLine = "line"
	KindFile = "file"
	SideNew  = "new"
	SideOld  = "old"
)

var (
	ErrNotFound = errors.New("no such comment")
	// ErrInvalid wraps every validation failure, so callers can answer 400.
	ErrInvalid = errors.New("invalid comment")
	// ErrClosed: the review was handed over (--wait) and takes no more changes.
	ErrClosed = errors.New("this review has been sent; start diffview again for another one")
	// ErrConflict: the review is not what the caller believed it to be.
	ErrConflict = errors.New("the review has changed")
)

// ChangeRef names one change of the selection a comment was made in.
type ChangeRef struct {
	ChangeID    string `json:"changeId"`
	CommitID    string `json:"commitId"`
	Description string `json:"description"` // first line only
}

// Comment is one line (or line range) comment, or a comment on a whole file.
//
// The anchor says which content was commented on, not merely where: Commit
// is the commit the side's text came from — the selection's newest commit
// for the new side; for the old side the parent(s) of its oldest commit,
// sorted and joined with ",". When the change is rewritten the commit no
// longer matches and Quote is what the comment is found again by.
type Comment struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // "line" or "file"
	// The selection the comment was made in, as the page names its ends
	// (change id, or commit id for a divergent change), oldest and newest.
	From    string      `json:"from"`
	To      string      `json:"to"`
	Changes []ChangeRef `json:"changes"` // that selection's changes, newest first
	Commit  string      `json:"commit"`
	Path    string      `json:"path"` // repo-relative, forward slashes
	Side    string      `json:"side"` // "new" or "old"; an old-side comment covers at least one deleted line
	Line    int         `json:"line"` // first line, 1-based, on Side; 0 for a file comment
	EndLine int         `json:"endLine"`
	Sig     string      `json:"sig"`   // the file's diff signature when commented ("" in the code view)
	Quote   []string    `json:"quote"` // the commented lines as they were
	Body    string      `json:"body"`
	Created string      `json:"created"` // RFC 3339, UTC
	Updated string      `json:"updated"`
}

// Review is the overall comment.
type Review struct {
	Body    string `json:"body"`
	Updated string `json:"updated,omitempty"`
}

// Document is the content of comments.json, and of an archived review.
type Document struct {
	Version  int       `json:"version"`
	Review   Review    `json:"review"`
	Comments []Comment `json:"comments"`
	// Set in archives only.
	Archived string `json:"archived,omitempty"` // when, RFC 3339
	Outcome  string `json:"outcome,omitempty"`  // "finished" or "discarded"
}

// Empty reports whether there is nothing to hand over or to archive.
func (d *Document) Empty() bool {
	return len(d.Comments) == 0 && strings.TrimSpace(d.Review.Body) == ""
}

// Store reads and writes <dir>/comments.json. Every operation is a locked
// read-modify-write of the whole file, so the file on disk is always the
// truth (it survives restarts and does not depend on the port).
//
// Two locks guard it: the mutex against this process's other requests, and
// an flock on <dir>/lock against another diffview serving the same workspace
// (see lockDir).
type Store struct {
	dir string
	now func() time.Time

	mu      sync.Mutex
	warning string
	// closed: a --wait review was handed over. Checked and set under mu, so
	// nothing can be saved behind a review that is on its way out.
	closed bool
	// trash holds comments deleted a moment ago, so that "Undo" can put
	// one back exactly as it was (same id, same place in the list). It is
	// memory only: an undo is a matter of seconds, not of restarts.
	trash map[string]trashed
}

type trashed struct {
	c     Comment
	after string // id of the comment it followed ("" = it was first)
	at    time.Time
}

// UndoWindow is how long a deleted comment can be restored.
const UndoWindow = 2 * time.Minute

// Open returns the store for a workspace whose .jj directory is jjDir. With
// several workspaces each has its own .jj, so each has its own review.
func Open(jjDir string) *Store {
	return &Store{dir: filepath.Join(jjDir, "diffview"), now: time.Now}
}

// Dir is where comments.json and the reviews archive live.
func (s *Store) Dir() string { return s.dir }

func (s *Store) file() string { return filepath.Join(s.dir, "comments.json") }

// Warning is non-empty after an unreadable comments.json was set aside; it
// says where the old file went, for the page to show.
func (s *Store) Warning() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.warning
}

func (s *Store) stamp() string { return s.now().UTC().Format(time.RFC3339) }

// Stamp identifies the file as it is on disk (size and modification time;
// "" when there is none). A server compares stamps to notice that another
// process changed the review.
func (s *Store) Stamp() string {
	info, err := os.Stat(s.file())
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
}

// lock takes both locks; the returned function releases them.
func (s *Store) lock() (unlock func()) {
	s.mu.Lock()
	release := lockDir(s.dir)
	return func() {
		release()
		s.mu.Unlock()
	}
}

// load reads the file; a missing one is an empty document. A file that
// cannot be understood is moved aside, never overwritten: the review in it
// may be recoverable by hand.
func (s *Store) load() (Document, error) {
	empty := Document{Version: Version, Comments: []Comment{}}
	data, err := os.ReadFile(s.file())
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	var doc Document
	why := ""
	if err := json.Unmarshal(data, &doc); err != nil {
		why = "is not valid JSON"
	} else if doc.Version != Version {
		why = fmt.Sprintf("has schema version %d, which this diffview does not know", doc.Version)
	}
	if why != "" {
		bak := s.file() + ".bak"
		if _, err := os.Stat(bak); err == nil {
			// An earlier backup is still there; do not replace it.
			bak = fmt.Sprintf("%s.%s", bak, s.now().UTC().Format("20060102T150405.000000000Z"))
		}
		if err := os.Rename(s.file(), bak); err != nil {
			return empty, fmt.Errorf("comments.json %s and could not be set aside: %w", why, err)
		}
		s.warning = fmt.Sprintf("The saved comments file %s; it was kept as %s and the review starts empty.", why, bak)
		return empty, nil
	}
	if doc.Comments == nil {
		doc.Comments = []Comment{}
	}
	return doc, nil
}

// save replaces the file atomically: a reader, or a crash, sees the old
// content or the new, never half of one.
func (s *Store) save(doc Document) error {
	doc.Version = Version
	return writeAtomic(s.file(), doc)
}

func writeAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'))
}

func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// Load returns the current review.
func (s *Store) Load() (Document, error) {
	defer s.lock()()
	return s.load()
}

// update runs one read-modify-write.
func (s *Store) update(change func(doc *Document) error) error {
	defer s.lock()()
	if s.closed {
		return ErrClosed
	}
	doc, err := s.load()
	if err != nil {
		return err
	}
	if err := change(&doc); err != nil {
		return err
	}
	return s.save(doc)
}

// Add validates and stores a new comment. The id and the timestamps are
// the store's; whatever the caller put there is ignored.
func (s *Store) Add(c Comment) (Comment, error) {
	if err := c.normalize(); err != nil {
		return Comment{}, err
	}
	c.ID = newID()
	err := s.update(func(doc *Document) error {
		if len(doc.Comments) >= MaxComments {
			return fmt.Errorf("%w: the review already has %d comments", ErrInvalid, MaxComments)
		}
		c.Created = s.stamp()
		c.Updated = c.Created
		doc.Comments = append(doc.Comments, c)
		return nil
	})
	return c, err
}

// Edit replaces a comment's text. Its anchor never changes.
func (s *Store) Edit(id, body string) (Comment, error) {
	body, err := cleanBody(body)
	if err != nil {
		return Comment{}, err
	}
	var out Comment
	err = s.update(func(doc *Document) error {
		for i := range doc.Comments {
			if doc.Comments[i].ID == id {
				doc.Comments[i].Body = body
				doc.Comments[i].Updated = s.stamp()
				out = doc.Comments[i]
				return nil
			}
		}
		return ErrNotFound
	})
	return out, err
}

func (s *Store) Delete(id string) error {
	return s.update(func(doc *Document) error {
		for i := range doc.Comments {
			if doc.Comments[i].ID == id {
				gone := trashed{c: doc.Comments[i], at: s.now()}
				if i > 0 {
					gone.after = doc.Comments[i-1].ID
				}
				if s.trash == nil {
					s.trash = map[string]trashed{}
				}
				for old, t := range s.trash {
					if s.now().Sub(t.at) > UndoWindow {
						delete(s.trash, old)
					}
				}
				s.trash[id] = gone
				doc.Comments = append(doc.Comments[:i], doc.Comments[i+1:]...)
				return nil
			}
		}
		return ErrNotFound
	})
}

// Restore undoes a Delete made by this process within UndoWindow: the
// comment comes back as it was — id, timestamps, and its place in the list
// (after the comment it followed, if that is still there). ErrNotFound if
// there is nothing to restore.
func (s *Store) Restore(id string) (Comment, error) {
	var out Comment
	err := s.update(func(doc *Document) error {
		t, ok := s.trash[id]
		if !ok || s.now().Sub(t.at) > UndoWindow {
			return ErrNotFound
		}
		for _, c := range doc.Comments {
			if c.ID == id {
				return ErrNotFound // already there
			}
		}
		at := 0
		if t.after != "" {
			at = len(doc.Comments)
			for i, c := range doc.Comments {
				if c.ID == t.after {
					at = i + 1
				}
			}
		}
		doc.Comments = append(doc.Comments[:at], append([]Comment{t.c}, doc.Comments[at:]...)...)
		delete(s.trash, id)
		out = t.c
		return nil
	})
	return out, err
}

// SetReview stores the overall comment; an empty body clears it.
func (s *Store) SetReview(body string) (Review, error) {
	body = strings.TrimRight(newlines(body), " \t\n")
	if utf8.RuneCountInString(body) > MaxBody {
		return Review{}, fmt.Errorf("%w: the overall comment is longer than %d characters", ErrInvalid, MaxBody)
	}
	var out Review
	err := s.update(func(doc *Document) error {
		doc.Review = Review{Body: body, Updated: s.stamp()}
		out = doc.Review
		return nil
	})
	return out, err
}

// ArchiveOptions refine Archive.
type ArchiveOptions struct {
	// Close: take no more changes afterwards (a --wait hand-over). The
	// store is closed before the review is rendered, in the same critical
	// section, so no request can add to a review that is being sent.
	Close bool
	// Expect, when not nil, is the set of comment ids the caller believes
	// the review consists of. If the review holds other comments — another
	// tab or another diffview finished or changed it — nothing is archived
	// and the error is ErrConflict.
	Expect []string
}

// Archive ends the current review: the document and its markdown (made by
// render from the document as it is under the lock) are written to
// reviews/<timestamp>.json and .md, and comments.json starts over empty.
// An empty review leaves nothing to keep: archive is then "".
//
// The archive is written before comments.json is cleared, so a failure in
// between leaves the comments in both places rather than in neither.
func (s *Store) Archive(outcome string, opts ArchiveOptions, render func(Document) (string, error)) (markdown, archive string, err error) {
	defer s.lock()()
	if s.closed {
		return "", "", ErrClosed
	}
	doc, err := s.load()
	if err != nil {
		return "", "", err
	}
	if opts.Expect != nil {
		want := map[string]bool{}
		for _, id := range opts.Expect {
			want[id] = true
		}
		same := len(want) == len(doc.Comments)
		for _, c := range doc.Comments {
			same = same && want[c.ID]
		}
		if !same {
			return "", "", fmt.Errorf("%w since this page loaded it: it has %d comment(s) now, the page was about to send %d",
				ErrConflict, len(doc.Comments), len(want))
		}
	}
	if opts.Close {
		s.closed = true
		defer func() {
			if err != nil {
				s.closed = false // nothing was sent; the review stays open
			}
		}()
	}
	if markdown, err = render(doc); err != nil {
		return "", "", err
	}
	if doc.Empty() {
		return markdown, "", nil
	}
	now := s.now().UTC()
	doc.Archived, doc.Outcome = now.Format(time.RFC3339), outcome
	dir := filepath.Join(s.dir, "reviews")
	base := now.Format("20060102T150405Z")
	// Two reviews finished within one second must not share a name.
	for n := 2; ; n++ {
		if _, statErr := os.Stat(filepath.Join(dir, base+".json")); errors.Is(statErr, os.ErrNotExist) {
			break
		}
		base = fmt.Sprintf("%s-%d", now.Format("20060102T150405Z"), n)
	}
	archive = filepath.Join(dir, base+".json")
	if err = writeAtomic(archive, doc); err != nil {
		return "", "", err
	}
	if err = writeFileAtomic(filepath.Join(dir, base+".md"), []byte(markdown)); err != nil {
		return "", "", err
	}
	if err = s.save(Document{Comments: []Comment{}}); err != nil {
		return "", "", err
	}
	return markdown, archive, nil
}

func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return "c" + hex.EncodeToString(b[:])
}

// A selection end or a commit: jj change ids and commit ids are lowercase
// letters and digits. Commit additionally allows "," (several parents).
var (
	refRe    = regexp.MustCompile(`^[a-z0-9]{1,64}$`)
	commitRe = regexp.MustCompile(`^[a-z0-9]{1,64}(,[a-z0-9]{1,64}){0,15}$`)
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// newlines makes every line ending a "\n": typed text has no use for a
// carriage return, and a lone one would be a line break to some readers of
// the export and not to others.
func newlines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

func cleanBody(body string) (string, error) {
	body = strings.TrimRight(newlines(body), " \t\n")
	if strings.TrimSpace(body) == "" {
		return "", invalid("the comment is empty")
	}
	if utf8.RuneCountInString(body) > MaxBody {
		return "", invalid("the comment is longer than %d characters", MaxBody)
	}
	return body, nil
}

// ValidPath reports whether p can be a repo-relative file path as jj prints
// them: forward slashes, no empty, "." or ".." segments, not absolute.
func ValidPath(p string) bool {
	if p == "" || len(p) > MaxPath || strings.ContainsRune(p, 0) || !utf8.ValidString(p) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// normalize checks a comment as received and tidies what may be tidied.
func (c *Comment) normalize() error {
	var err error
	if c.Body, err = cleanBody(c.Body); err != nil {
		return err
	}
	if !ValidPath(c.Path) {
		return invalid("path must be a file path relative to the repository root")
	}
	if !refRe.MatchString(c.From) || !refRe.MatchString(c.To) {
		return invalid("from and to must be change ids or commit ids")
	}
	if !commitRe.MatchString(c.Commit) {
		return invalid("commit must be a commit id")
	}
	if len(c.Sig) > 64 {
		return invalid("sig is too long")
	}
	if len(c.Changes) == 0 {
		return invalid("changes must list the selection's changes")
	}
	if err := CleanChanges(c.Changes); err != nil {
		return err
	}
	switch c.Kind {
	case KindFile:
		c.Side, c.Line, c.EndLine, c.Quote = SideNew, 0, 0, []string{}
	case KindLine:
		if c.Side != SideNew && c.Side != SideOld {
			return invalid(`side must be "new" or "old"`)
		}
		if c.Line < 1 || c.EndLine < c.Line {
			return invalid("line and endLine must be a range of line numbers starting at 1")
		}
		if len(c.Quote) == 0 || len(c.Quote) > MaxQuoteLines || len(c.Quote) > c.EndLine-c.Line+1 {
			return invalid("quote must hold the commented lines (at most %d)", MaxQuoteLines)
		}
		for i, q := range c.Quote {
			// A carriage return in the middle of a line is part of the
			// line (only "\n" ends one, as in the diff); it is stored as
			// it is and made visible in the export.
			if strings.Contains(q, "\n") {
				return invalid("quote[%d] is more than one line", i)
			}
			c.Quote[i] = CutLine(q)
		}
	default:
		return invalid(`kind must be "line" or "file"`)
	}
	return nil
}

// CleanChanges checks a list of changes as received from a page — ids that
// are ids, at most MaxChanges — and tidies the descriptions to one short
// line. Whatever is listed ends up in the export's "Reviewed:" lines, so
// nothing here may be free text except the description.
func CleanChanges(changes []ChangeRef) error {
	if len(changes) > MaxChanges {
		return invalid("at most %d changes can be listed", MaxChanges)
	}
	for i := range changes {
		ch := &changes[i]
		if !refRe.MatchString(ch.ChangeID) || !refRe.MatchString(ch.CommitID) {
			return invalid("changes[%d] needs a change id and a commit id", i)
		}
		desc := strings.TrimSpace(ch.Description)
		if cut := strings.IndexAny(desc, "\r\n"); cut >= 0 {
			desc = desc[:cut]
		}
		ch.Description = truncate(strings.ToValidUTF8(desc, "\uFFFD"), 200)
	}
	return nil
}

// CutMark ends a quoted line that was longer than MaxQuoteLine characters.
const CutMark = "…"

// CutLine cuts a line to MaxQuoteLine characters; a line that was longer
// ends in CutMark, so that the cut can be seen. The page cuts the same way
// (cutLine in web/js/anchor.js).
func CutLine(s string) string {
	if utf8.RuneCountInString(s) <= MaxQuoteLine {
		return s
	}
	return string([]rune(s)[:MaxQuoteLine-1]) + CutMark
}

// truncate cuts s to at most n characters.
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
