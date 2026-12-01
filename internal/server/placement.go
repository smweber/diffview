package server

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/smweber/diffview/internal/comments"
	"github.com/smweber/diffview/internal/diff"
	"github.com/smweber/diffview/internal/jj"
)

// Placement is where a comment shows in a selection. The server works it
// out for the page and for the export alike, so the two cannot disagree
// about which line a comment is on.
type Placement struct {
	// exact:     on the lines it was made on
	// moved:     the change was rewritten; the same lines are elsewhere now
	//            (other numbers, or a renamed file)
	// outdated:  the lines were edited or removed, or — old side — are no
	//            longer deleted lines of the selection
	// elsewhere: the comment belongs to another selection
	Status  string `json:"status"`
	Path    string `json:"path"` // the file it shows under (differs from the comment's after a rename)
	Side    string `json:"side"`
	Line    int    `json:"line"` // 0 when it has no line (whole-file, outdated, elsewhere)
	EndLine int    `json:"endLine"`
	// Partial: old side only — some of the lines are deleted, not all.
	Partial bool   `json:"partial,omitempty"`
	Reason  string `json:"reason,omitempty"` // for outdated
}

const (
	placeExact     = "exact"
	placeMoved     = "moved"
	placeOutdated  = "outdated"
	placeElsewhere = "elsewhere"
)

// selection is what placing needs to know about a selection: its ends as
// the page names them, and the commits behind them right now.
type selection struct {
	from, to             string // refs
	fromCommit, toCommit string
	oldCommit            string // parents of fromCommit, sorted, joined with ","
}

func parentsOf(c jj.Change) string {
	ids := append([]string(nil), c.Parents...)
	sort.Strings(ids)
	return strings.Join(ids, ",")
}

// lineMap says where the lines of one file at one commit are at another.
type lineMap struct {
	// unreadable: the first commit is gone from the repository, so there
	// is no diff to follow; the caller falls back to searching the text.
	unreadable bool
	gone       string      // non-empty: the file has no text there any more, and why
	path       string      // the file's path at the second commit
	same       bool        // every line is where it was
	to         map[int]int // unchanged lines: number at the first commit -> at the second
}

// delInfo describes one file of a selection's diff, for old-side comments.
type delInfo struct {
	inDiff  bool
	oldPath string       // the file's path on the old side
	deleted map[int]bool // old line numbers the selection deletes
}

// placeCache remembers line maps and deletions. Both are functions of
// commit ids and a path, and a commit never changes, so entries never go
// wrong; the map is simply emptied when it has grown large.
type placeCache struct {
	mu sync.Mutex
	m  map[string]any
}

func (c *placeCache) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[key]
	return v, ok
}

func (c *placeCache) put(key string, v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) > 2000 {
		c.m = map[string]any{}
	}
	c.m[key] = v
}

func noSuchRevision(err error) bool {
	var jjErr *jj.Error
	return errors.As(err, &jjErr) && jjErr.NoSuchRevision()
}

// walk calls fn for every line of a full-context file diff with its line
// numbers (0 on the side it is not on).
func walk(f *diff.File, fn func(kind byte, oldNo, newNo int)) {
	for _, h := range f.Hunks {
		oldNo, newNo := h.OldStart, h.NewStart
		for _, l := range h.Lines {
			switch l.Kind {
			case diff.Context:
				fn(l.Kind, oldNo, newNo)
				oldNo, newNo = oldNo+1, newNo+1
			case diff.Del:
				fn(l.Kind, oldNo, 0)
				oldNo++
			case diff.Add:
				fn(l.Kind, 0, newNo)
				newNo++
			}
		}
	}
}

// lineMap follows path from commit a to commit b through `jj diff --from a
// --to b`: read-only, and exact — a line either is in the diff's unchanged
// context, with its new number, or it was edited or removed.
func (s *Server) lineMap(ctx context.Context, a, b, path string) (*lineMap, error) {
	key := "map\x00" + a + "\x00" + b + "\x00" + path
	if v, ok := s.places.get(key); ok {
		return v.(*lineMap), nil
	}
	lm, err := s.buildLineMap(ctx, a, b, path)
	if err != nil {
		return nil, err
	}
	s.places.put(key, lm)
	return lm, nil
}

