// Package symbols is the text half of symbol navigation: what counts as a
// name, where a name occurs in a line as a whole word, which lines look
// like its definition, and in what order results are shown. Pure functions;
// the searching itself (jj) and the HTTP shapes live elsewhere.
package symbols

import (
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// MaxNameLen bounds a name, in bytes. Longer "names" are not identifiers
// anyone navigates by, and the name goes into a regular expression.
const MaxNameLen = 100

// IsWordRune says whether r can be part of a name: letters, digits and the
// underscore, in any script. Punctuation that some languages allow in names
// (Elixir's `valid?`, a shell's `my-func`) is left out on purpose: the same
// characters are operators elsewhere, and a search for the part before them
// still finds every use.
func IsWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// IsName says whether s can be searched for: non-empty, made of word runes
// only, not just digits and underscores, and not too long. Because of this
// check a name needs no escaping anywhere — in a regular expression, in a
// jj string pattern, in a command line.
func IsName(s string) bool {
	if s == "" || len(s) > MaxNameLen || !utf8.ValidString(s) {
		return false
	}
	named := false
	for _, r := range s {
		if !IsWordRune(r) {
			return false
		}
		if r != '_' && !unicode.IsDigit(r) {
			named = true
		}
	}
	return named
}

// WordAt returns the name around byte offset off of line: the run of word
// runes that contains the byte at off or, failing that, ends right before
// it (so a position just past a name still means that name). ok is false
// when there is none or the offset is out of range.
func WordAt(line string, off int) (word string, start int, ok bool) {
	if off < 0 || off > len(line) {
		return "", 0, false
	}
	// Step back to a rune boundary: an offset into the middle of a
	// character means that character.
	for off > 0 && off < len(line) && !utf8.RuneStart(line[off]) {
		off--
	}
	start, end := off, off
	for end < len(line) {
		r, size := utf8.DecodeRuneInString(line[end:])
		if !IsWordRune(r) {
			break
		}
		end += size
	}
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(line[:start])
		if !IsWordRune(r) {
			break
		}
		start -= size
	}
	if start == end || !IsName(line[start:end]) {
		return "", 0, false
	}
	return line[start:end], start, true
}

// Occurrences returns the byte offsets at which name occurs in line as a
// whole word: not preceded or followed by another word rune.
func Occurrences(line, name string) []int {
	if name == "" {
		return nil
	}
	var out []int
	for from := 0; ; {
		i := strings.Index(line[from:], name)
		if i < 0 {
			return out
		}
		at := from + i
		end := at + len(name)
		before, _ := utf8.DecodeLastRuneInString(line[:at])
		after, _ := utf8.DecodeRuneInString(line[end:])
		if (at == 0 || !IsWordRune(before)) && (end == len(line) || !IsWordRune(after)) {
			out = append(out, at)
		}
		// Step one rune, not len(name): "aa" occurs in "aaa" twice as text,
		// and the second place is the one that may sit on a word boundary.
		_, size := utf8.DecodeRuneInString(line[at:])
		from = at + size
	}
}

// language maps a file name to the key of its definition patterns, or "".
func language(file string) string {
	switch strings.ToLower(path.Ext(file)) {
	case ".gleam":
		return "gleam"
	case ".ex", ".exs":
		return "elixir"
	case ".go":
		return "go"
	case ".py", ".pyi":
		return "python"
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts":
		return "js"
	case ".sql":
		return "sql"
	case ".sh", ".bash", ".zsh":
		return "sh"
	case ".fish":
		return "fish"
	case ".toml":
		return "toml"
	case ".rs":
		return "rust"
	}
	return ""
}

// A definition pattern. NAME stands for the name looked up.
type pattern struct {
	re string
	// weak: a shape that is a definition only in some contexts — a member
	// of a grouped declaration or a struct field (Go), a local binding, a
	// custom type's constructor (Gleam). Such lines rank below the strong
	// shapes (`func NAME`, `type NAME`), and the page's automatic jump
	// ignores them when there is a strong one.
	weak bool
	// upper: only for names that start with an upper-case letter (Gleam
	// constructors).
	upper bool
}

