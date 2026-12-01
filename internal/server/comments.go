package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"

	"github.com/smweber/diffview/internal/comments"
)

// maxBody bounds every request body. A comment is at most a few tens of
// kilobytes (comments.Max*); a megabyte leaves room for JSON escaping.
const maxBody = 1 << 20

// readJSON decodes a request body into v, or answers the error itself.
//
// Insisting on Content-Type: application/json is a security rule, not
// tidiness: a form on another site can POST here, but only as
// urlencoded, multipart or text/plain — any other type needs a CORS
// preflight, which this server never answers. (The Sec-Fetch-Site check in
// localOnly stops the same request in current browsers; this holds in all.)
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body is too large")
		} else {
			writeError(w, http.StatusBadRequest, "could not read the request body")
		}
		return false
	}
	// Routes that take no fields (delete, discard) accept an empty body.
	if len(strings.TrimSpace(string(data))) == 0 {
		return true
	}
	if err := json.Unmarshal(data, v); err != nil {
		writeError(w, http.StatusBadRequest, "request body is not valid JSON: "+err.Error())
		return false
	}
	return true
}

// writeStoreErr maps a comment-store error to a status.
func writeStoreErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, comments.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, comments.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, comments.ErrClosed):
		writeSent(w)
	case errors.Is(err, comments.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "comment storage: "+err.Error())
	}
}

// hub fans small messages out to the open event streams, so that a comment
// saved in one tab shows up in the others.
type hub struct {
	mu   sync.Mutex
	subs map[chan string]struct{}
}

func (h *hub) subscribe() (ch chan string, cancel func()) {
	ch = make(chan string, 8)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = map[chan string]struct{}{}
	}
	h.subs[ch] = struct{}{}
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

// publish never blocks: a listener that is not keeping up misses the
// message, and learns the state from its next request anyway.
func (h *hub) publish(msg string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

// commentsChanged tells every page to fetch the comments again. finished:
// a --wait review was handed over and this server is about to exit.
func (s *Server) commentsChanged(finished bool) {
	data, _ := json.Marshal(map[string]bool{"finished": finished})
	s.hub.publish(string(data))
}

// mutate runs one change to the stored review and notes what the file
// looks like afterwards, so that checkStore can tell this server's own
// writes from another process's.
func (s *Server) mutate(change func() error) error {
	s.stampMu.Lock()
	defer s.stampMu.Unlock()
	err := change()
	s.stamp = s.store.Stamp()
	return err
}

// checkStore is called on every poll of the watcher (so only while a page
// is listening): if comments.json is not as this server left it, another
// diffview on the same workspace changed the review — a `diffview --wait`
// beside one left running, say — and the pages here are told to look again.
func (s *Server) checkStore() {
	if s.store == nil {
		return
	}
	s.stampMu.Lock()
	now := s.store.Stamp()
	changed := now != s.stamp
	s.stamp = now
	s.stampMu.Unlock()
	if changed {
		s.commentsChanged(false)
	}
}

// reviewInfo is the overall comment plus what the page needs to know about
// the review as a whole.
type reviewInfo struct {
	Body    string `json:"body"`
	Updated string `json:"updated,omitempty"`
	// Wait: diffview was started with --wait, so "Finish review" hands the
	// review to the waiting process and ends the session.
	Wait bool `json:"wait"`
	// Finished: that has happened.
	Finished bool `json:"finished"`
	Count    int  `json:"count"` // comments in the review
	// Warning: something the reviewer must be told about the stored
	// comments (an unreadable file was set aside).
	Warning string `json:"warning,omitempty"`
}

func (s *Server) reviewInfo(doc comments.Document) reviewInfo {
	return reviewInfo{
		Body: doc.Review.Body, Updated: doc.Review.Updated,
		Wait: s.wait, Finished: s.isFinished(), Count: len(doc.Comments), Warning: s.store.Warning(),
	}
}

func (s *Server) isFinished() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// placedComment is a comment together with where it shows in the
// selection the page asked about.
type placedComment struct {
	comments.Comment
	Placement *Placement `json:"placement,omitempty"`
}

type commentsResponse struct {
	Comments []placedComment `json:"comments"`
	Review   reviewInfo      `json:"review"`
}

// handleComments lists the review's comments, oldest first; ?path= keeps
// one file's, ?change= those made in a selection containing that change id.
//
// With ?from=&to= (the selection's ends as the page names them; and
// fromCommit/toCommit, the commits its rows were loaded from) every comment
// carries its placement in that selection. The page draws from that and
// decides nothing itself, so it shows a comment exactly where the export
// will say it is.
func (s *Server) handleComments(w http.ResponseWriter, r *http.Request) {
	doc, err := s.store.Load()
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	q := r.URL.Query()
	path, change := q.Get("path"), q.Get("change")
	var sel *selection
	if q.Get("from") != "" && q.Get("to") != "" {
		got, err := s.pageSelection(r.Context(), q.Get("from"), q.Get("to"), q.Get("fromCommit"), q.Get("toCommit"))
		if err != nil {
			writeErr(w, err)
			return
		}
		sel = &got
	}
	out := []placedComment{}
	for _, c := range doc.Comments {
		if path != "" && c.Path != path {
			continue
		}
		if change != "" && !inSelection(c, change) {
			continue
		}
		pc := placedComment{Comment: c}
		if sel != nil {
			p, err := s.place(r.Context(), c, *sel)
			if err != nil {
				writeErr(w, err)
				return
			}
			pc.Placement = &p
		}
		out = append(out, pc)
	}
	writeJSON(w, http.StatusOK, commentsResponse{Comments: out, Review: s.reviewInfo(doc)})
}

func inSelection(c comments.Comment, changeID string) bool {
	for _, ch := range c.Changes {
		if ch.ChangeID == changeID {
			return true
		}
	}
	return false
}

// mutable answers 409 once a --wait review has been handed over: the
// process is on its way out and anything saved now would be lost to the
// agent that already has the review. It is only the early answer; what
// actually closes the review is the store (comments.ErrClosed), under its
// lock.
func (s *Server) mutable(w http.ResponseWriter) bool {
	if s.isFinished() {
		writeSent(w)
		return false
	}
	return true
}

// writeSent is the 409 for "this review was handed over". It says so in a
// field of its own: a page that was not listening when that happened (a
// hidden tab holds no event stream) learns it from whatever it asks next.
func writeSent(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]any{"error": comments.ErrClosed.Error(), "finished": true})
}