func (s *Server) buildLineMap(ctx context.Context, a, b, path string) (*lineMap, error) {
	between := func(context int, paths ...string) ([]diff.File, error) {
		out, err := s.repo.DiffBetween(ctx, a, b, jj.DiffOptions{Paths: paths, Context: context})
		if err != nil {
			return nil, err
		}
		return diff.Parse(out)
	}
	find := func(files []diff.File) *diff.File {
		for i := range files {
			if files[i].OldPath == path || (files[i].OldPath == "" && files[i].NewPath == path) {
				return &files[i]
			}
		}
		return nil
	}
	files, err := between(jj.FullContext, path)
	if noSuchRevision(err) {
		return &lineMap{unreadable: true, path: path}, nil
	} else if err != nil {
		return nil, err
	}
	f := find(files)
	if f == nil {
		return &lineMap{same: true, path: path}, nil // not in the diff: untouched
	}
	if f.NewPath == "" {
		// Deleted — or renamed: with only the old path asked for, jj shows
		// a rename as a deletion. The whole diff says which.
		all, err := between(0)
		if err != nil {
			return nil, err
		}
		renamed := ""
		for i := range all {
			if all[i].OldPath == path && all[i].NewPath != "" && all[i].NewPath != path && all[i].Status == diff.Renamed {
				renamed = all[i].NewPath
			}
		}
		if renamed == "" {
			return &lineMap{gone: "the file is no longer there", path: path}, nil
		}
		if files, err = between(jj.FullContext, path, renamed); err != nil {
			return nil, err
		}
		f = nil
		for i := range files {
			if files[i].OldPath == path && files[i].NewPath == renamed {
				f = &files[i]
			}
		}
		if f == nil {
			return &lineMap{gone: "the file is no longer there", path: path}, nil
		}
	}
	lm := &lineMap{path: f.Path(), to: map[int]int{}}
	switch {
	case f.Binary:
		lm.gone = "the file is binary now"
	case f.OldPath == "":
		// Added between the two commits: none of its lines was commented on.
		lm.gone = "the file was replaced"
	case len(f.Hunks) == 0:
		lm.same = true // renamed or re-moded without a change to its text
	default:
		walk(f, func(kind byte, oldNo, newNo int) {
			if kind == diff.Context {
				lm.to[oldNo] = newNo
			}
		})
	}
	return lm, nil
}

// mapRange maps lines line..end; ok only if every one of them is unchanged
// and they are still next to each other (nothing inserted in between).
func (lm *lineMap) mapRange(line, end int) (int, bool) {
	if lm.same {
		return line, true
	}
	first, ok := lm.to[line]
	if !ok {
		return 0, false
	}
	for n := line + 1; n <= end; n++ {
		if lm.to[n] != first+n-line {
			return 0, false
		}
	}
	return first, true
}

// deletions reads one file of the selection's diff — the same request the
// page shows its rows from, so old line numbers mean the same thing.
func (s *Server) deletions(ctx context.Context, sel selection, path string) (*delInfo, error) {
	key := "del\x00" + sel.fromCommit + "\x00" + sel.toCommit + "\x00" + path
	if v, ok := s.places.get(key); ok {
		return v.(*delInfo), nil
	}
	out, err := s.repo.Diff(ctx, jj.Range(sel.fromCommit, sel.toCommit), jj.DiffOptions{Paths: []string{path}, Context: jj.FullContext})
	if err != nil {
		return nil, err
	}
	files, err := diff.Parse(out)
	if err != nil {
		return nil, err
	}
	di := &delInfo{deleted: map[int]bool{}}
	for i := range files {
		f := &files[i]
		if f.Path() != path {
			continue
		}
		di.inDiff, di.oldPath = true, f.OldPath
		if di.oldPath == "" {
			di.oldPath = path
		}
		walk(f, func(kind byte, oldNo, _ int) {
			if kind == diff.Del {
				di.deleted[oldNo] = true
			}
		})
	}
	s.places.put(key, di)
	return di, nil
}