// The definition patterns, per language. They are heuristics over single
// lines: good enough to put the likely definition first, and labelled as
// guesses in the page. Whole-line comments never match (commentPrefixes).
var defPatterns = map[string][]pattern{
	"gleam": {
		{re: `^\s*(pub\s+)?(opaque\s+)?(fn|type|const)\s+NAME\b`},
		{re: `^\s*(@external\(.*\)\s*)?(pub\s+)?fn\s+NAME\b`},
		{re: `\blet\s+(assert\s+)?NAME\b`, weak: true},
		// A custom type's constructors, one per line: `  Red`,
		// `  Circle(radius: Float)`, `  Pair(Int, a)`. The first field (label
		// optional) must look like a type — upper case, a tuple, a function
		// — so that a call such as `  Circle(r)` does not count. A line that
		// opens a multi-line constructor (`  Line(`) counts too; so does the
		// same shape of a multi-line call, hence weak.
		{re: `^\s+NAME\s*$`, weak: true, upper: true},
		{re: `^\s+NAME\(\s*(\w+\s*:\s*)?([A-Z]|#\(|fn\s*\()`, weak: true, upper: true},
		{re: `^\s+NAME\(\s*$`, weak: true, upper: true},
	},
	"elixir": {
		{re: `^\s*(def|defp|defmacro|defmacrop|defguard|defguardp|defdelegate|defn|defnp)\s+NAME\b`},
		{re: `^\s*(defmodule|defprotocol|defimpl|defexception)\s+([\w.]+\.)?NAME\s*(do\b|,|$)`},
		{re: `^\s*@NAME\s+\S`},
	},
	"go": {
		{re: `^func\s+(\([^)]*\)\s*)?NAME\b`},
		{re: `^\s*(type|var|const)\s+NAME\b`},
		// Members of type ( … ), var ( … ) and const ( … ) blocks, and
		// struct fields: the name, then a type. No statement has that shape.
		{re: `^\s+NAME(\s*,\s*\w+)*\s+[*\[\]]*(map\[|chan\b|func\b|struct\b|interface\b|[A-Za-z_][\w.]*)`, weak: true},
		// A var/const block member with a value and no type, at one tab:
		// `	maxItems = 100`. An assignment at the top level of a function
		// body has the same shape — one reason this is weak.
		{re: `^\tNAME(\s*,\s*\w+)*\s*=[^=]`, weak: true},
		// A const block member that repeats the previous expression (iota).
		{re: `^\tNAME\s*(//.*)?$`, weak: true},
		// Short variable declarations: locals, of which a name may have many.
		{re: `\bNAME\b(\s*,\s*[\w.]+)*\s*:=`, weak: true},
		{re: `(\bvar\s+|:=\s*|,\s*)[\w\s,]*\bNAME\b(\s*,\s*\w+)*\s*:=`, weak: true},
	},
	"python": {
		{re: `^\s*(async\s+)?def\s+NAME\b`},
		{re: `^\s*class\s+NAME\b`},
		// Module level only: indented assignments are mostly re-assignments.
		{re: `^NAME\s*(:[^=]+)?=([^=]|$)`},
	},
	"js": {
		{re: `\b(async\s+)?function\s*\*?\s*NAME\b`},
		// Anchored, so that `import type NAME from …` and prose do not count.
		{re: `^\s*(export\s+)?(default\s+)?(declare\s+)?(abstract\s+)?(const\s+)?(class|interface|type|enum|namespace|module)\s+NAME\b`},
		{re: `\b(const|let|var)\s+NAME\b`},
		// Method shorthand: `name(args) {`, with modifiers and a return type.
		{re: `^\s*((static|async|get|set|public|private|protected|readonly|override)\s+)*\*?\s*NAME\s*(<[^>]*>)?\s*\([^)]*\)\s*(:\s*[^{]+)?\{\s*$`},
		// Properties holding a function.
		{re: `^\s*((static|public|private|protected|readonly)\s+)*NAME\s*[:=]\s*(async\s*)?(function\b|\([^)]*\)\s*(:\s*[^=]+)?=>|\w+\s*=>)`},
	},
	"sql": {
		{re: `(?i)^\s*create\s+(or\s+replace\s+)?((temp|temporary|unique|materialized|unlogged|global|local)\s+)*(table|view|function|procedure|index|type|trigger|schema|sequence|domain|extension|aggregate|role)\s+(concurrently\s+)?(if\s+not\s+exists\s+)?(["\x60]?\w+["\x60]?\.)?["\x60]?NAME\b`},
	},
	"sh": {
		{re: `^\s*(function\s+)?NAME\s*\(\s*\)`},
		{re: `^\s*function\s+NAME\b`},
		{re: `^\s*((export|local|readonly|declare|typeset)\s+(-\w+\s+)*)?NAME=`},
	},
	"fish": {
		{re: `^\s*function\s+NAME\b`},
		{re: `^\s*set\s+(-{1,2}\w+\s+)*NAME\b`},
	},
	"toml": {
		{re: `^\s*([\w-]+\.)*NAME\s*=`},
		{re: `^\s*\[+\s*([\w-]+\.)*NAME\s*\]+`},
	},
	"rust": {
		{re: `^\s*(pub(\([^)]*\))?\s+)?((default|async|const|unsafe|extern(\s+"[^"]*")?)\s+)*fn\s+NAME\b`},
		{re: `^\s*(pub(\([^)]*\))?\s+)?(struct|enum|trait|type|mod|union|const|static(\s+mut)?)\s+NAME\b`},
		{re: `\bmacro_rules!\s+NAME\b`},
		{re: `\blet\s+(mut\s+)?NAME\b`, weak: true},
	},
}

