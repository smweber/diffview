// Package server exposes the JSON API and the embedded frontend.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"

	"diffview/internal/highlight"
	"diffview/internal/jj"
	"diffview/web"
)

type Server struct {
	repo *jj.Repo
	// The selection given on the command line; /api/diff falls back to it.
	from, to string
}

// New returns the handler for everything diffview serves.
func New(repo *jj.Repo, from, to string) http.Handler {
	s := &Server{repo: repo, from: from, to: to}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/log", s.handleLog)
	mux.HandleFunc("GET /api/diff", s.handleDiff)
	mux.HandleFunc("GET /api/diff/file", s.handleDiffFile)
	mux.HandleFunc("GET /api/file", s.handleFile)
	mux.HandleFunc("GET /api/tree", s.handleTree)
	mux.HandleFunc("POST /api/refresh", s.handleRefresh)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint")
	})
	css := []byte(highlight.CSS())
	mux.HandleFunc("/chroma.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(css)
	})
	mux.Handle("/", http.FileServerFS(web.FS))
	return localOnly(headers(mux))
}

// localOnly rejects requests whose Host (or Origin, when a browser sends one)
// is not this machine. Binding to 127.0.0.1 is not enough: with DNS rebinding
// a hostile page can reach the port under its own hostname.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLocalHost(r.Host) {
			writeError(w, http.StatusForbidden, "forbidden host")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !isLocalHost(u.Host) {
				writeError(w, http.StatusForbidden, "forbidden origin")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isLocalHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// headers sets what every response needs. no-store: the repo changes under
// us and the binary may be rebuilt between runs on the same port. The frame
// rules stop another site embedding the UI to trick clicks out of the user.
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeErr maps an error to a status: jj rejecting the request (bad revset,
// unknown path) is the caller's fault, anything else is ours. Requests the
// client abandoned also land in the default case; nobody reads those.
func writeErr(w http.ResponseWriter, err error) {
	var jjErr *jj.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, err.Error())
	case errors.As(err, &jjErr) && strings.Contains(jjErr.Stderr, "No such path"):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.As(err, &jjErr):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
