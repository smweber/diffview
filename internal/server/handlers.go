package server

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"

	"diffview/internal/diff"
	"diffview/internal/highlight"
	"diffview/internal/jj"
)

const defaultLogLimit = 500

type logResponse struct {
	Revset  string      `json:"revset"`
	Changes []jj.Change `json:"changes"`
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
	changes, err := s.repo.Log(r.Context(), revset, limit)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, logResponse{Revset: revset, Changes: changes})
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
}

func newFileInfo(f *diff.File) fileInfo {
	info := fileInfo{
		Path: f.Path(), Status: f.Status, Binary: f.Binary,
		Added: f.Added, Removed: f.Removed, OldMode: f.OldMode, NewMode: f.NewMode,
	}
	if f.OldPath != "" && f.OldPath != info.Path {
		info.OldPath = f.OldPath
	}
	return info
}

type diffResponse struct {
	From    string      `json:"from"`
	To      string      `json:"to"`
	Changes []jj.Change `json:"changes"`
	Files   []fileInfo  `json:"files"`
	Added   int         `json:"added"`
	Removed int         `json:"removed"`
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
		// or reversed range would be misleading.
		writeError(w, http.StatusBadRequest, "the selection is empty: \"from\" must be \"to\" or one of its ancestors")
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
	resp := diffResponse{From: from, To: to, Changes: changes, Files: make([]fileInfo, len(files))}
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
		// Same treatment as the diff view gives stray bytes: U+FFFD.
		text := strings.ToValidUTF8(string(data), "\uFFFD")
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
// so uncommitted edits show up without every read touching the op log.
func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if err := s.repo.Snapshot(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	op, err := s.repo.OpID(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"opId": op})
}
