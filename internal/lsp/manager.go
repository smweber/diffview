package lsp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Errors that mean "no answer from a language server, use something else".
var (
	// ErrNoServer: no server is known for the file's language, or its
	// binary is not on PATH.
	ErrNoServer = errors.New("no language server for this file")
	// ErrNotStarted: a server exists but has not been started, and this
	// request may not start one (Request.Start is false).
	ErrNotStarted = errors.New("the language server has not been started")
	// ErrStarting: the server is still starting; try again shortly.
	ErrStarting = errors.New("the language server is still starting")
)

// Options tunes a Manager; zero values pick the defaults.
type Options struct {
	Specs []Spec // default: Builtin
	// StartWait is how long a request waits for a server that is still
	// starting before giving up with ErrStarting (the start carries on).
	StartWait time.Duration
	// InitTimeout bounds a server's start; CallTimeout one request.
	InitTimeout, CallTimeout time.Duration
	// RetryAfter is how long a server that failed to start, or died, is
	// left alone before another start is tried.
	RetryAfter time.Duration
	// Env is the servers' environment (default: this process's).
	Env []string
}

const (
	DefaultStartWait   = 2500 * time.Millisecond
	DefaultInitTimeout = 60 * time.Second
	DefaultCallTimeout = 8 * time.Second
	DefaultRetryAfter  = 30 * time.Second
	// How long a server gets for each step of a polite shutdown.
	shutdownGrace = 2 * time.Second
)

// Manager starts language servers on demand — one per Spec, with the
// repository root as workspace — and stops them all in Close.
type Manager struct {
	root    string // absolute workspace root
	roots   []string
	opts    Options
	mu      sync.Mutex
	servers map[string]*server // by Spec.Name
	argv    map[string][]string
	closed  bool
}

// NewManager returns a manager for the workspace at root. Nothing is
// started until a request with Start set arrives.
func NewManager(root string, opts Options) *Manager {
	if opts.Specs == nil {
		opts.Specs = Builtin
	}
	if opts.StartWait == 0 {
		opts.StartWait = DefaultStartWait
	}
	if opts.InitTimeout == 0 {
		opts.InitTimeout = DefaultInitTimeout
	}
	if opts.CallTimeout == 0 {
		opts.CallTimeout = DefaultCallTimeout
	}
	if opts.RetryAfter == 0 {
		opts.RetryAfter = DefaultRetryAfter
	}
	m := &Manager{root: root, roots: []string{root}, opts: opts, servers: map[string]*server{}, argv: map[string][]string{}}
	// Servers may report paths with symlinks resolved (/tmp vs /private/tmp).
	if real, err := filepath.EvalSymlinks(root); err == nil && real != root {
		m.roots = append(m.roots, real)
	}
	return m
}

// ServerFor names the server that would answer for a file ("gopls"), or ""
// when there is none: unknown language, no binary on PATH, or the file is
// not in a project of that language (no marker file — go.mod, gleam.toml …
// — in its directory or above, up to the workspace root).
func (m *Manager) ServerFor(file string) string {
	if spec, _, argv := m.find(file); argv != nil {
		return spec.Name
	}
	return ""
}

// find returns the spec, languageId and resolved command line for a file;
// argv is nil when there is no usable server. PATH lookups (and Accept's
// verdicts) are remembered.
func (m *Manager) find(file string) (*Spec, string, []string) {
	spec, langID := specFor(m.opts.Specs, file)
	if spec == nil || !m.inProject(spec, file) {
		return nil, "", nil
	}
	m.mu.Lock()
	argv, ok := m.argv[spec.Name]
	m.mu.Unlock()
	if ok {
		return spec, langID, argv
	}
	// Outside the lock: Accept may run the binary. Two requests at once
	// may both look; they come to the same answer.
	for _, cmd := range spec.Commands {
		if bin, err := exec.LookPath(cmd[0]); err == nil {
			cand := append([]string{bin}, cmd[1:]...)
			if spec.Accept == nil || spec.Accept(cand, m.opts.Env) {
				argv = cand
				break
			}
		}
	}
	m.mu.Lock()
	m.argv[spec.Name] = argv
	m.mu.Unlock()
	return spec, langID, argv
}