// commentPrefixes start a whole-line comment, per language. Such a line is
// never a definition, whatever words it contains ("// the type Foo is").
var commentPrefixes = map[string][]string{
	"gleam":  {"//"},
	"elixir": {"#"},
	"go":     {"//", "/*"},
	"python": {"#"},
	"js":     {"//", "/*", "*/", "* "},
	"sql":    {"--", "/*"},
	"sh":     {"#"},
	"fish":   {"#"},
	"toml":   {"#"},
	"rust":   {"//", "/*"},
}

func isComment(lang, line string) bool {
	t := strings.TrimLeft(line, " \t")
	if lang == "js" && t == "*" {
		return true // an empty line inside a /** … */ block
	}
	for _, p := range commentPrefixes[lang] {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// Words that the method-shorthand pattern would otherwise take for a
// method: `if (x) {` has the same shape as `render(x) {`.
var jsKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true, "with": true,
	"function": true, "return": true, "do": true, "else": true, "try": true,
}

// sentinel stands in for the name inside a line before the patterns are
// tried. Go's \b only knows ASCII word characters, so a pattern built from
// the name itself would miss `fn größe(` or `def naïveté(`; with the
// name's whole-word occurrences swapped for an ASCII word, one set of
// compiled patterns serves every name.
const sentinel = "Dv9NameQq7"

type compiledPattern struct {
	re          *regexp.Regexp
	weak, upper bool
}

var (
	compileOnce sync.Once
	compiled    map[string][]compiledPattern
)

func patternsFor(lang string) []compiledPattern {
	compileOnce.Do(func() {
		compiled = map[string][]compiledPattern{}
		for l, patterns := range defPatterns {
			for _, p := range patterns {
				compiled[l] = append(compiled[l], compiledPattern{regexp.MustCompile(strings.ReplaceAll(p.re, "NAME", sentinel)), p.weak, p.upper})
			}
		}
	})
	return compiled[lang]
}

// Strength is how sure a definition pattern is.
type Strength int

const (
	NoDefinition Strength = iota
	Weak                  // a shape that defines only in some contexts
	Strong
)

// Definition judges whether line, a line of file, looks like a definition
// of name (which must satisfy IsName), and how surely.
func Definition(file, line, name string) Strength {
	lang := language(file)
	if lang == "" || !IsName(name) || (lang == "js" && jsKeywords[name]) || isComment(lang, line) {
		return NoDefinition
	}
	at := Occurrences(line, name)
	if len(at) == 0 {
		return NoDefinition
	}
	var b strings.Builder
	last := 0
	for _, i := range at {
		if i < last {
			continue
		}
		b.WriteString(line[last:i])
		b.WriteString(sentinel)
		last = i + len(name)
	}
	b.WriteString(line[last:])
	marked := b.String()
	first, _ := utf8.DecodeRuneInString(name)
	best := NoDefinition
	for _, p := range patternsFor(lang) {
		if p.upper && !unicode.IsUpper(first) {
			continue
		}
		if p.re.MatchString(marked) {
			if !p.weak {
				return Strong
			}
			best = Weak
		}
	}
	return best
}

// IsDefinition says whether line looks like a definition of name at all.
func IsDefinition(file, line, name string) bool {
	return Definition(file, line, name) != NoDefinition
}

// DefinitionPattern is one regular expression (Rust regex syntax, as jj
// takes it; jj matches it against each line) for lines likely to define
// name in any of the languages above. It only narrows a second search when
// the first one hit its cap before reaching the defining file, and
// Definition still judges every line it finds. It covers the keyword forms
// (`fn|def|func|class|type|const|… NAME`, SQL's CREATE …), shell `NAME()`
// and `[export|local …] NAME=`, an assignment at column 0 (Python module
// level, TOML, shell), Go's `NAME :=` and one-tab block members with a
// value, TOML tables and Elixir's `@NAME`. It leaves out the shapes that
// would make it match half of every file: struct fields and typed block
// members (Go), Gleam constructors, JavaScript method shorthand and
// function-valued properties, indented TOML keys.
func DefinitionPattern(name string) string {
	keywords := `\b(fn|def|defp|defmacro|defmacrop|defmodule|defprotocol|defguard|func|function|class|type|const|let|var|interface|enum|struct|trait|mod|static|namespace|set|(?i:table|view|procedure|index))\s+([\w.]+\.|\([^)]*\)\s*|mut\s+|assert\s+)?` + name + `\b`
	return strings.Join([]string{
		keywords,
		`^\s*(function\s+)?` + name + `\s*\(\s*\)\s*[{(]`,                          // sh: name() {
		`^\s*((export|local|readonly|declare|typeset)\s+(-\w+\s+)*)?` + name + `=`, // sh: NAME=
		`^([\w-]+\.)*` + name + `\s*(:[^=]+)?=([^=]|$)`,                            // column 0: Python, TOML, sh
		`\b` + name + `\b(\s*,\s*[\w.]+)*\s*:=`,                                    // Go: name :=
		`^\t` + name + `(\s*,\s*\w+)*\s*=[^=]`,                                     // Go: block member with a value
		`^\s*\[+\s*([\w-]+\.)*` + name + `\s*\]`,                                   // TOML: [table]
		`^\s*@` + name + `\s`,                                                      // Elixir: @attr
	}, "|")
}

// Match is one line that mentions the name.
type Match struct {
	Path string // repo-relative, slash-separated
	Line int    // 1-based
	Text string // the line, without its line ending
	Def  bool   // looks like a definition (IsDefinition)
	Weak bool   // ... only by a weak pattern (Definition == Weak)
}

// Rank orders matches for display, in place: likely definitions first —
// strong shapes before weak ones —, then the rest; within each group the file the lookup started from, then its directory,
// then everything else by path; lines ascending within a file.
func Rank(matches []Match, fromPath string) {
	dir := path.Dir(fromPath)
	class := func(m *Match) int {
		c := 0
		switch {
		case !m.Def:
			c += 8
		case m.Weak:
			c += 4
		}
		switch {
		case m.Path == fromPath:
		case path.Dir(m.Path) == dir:
			c++
		default:
			c += 2
		}
		return c
	}
	sort.SliceStable(matches, func(i, j int) bool {
		a, b := &matches[i], &matches[j]
		if ca, cb := class(a), class(b); ca != cb {
			return ca < cb
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Line < b.Line
	})
}
