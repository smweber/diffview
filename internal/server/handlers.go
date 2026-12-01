package server

import (
	"bytes"
	"hash/fnv"
	"net/http"
	"strconv"
	"strings"

	"github.com/smweber/diffview/internal/diff"
	"github.com/smweber/diffview/internal/highlight"
	"github.com/smweber/diffview/internal/jj"
)

const defaultLogLimit = 500

// maxImmutableDepth caps the `immutable` parameter of /api/log. The row
// limit bounds what is listed anyway; this bounds what jj is asked to walk.
const maxImmutableDepth = 5000

type logResponse struct {
	Revset  string      `json:"revset"`
	Changes []jj.Change `json:"changes"`
	// Truncated: the revset has more changes than the limit let through.
	Truncated bool `json:"truncated"`
	// Immutable describes the "immutable history" fold; only for the
	// default list (no revset given).
	Immutable *immutableInfo `json:"immutable,omitempty"`
}

type immutableInfo struct {
	// Depth is the `immutable` parameter as applied: how many generations
	// of immutable history, counted from the immutable heads, were added
	// to the default list.
	Depth int `json:"depth"`
	// Available: there is immutable history the default list does not
	// show, so the fold is worth offering at all.
	Available bool `json:"available"`
	// More: immutable history exists beyond what this response lists.
	More bool `json:"more"`
}

// immutableHistory builds the revset for the default list plus `depth`
// generations of immutable history, and says what lies beyond. Everything
// in the revset is fixed text, the user's own revsets.log, or an integer.
func (s *Server) immutableHistory(r *http.Request, depth int) (revset string, info *immutableInfo) {
	ctx := r.Context()
	def := "(" + s.repo.DefaultLogRevset(ctx) + ")"
	info = &immutableInfo{Depth: depth}
	// Older immutable changes exist if any ancestor of an immutable head
	// is missing from what is listed. jj stops at the first one found.
	beyond := func(listed string) bool {
		found, err := s.repo.Any(ctx, "::immutable_heads() ~ ("+listed+")")
		return err == nil && found
	}
	info.Available = beyond(def)
	if depth == 0 || !info.Available {
		info.More = info.Available
		return "", info // the plain default list, exactly as `jj log` has it
	}
	revset = def + " | ancestors(immutable_heads(), " + strconv.Itoa(depth) + ")"
	info.More = beyond(revset)
	return revset, info
}

func (s *Server) handleLog(w http.ResponseWriter, r *http.Request) {
	revset := r.URL.Query().Get("revset")
	limit := defaultLogLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = n
	}
	// The change list shows what `jj log` shows, graph included.
	depth := 0
	if v := r.URL.Query().Get("immutable"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > maxImmutableDepth {
			writeError(w, http.StatusBadRequest, "immutable must be an integer from 0 to "+strconv.Itoa(maxImmutableDepth))
			return
		}
		depth = n
	}
	// The fold belongs to the default list; a revset the user typed is
	// listed exactly as typed.
	listed := revset
	var info *immutableInfo
	if revset == "" {
		listed, info = s.immutableHistory(r, depth)
	}
	// One more than asked for, to learn whether the list was cut short.
	changes, err := s.repo.LogGraph(r.Context(), listed, limit+1)
	if err != nil {
		writeErr(w, err)
		return
	}
	truncated := len(changes) > limit
	if truncated {
		changes = changes[:limit]
	}
	writeJSON(w, http.StatusOK, logResponse{Revset: revset, Changes: changes, Truncated: truncated, Immutable: info})
}

