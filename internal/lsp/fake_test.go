package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"
)

// The manager tests need language servers that misbehave on demand. The
// test binary doubles as one: started with DIFFVIEW_FAKE_LSP set, it speaks
// just enough LSP on stdin/stdout, in the mode the variable names.
//
//	ok        answers everything
//	slow      takes a second to answer `initialize`
//	crash     exits in the middle of a definition request
//	stubborn  never answers a definition, ignores `shutdown`, and has a
//	          child process (its pid goes to $DIFFVIEW_FAKE_PIDS)
//	utf8      claims UTF-8 positions, which nobody offered
//	stray     after answering a hover, prints a line that is not the
//	          protocol on stdout — and carries on running
//	docs      a hover answers with the documents open in it ("name=text"
//	          each); a definition takes 300 ms
//	sleep     the child of "stubborn": just sits there
//
// Every process appends its pid (and its child's) as a line to
// $DIFFVIEW_FAKE_PIDS.
const fakeEnv = "DIFFVIEW_FAKE_LSP"

var bg = context.Background()

func TestMain(m *testing.M) {
	if mode := os.Getenv(fakeEnv); mode != "" {
		runFake(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runFake(mode string) {
	if mode == "sleep" {
		time.Sleep(time.Hour)
		return
	}
	if pids := os.Getenv("DIFFVIEW_FAKE_PIDS"); pids != "" {
		line := fmt.Sprint(os.Getpid())
		if mode == "stubborn" {
			child := exec.Command(os.Args[0])
			child.Env = append(os.Environ(), fakeEnv+"=sleep")
			if err := child.Start(); err == nil {
				line += fmt.Sprint(" ", child.Process.Pid)
			}
		}
		if f, err := os.OpenFile(pids, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			f.WriteString(line + "\n")
			f.Close()
		}
	}
	in := bufio.NewReader(os.Stdin)
	reply := func(id json.RawMessage, result string) {
		WriteMessage(os.Stdout, []byte(`{"jsonrpc":"2.0","id":`+string(id)+`,"result":`+result+`}`))
	}
	docs := map[string]string{} // uri -> text, as the client last sent it
	for {
		body, err := ReadMessage(in)
		if err != nil {
			return
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				TextDocument struct {
					URI  string `json:"uri"`
					Text string `json:"text"`
				} `json:"textDocument"`
				Position struct {
					Line      int `json:"line"`
					Character int `json:"character"`
				} `json:"position"`
				ContentChanges []struct {
					Text string `json:"text"`
				} `json:"contentChanges"`
			} `json:"params"`
		}
		json.Unmarshal(body, &msg)
		uri := msg.Params.TextDocument.URI
		switch msg.Method {
		case "initialize":
			if mode == "slow" {
				time.Sleep(time.Second)
			}
			enc := ""
			if mode == "utf8" {
				enc = `"positionEncoding":"utf-8",`
			}
			// A request of the server's own before the answer, and a
			// notification: both must be coped with.
			WriteMessage(os.Stdout, []byte(`{"jsonrpc":"2.0","id":"cfg","method":"workspace/configuration","params":{"items":[{}]}}`))
			WriteMessage(os.Stdout, []byte(`{"jsonrpc":"2.0","method":"window/logMessage","params":{"type":3,"message":"starting"}}`))
			reply(msg.ID, `{"capabilities":{`+enc+`"definitionProvider":true}}`)
		case "textDocument/didOpen":
			docs[uri] = msg.Params.TextDocument.Text
		case "textDocument/didChange":
			for _, c := range msg.Params.ContentChanges {
				docs[uri] = c.Text
			}
		case "textDocument/didClose":
			delete(docs, uri)
		case "textDocument/definition":
			switch mode {
			case "crash":
				os.Exit(3)
			case "stubborn":
				continue
			case "docs":
				time.Sleep(300 * time.Millisecond)
			}
			// Echo the position back as a location in the same file, as a
			// LocationLink; plus one outside the workspace.
			p := msg.Params.Position
			reply(msg.ID, fmt.Sprintf(`[{"targetUri":%q,"targetRange":{"start":{"line":0,"character":0},"end":{"line":9,"character":0}},"targetSelectionRange":{"start":{"line":%d,"character":%d},"end":{"line":%d,"character":%d}}},{"uri":"file:///usr/lib/fake%%20sdk/x.fk","range":{"start":{"line":41,"character":2},"end":{"line":41,"character":5}}}]`,
				uri, p.Line, p.Character, p.Line, p.Character+3))
		case "textDocument/references":
			reply(msg.ID, fmt.Sprintf(`[{"uri":%q,"range":{"start":{"line":1,"character":0},"end":{"line":1,"character":3}}},{"uri":%q,"range":{"start":{"line":1,"character":0},"end":{"line":1,"character":3}}}]`, uri, uri))
		case "textDocument/hover":
			if mode == "docs" {
				var open []string
				for u, text := range docs {
					open = append(open, u[strings.LastIndexByte(u, '/')+1:]+"="+text)
				}
				sort.Strings(open)
				text, _ := json.Marshal(strings.Join(open, " "))
				reply(msg.ID, `{"contents":`+string(text)+`}`)
				continue
			}
			// The document as the server knows it: proves the sync.
			text, _ := json.Marshal("```fake\n" + strings.TrimSpace(docs[uri]) + "\n```\ndocs *here*")
			reply(msg.ID, `{"contents":{"kind":"markdown","value":`+string(text)+`}}`)
			if mode == "stray" {
				os.Stdout.WriteString("a log line on the wrong stream\n")
			}
		case "shutdown":
			if mode == "stubborn" {
				continue
			}
			reply(msg.ID, `null`)
		case "exit":
			if mode != "stubborn" {
				return
			}
		default:
			if len(msg.ID) > 0 && msg.Method != "" {
				WriteMessage(os.Stdout, []byte(`{"jsonrpc":"2.0","id":`+string(msg.ID)+`,"error":{"code":-32601,"message":"no"}}`))
			}
		}
	}
}
