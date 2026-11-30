// Package lsp talks to language servers: a small JSON-RPC 2.0 client over a
// server's stdin/stdout (conn.go) and a manager that starts one server per
// language on first use and stops them all on exit (manager.go). Standard
// library only.
package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

// MaxMessage bounds one message's body. A server announcing more than this
// is broken (or not a language server); the connection is dropped.
const MaxMessage = 64 << 20

// ErrClosed is returned by calls on a connection that has ended — the
// server exited, crashed, or sent something that is not the protocol.
var ErrClosed = errors.New("language server connection closed")

// Error is a JSON-RPC error object.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return fmt.Sprintf("language server error %d: %s", e.Code, e.Message) }

const codeMethodNotFound = -32601

// ReadMessage reads one framed message: header lines, an empty line, then
// exactly Content-Length bytes. It copes with whatever chunks the reader
// hands out.
func ReadMessage(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if err == io.EOF && line != "" {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("lsp: malformed header line %q", line)
		}
		if strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 0 {
				return nil, fmt.Errorf("lsp: bad Content-Length %q", value)
			}
			length = n
		}
	}
	if length < 0 {
		return nil, errors.New("lsp: message without Content-Length")
	}
	if length > MaxMessage {
		return nil, fmt.Errorf("lsp: message of %d bytes is over the limit", length)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return body, nil
}

// WriteMessage frames body and writes it in one Write call.
func WriteMessage(w io.Writer, body []byte) error {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Content-Length: %d\r\n\r\n", len(body))
	buf.Write(body)
	_, err := w.Write(buf.Bytes())
	return err
}

// wire is any JSON-RPC message: a request (method + id), a notification
// (method only) or a response (id + result or error).
type wire struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Handler answers a request the server makes of the client. A nil result
// with a nil error is sent as `"result": null`.
type Handler func(method string, params json.RawMessage) (result any, err *Error)

// Conn is one JSON-RPC connection. Calls may be made from any goroutine;
// answers are matched to them by id, whatever arrives in between.
type Conn struct {
	w      io.Writer
	out    chan []byte // messages waiting to be written
	handle Handler

	mu      sync.Mutex
	pending map[int64]chan *wire
	nextID  int64
	err     error // why the connection ended
	done    chan struct{}
}

// NewConn starts reading r. handle answers the server's own requests (nil:
// every one gets "method not found"). Notifications from the server are
// read and dropped. The connection ends when r does; closing the streams
// is the caller's business.
func NewConn(r io.Reader, w io.Writer, handle Handler) *Conn {
	c := &Conn{w: w, out: make(chan []byte, 256), handle: handle, pending: map[int64]chan *wire{}, done: make(chan struct{})}
	go c.readLoop(bufio.NewReaderSize(r, 64<<10))
	go c.writeLoop()
	return c
}

// Done is closed when the connection has ended.
func (c *Conn) Done() <-chan struct{} { return c.done }

func (c *Conn) readLoop(br *bufio.Reader) {
	var err error
	for {
		var body []byte
		if body, err = ReadMessage(br); err != nil {
			break
		}
		var msg wire
		if json.Unmarshal(body, &msg) != nil {
			continue // one garbled message is not the end of the session
		}
		hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
		switch {
		case msg.Method != "" && hasID:
			c.answer(&msg)
		case msg.Method != "":
			// A notification (diagnostics, progress, log messages).
		case hasID:
			id, perr := strconv.ParseInt(string(msg.ID), 10, 64)
			if perr != nil {
				continue // not an id of ours
			}
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- &msg // buffered: never blocks
			}
		}
	}
	c.mu.Lock()
	c.err = err
	c.mu.Unlock()
	close(c.done)
}

// answer replies to a request from the server, echoing its id as it came
// (servers use numbers or strings).
func (c *Conn) answer(req *wire) {
	resp := wire{JSONRPC: "2.0", ID: req.ID}
	var result any
	if c.handle != nil {
		result, resp.Error = c.handle(req.Method, req.Params)
	} else {
		resp.Error = &Error{Code: codeMethodNotFound, Message: "not supported: " + req.Method}
	}
	if resp.Error == nil {
		data, err := json.Marshal(result)
		if err != nil {
			data = []byte("null")
		}
		resp.Result = data
	}
	c.send(&resp)
}

// send queues a message for the writer goroutine. It never blocks: a
// server that has stopped reading its input must not hold up the caller,
// whose timeout would otherwise never be looked at.
func (c *Conn) send(msg *wire) error {
	msg.JSONRPC = "2.0"
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	select {
	case <-c.done:
		return ErrClosed
	default:
	}
	select {
	case c.out <- body:
		return nil
	default:
		return errors.New("the language server is not reading its input")
	}
}

// writeLoop writes the queued messages, in order, until the connection
// ends or a write fails (the reader then sees the end soon after).
func (c *Conn) writeLoop() {
	for {
		select {
		case body := <-c.out:
			if WriteMessage(c.w, body) != nil {
				return
			}
		case <-c.done:
			return
		}
	}
}

// Call sends a request and waits for its answer, the end of the connection
// or ctx, whichever comes first. result (may be nil) receives the answer's
// result. When ctx ends first the server is told to cancel the request.
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ch := make(chan *wire, 1)
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.pending[id] = ch
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	if err := c.send(&wire{ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method, Params: raw}); err != nil {
		forget()
		return err
	}
	select {
	case msg := <-ch:
		if msg.Error != nil {
			return msg.Error
		}
		if result == nil || len(msg.Result) == 0 {
			return nil
		}
		return json.Unmarshal(msg.Result, result)
	case <-c.done:
		forget()
		return ErrClosed
	case <-ctx.Done():
		forget()
		c.Notify("$/cancelRequest", map[string]any{"id": id})
		return ctx.Err()
	}
}

// Notify sends a notification: no id, no answer.
func (c *Conn) Notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.send(&wire{Method: method, Params: raw})
}
