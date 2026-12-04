// Package server exposes the JSON API and the embedded frontend.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/smweber/diffview/internal/comments"
	"github.com/smweber/diffview/internal/highlight"
	"github.com/smweber/diffview/internal/jj"
	"github.com/smweber/diffview/internal/lsp"
	"github.com/smweber/diffview/web"
)

// Options configures New. The zero value of each interval picks its default.
type Options struct {
	// The initial selection (from the command line): what /api/diff shows
	// when the page does not ask for a selection of its own.
	From, To string
	// PollInterval is how often the operation id is read while a page is
	// listening on /api/events.
	PollInterval time.Duration
	// ScanInterval is how often the tracked working-copy files are stat'ed
	// (read-only) while a page is listening, to notice uncommitted edits;
	// negative turns the scan off.
	ScanInterval time.Duration
	// Wait: diffview runs as `diffview --wait`. "Finish review" then hands
	// the review's markdown to OnFinish (once) and the server stops taking
	// changes; the caller prints it and shuts down.
	// archive is the path of the archived review's .json ("" if the
	// review was empty); its .md sits beside it.
	Wait     bool
	OnFinish func(markdown, archive string)
	// LSP answers symbol navigation through language servers where it
	// can; nil (--no-lsp) leaves it all to the text search. The caller
	// owns it and closes it.
	LSP *lsp.Manager
	// OnQuit, if set, is called once when the page asks diffview to stop
	// (POST /api/quit), after the answer has been sent. Not with Wait:
	// there "Finish review" is how the session ends.
	OnQuit func()
}

const (
	DefaultPollInterval = time.Second
	DefaultScanInterval = 2 * time.Second
)

type Server struct {
	repo *jj.Repo
	// The initial selection; the server itself holds no "current" selection,
	// each page passes the one it is showing.
	from, to string
	watch    *watcher

	// The review being written: .jj/diffview/comments.json of the workspace.
	store *comments.Store
	hub   hub
	// --wait: done is closed when the review has been handed over.
	// What comments.json looked like after this server's last write; see
	// checkStore.
	stampMu sync.Mutex
	stamp   string
	// Symbol navigation (nav.go): the language servers, if any, and the
	// text searches already made.
	lsp      *lsp.Manager
	searches searchCache
	// Line maps between commits, for placing comments (placement.go).
	places     placeCache
	wait       bool
	onFinish   func(markdown, archive string)
	done       chan struct{}
	finishOnce sync.Once
	handOver   sync.Once
	onQuit     func()
	quitOnce   sync.Once
}

// New returns the handler for everything diffview serves.
func New(repo *jj.Repo, opts Options) http.Handler {
	return build(repo, opts).handler()
}

func build(repo *jj.Repo, opts Options) *Server {
	if opts.PollInterval == 0 {
		opts.PollInterval = DefaultPollInterval
	}
	if opts.ScanInterval == 0 {
		opts.ScanInterval = DefaultScanInterval
	}
	s := &Server{repo: repo, from: opts.From, to: opts.To, wait: opts.Wait, onFinish: opts.OnFinish, done: make(chan struct{}), lsp: opts.LSP}
	if !opts.Wait {
		s.onQuit = opts.OnQuit
	}
	s.watch = newWatcher(repo, opts.PollInterval, opts.ScanInterval)
	if repo != nil {
		// The workspace's own .jj: with several workspaces, each has its
		// own review. jj never snapshots anything under .jj.
		s.store = comments.Open(filepath.Join(repo.Root, ".jj"))
		s.stamp = s.store.Stamp()
		s.watch.onPoll = s.checkStore
	}
	if s.lsp != nil {
		s.watch.onFiles = s.lsp.FilesChanged
	}
	return s
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", s.handleInfo)
	mux.HandleFunc("POST /api/quit", s.handleQuit)
	mux.HandleFunc("GET /api/log", s.handleLog)
	mux.HandleFunc("GET /api/diff", s.handleDiff)
	mux.HandleFunc("GET /api/diff/file", s.handleDiffFile)
	mux.HandleFunc("GET /api/file", s.handleFile)
	mux.HandleFunc("GET /api/tree", s.handleTree)
	mux.HandleFunc("POST /api/refresh", s.handleRefresh)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("POST /api/nav/definition", s.handleNav("definition"))
	mux.HandleFunc("POST /api/nav/references", s.handleNav("references"))
	mux.HandleFunc("POST /api/nav/hover", s.handleNav("hover"))
	mux.HandleFunc("GET /api/comments", s.review(s.handleComments))
	mux.HandleFunc("POST /api/comments", s.review(s.handleCommentCreate))
	mux.HandleFunc("PUT /api/comments/{id}", s.review(s.handleCommentUpdate))
	mux.HandleFunc("DELETE /api/comments/{id}", s.review(s.handleCommentDelete))
	mux.HandleFunc("POST /api/comments/{id}/restore", s.review(s.handleCommentRestore))
	mux.HandleFunc("GET /api/review", s.review(s.handleReviewGet))
	mux.HandleFunc("PUT /api/review", s.review(s.handleReviewPut))
	mux.HandleFunc("GET /api/review/export", s.review(s.handleReviewExport))
	mux.HandleFunc("POST /api/review/finish", s.review(s.handleReviewFinish))
	mux.HandleFunc("POST /api/review/discard", s.review(s.handleReviewDiscard))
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

// review wraps the comment routes: they need the store, which exists only
// with a repository (a server built without one serves the static files).
func (s *Server) review(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.store == nil {
			writeError(w, http.StatusInternalServerError, "no repository")
			return
		}
		next(w, r)
	}
}

// localOnly rejects requests whose Host (or Origin, when a browser sends one)
// is not this machine. Binding to 127.0.0.1 is not enough: with DNS rebinding
// a hostile page can reach the port under its own hostname.
//
// It also rejects API requests a browser marks as coming from another site.
// "No-cors" requests — <img src>, <script src>, a navigation — carry no
// Origin header, so the check above does not see them; Sec-Fetch-Site does.
// The page's own requests say "same-origin"; "none" is the user typing a
// URL. Clients that send no such header (curl, tests) are not browsers
// being steered by a hostile page.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if site := r.Header.Get("Sec-Fetch-Site"); strings.HasPrefix(r.URL.Path, "/api/") &&
			site != "" && site != "same-origin" && site != "none" {
			writeError(w, http.StatusForbidden, "forbidden cross-site request")
			return
		}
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
//
// A revision that does not exist is 404 rather than 400 so the page can tell
// "the selected change was abandoned" from a malformed request.
func writeErr(w http.ResponseWriter, err error) {
	var jjErr *jj.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, err.Error())
	case errors.As(err, &jjErr) && strings.Contains(jjErr.Stderr, "No such path"):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.As(err, &jjErr) && jjErr.NoSuchRevision():
		writeError(w, http.StatusNotFound, err.Error())
	case errors.As(err, &jjErr) && strings.Contains(jjErr.Stderr, "revsets with gaps"):
		writeError(w, http.StatusBadRequest, "These changes can't be viewed as one range: it has changes missing in between (a change inside it has a parent outside it).")
	case errors.As(err, &jjErr):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