// inProject says whether file (relative, slash-separated) lies in a
// project the spec's server can make sense of: one of its Markers is a
// regular file in the file's directory or a parent, up to the workspace
// root. Without one, servers such as `gleam lsp` start anyway, find
// nothing, and write build output into the repository.
func (m *Manager) inProject(spec *Spec, file string) bool {
	if len(spec.Markers) == 0 {
		return true
	}
	for dir := path.Dir(file); ; dir = path.Dir(dir) {
		if dir == ".." || strings.HasPrefix(dir, "../") || path.IsAbs(dir) {
			return false
		}
		for _, marker := range spec.Markers {
			if info, err := os.Stat(filepath.Join(m.root, filepath.FromSlash(dir), marker)); err == nil && info.Mode().IsRegular() {
				return true
			}
		}
		if dir == "." {
			return false
		}
	}
}

// server is one language server process and its connection.
type server struct {
	name    string
	started time.Time
	ready   chan struct{} // closed when the start has succeeded or failed
	err     error         // why the start failed; read after ready
	cmd     *exec.Cmd
	conn    *Conn
	exited  chan struct{} // closed when the process has been reaped
	stderr  tail
	// mu guards cmd, stopped and killed: Close may arrive before the
	// process exists, and the process group must be killed before the
	// process is reaped (afterwards its id may belong to someone else).
	mu      sync.Mutex
	stopped bool
	killed  bool

	docMu sync.Mutex
	docs  map[string]*doc // by URI: the documents open in the server now
}

// doc is a document the server has open: what it was last sent, and how
// many requests in flight rely on it.
type doc struct {
	version int
	sum     [sha256.Size]byte
	users   int
}

// kill kills the server's process group, once, and never after the process
// has been reaped (the reaper calls it first).
func (s *server) kill() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd != nil && !s.killed {
		s.killed = true
		killGroup(s.cmd)
	}
}

// dead says whether the server can no longer answer.
func (s *server) dead() bool {
	select {
	case <-s.ready:
	default:
		return false // still starting
	}
	if s.err != nil {
		return true
	}
	select {
	case <-s.conn.Done():
		return true
	default:
		return false
	}
}

// get returns the server for a spec, starting one if allowed.
func (m *Manager) get(spec *Spec, argv []string, start bool) (*server, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrClosed
	}
	s := m.servers[spec.Name]
	if s != nil && (!s.dead() || !start || time.Since(s.started) < m.opts.RetryAfter) {
		return s, nil
	}
	if !start {
		return nil, ErrNotStarted
	}
	if s != nil {
		// Replaced: nothing will stop it later, so make sure now that
		// nothing of it runs on (normally its reaper has seen to that).
		s.kill()
	}
	s = &server{name: spec.Name, started: time.Now(), ready: make(chan struct{}), exited: make(chan struct{}), docs: map[string]*doc{}}
	m.servers[spec.Name] = s
	go m.start(s, spec, argv)
	return s, nil
}

