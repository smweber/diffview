package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"
)

func frame(body string) string {
	var b bytes.Buffer
	WriteMessage(&b, []byte(body))
	return b.String()
}

func TestReadMessageFraming(t *testing.T) {
	// Three messages back to back; the second with an extra header and
	// odd header spelling, the third with a multi-byte body.
	in := frame(`{"a":1}`) +
		"content-length:  7\r\nContent-Type: application/vscode-jsonrpc; charset=utf-8\r\n\r\n" + `{"b":2}` +
		frame(`{"c":"münze 😀"}`)
	readers := map[string]io.Reader{
		"whole":       strings.NewReader(in),
		"byte a time": iotest.OneByteReader(strings.NewReader(in)),
		"halves":      iotest.HalfReader(strings.NewReader(in)),
		"data+err":    iotest.DataErrReader(strings.NewReader(in)),
	}
	for name, r := range readers {
		br := bufio.NewReaderSize(r, 16)
		for _, want := range []string{`{"a":1}`, `{"b":2}`, `{"c":"münze 😀"}`} {
			got, err := ReadMessage(br)
			if err != nil || string(got) != want {
				t.Fatalf("%s: got %q, %v; want %q", name, got, err, want)
			}
		}
		if _, err := ReadMessage(br); err != io.EOF {
			t.Errorf("%s: at the end: %v, want io.EOF", name, err)
		}
	}
}

