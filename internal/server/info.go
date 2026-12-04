package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// infoResponse is what the page shows about the session: which repository
// it is (with several diffviews open, the tabs are told apart by it), and
// whether it may stop the server.
type infoResponse struct {
	// Root is the workspace root, absolute; Path is the same with the home
	// directory as "~"; Name is its last element.
	Root string `json:"root"`
	Path string `json:"path"`
	Name string `json:"name"`
	// Quit: POST /api/quit stops diffview.
	Quit bool `json:"quit"`
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	if s.repo == nil {
		writeError(w, http.StatusInternalServerError, "no repository")
		return
	}
	home, _ := os.UserHomeDir()
	writeJSON(w, http.StatusOK, infoResponse{
		Root: s.repo.Root,
		Path: tildePath(s.repo.Root, home),
		Name: filepath.Base(s.repo.Root),
		Quit: s.onQuit != nil,
	})
}

// tildePath writes a path under home as ~/…; others are unchanged.
func tildePath(p, home string) string {
	if home == "" || home == string(filepath.Separator) {
		return p
	}
	if p == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(p, home+string(filepath.Separator)); ok {
		return "~" + string(filepath.Separator) + rest
	}
	return p
}

// handleQuit stops diffview at the page's request. Like every route that
// changes something it takes JSON only, so a form on another site cannot
// send it.
func (s *Server) handleQuit(w http.ResponseWriter, r *http.Request) {
	if s.onQuit == nil {
		writeError(w, http.StatusNotFound, "stopping from the page is not available here")
		return
	}
	var none struct{}
	if !readJSON(w, r, &none) {
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	s.quitOnce.Do(s.onQuit)
}
