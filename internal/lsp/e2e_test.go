package lsp

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// End-to-end tests against the two servers diffview promises to work with.
// Each skips when its binary is missing; neither needs the network (the
// fixtures have no dependencies).

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// at builds the request for the first occurrence of `needle` in a file,
// offset by delta bytes into it. The column is converted to UTF-16.
func at(t *testing.T, root, file, needle string, delta int) Request {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		if off := strings.Index(line, needle); off >= 0 {
			return Request{Path: file, Content: data, Line: i, Col: UTF16Col(line, off+delta), Start: true}
		}
	}
	t.Fatalf("%q not found in %s", needle, file)
	return Request{}
}

// eventually retries while the server is still starting (or, for a moment
// after that, still loading the workspace and answering with nothing).
func eventually[T any](t *testing.T, what string, try func() (T, error), good func(T) bool) T {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		v, err := try()
		if err == nil && good(v) {
			return v
		}
		if err != nil && !errors.Is(err, ErrStarting) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s: %v", what, err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: no usable answer in time (last: %+v, %v)", what, v, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestGoplsEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := t.TempDir()
	// The module is not at the workspace root, as in a repo with several
	// projects; and the line of the call has non-ASCII text before the
	// name, so a wrong position encoding would miss it.
	writeFiles(t, root, map[string]string{
		"svc/go.mod":       "module example.com/svc\n\ngo 1.21\n",
		"svc/util/util.go": "// Package util has helpers.\npackage util\n\n// Double returns twice n.\nfunc Double(n int) int { return n * 2 }\n",
		"svc/main.go":      "package main\n\nimport (\n\t\"strings\"\n\n\t\"example.com/svc/util\"\n)\n\nfunc main() {\n\tprintln(\"héllo 😀 wörld\", util.Double(21), strings.ToUpper(\"x\"))\n\tprintln(util.Double(1))\n}\n",
	})
	m := NewManager(root, Options{Env: append(os.Environ(), "GOPROXY=off", "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local", "GOWORK=off")})
	defer m.Close()

	req := at(t, root, "svc/main.go", "Double(21)", 2)
	locs := eventually(t, "definition", func() ([]Location, error) {
		l, _, err := m.Definition(bg, req)
		return l, err
	}, func(l []Location) bool { return len(l) > 0 })
	if len(locs) != 1 || locs[0].Path != "svc/util/util.go" || locs[0].External || locs[0].Line != 4 || locs[0].Col != 5 {
		t.Errorf("definition = %+v", locs)
	}

	text, name, err := m.Hover(bg, req)
	if err != nil || name != "gopls" || !strings.Contains(text, "Double(n int) int") || !strings.Contains(text, "Double returns twice n.") {
		t.Errorf("hover = %q, %v (%s)", text, err, name)
	}

	refs, _, err := m.References(bg, req)
	if err != nil {
		t.Fatalf("references: %v", err)
	}
	got := map[string]int{}
	for _, r := range refs {
		got[r.Path]++
	}
	if got["svc/main.go"] != 2 || got["svc/util/util.go"] != 1 || len(refs) != 3 {
		t.Errorf("references = %+v", refs)
	}

	// The standard library is outside the repository.
	ext, _, err := m.Definition(bg, at(t, root, "svc/main.go", "ToUpper", 1))
	if err != nil || len(ext) != 1 || !ext[0].External || !strings.HasSuffix(ext[0].Path, "strings/strings.go") || !filepath.IsAbs(ext[0].Path) {
		t.Errorf("stdlib definition = %+v, %v", ext, err)
	}
}

func TestGleamEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("gleam"); err != nil {
		t.Skip("gleam not installed")
	}
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"gleam.toml":        "name = \"fx\"\nversion = \"1.0.0\"\n\n[dependencies]\n",
		"src/helpers.gleam": "/// Twice the number.\npub fn double(x: Int) -> Int {\n  x * 2\n}\n\npub const limit = 10\n",
		"src/fx.gleam":      "import helpers\n\npub fn main() -> Int {\n  let _greeting = \"héllo 😀 wörld\"\n  let #(_a, b) = #(\"ünï 😀\", helpers.double(helpers.limit))\n  b\n}\n",
	})
	m := NewManager(root, Options{})
	defer m.Close()

	req := at(t, root, "src/fx.gleam", "double(", 2)
	locs := eventually(t, "definition", func() ([]Location, error) {
		l, _, err := m.Definition(bg, req)
		return l, err
	}, func(l []Location) bool { return len(l) > 0 })
	if len(locs) != 1 || locs[0].Path != "src/helpers.gleam" || locs[0].External || locs[0].Line != 1 {
		t.Errorf("definition = %+v", locs)
	}

	text, name, err := m.Hover(bg, req)
	if err != nil || name != "gleam lsp" || !strings.Contains(text, "fn(Int) -> Int") || !strings.Contains(text, "Twice the number.") {
		t.Errorf("hover = %q, %v (%s)", text, err, name)
	}

	refs, _, err := m.References(bg, req)
	if err != nil {
		t.Fatalf("references: %v", err)
	}
	got := map[string]int{}
	for _, r := range refs {
		got[r.Path]++
	}
	if got["src/fx.gleam"] != 1 || got["src/helpers.gleam"] != 1 {
		t.Errorf("references = %+v", refs)
	}
}

