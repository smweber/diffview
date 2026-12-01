package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/smweber/diffview/internal/lsp"
)

// The test binary doubles as a language server that gives wrong answers,
// for the checks navLSP makes of an answer: started with fakeLSPEnv set,
// it answers a definition with line 2 of the file asked about (whatever is
// there) and references with the very start of lib/retry.py.
const fakeLSPEnv = "DIFFVIEW_FAKE_NAV_LSP"

func TestMain(m *testing.M) {
	if os.Getenv(fakeLSPEnv) != "" {
		runFakeLSP()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runFakeLSP() {
	in := bufio.NewReader(os.Stdin)
	var root string
	for {
		body, err := lsp.ReadMessage(in)
		if err != nil {
			return
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				RootURI      string `json:"rootUri"`
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			} `json:"params"`
		}
		json.Unmarshal(body, &msg)
		reply := func(result string) {
			lsp.WriteMessage(os.Stdout, []byte(`{"jsonrpc":"2.0","id":`+string(msg.ID)+`,"result":`+result+`}`))
		}
		at := func(uri string, line, char int) string {
			return fmt.Sprintf(`{"uri":%q,"range":{"start":{"line":%d,"character":%d},"end":{"line":%d,"character":%d}}}`, uri, line, char, line, char+1)
		}
		switch msg.Method {
		case "initialize":
			root = msg.Params.RootURI
			reply(`{"capabilities":{}}`)
		case "textDocument/definition":
			reply("[" + at(msg.Params.TextDocument.URI, 1, 0) + "]")
		case "textDocument/references":
			reply("[" + at(root+"/lib/retry.py", 0, 0) + "]")
		case "shutdown":
			reply("null")
		case "exit":
			return
		default:
			if len(msg.ID) > 0 && msg.Method != "" {
				reply("null")
			}
		}
	}
}