// validUTF8 replaces every byte that is not part of valid UTF-8 with U+FFFD
// — one per byte, which is what encoding/json does to the diff rows, so a
// line reads the same wherever it is served from. (strings.ToValidUTF8
// would turn a run of bad bytes into a single U+FFFD.)
func validUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && size == 1 {
			b.WriteString("�")
		} else {
			b.WriteString(s[:size])
		}
		s = s[size:]
	}
	return b.String()
}

// textLines splits file content into the lines the page shows: without
// their line endings ("\n" or "\r\n"; a "\r" elsewhere is part of a line).
func textLines(data []byte) []string {
	if len(data) == 0 {
		return []string{}
	}
	lines := strings.Split(strings.TrimSuffix(validUTF8(string(data)), "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

// search is the fallback when the commit a comment was made on can no
// longer be read: its quoted lines are looked for in the file as it is at
// commit, and accepted only where they occur exactly once.
func (s *Server) search(ctx context.Context, commit, path string, c comments.Comment) (line int, found bool, err error) {
	data, err := s.repo.FileShow(ctx, commit, path)
	var jjErr *jj.Error
	if errors.As(err, &jjErr) {
		return 0, false, nil // no such file there: a definite "not found"
	} else if err != nil {
		return 0, false, err
	}
	if isBinary(data) || len(c.Quote) < c.EndLine-c.Line+1 {
		return 0, false, nil // a cut quote cannot vouch for the whole range
	}
	line, found = comments.LocateUnique(textLines(data), c.Quote)
	return line, found, nil
}

// place works out where comment c shows in selection sel. An error means
// jj could not be asked (a timeout, a cancelled request) — never "the
// comment is outdated": only a definite answer makes a comment outdated.
func (s *Server) place(ctx context.Context, c comments.Comment, sel selection) (Placement, error) {
	p := Placement{Path: c.Path, Side: c.Side}
	outdated := func(reason string) (Placement, error) {
		p.Status, p.Line, p.EndLine, p.Reason = placeOutdated, 0, 0, reason
		return p, nil
	}
	old := c.Side == comments.SideOld && c.Kind == comments.KindLine
	// The new side's text is decided by the newest change alone. The old
	// side's deletions are the oldest change's (and what follows it in the
	// selection): a sibling that merely shares the parent deletes other lines.
	sameEnd := c.To == sel.to
	if old {
		sameEnd = c.From == sel.from
	}
	if c.Kind == comments.KindFile {
		if c.Commit != sel.toCommit && !sameEnd {
			p.Status = placeElsewhere
			return p, nil
		}
		p.Status = placeExact
		return p, nil
	}
	line, end := c.Line, c.EndLine
	target, path := sel.toCommit, c.Path
	var dels *delInfo
	if old {
		if !sameEnd {
			p.Status = placeElsewhere
			return p, nil
		}
		var err error
		if dels, err = s.deletions(ctx, sel, c.Path); err != nil {
			return p, err
		}
		if !dels.inDiff {
			return outdated("the file is no longer changed here")
		}
		target, path = sel.oldCommit, dels.oldPath
	} else if c.Commit != target && !sameEnd {
		p.Status = placeElsewhere
		return p, nil
	}
	if c.Commit != target {
		if strings.Contains(c.Commit, ",") || strings.Contains(target, ",") {
			// The old side of a merge is jj's merge of its parents, which
			// is not the text of any one commit to follow lines through.
			return outdated("the change was rewritten")
		}
		lm, err := s.lineMap(ctx, c.Commit, target, path)
		if err != nil {
			return p, err
		}
		switch {
		case lm.unreadable:
			at, found, err := s.search(ctx, target, path, c)
			if err != nil {
				return p, err
			}
			if !found {
				return outdated("the code has changed")
			}
			line, end = at, at+c.EndLine-c.Line
		case lm.gone != "":
			return outdated(lm.gone)
		default:
			at, ok := lm.mapRange(line, end)
			if !ok {
				return outdated("the code has changed")
			}
			line, end = at, at+c.EndLine-c.Line
			if !old {
				p.Path = lm.path
			}
		}
	}
	if old {
		n := 0
		for l := line; l <= end; l++ {
			if dels.deleted[l] {
				n++
			}
		}
		if n == 0 {
			return outdated("the lines are no longer deleted")
		}
		p.Partial = n < end-line+1
	}
	p.Status, p.Line, p.EndLine = placeExact, line, end
	if line != c.Line || p.Path != c.Path {
		p.Status = placeMoved
	}
	return p, nil
}

// pageSelection resolves the selection a page says it is showing. The
// commits are the ones the page loaded its rows from when it names them
// (they may have been rewritten since; the rows on screen have not).
func (s *Server) pageSelection(ctx context.Context, from, to, fromCommit, toCommit string) (selection, error) {
	sel := selection{from: from, to: to, fromCommit: fromCommit, toCommit: toCommit}
	revset := jj.Range(from, to)
	if fromCommit != "" && toCommit != "" {
		revset = fromCommit
	}
	changes, err := s.repo.Log(ctx, revset, 0)
	if err != nil {
		return sel, err
	}
	if len(changes) == 0 {
		return sel, &jj.Error{Stderr: "Revision `" + revset + "` doesn't exist"}
	}
	oldest := changes[len(changes)-1]
	if sel.fromCommit == "" || sel.toCommit == "" {
		sel.fromCommit, sel.toCommit = oldest.CommitID, changes[0].CommitID
	}
	sel.oldCommit = parentsOf(oldest)
	return sel, nil
}

// locator returns the function the exporter asks where each comment's code
// is now: each comment placed in its own selection as that resolves today.
// It reads the repository (every jj call goes through Repo.read) and
// remembers the selections it resolved for the one export. The first
// failure to ask jj is kept in *failed: an export must not be sent with
// places nobody checked.
func (s *Server) locator(ctx context.Context, failed *error) comments.Locator {
	type resolved struct {
		sel  selection
		gone bool
	}
	seen := map[string]resolved{}
	resolve := func(c comments.Comment) (resolved, error) {
		old := c.Side == comments.SideOld && c.Kind == comments.KindLine
		revset := c.To
		if old {
			revset = jj.Range(c.From, c.To)
		}
		if got, ok := seen[revset]; ok {
			return got, nil
		}
		got := resolved{sel: selection{from: c.From, to: c.To}}
		changes, err := s.repo.Log(ctx, revset, 0)
		var jjErr *jj.Error
		switch {
		case errors.As(err, &jjErr):
			got.gone = true // jj's own answer: no such change, or no longer one change
		case err != nil:
			return got, err
		case len(changes) == 0 || (!old && len(changes) != 1):
			got.gone = true
		default:
			oldest := changes[len(changes)-1]
			got.sel.fromCommit, got.sel.toCommit, got.sel.oldCommit = oldest.CommitID, changes[0].CommitID, parentsOf(oldest)
		}
		seen[revset] = got
		return got, nil
	}
	return func(c comments.Comment) comments.Located {
		asWas := comments.Located{Status: comments.Current, Line: c.Line, EndLine: c.EndLine}
		if s.repo == nil || *failed != nil {
			return asWas
		}
		r, err := resolve(c)
		if err != nil {
			*failed = err
			return asWas
		}
		if r.gone {
			return comments.Located{Status: comments.Outdated, Reason: "the change no longer exists"}
		}
		p, err := s.place(ctx, c, r.sel)
		if err != nil {
			*failed = err
			return asWas
		}
		if p.Status == placeOutdated {
			return comments.Located{Status: comments.Outdated, Reason: p.Reason}
		}
		return comments.Located{Status: comments.Current, Path: p.Path, Line: p.Line, EndLine: p.EndLine, Partial: p.Partial}
	}
}