// fileInfo describes one changed file; it is the element of /api/diff's file
// list and the header of /api/diff/file.
type fileInfo struct {
	Path    string `json:"path"`
	OldPath string `json:"oldPath,omitempty"` // set for renames and copies only
	Status  string `json:"status"`
	Binary  bool   `json:"binary"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	OldMode string `json:"oldMode,omitempty"`
	NewMode string `json:"newMode,omitempty"`
	// Sig changes whenever this file's diff does; the page keys "viewed"
	// marks on it.
	Sig string `json:"sig"`
}

// signature hashes what identifies a file's diff: status, paths, modes and
// the blob ids of both sides (the "index" line). Pure renames and mode-only
// changes have no index line; their other fields say everything.
func signature(f *diff.File) string {
	h := fnv.New64a()
	for _, part := range []string{f.Status, f.OldPath, f.NewPath, f.OldMode, f.NewMode, f.Index} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return strconv.FormatUint(h.Sum64(), 36)
}

func newFileInfo(f *diff.File) fileInfo {
	info := fileInfo{
		Path: f.Path(), Status: f.Status, Binary: f.Binary,
		Added: f.Added, Removed: f.Removed, OldMode: f.OldMode, NewMode: f.NewMode,
		Sig: signature(f),
	}
	if f.OldPath != "" && f.OldPath != info.Path {
		info.OldPath = f.OldPath
	}
	return info
}

type diffResponse struct {
	// Repo is the workspace root; the page namespaces what it stores by it.
	Repo string `json:"repo"`
	From string `json:"from"`
	To   string `json:"to"`
	// The commits the selection's ends were when this list was made. The
	// page fetches rows by these, not by change id, so a change rewritten
	// in the meantime cannot give rows that disagree with the list.
	FromCommit string      `json:"fromCommit"`
	ToCommit   string      `json:"toCommit"`
	Changes    []jj.Change `json:"changes"`
	Files      []fileInfo  `json:"files"`
	Added      int         `json:"added"`
	Removed    int         `json:"removed"`
}

// selection reads from/to, defaulting to the command-line selection; giving
// only one of them selects that single change.
func (s *Server) selection(r *http.Request) (from, to string) {
	from, to = r.URL.Query().Get("from"), r.URL.Query().Get("to")
	switch {
	case from == "" && to == "":
		return s.from, s.to
	case from == "":
		return to, to
	case to == "":
		return from, from
	}
	return from, to
}

func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	from, to := s.selection(r)
	revset := jj.Range(from, to)
	changes, err := s.repo.Log(r.Context(), revset, 0)
	if err != nil {
		writeErr(w, err)
		return
	}
	if len(changes) == 0 {
		// jj happily diffs an empty set; showing "no changes" for a mistyped
		// or reversed range would be misleading. Two changes on different
		// branches (a shift-click across them) also end up here.
		writeError(w, http.StatusBadRequest, "These two changes aren't on one line of history, so they can't be viewed as a range.")
		return
	}
	out, err := s.repo.Diff(r.Context(), revset, jj.DiffOptions{Context: 0})
	if err != nil {
		writeErr(w, err)
		return
	}
	files, err := diff.Parse(out)
	if err != nil {
		writeErr(w, err)
		return
	}
	resp := diffResponse{
		Repo: s.repo.Root, From: from, To: to,
		FromCommit: changes[len(changes)-1].CommitID, ToCommit: changes[0].CommitID,
		Changes: changes, Files: make([]fileInfo, len(files)),
	}
	for i := range files {
		resp.Files[i] = newFileInfo(&files[i])
		resp.Added += files[i].Added
		resp.Removed += files[i].Removed
	}
	writeJSON(w, http.StatusOK, resp)
}

type fileDiffResponse struct {
	fileInfo
	Lang     string     `json:"lang"`
	OldNoEOL bool       `json:"oldNoEol"`
	NewNoEOL bool       `json:"newNoEol"`
	Rows     []diff.Row `json:"rows"`
}

func (s *Server) handleDiffFile(w http.ResponseWriter, r *http.Request) {
	from, to := s.selection(r)
	path := r.URL.Query().Get("path")
	if path == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	// Full context makes the hunks span the whole file, so both sides can be
	// rebuilt from the diff alone and always agree with it.
	out, err := s.repo.Diff(r.Context(), jj.Range(from, to), jj.DiffOptions{Paths: []string{path}, Context: jj.FullContext})
	if err != nil {
		writeErr(w, err)
		return
	}
	files, err := diff.Parse(out)
	if err != nil {
		writeErr(w, err)
		return
	}
	var f *diff.File
	for i := range files {
		if files[i].Path() == path {
			f = &files[i]
		}
	}
	if f == nil {
		writeError(w, http.StatusNotFound, "file is not changed in this selection: "+path)
		return
	}
	writeJSON(w, http.StatusOK, fileDiffResponse{
		fileInfo: newFileInfo(f),
		Lang:     highlight.Language(path),
		OldNoEOL: f.OldNoEOL,
		NewNoEOL: f.NewNoEOL,
		Rows:     diff.BuildRows(f, highlight.Lines),
	})
}

type fileResponse struct {
	Rev    string   `json:"rev"`
	Path   string   `json:"path"`
	Lang   string   `json:"lang"`
	Binary bool     `json:"binary"`
	NoEOL  bool     `json:"noEol"`
	Lines  []string `json:"lines"` // highlighted HTML, one entry per line
}

func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	rev, path := revParam(r), r.URL.Query().Get("path")
	if path == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	data, err := s.repo.FileShow(r.Context(), rev, path)
	if err != nil {
		writeErr(w, err)
		return
	}
	resp := fileResponse{Rev: rev, Path: path, Lang: highlight.Language(path), Lines: []string{}}
	switch {
	case isBinary(data):
		resp.Binary = true
	case len(data) > 0:
		// Same treatment as the diff view gives stray bytes: one U+FFFD
		// per byte (see validUTF8).
		text := validUTF8(string(data))
		resp.NoEOL = !strings.HasSuffix(text, "\n")
		resp.Lines = highlight.Lines(path, strings.TrimSuffix(text, "\n"))
	}
	writeJSON(w, http.StatusOK, resp)
}

// isBinary uses the rule git and jj use for diffs — a NUL byte — so a file
// is binary here exactly when its diff is.
func isBinary(data []byte) bool {
	return bytes.IndexByte(data, 0) >= 0
}

type treeResponse struct {
	Rev   string   `json:"rev"`
	Files []string `json:"files"`
}

func (s *Server) handleTree(w http.ResponseWriter, r *http.Request) {
	rev := revParam(r)
	files, err := s.repo.FileList(r.Context(), rev)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, treeResponse{Rev: rev, Files: files})
}

func revParam(r *http.Request) string {
	if rev := r.URL.Query().Get("rev"); rev != "" {
		return rev
	}
	return "@"
}

// handleRefresh snapshots the working copy; the page calls it once per load
// and per Reload — the only times diffview writes to the repo, and only
// because the user asked. It answers with the state the page is about to
// load at, in the form /api/events reports later states.
func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	// It changes something (the operation log), so like every such route it
	// takes JSON only: a form on another site cannot send that.
	var none struct{}
	if !readJSON(w, r, &none) {
		return
	}
	if err := s.repo.Snapshot(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	st, err := s.watch.state(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}