// start launches the process and performs the LSP handshake. It runs on
// its own goroutine and outlives the request that caused it.
func (m *Manager) start(s *server, spec *Spec, argv []string) {
	fail := func(err error) {
		s.err = err
		close(s.ready)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = m.root
	cmd.Env = m.opts.Env
	cmd.Stderr = &s.stderr // drained by os/exec for as long as the process lives
	// A grandchild holding the pipes open must not make Wait hang.
	cmd.WaitDelay = shutdownGrace
	ownGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		close(s.exited)
		fail(err)
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		close(s.exited)
		fail(err)
		return
	}
	if err := cmd.Start(); err != nil {
		close(s.exited)
		fail(fmt.Errorf("%s: %w", s.name, err))
		return
	}
	s.mu.Lock()
	s.cmd = cmd
	stopped := s.stopped
	s.mu.Unlock()
	s.conn = NewConn(stdout, stdin, m.serverRequest)
	go func() {
		// The connection ends when the server exits — or when it wrote
		// something that is not the protocol (a stray line on stdout, a bad
		// header, an oversized message). Either way it is of no further
		// use, and a process that is still alive, in a process group of its
		// own, would outlive diffview: kill the group, then reap. (Wait
		// closes stdout; the reader has seen the end of it first.)
		<-s.conn.Done()
		s.kill()
		cmd.Wait()
		close(s.exited)
	}()
	if stopped {
		// Close came while the process was being created.
		s.kill()
		fail(ErrClosed)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), m.opts.InitTimeout)
	defer cancel()
	rootURI := fileURI(m.root)
	var res struct {
		Capabilities struct {
			PositionEncoding string `json:"positionEncoding"`
		} `json:"capabilities"`
	}
	params := map[string]any{
		"processId":  os.Getpid(),
		"clientInfo": map[string]any{"name": "diffview"},
		"rootUri":    rootURI,
		"rootPath":   m.root,
		"workspaceFolders": []map[string]any{
			{"uri": rootURI, "name": filepath.Base(m.root)},
		},
		"capabilities": map[string]any{
			"general": map[string]any{"positionEncodings": []string{"utf-16"}},
			"textDocument": map[string]any{
				"synchronization": map[string]any{},
				"hover":           map[string]any{"contentFormat": []string{"plaintext", "markdown"}},
				"definition":      map[string]any{"linkSupport": true},
				"references":      map[string]any{},
			},
			"workspace": map[string]any{"workspaceFolders": true, "configuration": true,
				// Changes are sent unasked (FilesChanged); registrations are
				// acknowledged and otherwise ignored.
				"didChangeWatchedFiles": map[string]any{"dynamicRegistration": true}},
		},
	}
	if spec.InitOptions != nil {
		params["initializationOptions"] = spec.InitOptions
	}
	err = s.conn.Call(ctx, "initialize", params, &res)
	if err == nil && res.Capabilities.PositionEncoding != "" && res.Capabilities.PositionEncoding != "utf-16" {
		err = fmt.Errorf("it insists on %s positions, which were not offered", res.Capabilities.PositionEncoding)
	}
	if err == nil {
		err = s.conn.Notify("initialized", map[string]any{})
	}
	if err != nil {
		s.kill()
		if msg := s.stderr.String(); msg != "" {
			err = fmt.Errorf("%w (%s)", err, msg)
		}
		fail(fmt.Errorf("%s did not start: %w", s.name, err))
		return
	}
	close(s.ready)
}

// serverRequest answers what servers ask of their client. diffview has no
// settings, registers nothing and applies no edits; the answers say so in
// the form each request expects, and anything else is "method not found".
func (m *Manager) serverRequest(method string, params json.RawMessage) (any, *Error) {
	switch method {
	case "workspace/configuration":
		var p struct {
			Items []json.RawMessage `json:"items"`
		}
		json.Unmarshal(params, &p)
		return make([]any, len(p.Items)), nil // null for each: "use your defaults"
	case "client/registerCapability", "client/unregisterCapability",
		"window/workDoneProgress/create", "window/showMessageRequest":
		return nil, nil
	case "window/showDocument":
		return map[string]any{"success": false}, nil
	case "workspace/workspaceFolders":
		return []map[string]any{{"uri": fileURI(m.root), "name": filepath.Base(m.root)}}, nil
	case "workspace/applyEdit":
		return map[string]any{"applied": false, "failureReason": "diffview is read-only"}, nil
	}
	return nil, &Error{Code: codeMethodNotFound, Message: "not supported: " + method}
}

// FileChange is a file of the workspace that changed on disk.
type FileChange struct {
	// Path is relative to the workspace root, slash-separated.
	Path string
	Kind ChangeKind
}

// ChangeKind is LSP's FileChangeType.
type ChangeKind int

const (
	Created ChangeKind = 1
	Changed ChangeKind = 2
	Deleted ChangeKind = 3
)

