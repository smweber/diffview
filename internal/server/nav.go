package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/smweber/diffview/internal/comments"
	"github.com/smweber/diffview/internal/jj"
	"github.com/smweber/diffview/internal/lsp"
	"github.com/smweber/diffview/internal/symbols"
)

// Symbol navigation: where is the name under the pointer defined, where
// else is it used, what is it. Three narrow routes, one request shape:
//
//	POST /api/nav/definition   POST /api/nav/references   POST /api/nav/hover
//
// Two engines answer. A language server (internal/lsp), when one is
// installed for the file's language and the file on the viewed side is
// byte for byte the file on disk — servers read the disk, not revisions.
// Otherwise, and whenever the server has nothing, is slow to start or
// fails: a whole-word text search of the revision (jj file search), with
// per-language guesses at which lines are definitions. The response names
// the engine, so the reader knows how far to trust it.
//
// POST with a JSON body, like everything that causes something: these
// routes may start a process. Nothing here snapshots; jj is only read.

const (
	textEngine = "text search"
	// What one response may carry.
	maxNavItems = 1000
	maxDefItems = 100
	maxSnippet  = 300 // bytes of one line
	// Files an answer of a language server may touch; each is compared
	// with the revision.
	maxNavFiles = 200
	// A file larger than this is not handed to a language server.
	maxLSPFile = 4 << 20
	// Searches remembered (per commit and name; a commit never changes).
	maxSearchCache = 32
)

type navRequest struct {
	// Rev is the commit whose files are being looked at: the side of the
	// diff the name was clicked on, or the code view's revision.
	Rev  string `json:"rev"`
	Path string `json:"path"`
	// Line is 1-based. Col is the offset of the name in the line in UTF-16
	// code units — what a JavaScript string index is, and what LSP counts.
	Line int    `json:"line"`
	Col  int    `json:"col"`
	Name string `json:"name"`
	// Passive: the pointer merely rests on the name. A language server
	// that is not running yet is not started for that.
	Passive bool `json:"passive"`
}

type navItem struct {
	// Path is repo-relative; for an External item it is as the language
	// server gave it (absolute when outside the repository).
	Path string `json:"path"`
	Line int    `json:"line"` // 1-based
	Col  int    `json:"col"`  // UTF-16 offset of the name in the full line
	// Text is the line, cut around the name when very long ("…" marks a
	// cut). Empty for external items: their files are not read.
	Text string `json:"text"`
	// Def: a definition — a language server's answer, or (text search) a
	// line that matches a definition pattern of the file's language.
	Def bool `json:"def,omitempty"`
	// Weak (text search only): the line matches only a pattern that is a
	// definition in some contexts — a struct field, a member of a grouped
	// declaration, a local binding. Ranked after the strong ones; the page
	// does not jump to it when a strong one exists.
	Weak bool `json:"weak,omitempty"`
	// External: not a file of this revision (the standard library, a
	// dependency, build output). Shown, but cannot be opened.
	External bool `json:"external,omitempty"`
}

type navResponse struct {
	Name string `json:"name"`
	// Engine is "text search" or the language server's name ("gopls").
	Engine string `json:"engine"`
	LSP    bool   `json:"lsp"`
	// Note says, when a language server exists for the file but did not
	// answer, why.
	Note string `json:"note,omitempty"`
	// Retry: the note is about something that passes — a server still
	// starting, one that did not answer in time — so asking again may get
	// its answer.
	Retry     bool      `json:"retry,omitempty"`
	Hover     string    `json:"hover,omitempty"`
	Items     []navItem `json:"items"`
	Truncated bool      `json:"truncated,omitempty"`
}

var navRevRe = regexp.MustCompile(`^[a-z0-9]{1,64}$`)