func TestReadMessageRejectsBrokenFrames(t *testing.T) {
	for name, in := range map[string]string{
		"no length":        "Content-Type: x\r\n\r\n{}",
		"bad length":       "Content-Length: abc\r\n\r\n{}",
		"negative length":  "Content-Length: -1\r\n\r\n{}",
		"over the limit":   "Content-Length: 99999999999\r\n\r\n{}",
		"not a header":     "hello\r\n\r\n{}",
		"body cut short":   "Content-Length: 10\r\n\r\n{}",
		"header cut short": "Content-Length: 10",
	} {
		if _, err := ReadMessage(bufio.NewReader(strings.NewReader(in))); err == nil || err == io.EOF {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// peer is the other end of a Conn in tests: it reads what the client
// writes and writes what the test tells it to.
type peer struct {
	t   *testing.T
	in  *bufio.Reader // what the client sent
	out io.WriteCloser
	mu  sync.Mutex
}

func newPeer(t *testing.T, handle Handler) (*Conn, *peer) {
	toServer, fromClient := io.Pipe()
	toClient, fromServer := io.Pipe()
	t.Cleanup(func() {
		fromServer.Close()
		toServer.Close()
	})
	// The client's end is read a byte at a time: frames must survive it.
	c := NewConn(iotest.OneByteReader(toClient), fromClient, handle)
	_ = toServer
	return c, &peer{t: t, in: bufio.NewReader(toServer), out: fromServer}
}

func (p *peer) read() wire {
	p.t.Helper()
	body, err := ReadMessage(p.in)
	if err != nil {
		p.t.Fatalf("peer read: %v", err)
	}
	var msg wire
	if err := json.Unmarshal(body, &msg); err != nil {
		p.t.Fatalf("peer got %q: %v", body, err)
	}
	return msg
}

func (p *peer) write(body string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := WriteMessage(p.out, []byte(body)); err != nil {
		p.t.Errorf("peer write: %v", err)
	}
}

func TestCallsAreMatchedByIDAmongOtherTraffic(t *testing.T) {
	asked := make(chan string, 4)
	c, p := newPeer(t, func(method string, params json.RawMessage) (any, *Error) {
		asked <- method + " " + string(params)
		switch method {
		case "workspace/configuration":
			return []any{nil, nil}, nil
		case "client/registerCapability":
			return nil, nil
		}
		return nil, &Error{Code: codeMethodNotFound, Message: "no"}
	})

	type answer struct {
		N int `json:"n"`
	}
	results := make(chan string, 2)
	call := func(method string) {
		var a answer
		err := c.Call(context.Background(), method, map[string]int{"x": 1}, &a)
		if err != nil {
			results <- method + " error " + err.Error()
			return
		}
		results <- method + " " + string(rune('0'+a.N))
	}
	go call("first")
	first := p.read()
	go call("second")
	second := p.read()
	if first.Method != "first" || second.Method != "second" || string(first.ID) == string(second.ID) || string(first.Params) != `{"x":1}` {
		t.Fatalf("requests: %+v %+v", first, second)
	}

	// Before any answer: a notification, requests of the server's own
	// (number and string ids, one unknown), and an answer nobody waits for.
	p.write(`{"jsonrpc":"2.0","method":"window/logMessage","params":{"type":3,"message":"hi"}}`)
	p.write(`{"jsonrpc":"2.0","id":7,"method":"workspace/configuration","params":{"items":[{},{}]}}`)
	p.write(`{"jsonrpc":"2.0","id":"reg-1","method":"client/registerCapability","params":{}}`)
	p.write(`{"jsonrpc":"2.0","id":8,"method":"what/ever"}`)
	p.write(`{"jsonrpc":"2.0","id":4242,"result":{"n":9}}`)
	p.write(`not json at all`)
	// The replies come in any order (each is written by its own goroutine).
	replies := map[string]wire{}
	for i := 0; i < 3; i++ {
		got := p.read()
		replies[string(got.ID)] = got
	}
	for _, want := range []struct{ id, result, errCode string }{
		{"7", "[null,null]", ""}, {`"reg-1"`, "null", ""}, {"8", "", "-32601"},
	} {
		got, ok := replies[want.id]
		if !ok || string(got.Result) != want.result || got.Method != "" {
			t.Errorf("reply to server request %s: %+v (present %v)", want.id, got, ok)
		}
		if (want.errCode != "") != (got.Error != nil) {
			t.Errorf("reply %s: error = %v", want.id, got.Error)
		}
	}
	seen := map[string]bool{<-asked: true, <-asked: true, <-asked: true}
	if !seen[`workspace/configuration {"items":[{},{}]}`] {
		t.Errorf("handler saw %v", seen)
	}

	// Answers in the opposite order, the second one an error.
	p.write(`{"jsonrpc":"2.0","id":` + string(second.ID) + `,"error":{"code":-32603,"message":"boom"}}`)
	p.write(`{"jsonrpc":"2.0","id":` + string(first.ID) + `,"result":{"n":1}}`)
	got := map[string]bool{<-results: true, <-results: true}
	if !got["first 1"] || !got["second error language server error -32603: boom"] {
		t.Errorf("results: %v", got)
	}
}

func TestCallTimeoutCancelsTheRequest(t *testing.T) {
	c, p := newPeer(t, nil)
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		done <- c.Call(ctx, "slow", nil, nil)
	}()
	req := p.read()
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	cancel := p.read()
	if cancel.Method != "$/cancelRequest" || string(cancel.Params) != `{"id":`+string(req.ID)+`}` {
		t.Errorf("cancel = %+v", cancel)
	}
	// A late answer to the abandoned call is dropped; the next call works.
	p.write(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":1}`)
	go func() { done <- c.Call(context.Background(), "next", nil, nil) }()
	next := p.read()
	p.write(`{"jsonrpc":"2.0","id":` + string(next.ID) + `,"result":null}`)
	if err := <-done; err != nil {
		t.Errorf("next call: %v", err)
	}
}

func TestPendingCallsFailWhenTheServerGoes(t *testing.T) {
	c, p := newPeer(t, nil)
	done := make(chan error, 2)
	go func() { done <- c.Call(context.Background(), "a", nil, nil) }()
	go func() { done <- c.Call(context.Background(), "b", nil, nil) }()
	p.read()
	p.read()
	p.out.Close() // the server dies with both calls open
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if !errors.Is(err, ErrClosed) {
				t.Errorf("err = %v, want ErrClosed", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a call is still hanging after the connection ended")
		}
	}
	<-c.Done()
	if err := c.Call(context.Background(), "late", nil, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("call on a dead connection: %v", err)
	}
	if err := c.Notify("late", nil); !errors.Is(err, ErrClosed) {
		t.Errorf("notify on a dead connection: %v", err)
	}
}