func (s *Server) handleCommentCreate(w http.ResponseWriter, r *http.Request) {
	var c comments.Comment
	if !s.mutable(w) || !readJSON(w, r, &c) {
		return
	}
	var saved comments.Comment
	err := s.mutate(func() (err error) {
		saved, err = s.store.Add(c)
		return err
	})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	s.commentsChanged(false)
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) handleCommentUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Body string `json:"body"`
	}
	if !s.mutable(w) || !readJSON(w, r, &body) {
		return
	}
	var saved comments.Comment
	err := s.mutate(func() (err error) {
		saved, err = s.store.Edit(r.PathValue("id"), body.Body)
		return err
	})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	s.commentsChanged(false)
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleCommentDelete(w http.ResponseWriter, r *http.Request) {
	var none struct{}
	if !s.mutable(w) || !readJSON(w, r, &none) {
		return
	}
	if err := s.mutate(func() error { return s.store.Delete(r.PathValue("id")) }); err != nil {
		writeStoreErr(w, err)
		return
	}
	s.commentsChanged(false)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// handleCommentRestore undoes a delete made a moment ago: the comment
// comes back with its id, its timestamps and its place (comments.Restore).
func (s *Server) handleCommentRestore(w http.ResponseWriter, r *http.Request) {
	var none struct{}
	if !s.mutable(w) || !readJSON(w, r, &none) {
		return
	}
	var back comments.Comment
	err := s.mutate(func() (err error) {
		back, err = s.store.Restore(r.PathValue("id"))
		return err
	})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	s.commentsChanged(false)
	writeJSON(w, http.StatusOK, back)
}

func (s *Server) handleReviewGet(w http.ResponseWriter, r *http.Request) {
	doc, err := s.store.Load()
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.reviewInfo(doc))
}

func (s *Server) handleReviewPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Body string `json:"body"`
	}
	if !s.mutable(w) || !readJSON(w, r, &body) {
		return
	}
	err := s.mutate(func() error {
		_, err := s.store.SetReview(body.Body)
		return err
	})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	s.commentsChanged(false)
	s.handleReviewGet(w, r)
}