// FilesChanged tells the running servers about files that changed on disk
// (workspace/didChangeWatchedFiles), each server the files of its
// languages and its project markers. Servers that cache what they read
// from disk — TypeScript 7's — would otherwise go on answering from the
// old text. Nothing is started.
func (m *Manager) FilesChanged(changes []FileChange) {
	if len(changes) == 0 {
		return
	}
	m.mu.Lock()
	var running []*server
	for _, s := range m.servers {
		if !s.dead() {
			running = append(running, s)
		}
	}
	m.mu.Unlock()
	for _, s := range running {
		select {
		case <-s.ready:
		default:
			continue // starting: it reads the disk as it is now
		}
		spec := m.spec(s.name)
		if spec == nil {
			continue
		}
		var events []map[string]any
		for _, c := range changes {
			if !spec.watches(c.Path) {
				continue
			}
			events = append(events, map[string]any{"uri": fileURI(filepath.Join(m.root, filepath.FromSlash(c.Path))), "type": int(c.Kind)})
		}
		if len(events) > 0 {
			s.conn.Notify("workspace/didChangeWatchedFiles", map[string]any{"changes": events})
		}
	}
}

// spec returns the spec of the given name.
func (m *Manager) spec(name string) *Spec {
	for i := range m.opts.Specs {
		if m.opts.Specs[i].Name == name {
			return &m.opts.Specs[i]
		}
	}
	return nil
}

// Request is a position in a file of the workspace.
type Request struct {
	// Path is relative to the workspace root, slash-separated.
	Path string
	// Content is the file's text — what is on disk; the server is shown
	// exactly this, so its answer is about these bytes.
	Content []byte
	// Line is 0-based; Col is in UTF-16 code units.
	Line, Col int
	// Start allows the server to be started if it is not running yet.
	Start bool
}

// Location is a place a server pointed to.
type Location struct {
	// Path is relative to the workspace root (slash-separated), or the
	// absolute path of a file outside it when External.
	Path     string
	External bool
	// 0-based; columns in UTF-16 code units.
	Line, Col, EndLine, EndCol int
}

// call runs one request against the file's server and returns the server's
// name with the outcome. The document is synchronised first, so the answer
// is about req.Content.
func (m *Manager) call(ctx context.Context, req Request, method string, extra map[string]any, result any) (string, error) {
	spec, langID, argv := m.find(req.Path)
	if argv == nil {
		return "", ErrNoServer
	}
	s, err := m.get(spec, argv, req.Start)
	if err != nil {
		return spec.Name, err
	}
	wait := time.NewTimer(m.opts.StartWait)
	defer wait.Stop()
	select {
	case <-s.ready:
	case <-wait.C:
		return spec.Name, ErrStarting
	case <-ctx.Done():
		return spec.Name, ctx.Err()
	}
	if s.err != nil {
		return spec.Name, s.err
	}
	uri := fileURI(filepath.Join(m.root, filepath.FromSlash(req.Path)))
	release, err := s.open(uri, langID, req.Content)
	if err != nil {
		return spec.Name, err
	}
	defer release()
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     map[string]any{"line": req.Line, "character": req.Col},
	}
	for k, v := range extra {
		params[k] = v
	}
	ctx, cancel := context.WithTimeout(ctx, m.opts.CallTimeout)
	defer cancel()
	return spec.Name, s.conn.Call(ctx, method, params, result)
}

// open shows the server the document as req.Content has it, for the
// length of one request: didOpen if it is not open (didChange, full text,
// if it is open for another request with other content), and didClose
// once the last request using it is done (the returned release).
//
// Documents are not kept open between requests. A server answers from its
// copy of an open document, not from the disk; one left open would go
// stale as soon as the file changed on disk, and lookups from other files
// would get line numbers of that old copy. Closed, the file is the disk's
// again: gopls and `gleam lsp` re-read it (both checked end to end, see
// TestStaleDocuments in e2e_test.go).
func (s *server) open(uri, langID string, content []byte) (release func(), err error) {
	sum := sha256.Sum256(content)
	s.docMu.Lock()
	defer s.docMu.Unlock()
	d := s.docs[uri]
	switch {
	case d == nil:
		d = &doc{version: 1, sum: sum}
		err = s.conn.Notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": langID, "version": 1, "text": string(content)},
		})
		if err != nil {
			return nil, err
		}
		s.docs[uri] = d
	case d.sum != sum:
		d.version++
		d.sum = sum
		err = s.conn.Notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": d.version},
			"contentChanges": []map[string]any{{"text": string(content)}},
		})
		if err != nil {
			return nil, err
		}
	}
	d.users++
	return func() {
		s.docMu.Lock()
		defer s.docMu.Unlock()
		if d.users--; d.users == 0 && s.docs[uri] == d {
			delete(s.docs, uri)
			s.conn.Notify("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": uri}})
		}
	}, nil
}