func (s *Server) handleNav(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req navRequest
		if !readJSON(w, r, &req) {
			return
		}
		switch {
		case !navRevRe.MatchString(req.Rev):
			writeError(w, http.StatusBadRequest, "rev must be a commit or change id")
			return
		case !comments.ValidPath(req.Path):
			writeError(w, http.StatusBadRequest, "path must be a file path relative to the repository root")
			return
		case !symbols.IsName(req.Name):
			writeError(w, http.StatusBadRequest, "name must be an identifier")
			return
		case req.Line < 1 || req.Col < 0 || req.Line > 1<<30 || req.Col > 1<<30:
			writeError(w, http.StatusBadRequest, "line must be 1 or more and col 0 or more")
			return
		}
		resp := navResponse{Name: req.Name, Items: []navItem{}}
		note, answered := s.navLSP(r.Context(), op, req, &resp)
		if !answered {
			resp = navResponse{Name: req.Name, Engine: textEngine, Note: note.text, Retry: note.retry, Items: []navItem{}}
			if err := s.navText(r.Context(), op, req, &resp); err != nil {
				writeErr(w, err)
				return
			}
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// ---- text search ----

type searchResult struct {
	matches   []symbols.Match // in jj's order (by path), lines cleaned
	truncated bool
}

type searchEntry struct {
	done chan struct{}
	res  *searchResult
	err  error
}

// searchCache remembers finished searches and shares running ones: the
// page asks for definition, references and hover of one name at once.
type searchCache struct {
	mu      sync.Mutex
	entries map[string]*searchEntry
}

var commitIDRe = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// symbolSearch finds the lines of rev that mention name as a whole word.
func (s *Server) symbolSearch(ctx context.Context, rev, name string) (*searchResult, error) {
	// Only a full commit id names content that cannot change.
	if !commitIDRe.MatchString(rev) {
		return s.runSearch(ctx, rev, name)
	}
	key := rev + "\x00" + name
	c := &s.searches
	c.mu.Lock()
	e := c.entries[key]
	if e == nil {
		if c.entries == nil || len(c.entries) >= maxSearchCache {
			c.entries = map[string]*searchEntry{}
		}
		e = &searchEntry{done: make(chan struct{})}
		c.entries[key] = e
		go func() {
			// Not the request's context: others may be waiting for this
			// search when the first asker has gone. Search has its own timeout.
			e.res, e.err = s.runSearch(context.WithoutCancel(ctx), rev, name)
			if e.err != nil {
				c.mu.Lock()
				if c.entries[key] == e {
					delete(c.entries, key)
				}
				c.mu.Unlock()
			}
			close(e.done)
		}()
	}
	c.mu.Unlock()
	select {
	case <-e.done:
		return e.res, e.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Server) runSearch(ctx context.Context, rev, name string) (*searchResult, error) {
	// IsName has made sure the name is plain word characters.
	hits, truncated, err := s.repo.Search(ctx, rev, `\b`+name+`\b`, jj.DefaultSearchLimits)
	if err != nil {
		return nil, err
	}
	if truncated {
		// The cap may have been reached before the defining file was. A
		// second, narrow search looks for definition-shaped lines only.
		lim := jj.DefaultSearchLimits
		lim.Hits = 200
		if more, _, err := s.repo.Search(ctx, rev, symbols.DefinitionPattern(name), lim); err == nil {
			hits = append(more, hits...)
		}
	}
	res := &searchResult{truncated: truncated}
	type place struct {
		path string
		line int
	}
	seen := map[place]bool{}
	for _, h := range hits {
		if seen[place{h.Path, h.Line}] {
			continue
		}
		seen[place{h.Path, h.Line}] = true
		text := strings.TrimSuffix(validUTF8(h.Text), "\r")
		if len(symbols.Occurrences(text, name)) == 0 {
			continue // jj's idea of a word boundary differs here, or the line was cut
		}
		strength := symbols.Definition(h.Path, text, name)
		res.matches = append(res.matches, symbols.Match{Path: h.Path, Line: h.Line, Text: text, Def: strength != symbols.NoDefinition, Weak: strength == symbols.Weak})
	}
	return res, nil
}

// navText answers from the text search. definition: the lines that look
// like definitions; references: every line; hover: the first few
// definition lines, which is the nearest thing to a signature it has.
func (s *Server) navText(ctx context.Context, op string, req navRequest, resp *navResponse) error {
	res, err := s.symbolSearch(ctx, req.Rev, req.Name)
	if err != nil {
		return err
	}
	matches := make([]symbols.Match, 0, len(res.matches))
	for _, m := range res.matches {
		if op == "references" || m.Def {
			matches = append(matches, m)
		}
	}
	symbols.Rank(matches, req.Path)
	limit := maxNavItems
	switch op {
	case "definition":
		limit = maxDefItems
	case "hover":
		limit = 3
	}
	resp.Truncated = res.truncated
	if len(matches) > limit {
		matches = matches[:limit]
		resp.Truncated = resp.Truncated || op != "hover"
	}
	for _, m := range matches {
		item := textItem(m.Path, m.Line, m.Text, req.Name, -1, m.Def)
		item.Weak = m.Weak
		resp.Items = append(resp.Items, item)
	}
	return nil
}

// textItem builds an item for a line of a file. byteCol is where a
// language server pointed (-1: nowhere); the item's column is the name's
// occurrence there or, when it pointed elsewhere in the line (the start of
// a declaration, say), the first one.
func textItem(path string, line int, text, name string, byteCol int, def bool) navItem {
	at := symbols.Occurrences(text, name)
	col := 0
	if len(at) > 0 {
		col = at[0]
	}
	for _, i := range at {
		if i == byteCol {
			col = i
		}
	}
	if len(at) == 0 && byteCol > 0 && byteCol <= len(text) {
		col = byteCol
	}
	return navItem{Path: path, Line: line, Col: lsp.UTF16Col(text, col), Text: snippet(text, col), Def: def}
}

// snippet cuts a long line down to maxSnippet bytes around offset at,
// on character boundaries, marking each cut with "…".
func snippet(text string, at int) string {
	if len(text) <= maxSnippet {
		return text
	}
	start := 0
	if at > maxSnippet/3 {
		start = at - maxSnippet/3
	}
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	end := start + maxSnippet
	if end > len(text) {
		end = len(text)
	}
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	out := text[start:end]
	if start > 0 {
		out = "…" + out
	}
	if end < len(text) {
		out += "…"
	}
	return out
}

// ---- language servers ----

// diskFile reads a tracked file from the working copy, refusing anything
// that is not a plain file inside the repository: a path with "..", a
// symlink, a directory component that is a symlink leading out.
func (s *Server) diskFile(rel string) ([]byte, bool) {
	if !comments.ValidPath(rel) {
		return nil, false
	}
	full := filepath.Join(s.repo.Root, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxLSPFile {
		return nil, false
	}
	root, err := filepath.EvalSymlinks(s.repo.Root)
	if err != nil {
		return nil, false
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(full))
	if err != nil {
		return nil, false
	}
	if inside, err := filepath.Rel(root, dir); err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) || filepath.IsAbs(inside) {
		return nil, false
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, false
	}
	return data, true
}

// Why a file on disk cannot stand in for the file at a revision.
type diskState int

const (
	diskSame    diskState = iota // byte-identical: a language server's view is the reader's
	diskDiffers                  // tracked at the revision, but the disk has other content (or none)
	diskAbsent                   // not a file of the revision at all
)

// sameOnDisk compares path as it is at rev with the working copy.
func (s *Server) sameOnDisk(ctx context.Context, rev, path string) (data []byte, state diskState, err error) {
	want, err := s.repo.FileShow(ctx, rev, path)
	var jjErr *jj.Error
	if errors.As(err, &jjErr) && strings.Contains(jjErr.Stderr, "No such path") {
		return nil, diskAbsent, nil
	} else if err != nil {
		return nil, diskDiffers, err
	}
	have, ok := s.diskFile(path)
	if !ok || !bytes.Equal(have, want) {
		return nil, diskDiffers, nil
	}
	return have, diskSame, nil
}

// lineAt returns 0-based line n of data without its line ending.
func lineAt(data []byte, n int) (string, bool) {
	for i := 0; ; i++ {
		end := bytes.IndexByte(data, '\n')
		if i == n {
			if end < 0 {
				end = len(data)
				if end == 0 {
					return "", false // past the final newline
				}
			}
			return strings.TrimSuffix(string(data[:end]), "\r"), true
		}
		if end < 0 {
			return "", false
		}
		data = data[end+1:]
	}
}

// navNote says why a language server did not answer ("" when there is
// nothing worth telling), and whether asking again may help.
type navNote struct {
	text  string
	retry bool
}

func notef(format string, args ...any) navNote { return navNote{text: fmt.Sprintf(format, args...)} }

// navLSP tries to answer through a language server. answered is false
// when the text search should answer instead; note then says why, if a
// server exists for the file at all (and it is worth telling).
func (s *Server) navLSP(ctx context.Context, op string, req navRequest, resp *navResponse) (note navNote, answered bool) {
	if s.lsp == nil {
		return navNote{}, false
	}
	// "" also when the file is not in a project of the server's (no
	// go.mod, gleam.toml … above it): then nothing is started.
	server := s.lsp.ServerFor(req.Path)
	if server == "" {
		return navNote{}, false
	}
	// The server reads the disk; the reader is looking at a revision.
	content, state, err := s.sameOnDisk(ctx, req.Rev, req.Path)
	if err != nil || state == diskAbsent {
		return navNote{}, false
	}
	if state == diskDiffers {
		return notef("%s was not asked: this version of the file is not the one on disk", server), false
	}
	if isBinary(content) || !utf8.Valid(content) {
		return navNote{}, false
	}
	// The position must be the name the page says it is; if the two
	// disagree the page is showing something else than this file.
	line, ok := lineAt(content, req.Line-1)
	if !ok {
		return navNote{}, false
	}
	if word, start, ok := symbols.WordAt(line, lsp.ByteOffset(line, req.Col)); !ok || word != req.Name {
		return navNote{}, false
	} else {
		req.Col = lsp.UTF16Col(line, start)
	}
	lreq := lsp.Request{Path: req.Path, Content: content, Line: req.Line - 1, Col: req.Col, Start: !req.Passive}

	var locs []lsp.Location
	switch op {
	case "definition":
		locs, _, err = s.lsp.Definition(ctx, lreq)
	case "references":
		locs, _, err = s.lsp.References(ctx, lreq)
	case "hover":
		resp.Hover, _, err = s.lsp.Hover(ctx, lreq)
	}
	switch {
	case errors.Is(err, lsp.ErrNotStarted), errors.Is(err, lsp.ErrNoServer):
		return navNote{}, false // nothing was asked of it; nothing to explain
	case errors.Is(err, lsp.ErrStarting):
		return navNote{text: fmt.Sprintf("%s is still starting; ask again in a moment", server), retry: true}, false
	case errors.Is(err, context.DeadlineExceeded):
		return navNote{text: fmt.Sprintf("%s did not answer in time", server), retry: true}, false
	case err != nil:
		return notef("%s failed: %s", server, firstLine(err.Error(), 200)), false
	}
	resp.Engine, resp.LSP = server, true
	if op == "hover" {
		return notef("%s has nothing to say about this name", server), resp.Hover != ""
	}

	// Every file the answer points into must also be, on disk, what it is
	// at the revision: the line numbers are the disk's.
	files := map[string][]byte{}
	var inRepo []symbols.Match
	var external []navItem
	cols := map[string]int{}
	for _, loc := range locs {
		if loc.External {
			external = append(external, navItem{Path: loc.Path, Line: loc.Line + 1, Col: loc.Col, External: true, Def: op == "definition"})
			continue
		}
		data, known := files[loc.Path]
		if !known {
			if len(files) >= maxNavFiles {
				resp.Truncated = true
				continue
			}
			var state diskState
			data, state, err = s.sameOnDisk(ctx, req.Rev, loc.Path)
			switch {
			case err != nil:
				return notef("%s answered, but %s could not be checked against this revision", server, loc.Path), false
			case state == diskDiffers:
				return notef("%s answered with %s, which is not the same on disk as in this revision", server, loc.Path), false
			case state == diskAbsent:
				data = nil // inside the directory, not in the revision: build output, an ignored dependency
			}
			files[loc.Path] = data
		}
		if data == nil {
			external = append(external, navItem{Path: loc.Path, Line: loc.Line + 1, Col: loc.Col, External: true, Def: op == "definition"})
			continue
		}
		text, ok := lineAt(data, loc.Line)
		if !ok {
			continue // a position past the end of the file: not about this content
		}
		text = validUTF8(text)
		// A cheap check that the server's copy of the file is the disk's:
		// a definition or use of a name is on a line that contains it. (A
		// position at the very start of a file is a whole file — a module.)
		// A server answering from a stale copy fails this almost always.
		if len(symbols.Occurrences(text, req.Name)) == 0 && (loc.Line != 0 || loc.Col != 0) {
			return notef("%s answered with %s line %d, which does not mention %s: its view of the files is out of date", server, loc.Path, loc.Line+1, req.Name), false
		}
		cols[fmt.Sprintf("%s\x00%d", loc.Path, loc.Line+1)] = lsp.ByteOffset(text, loc.Col)
		inRepo = append(inRepo, symbols.Match{Path: loc.Path, Line: loc.Line + 1, Text: text, Def: op == "definition"})
	}
	if len(inRepo)+len(external) == 0 {
		return notef("%s found nothing for this name", server), false
	}
	symbols.Rank(inRepo, req.Path)
	seen := map[string]bool{}
	for _, m := range inRepo {
		key := fmt.Sprintf("%s\x00%d", m.Path, m.Line)
		if seen[key] {
			continue // two uses on one line are one row
		}
		seen[key] = true
		if len(resp.Items) >= maxNavItems {
			resp.Truncated = true
			break
		}
		resp.Items = append(resp.Items, textItem(m.Path, m.Line, m.Text, req.Name, cols[key], m.Def))
	}
	for _, item := range external {
		if len(resp.Items) >= maxNavItems {
			resp.Truncated = true
			break
		}
		resp.Items = append(resp.Items, item)
	}
	return navNote{}, true
}

// firstLine is the first line of s, cut to max bytes.
func firstLine(s string, max int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > max {
		s = strings.ToValidUTF8(s[:max], "") + "…"
	}
	return s
}
