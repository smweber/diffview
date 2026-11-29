package highlight

import (
	"fmt"
	"sort"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/styles"
)

const (
	lightStyle = "github"
	darkStyle  = "github-dark"
)

// The light style's string colour (#0a3069) is almost the text colour, so
// strings get a clearly different one.
const (
	lightStringFrom = "#0a3069"
	lightStringTo   = "#116329"
)

// Colours for token classes the styles leave unreadable or uncoloured,
// applied while the rules are generated.
var (
	lightFixes = map[string]string{
		"ss": "#0550ae", // symbols / Elixir atoms: #032f62 is nearly the text colour
		"bp": "#0550ae", // self, this: the style's grey is too faint on diff backgrounds
	}
	darkFixes = map[string]string{
		"nb": "#d2a8ff", // builtins (SQL types, shell and Python builtins) have no dark colour
		"bp": "#79c0ff",
	}
)

// Per-language fixes, scoped by the data-lang attribute the page puts on each
// file. Chroma's TOML lexer tags keys and table names as plain names (nx),
// which both styles leave uncoloured.
const overrides = `.file[data-lang="TOML"] .code .nx{color:#0550ae}
@media (prefers-color-scheme: dark) {
  .file[data-lang="TOML"] .code .nx{color:#7ee787}
}
`

// CSS returns the token colour rules for both themes, scoped under .code.
// The dark rules restate every property so nothing leaks through from the
// light theme.
func CSS() string {
	var b strings.Builder
	var light strings.Builder
	writeRules(&light, styles.Get(lightStyle), lightFixes, "")
	b.WriteString(strings.ReplaceAll(light.String(), "color:"+lightStringFrom, "color:"+lightStringTo))
	b.WriteString("@media (prefers-color-scheme: dark) {\n")
	writeRules(&b, styles.Get(darkStyle), darkFixes, "  ")
	b.WriteString("}\n")
	b.WriteString(overrides)
	return b.String()
}

func writeRules(b *strings.Builder, style *chroma.Style, fixes map[string]string, indent string) {
	type rule struct{ class, body string }
	var rules []rule
	for t, class := range chroma.StandardTypes {
		if t <= 0 || class == "" || class == "w" {
			continue
		}
		e := style.Get(t)
		color, weight, slant, deco := "inherit", "normal", "normal", "none"
		if e.Colour.IsSet() {
			color = e.Colour.String()
		}
		if fix, ok := fixes[class]; ok {
			color = fix
		}
		if e.Bold == chroma.Yes {
			weight = "bold"
		}
		if e.Italic == chroma.Yes {
			slant = "italic"
		}
		if e.Underline == chroma.Yes {
			deco = "underline"
		}
		rules = append(rules, rule{class, fmt.Sprintf("color:%s;font-weight:%s;font-style:%s;text-decoration:%s", color, weight, slant, deco)})
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].class < rules[j].class })
	for _, r := range rules {
		fmt.Fprintf(b, "%s.code .%s{%s}\n", indent, r.class, r.body)
	}
}