// Definition asks where the name at the position is defined. The string is
// the server's name, also with an error.
func (m *Manager) Definition(ctx context.Context, req Request) ([]Location, string, error) {
	var raw json.RawMessage
	name, err := m.call(ctx, req, "textDocument/definition", nil, &raw)
	if err != nil {
		return nil, name, err
	}
	return m.locations(raw), name, nil
}

// References asks for every use of the name at the position, its
// declaration included.
func (m *Manager) References(ctx context.Context, req Request) ([]Location, string, error) {
	var raw json.RawMessage
	name, err := m.call(ctx, req, "textDocument/references", map[string]any{
		"context": map[string]any{"includeDeclaration": true},
	}, &raw)
	if err != nil {
		return nil, name, err
	}
	return m.locations(raw), name, nil
}

// Hover asks what the server knows about the name at the position — type,
// signature, documentation — as plain text ("" when it has nothing).
func (m *Manager) Hover(ctx context.Context, req Request) (string, string, error) {
	var raw json.RawMessage
	name, err := m.call(ctx, req, "textDocument/hover", nil, &raw)
	if err != nil {
		return "", name, err
	}
	return hoverText(raw), name, nil
}

// locations decodes a definition or references result: null, a Location,
// a list of them, or a list of LocationLinks.
func (m *Manager) locations(raw json.RawMessage) []Location {
	type pos struct {
		Line      int `json:"line"`
		Character int `json:"character"`
	}
	type rng struct {
		Start pos `json:"start"`
		End   pos `json:"end"`
	}
	type entry struct {
		URI                  string `json:"uri"`
		Range                *rng   `json:"range"`
		TargetURI            string `json:"targetUri"`
		TargetRange          *rng   `json:"targetRange"`
		TargetSelectionRange *rng   `json:"targetSelectionRange"`
	}
	var list []entry
	if json.Unmarshal(raw, &list) != nil {
		var one entry
		if json.Unmarshal(raw, &one) != nil {
			return nil
		}
		list = []entry{one}
	}
	var out []Location
	seen := map[Location]bool{}
	for _, e := range list {
		uri, r := e.URI, e.Range
		if e.TargetURI != "" {
			uri, r = e.TargetURI, e.TargetSelectionRange
			if r == nil {
				r = e.TargetRange
			}
		}
		if uri == "" || r == nil || r.Start.Line < 0 || r.Start.Character < 0 {
			continue
		}
		file, ok := uriPath(uri)
		if !ok {
			continue
		}
		loc := Location{Path: file, External: true, Line: r.Start.Line, Col: r.Start.Character, EndLine: r.End.Line, EndCol: r.End.Character}
		if rel, ok := m.relative(file); ok {
			loc.Path, loc.External = rel, false
		}
		if !seen[loc] {
			seen[loc] = true
			out = append(out, loc)
		}
	}
	return out
}

// relative turns an absolute path into one relative to the workspace root,
// if it is inside it.
func (m *Manager) relative(file string) (string, bool) {
	for _, root := range m.roots {
		rel, err := filepath.Rel(root, file)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return filepath.ToSlash(rel), true
		}
	}
	return "", false
}

// maxHover bounds the hover text handed on.
const maxHover = 16 << 10

