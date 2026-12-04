package lsp

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestTypeScriptEndToEnd talks to each TypeScript server found on PATH:
// TypeScript 7's `tsc --lsp`, and typescript-language-server (which needs
// TypeScript 6 or older where it can find it: installed beside it, or in
// the project). The project is in a subdirectory, has no node_modules and
// mixes TypeScript with JavaScript that imports it.
func TestTypeScriptEndToEnd(t *testing.T) {
	builtin, _ := specFor(Builtin, "x.ts")
	for _, cmd := range builtin.Commands {
		t.Run(cmd[0], func(t *testing.T) {
			bin, err := exec.LookPath(cmd[0])
			if err != nil {
				t.Skip(cmd[0] + " not installed")
			}
			if !builtin.Accept(append([]string{bin}, cmd[1:]...), nil) {
				t.Skip(bin + " cannot serve (tsc older than 7)")
			}
			spec := *builtin
			spec.Commands = [][]string{cmd}
			testTypeScript(t, spec)
		})
	}
}

func testTypeScript(t *testing.T, spec Spec) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"web/package.json":  "{\"name\": \"fx\", \"private\": true, \"type\": \"module\"}\n",
		"web/tsconfig.json": "{\"compilerOptions\": {\"allowJs\": true, \"checkJs\": true, \"module\": \"nodenext\", \"strict\": true, \"noEmit\": true}, \"include\": [\"src\"]}\n",
		"web/src/util.ts":   "/** Twice the number. */\nexport function double(n: number): number {\n  return n * 2;\n}\n",
		"web/src/main.ts":   "import { double } from './util.js';\n\nconst s: string = \"héllo 😀 wörld\"; console.log(s, double(21), \"x\".toUpperCase());\nconsole.log(double(1));\n",
		"web/src/app.js":    "import { double } from './util.js';\n\nexport const four = double(2);\n",
	})
	m := NewManager(root, Options{Specs: []Spec{spec}})
	defer m.Close()

	if got := m.ServerFor("web/src/app.js"); got != "typescript" {
		t.Fatalf("ServerFor(app.js) = %q", got)
	}

	req := at(t, root, "web/src/main.ts", "double(21)", 2)
	// Not eventually: the first answer must already be the declaration,
	// not the import line (typescript-language-server's syntax server).
	var locs []Location
	deadline := time.Now().Add(90 * time.Second)
	for {
		var err error
		locs, _, err = m.Definition(bg, req)
		if err != nil && strings.Contains(err.Error(), "Could not find a valid TypeScript installation") {
			t.Skip("no TypeScript 6 or older beside typescript-language-server")
		}
		if err == nil || !errors.Is(err, ErrStarting) || time.Now().After(deadline) {
			if err != nil {
				t.Fatalf("definition: %v", err)
			}
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if len(locs) != 1 || locs[0].Path != "web/src/util.ts" || locs[0].External || locs[0].Line != 1 {
		t.Errorf("definition = %+v", locs)
	}

	text, name, err := m.Hover(bg, req)
	if err != nil || name != "typescript" || !strings.Contains(text, "double(n: number): number") || !strings.Contains(text, "Twice the number.") {
		t.Errorf("hover = %q, %v (%s)", text, err, name)
	}

	refs := eventually(t, "references", func() ([]Location, error) {
		l, _, err := m.References(bg, req)
		return l, err
	}, func(l []Location) bool { return len(l) >= 5 })
	got := map[string]int{}
	for _, r := range refs {
		got[r.Path]++
	}
	// Declaration and import line count too: util.ts 1, main.ts import +
	// two calls, app.js import + one call.
	if got["web/src/util.ts"] != 1 || got["web/src/main.ts"] != 3 || got["web/src/app.js"] != 2 {
		t.Errorf("references = %+v", refs)
	}

	// From JavaScript into TypeScript.
	js := eventually(t, "definition from .js", func() ([]Location, error) {
		l, _, err := m.Definition(bg, at(t, root, "web/src/app.js", "double(2)", 1))
		return l, err
	}, func(l []Location) bool { return len(l) > 0 })
	if len(js) != 1 || js[0].Path != "web/src/util.ts" || js[0].Line != 1 {
		t.Errorf("definition from .js = %+v", js)
	}

	// The standard library's declarations are outside the repository.
	ext, _, err := m.Definition(bg, at(t, root, "web/src/main.ts", "toUpperCase", 1))
	if err != nil || len(ext) == 0 || !ext[0].External || !strings.HasSuffix(ext[0].Path, ".d.ts") || !filepath.IsAbs(ext[0].Path) {
		t.Errorf("lib definition = %+v, %v", ext, err)
	}
}

func TestTscMajor(t *testing.T) {
	for out, want := range map[string]int{
		"Version 7.0.2\n": 7, "Version 6.0.3\n": 6, "Version 10.1.0-dev.2026": 10,
		"": 0, "error TS5023: Unknown compiler option": 0, "Version x": 0,
	} {
		if got := tscMajor(out); got != want {
			t.Errorf("tscMajor(%q) = %d, want %d", out, got, want)
		}
	}
}
