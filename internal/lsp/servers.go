package lsp

import (
	"context"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Spec describes one language server: how to start it and which files it
// is for.
type Spec struct {
	// Name is what the page shows as the engine that answered ("gopls").
	Name string
	// Commands are the command lines to try, in order; the first whose
	// binary is on PATH is used. A server is never installed or downloaded.
	Commands [][]string
	// Langs maps a file extension (lower case, with the dot) to the LSP
	// languageId sent when the file is opened.
	Langs map[string]string
	// Markers are the files that make a directory a project of this
	// language (go.mod, gleam.toml). The server is used for a file only
	// when one of them is in the file's directory or a parent, up to the
	// workspace root. None: any file of the language.
	Markers []string
	// Accept, if set, is asked about each command found on PATH (argv
	// resolved, the environment servers run with) and can turn it down —
	// a binary of the right name that cannot serve. The first command
	// found and accepted is used; the verdict is remembered.
	Accept func(argv, env []string) bool
	// InitOptions is sent as initializationOptions, if set.
	InitOptions map[string]any
}

// Builtin is the table of servers diffview knows how to start. gopls,
// `gleam lsp` and both TypeScript servers are tested end to end
// (e2e_test.go, e2e_ts_test.go); the others are the
// documented stdio command lines of well-known servers and are untested
// here — see docs/design.md.
var Builtin = []Spec{
	{Name: "gopls", Commands: [][]string{{"gopls", "serve"}},
		Langs: map[string]string{".go": "go"}, Markers: []string{"go.mod", "go.work"}},
	{Name: "gleam lsp", Commands: [][]string{{"gleam", "lsp"}},
		Langs: map[string]string{".gleam": "gleam"}, Markers: []string{"gleam.toml"}},
	{Name: "typescript", Commands: [][]string{
		// TypeScript 7 (the native compiler) is its own language server;
		// typescript-language-server drives tsserver.js, which TypeScript
		// 7 no longer has (it needs TypeScript 6 or older); tsgo is the
		// native preview package.
		{"tsc", "--lsp", "--stdio"},
		{"typescript-language-server", "--stdio"},
		{"tsgo", "--lsp", "--stdio"},
	}, Accept: acceptTypeScript,
		// typescript-language-server: otherwise a syntax-only server
		// answers while the project loads, and the first definition of
		// an imported name is its import line.
		InitOptions: map[string]any{"tsserver": map[string]any{"useSyntaxServer": "never"}},
		Langs: map[string]string{
			".ts": "typescript", ".mts": "typescript", ".cts": "typescript", ".tsx": "typescriptreact",
			".js": "javascript", ".mjs": "javascript", ".cjs": "javascript", ".jsx": "javascriptreact",
		}, Markers: []string{"package.json", "tsconfig.json", "jsconfig.json", "deno.json", "deno.jsonc"}},
	{Name: "pyright", Commands: [][]string{{"pyright-langserver", "--stdio"}, {"basedpyright-langserver", "--stdio"}, {"pylsp"}},
		Langs:   map[string]string{".py": "python", ".pyi": "python"},
		Markers: []string{"pyproject.toml", "setup.py", "setup.cfg", "requirements.txt", "Pipfile", "pyrightconfig.json"}},
	{Name: "rust-analyzer", Commands: [][]string{{"rust-analyzer"}},
		Langs: map[string]string{".rs": "rust"}, Markers: []string{"Cargo.toml"}},
	{Name: "elixir-ls", Commands: [][]string{{"elixir-ls"}, {"expert", "--stdio"}, {"nextls", "--stdio"}},
		Langs: map[string]string{".ex": "elixir", ".exs": "elixir"}, Markers: []string{"mix.exs"}},
	{Name: "bash-language-server", Commands: [][]string{{"bash-language-server", "start"}},
		// A shell script needs no project around it.
		Langs: map[string]string{".sh": "shellscript", ".bash": "shellscript"}},
}

// acceptTypeScript turns down a tsc older than 7: it has no --lsp.
func acceptTypeScript(argv, env []string) bool {
	if name := strings.TrimSuffix(filepath.Base(argv[0]), ".exe"); name != "tsc" && name != "tsc.cmd" {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], "--version")
	cmd.Env = env
	out, err := cmd.Output()
	return err == nil && tscMajor(string(out)) >= 7
}

// tscMajor reads the major version from `tsc --version` ("Version 7.0.2"),
// or 0.
func tscMajor(out string) int {
	f := strings.Fields(out)
	if len(f) < 2 || f[0] != "Version" {
		return 0
	}
	n, _ := strconv.Atoi(strings.SplitN(f[1], ".", 2)[0])
	return n
}

// watches says whether the spec's server cares about a file changing: one
// of its languages, or one of its project markers.
func (s *Spec) watches(file string) bool {
	if _, ok := s.Langs[strings.ToLower(path.Ext(file))]; ok {
		return true
	}
	for _, m := range s.Markers {
		if path.Base(file) == m {
			return true
		}
	}
	return false
}

// specFor returns the spec whose Langs has the file's extension.
func specFor(specs []Spec, file string) (*Spec, string) {
	ext := strings.ToLower(path.Ext(file))
	for i := range specs {
		if id, ok := specs[i].Langs[ext]; ok {
			return &specs[i], id
		}
	}
	return nil, ""
}
