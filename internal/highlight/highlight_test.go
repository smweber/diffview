package highlight

import (
	"strings"
	"testing"
)

func TestLexersResolveByFilename(t *testing.T) {
	for name, want := range map[string]string{
		"x.gleam": "Gleam", "x.fish": "Fish", "x.ex": "Elixir", "x.go": "Go", "x.py": "Python",
		"x.js": "JavaScript", "x.ts": "TypeScript", "x.sh": "Bash", "x.toml": "TOML",
	} {
		if got := Language(name); got != want {
			t.Errorf("Language(%q) = %q, want %q", name, got, want)
		}
	}
	// Display names: generic SQL, consistent capitalisation, nothing for
	// plain text or unknown types.
	for name, want := range map[string]string{
		"x.sql": "SQL", "X.SQL": "SQL", "x.md": "Markdown", "x.txt": "", "unknown.zzz": "",
		// Go's module files: not AMPL (.mod), shown as plain text.
		"go.mod": "Go module", "svc/go.mod": "Go module", "go.sum": "Go checksums", "go.work": "Go workspace",
	} {
		if got := Language(name); got != want {
			t.Errorf("Language(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestLinesCountMatchesInput(t *testing.T) {
	for _, text := range []string{"", "x", "x\n", "\n\n", "package main\n\nfunc main() {\n}", "a\r\nb"} {
		for _, name := range []string{"a.go", "a.gleam", "a.fish", "a.py", "a.unknown", "a.sql", "a.toml"} {
			got := Lines(name, text)
			if want := strings.Count(text, "\n") + 1; len(got) != want {
				t.Errorf("Lines(%q, %q) = %d lines, want %d", name, text, len(got), want)
			}
		}
	}
}

func TestLinesEscapesAndTags(t *testing.T) {
	got := Lines("a.go", "package main\n// <b> & co\nvar s = `multi\nline`")
	if len(got) != 4 {
		t.Fatalf("lines = %q", got)
	}
	if !strings.Contains(got[0], `<span class="kn">package</span>`) {
		t.Errorf("keyword not tagged: %q", got[0])
	}
	if !strings.Contains(got[1], "&lt;b&gt; &amp; co") || strings.Contains(got[1], "<b>") {
		t.Errorf("comment not escaped: %q", got[1])
	}
	// A token spanning lines is closed and reopened on each line.
	for _, l := range got[2:] {
		if strings.Count(l, "<span") != strings.Count(l, "</span>") {
			t.Errorf("unbalanced spans: %q", l)
		}
	}
	if !strings.Contains(got[3], `<span class="s">line`) {
		t.Errorf("string continuation not tagged: %q", got[3])
	}
	if plain := Lines("a.unknown", "<x>"); plain[0] != "&lt;x&gt;" {
		t.Errorf("plain = %q", plain)
	}
}

func TestLinesSkipsHugeInput(t *testing.T) {
	long := "var x = \"" + strings.Repeat("a", maxLineLen) + "\""
	if got := Lines("a.go", long); strings.Contains(got[0], "<span") {
		t.Error("long line was tokenised")
	}
}

func TestCSSHasBothThemes(t *testing.T) {
	css := CSS()
	if !strings.Contains(css, ".code .k{") || !strings.Contains(css, "prefers-color-scheme: dark") {
		t.Errorf("unexpected css:\n%.300s", css)
	}
}

func TestGoModIsPlainText(t *testing.T) {
	if got := Lines("svc/go.mod", "module example.com/x\n\ngo 1.21\n"); got[0] != "module example.com/x" {
		t.Errorf("go.mod line = %q", got[0])
	}
}

func TestSQLUsesPostgresLexer(t *testing.T) {
	got := Lines("schema.sql", "created_at TIMESTAMPTZ NOT NULL DEFAULT now()")[0]
	if !strings.Contains(got, `<span class="nb">TIMESTAMPTZ</span>`) && !strings.Contains(got, `<span class="kt">TIMESTAMPTZ</span>`) {
		t.Errorf("TIMESTAMPTZ not recognised as a type: %s", got)
	}
}

// CRLF must come out the same with and without a lexer: no "\r" anywhere.
func TestLinesStripCarriageReturns(t *testing.T) {
	for _, name := range []string{"a.go", "a.unknown", "a.txt", "a.py"} {
		got := Lines(name, "x = 1\r\ny = 2\r")
		if len(got) != 2 || strings.Contains(strings.Join(got, ""), "\r") {
			t.Errorf("Lines(%q) = %q", name, got)
		}
	}
	if got := Lines("a.unknown", "a\rb\r\n"); got[0] != "a\rb" {
		t.Errorf("a lone CR inside a line must survive: %q", got)
	}
}

func TestCSSOverrides(t *testing.T) {
	css := CSS()
	if strings.Contains(css, "color:"+lightStringFrom) {
		t.Error("light string colour was not replaced")
	}
	light, dark, _ := strings.Cut(css, "@media")
	for _, want := range []string{".code .ss{color:#0550ae", ".code .bp{color:#0550ae"} {
		if !strings.Contains(light, want) {
			t.Errorf("light css lacks %s", want)
		}
	}
	for _, want := range []string{".code .nb{color:#d2a8ff", ".code .bp{color:#79c0ff"} {
		if !strings.Contains(dark, want) {
			t.Errorf("dark css lacks %s", want)
		}
	}
	if !strings.Contains(css, ".code .s{color:"+lightStringTo) || !strings.Contains(css, `[data-lang="TOML"] .code .nx`) {
		t.Errorf("overrides missing")
	}
}
