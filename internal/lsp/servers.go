package lsp

import (
	"path"
	"strings"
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
}

// Builtin is the table of servers diffview knows how to start. gopls and
// `gleam lsp` are tested end to end (lsp_e2e_test.go); the others are the
// documented stdio command lines of well-known servers and are untested
// here — see docs/design.md.
var Builtin = []Spec{
	{Name: "gopls", Commands: [][]string{{"gopls", "serve"}},
		Langs: map[string]string{".go": "go"}, Markers: []string{"go.mod", "go.work"}},
	{Name: "gleam lsp", Commands: [][]string{{"gleam", "lsp"}},
		Langs: map[string]string{".gleam": "gleam"}, Markers: []string{"gleam.toml"}},
	{Name: "typescript-language-server", Commands: [][]string{{"typescript-language-server", "--stdio"}},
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