// hoverText flattens a hover result — MarkupContent, a MarkedString or a
// list of MarkedStrings — into plain text. Markdown is kept as written,
// less the fence lines around code; the page shows it as text.
func hoverText(raw json.RawMessage) string {
	var h struct {
		Contents json.RawMessage `json:"contents"`
	}
	if json.Unmarshal(raw, &h) != nil || len(h.Contents) == 0 {
		return ""
	}
	var parts []string
	var add func(json.RawMessage)
	add = func(c json.RawMessage) {
		var s string
		if json.Unmarshal(c, &s) == nil {
			parts = append(parts, s)
			return
		}
		var list []json.RawMessage
		if json.Unmarshal(c, &list) == nil {
			for _, item := range list {
				add(item)
			}
			return
		}
		var obj struct {
			Value string `json:"value"`
		}
		if json.Unmarshal(c, &obj) == nil {
			parts = append(parts, obj.Value)
		}
	}
	add(h.Contents)
	// Code fences are dropped, code inside them is kept as it is. Prose is
	// dedented run by run: servers pass doc comments on with the space
	// after the comment marker (gleam: " Takes `percent` off…"), and the
	// common indentation of a run is removed — not each line's, so an
	// indented code block in the docs keeps its shape.
	var lines, prose []string
	flush := func() {
		lines = append(lines, dedent(prose)...)
		prose = nil
	}
	fenced := false
	for _, line := range strings.Split(strings.ReplaceAll(strings.Join(parts, "\n\n"), "\r\n", "\n"), "\n") {
		line = strings.TrimRight(line, " \t")
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			flush()
			fenced = !fenced
			continue
		}
		if fenced {
			lines = append(lines, line)
		} else {
			prose = append(prose, line)
		}
	}
	flush()
	text := strings.Trim(strings.Join(lines, "\n"), "\n")
	if len(text) > maxHover {
		text = strings.ToValidUTF8(text[:maxHover], "") + "…"
	}
	return text
}

// dedent removes the indentation that all non-blank lines share.
func dedent(lines []string) []string {
	common := ""
	first := true
	for _, l := range lines {
		if l == "" {
			continue
		}
		indent := l[:len(l)-len(strings.TrimLeft(l, " \t"))]
		if first {
			common, first = indent, false
			continue
		}
		for !strings.HasPrefix(indent, common) {
			common = common[:len(common)-1]
		}
	}
	if common == "" {
		return lines
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimPrefix(l, common)
	}
	return out
}

// fileURI is the file: URI of an absolute path.
func fileURI(file string) string {
	p := filepath.ToSlash(file)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // a Windows drive path
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// uriPath is the path of a file: URI; ok is false for anything else.
func uriPath(uri string) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Path == "" {
		return "", false
	}
	return filepath.Clean(filepath.FromSlash(u.Path)), true
}

// Close stops every server: a `shutdown` request and an `exit`
// notification for those that can still hear it, then — for any that has
// not gone within the grace period — a kill of its whole process group.
// It returns when all processes have been reaped. The manager starts
// nothing afterwards.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	servers := m.servers
	m.servers = map[string]*server{}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range servers {
		wg.Add(1)
		go func(s *server) {
			defer wg.Done()
			s.stop()
		}(s)
	}
	wg.Wait()
}

func (s *server) stop() {
	s.mu.Lock()
	s.stopped = true
	cmd := s.cmd
	s.mu.Unlock()
	select {
	case <-s.ready:
	default:
		// A start still under way is not waited for: kill what there is
		// (start itself kills a process that appears after this).
		if cmd != nil {
			s.kill()
		}
		select {
		case <-s.exited:
		case <-time.After(2 * shutdownGrace):
		}
		return
	}
	if s.cmd == nil {
		return // never got as far as a process
	}
	if s.err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		if s.conn.Call(ctx, "shutdown", nil, nil) == nil {
			s.conn.Notify("exit", nil)
		}
		cancel()
		select {
		case <-s.exited:
			return // gone by itself, and reaped
		case <-time.After(shutdownGrace):
		}
	}
	s.kill() // a no-op if it is gone already: the reaper killed the group first
	select {
	case <-s.exited:
	case <-time.After(2 * shutdownGrace):
	}
}

// tail keeps the last few kilobytes written to it: a server's stderr, for
// the error message when it fails to start.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

const tailMax = 2 << 10

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > tailMax {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-tailMax:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(t.buf), ""))
}