// TestStaleDocuments follows the review's reproduction: a file opened for
// one lookup, then edited on disk, must not be answered from the server's
// old copy when the next lookup starts in another file. Also for a file
// the server only ever read from disk itself. For gopls, gleam lsp and
// TypeScript.
func TestStaleDocuments(t *testing.T) {
	const top = "// one\n// two\n// three\n"
	cases := []struct {
		server, bin string
		env         []string
		files       map[string]string
		defFile     string // where the name is defined (and edited)
		defNeedle   string // the name on its defining line
		useFile     string
		useNeedle   string
		defLine     int // 0-based, before the edit
	}{
		{
			server: "gopls", bin: "gopls",
			env: []string{"GOPROXY=off", "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local", "GOWORK=off"},
			files: map[string]string{
				"svc/go.mod":       "module example.com/shop\n\ngo 1.21\n",
				"svc/cart/cart.go": "// Package cart adds up.\npackage cart\n\n// Total sums.\nfunc Total(lines []int) int {\n\treturn len(lines)\n}\n",
				"svc/main.go":      "package main\n\nimport \"example.com/shop/cart\"\n\nfunc main() {\n\tprintln(cart.Total(nil))\n}\n",
			},
			defFile: "svc/cart/cart.go", defNeedle: "Total(", useFile: "svc/main.go", useNeedle: "Total(", defLine: 4,
		},
		{
			server: "gleam lsp", bin: "gleam",
			files: map[string]string{
				"gleam.toml":        "name = \"fx\"\nversion = \"1.0.0\"\n\n[dependencies]\n",
				"src/helpers.gleam": "/// Twice the number.\npub fn double(x: Int) -> Int {\n  x * 2\n}\n",
				"src/fx.gleam":      "import helpers\n\npub fn main() -> Int {\n  helpers.double(2)\n}\n",
			},
			defFile: "src/helpers.gleam", defNeedle: "double(", useFile: "src/fx.gleam", useNeedle: "double(", defLine: 1,
		},
		{
			// bin "": whichever TypeScript server the table finds.
			server: "typescript",
			files: map[string]string{
				"web/package.json":  "{\"name\": \"fx\", \"private\": true, \"type\": \"module\"}\n",
				"web/tsconfig.json": "{\"compilerOptions\": {\"module\": \"nodenext\", \"strict\": true, \"noEmit\": true}}\n",
				"web/helpers.ts":    "/** Twice the number. */\nexport function double(x: number): number {\n  return x * 2;\n}\n",
				"web/fx.ts":         "import { double } from './helpers.js';\n\nexport const four = double(2);\n",
			},
			defFile: "web/helpers.ts", defNeedle: "double(", useFile: "web/fx.ts", useNeedle: "double(2", defLine: 1,
		},
	}
	for _, c := range cases {
		for _, openFirst := range []bool{true, false} {
			name := c.server + "/never-opened"
			if openFirst {
				name = c.server + "/opened"
			}
			t.Run(name, func(t *testing.T) {
				if _, err := exec.LookPath(c.bin); c.bin != "" && err != nil {
					t.Skip(c.bin + " not installed")
				}
				root := t.TempDir()
				writeFiles(t, root, c.files)
				m := NewManager(root, Options{Env: append(os.Environ(), c.env...)})
				defer m.Close()
				if m.ServerFor(c.useFile) == "" {
					t.Skip("no " + c.server + " server installed")
				}
				def := func(req Request) []Location {
					return eventually(t, "definition", func() ([]Location, error) {
						l, _, err := m.Definition(bg, req)
						return l, err
					}, func(l []Location) bool { return len(l) > 0 })
				}
				// The first lookup: from the defining file itself (the server
				// opens it), or from the file that uses the name.
				first := at(t, root, c.useFile, c.useNeedle, 1)
				if openFirst {
					first = at(t, root, c.defFile, c.defNeedle, 1)
				}
				if got := def(first); got[0].Path != c.defFile || got[0].Line != c.defLine {
					t.Fatalf("before the edit: %+v", got)
				}
				// Three lines more at the top of the defining file, on disk.
				p := filepath.Join(root, filepath.FromSlash(c.defFile))
				old, _ := os.ReadFile(p)
				if err := os.WriteFile(p, append([]byte(top), old...), 0o644); err != nil {
					t.Fatal(err)
				}
				// As diffview's working-copy scan reports it. gopls and gleam
				// lsp need it not (they re-read the disk when a document is
				// opened); TypeScript 7 keeps what it read until told.
				m.FilesChanged([]FileChange{{Path: c.defFile, Kind: Changed}})
				got := def(at(t, root, c.useFile, c.useNeedle, 1))
				if len(got) != 1 || got[0].Path != c.defFile || got[0].Line != c.defLine+3 {
					t.Errorf("after the edit: %+v, want %s line %d", got, c.defFile, c.defLine+3)
				}
			})
		}
	}
}