// export renders a review with every comment placed where its code is now.
// It fails rather than guess when jj cannot be asked.
func (s *Server) export(r *http.Request, doc comments.Document, extra []comments.ChangeRef) (string, error) {
	var failed error
	md := comments.Export(doc, s.locator(r.Context(), &failed), extra)
	if failed != nil {
		return "", fmt.Errorf("could not check where the comments are now: %w", failed)
	}
	return md, nil
}

// handleReviewExport answers with the review as markdown — the text "Copy
// review" copies and --wait prints. It is text, not JSON, so that
// `curl .../api/review/export` is directly useful.
func (s *Server) handleReviewExport(w http.ResponseWriter, r *http.Request) {
	doc, err := s.store.Load()
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	md, err := s.export(r, doc, nil)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	io.WriteString(w, md)
}

type finishRequest struct {
	// The changes on screen when the review was finished. They are named
	// as reviewed even if no comment was made on them.
	Changes []comments.ChangeRef `json:"changes"`
	// IDs of the comments the page is about to send, when it says so: if
	// the review holds other comments by now (another tab, another
	// diffview on this workspace), nothing is sent and the answer is 409 —
	// "Send this review (3 comments)" must never send something else.
	IDs *[]string `json:"ids"`
}

type finishResponse struct {
	Markdown string `json:"markdown"`
	// Archive is where the finished comments were moved ("" if there were none).
	Archive string `json:"archive"`
	Wait    bool   `json:"wait"`
}

// handleReviewFinish ends the review: the markdown is made, the comments
// move to the archive, and — with --wait — the markdown goes to the
// waiting process, which prints it and exits.
//
// With --wait the store closes itself in the same critical section that
// reads the review (comments.ArchiveOptions.Close): a request that arrives
// while the export is being worked out waits for the lock and is then
// refused with 409, as is a second finish. Nothing can be saved behind a
// review that is on its way to stdout.
func (s *Server) handleReviewFinish(w http.ResponseWriter, r *http.Request) {
	var req finishRequest
	if !s.mutable(w) || !readJSON(w, r, &req) {
		return
	}
	if err := comments.CleanChanges(req.Changes); err != nil {
		writeStoreErr(w, err)
		return
	}
	opts := comments.ArchiveOptions{Close: s.wait}
	if req.IDs != nil {
		opts.Expect = append([]string{}, *req.IDs...)
	}
	var md, archive string
	err := s.mutate(func() (err error) {
		md, archive, err = s.store.Archive("finished", opts, func(doc comments.Document) (string, error) {
			return s.export(r, doc, req.Changes)
		})
		return err
	})
	if err != nil {
		if errors.Is(err, comments.ErrClosed) || errors.Is(err, comments.ErrConflict) || errors.Is(err, comments.ErrInvalid) {
			writeStoreErr(w, err)
		} else {
			writeErr(w, err)
		}
		return
	}
	// The note is queued before the streams are told to end (they deliver
	// what is queued, then close); the hand-over comes after the answer, so
	// the page has it before the server shuts down.
	s.commentsChanged(s.wait)
	if s.wait {
		s.finishOnce.Do(func() { close(s.done) })
	}
	writeJSON(w, http.StatusOK, finishResponse{Markdown: md, Archive: archive, Wait: s.wait})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if s.wait && s.onFinish != nil {
		s.handOver.Do(func() { s.onFinish(md, archive) })
	}
}

// handleReviewDiscard throws the review away — into the archive, so that a
// mistaken click loses nothing.
func (s *Server) handleReviewDiscard(w http.ResponseWriter, r *http.Request) {
	var none struct{}
	if !s.mutable(w) || !readJSON(w, r, &none) {
		return
	}
	var archive string
	err := s.mutate(func() (err error) {
		_, archive, err = s.store.Archive("discarded", comments.ArchiveOptions{}, func(doc comments.Document) (string, error) {
			// What was thrown away is kept as it was written; nobody will
			// act on it, so its places are not looked up.
			return comments.Export(doc, nil, nil), nil
		})
		return err
	})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	s.commentsChanged(false)
	writeJSON(w, http.StatusOK, map[string]string{"archive": archive})
}

// commentsEvent formats one hub message for the event stream.
func commentsEvent(msg string) string {
	return fmt.Sprintf("event: comments\ndata: %s\n\n", msg)
}
