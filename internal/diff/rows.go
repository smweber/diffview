package diff

import (
	"html"
	"strings"
)

const (
	Eq     = "eq"
	AddRow = "add"
	DelRow = "del"
)

// Row is one displayed line. Eq rows carry both line numbers; OldHTML is left
// empty on an eq row when it equals NewHTML, which is the usual case.
type Row struct {
	Type    string `json:"type"`
	OldNo   int    `json:"oldNo,omitempty"`
	NewNo   int    `json:"newNo,omitempty"`
	OldHTML string `json:"oldHtml,omitempty"`
	NewHTML string `json:"newHtml,omitempty"`
	// The line ends in CRLF on that side. The "\r" is not part of the HTML.
	OldCR bool `json:"oldCr,omitempty"`
	NewCR bool `json:"newCr,omitempty"`
}

// Highlighter returns one HTML fragment per line of text (split on "\n").
type Highlighter func(path, text string) []string

// BuildRows flattens a file's hunks into rows. Each side's text is highlighted
// as one document so multi-line constructs colour correctly; when the diff was
// produced with full context the rows cover the entire file.
func BuildRows(f *File, hl Highlighter) []Row {
	// Carriage returns are split off first: lexers treat them unevenly, and a
	// change of line endings alone must still be visible in the rows.
	var oldText, newText []string
	var oldCR, newCR []bool
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			text, cr := strings.CutSuffix(l.Text, "\r")
			if l.Kind != Add {
				oldText, oldCR = append(oldText, text), append(oldCR, cr)
			}
			if l.Kind != Del {
				newText, newCR = append(newText, text), append(newCR, cr)
			}
		}
	}
	oldPath, newPath := f.OldPath, f.NewPath
	if oldPath == "" {
		oldPath = newPath
	}
	if newPath == "" {
		newPath = oldPath
	}
	oldHTML := highlightSide(hl, oldPath, oldText)
	newHTML := highlightSide(hl, newPath, newText)

	rows := make([]Row, 0, len(oldText)+len(newText))
	oi, ni := 0, 0
	for _, h := range f.Hunks {
		oldNo, newNo := h.OldStart, h.NewStart
		for _, l := range h.Lines {
			switch l.Kind {
			case Context:
				r := Row{Type: Eq, OldNo: oldNo, NewNo: newNo, NewHTML: newHTML[ni], OldCR: oldCR[oi], NewCR: newCR[ni]}
				if oldHTML[oi] != newHTML[ni] {
					r.OldHTML = oldHTML[oi]
				}
				rows = append(rows, r)
				oldNo, newNo, oi, ni = oldNo+1, newNo+1, oi+1, ni+1
			case Del:
				rows = append(rows, Row{Type: DelRow, OldNo: oldNo, OldHTML: oldHTML[oi], OldCR: oldCR[oi]})
				oldNo, oi = oldNo+1, oi+1
			case Add:
				rows = append(rows, Row{Type: AddRow, NewNo: newNo, NewHTML: newHTML[ni], NewCR: newCR[ni]})
				newNo, ni = newNo+1, ni+1
			}
		}
	}
	return rows
}

// highlightSide always returns exactly len(lines) entries, whatever hl does.
func highlightSide(hl Highlighter, path string, lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	out := hl(path, strings.Join(lines, "\n"))
	if len(out) == len(lines) {
		return out
	}
	out = make([]string, len(lines))
	for i, l := range lines {
		out[i] = html.EscapeString(l)
	}
	return out
}
