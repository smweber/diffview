// Package highlight turns source text into per-line HTML using Chroma.
// Tokens become <span class="..."> with Chroma's short class names; the
// matching stylesheet comes from CSS.
package highlight

import (
	"html"
	"path/filepath"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// Above these sizes text is escaped but not tokenised: some lexers are slow
// on huge or minified input and the colours add little there.
const (
	maxBytes   = 1 << 20
	maxLineLen = 5000
)

// goFiles are Go's own module files. Chroma has no lexer for them and would
// match go.mod to AMPL (by .mod), go.work.sum to nothing sensible: they are
// shown as plain text under a name of their own.
var goFiles = map[string]string{
	"go.mod":      "Go module",
	"go.sum":      "Go checksums",
	"go.work":     "Go workspace",
	"go.work.sum": "Go checksums",
}

// lexerFor picks the lexer for a file name; nil means no highlighting.
func lexerFor(filename string) chroma.Lexer {
	if _, ok := goFiles[filepath.Base(filename)]; ok {
		return nil
	}
	// Chroma maps .sql to its MySQL dialect; the PostgreSQL lexer knows far
	// more types and is the better default for generic SQL.
	if strings.EqualFold(filepath.Ext(filename), ".sql") {
		return lexers.Get("PostgreSQL SQL dialect")
	}
	return lexers.Match(filename)
}

// Language returns the display name of the language chosen for a file name,
// or "" when there is none (unknown types and plain text).
func Language(filename string) string {
	if name, ok := goFiles[filepath.Base(filename)]; ok {
		return name
	}
	l := lexerFor(filename)
	if l == nil {
		return ""
	}
	name := l.Config().Name
	switch name {
	case "plaintext":
		return ""
	case "PostgreSQL SQL dialect":
		return "SQL"
	}
	// A few lexers have lower-case names ("markdown").
	return strings.ToUpper(name[:1]) + name[1:]
}

// Lines highlights text as a file called filename and returns one HTML
// fragment per line; the result always has strings.Count(text, "\n")+1
// entries. The "\r" of CRLF line endings is dropped from the output.
func Lines(filename, text string) []string {
	want := strings.Count(text, "\n") + 1
	text = strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\r")
	lexer := lexerFor(filename)
	if lexer == nil || len(text) > maxBytes || hasLongLine(text) {
		return plain(text)
	}
	it, err := chroma.Coalesce(lexer).Tokenise(nil, text)
	if err != nil {
		return plain(text)
	}
	lines := make([]string, 0, want)
	var b strings.Builder
	for tok := it(); tok != chroma.EOF; tok = it() {
		class := classOf(tok.Type)
		parts := strings.Split(tok.Value, "\n")
		for i, part := range parts {
			if i > 0 {
				lines = append(lines, b.String())
				b.Reset()
			}
			if part == "" {
				continue
			}
			if class == "" {
				b.WriteString(html.EscapeString(part))
			} else {
				b.WriteString(`<span class="` + class + `">` + html.EscapeString(part) + `</span>`)
			}
		}
	}
	lines = append(lines, b.String())
	// Lexers may add a final newline of their own.
	for len(lines) > want && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) != want {
		return plain(text)
	}
	return lines
}

func plain(text string) []string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = html.EscapeString(l)
	}
	return lines
}

func hasLongLine(text string) bool {
	for len(text) > maxLineLen {
		i := strings.IndexByte(text[:maxLineLen+1], '\n')
		if i < 0 {
			return true
		}
		text = text[i+1:]
	}
	return false
}

// classOf maps a token type to its CSS class, falling back to the parent
// category for types Chroma has no class for. Plain text and whitespace get
// no span at all.
func classOf(t chroma.TokenType) string {
	for t > 0 {
		if c, ok := chroma.StandardTypes[t]; ok {
			if c == "w" {
				return ""
			}
			return c
		}
		t = t.Parent()
	}
	return ""
}
