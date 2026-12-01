package server

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/smweber/diffview/internal/jj"
)

// keepAlive is how often an idle event stream gets a comment line, so
// proxies and the browser do not decide the connection is dead.
const keepAlive = 20 * time.Second

// MaxScanFiles is the largest working copy the watcher will stat; beyond it
// uncommitted edits are only noticed on Reload.
const MaxScanFiles = 20000

// repoState is what a page compares to decide whether it is out of date:
// the latest operation, and a fingerprint of the working-copy files on disk.
type repoState struct {
	OpID string `json:"opId"`
	WC   string `json:"wc"` // "" when scanning is off or the repo is too big
}

// watcher notices that the repo changed and tells the pages listening on
// /api/events. It only works while somebody listens: its loop starts with
// the first subscriber and ends with the last, so an idle diffview spawns no
// jj processes.
//
// Everything it does is read-only. It must be: diffview watches repos that
// agents and people are running jj in, and a background `jj util snapshot`
// overlapping an editor-based or slow jj command (describe, commit, split,
// squash, diffedit, fix) makes that command fail with "Concurrent checkout"
// and can leave the working-copy change divergent. So:
//
//   - every poll it reads the operation id (`jj op log --ignore-working-copy`),
//     which catches every jj command;
//   - every scan interval it stats the files tracked in @ and hashes their
//     sizes and mtimes, which catches uncommitted edits to tracked files
//     without asking jj to record anything. New, still-untracked files are
//     not seen until something snapshots them (Reload does).
//
// Snapshots happen only on an explicit user action: page load and Reload.
type watcher struct {
	repo       *jj.Repo
	poll, scan time.Duration
	// onPoll, if set, runs on every poll: other things worth watching
	// while a page is listening (the comments file).
	onPoll func()

	mu      sync.Mutex
	subs    map[chan repoState]struct{}
	running bool
	last    repoState

	// The tracked-file list, re-read when the operation id moves.
	fpMu   sync.Mutex
	listOp string
	files  []string
}

func newWatcher(repo *jj.Repo, poll, scan time.Duration) *watcher {
	return &watcher{repo: repo, poll: poll, scan: scan, subs: map[chan repoState]struct{}{}}
}

// state reads the repo's current state. It never writes to the repo.
func (w *watcher) state(ctx context.Context) (repoState, error) {
	id, err := w.repo.OpID(ctx)
	if err != nil {
		return repoState{}, err
	}
	return repoState{OpID: id, WC: w.fingerprint(ctx, id)}, nil
}

// fingerprint hashes path, size and mtime of every file tracked in @ as of
// operation opID. Two calls agree exactly when no tracked file was touched
// in between. "" means "not scanned" (off, too many files, or jj failed).
func (w *watcher) fingerprint(ctx context.Context, opID string) string {
	if w.scan <= 0 {
		return ""
	}
	w.fpMu.Lock()
	defer w.fpMu.Unlock()
	if w.files == nil || w.listOp != opID {
		files, err := w.repo.FileList(ctx, "@")
		if err != nil {
			return ""
		}
		w.files, w.listOp = files, opID
	}
	if len(w.files) > MaxScanFiles {
		return ""
	}
	h := fnv.New64a()
	var buf []byte
	for _, p := range w.files {
		buf = append(buf[:0], p...)
		buf = append(buf, 0)
		if info, err := os.Lstat(filepath.Join(w.repo.Root, filepath.FromSlash(p))); err != nil {
			buf = append(buf, '-') // deleted on disk
		} else {
			buf = strconv.AppendInt(buf, info.Size(), 10)
			buf = append(buf, ' ')
			buf = strconv.AppendInt(buf, info.ModTime().UnixNano(), 10)
		}
		buf = append(buf, '\n')
		h.Write(buf)
	}
	return strconv.FormatUint(h.Sum64(), 36)
}

// subscribe registers a listener that already knows the repo is at
// `current`. The channel carries later states; only the newest is kept if
// the listener is slow. (When the loop is already running and has not yet
// seen `current`, its next poll tells everyone, this listener included; the
// page ignores a state it already has.)
func (w *watcher) subscribe(current repoState) (ch chan repoState, cancel func()) {
	ch = make(chan repoState, 1)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.subs[ch] = struct{}{}
	if !w.running {
		w.running = true
		w.last = current
		go w.loop()
	}
	return ch, func() {
		w.mu.Lock()
		delete(w.subs, ch)
		w.mu.Unlock()
	}
}

func (w *watcher) loop() {
	ticker := time.NewTicker(w.poll)
	defer ticker.Stop()
	nextScan := time.Now().Add(w.scan)
	for range ticker.C {
		w.mu.Lock()
		if len(w.subs) == 0 {
			w.running = false
			w.mu.Unlock()
			return
		}
		next := w.last
		w.mu.Unlock()
		if w.onPoll != nil {
			w.onPoll()
		}

		ctx, cancel := context.WithTimeout(context.Background(), jj.Timeout)
		id, err := w.repo.OpID(ctx)
		if err != nil || id == "" {
			cancel()
			continue
		}
		// A new operation may have rewritten the working copy, so scan
		// right away; otherwise scan on its own, slower clock, and never
		// spend more than a tenth of the time on it.
		if id != next.OpID || !time.Now().Before(nextScan) {
			start := time.Now()
			next.WC = w.fingerprint(ctx, id)
			nextScan = time.Now().Add(max(w.scan, 10*time.Since(start)))
		}
		next.OpID = id
		cancel()

		w.mu.Lock()
		if next != w.last {
			w.last = next
			for ch := range w.subs {
				select {
				case <-ch: // drop the stale state the listener never read
				default:
				}
				ch <- next
			}
		}
		w.mu.Unlock()
	}
}

// handleEvents is a server-sent event stream:
//
//	event: hello   data: {"opId": "...", "wc": "..."}   once, on connect
//	event: change  data: {"opId": "...", "wc": "..."}   whenever either moves
//	event: comments  data: {"finished": bool}           the review was edited
//
// The page compares both with what /api/refresh returned when it loaded.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}
	current, err := s.watch.state(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	ch, cancel := s.watch.subscribe(current)
	defer cancel()
	notes, cancelNotes := s.hub.subscribe()
	defer cancelNotes()

	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	send := func(event string, st repoState) {
		data, _ := json.Marshal(st)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		flusher.Flush()
	}
	send("hello", current)
	ping := time.NewTicker(keepAlive)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.done:
			// A --wait review was handed over: the process is about to
			// exit, and an open stream would hold up its shutdown. What is
			// already queued — the "finished" note — still goes out.
			for {
				select {
				case msg := <-notes:
					fmt.Fprint(w, commentsEvent(msg))
				default:
					flusher.Flush()
					return
				}
			}
		case st := <-ch:
			send("change", st)
		case msg := <-notes:
			fmt.Fprint(w, commentsEvent(msg))
			flusher.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
