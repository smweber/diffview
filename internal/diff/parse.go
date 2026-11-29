// Package diff parses git-format diffs (as printed by `jj diff --git`) and
// turns each file into rows for display.
package diff

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	Added    = "A"
	Modified = "M"
	Deleted  = "D"
	Renamed  = "R"
	Copied   = "C"
)

const (
	Context byte = ' '
	Add     byte = '+'
	Del     byte = '-'
)

// File is one file's entry in a diff. OldPath is empty for added files and
// NewPath is empty for deleted ones.
type File struct {
	OldPath, NewPath string
	Status           string
	OldMode, NewMode string
	// The "index" header line (old and new blob ids), "" when jj prints
	// none; it identifies the content on both sides without reading it.
	Index  string
	Binary bool
	Hunks  []Hunk
	// The last line of the old / new file has no trailing newline.
	OldNoEOL, NewNoEOL bool
	Added, Removed     int
}

// Path is the name to show for the file: the new path unless it was deleted.
func (f *File) Path() string {
	if f.NewPath != "" {
		return f.NewPath
	}
	return f.OldPath
}

type Hunk struct {
	OldStart, OldLines int
	NewStart, NewLines int
	Lines              []Line
}

type Line struct {
	Kind byte
	Text string
}

var hunkRe = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// Parse reads a whole git-format diff.
func Parse(data []byte) ([]File, error) {
	lines := strings.Split(string(data), "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	var files []File
	var cur *File
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if rest, ok := strings.CutPrefix(line, "diff --git "); ok {
			files = append(files, File{Status: Modified})
			cur = &files[len(files)-1]
			cur.OldPath, cur.NewPath = headerPaths(rest)
			continue
		}
		if cur == nil {
			continue
		}
		if m := hunkRe.FindStringSubmatch(line); m != nil {
			next, err := parseHunk(cur, m, lines, i+1)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", cur.Path(), err)
			}
			i = next - 1
			continue
		}
		parseHeaderLine(cur, line)
	}
	for i := range files {
		f := &files[i]
		switch f.Status {
		case Added:
			f.OldPath = ""
		case Deleted:
			f.NewPath = ""
		}
	}
	return files, nil
}

func parseHeaderLine(f *File, line string) {
	key, val, _ := strings.Cut(line, " ")
	switch {
	case strings.HasPrefix(line, "old mode "):
		f.OldMode = line[len("old mode "):]
	case strings.HasPrefix(line, "new mode "):
		f.NewMode = line[len("new mode "):]
	case strings.HasPrefix(line, "new file mode "):
		f.Status, f.NewMode = Added, line[len("new file mode "):]
	case strings.HasPrefix(line, "deleted file mode "):
		f.Status, f.OldMode = Deleted, line[len("deleted file mode "):]
	case strings.HasPrefix(line, "rename from "):
		f.Status, f.OldPath = Renamed, unquote(line[len("rename from "):])
	case strings.HasPrefix(line, "rename to "):
		f.Status, f.NewPath = Renamed, unquote(line[len("rename to "):])
	case strings.HasPrefix(line, "copy from "):
		f.Status, f.OldPath = Copied, unquote(line[len("copy from "):])
	case strings.HasPrefix(line, "copy to "):
		f.Status, f.NewPath = Copied, unquote(line[len("copy to "):])
	case key == "index":
		f.Index = val
	case strings.HasPrefix(line, "Binary files "), line == "GIT binary patch":
		f.Binary = true
	case key == "---":
		if p, ok := sidePath(val, "a/"); ok {
			f.OldPath = p
		}
	case key == "+++":
		if p, ok := sidePath(val, "b/"); ok {
			f.NewPath = p
		}
	}
}

// parseHunk reads the body of the hunk whose header matched m, starting at
// lines[i], and returns the index of the first line after it. The header's
// line counts decide where the hunk ends, so content that looks like a diff
// header is never misread.
func parseHunk(f *File, m []string, lines []string, i int) (int, error) {
	h := Hunk{OldLines: 1, NewLines: 1}
	h.OldStart, _ = strconv.Atoi(m[1])
	h.NewStart, _ = strconv.Atoi(m[3])
	if m[2] != "" {
		h.OldLines, _ = strconv.Atoi(m[2])
	}
	if m[4] != "" {
		h.NewLines, _ = strconv.Atoi(m[4])
	}
	oldLeft, newLeft := h.OldLines, h.NewLines
	last := Context
	for ; ; i++ {
		if i < len(lines) && strings.HasPrefix(lines[i], `\`) {
			// "\ No newline at end of file" refers to the line before it.
			if len(h.Lines) > 0 {
				f.OldNoEOL = f.OldNoEOL || last != Add
				f.NewNoEOL = f.NewNoEOL || last != Del
			}
			continue
		}
		if oldLeft <= 0 && newLeft <= 0 {
			break
		}
		if i >= len(lines) {
			return i, fmt.Errorf("truncated hunk at old line %d", h.OldStart)
		}
		line := lines[i]
		kind, text := Context, ""
		if line != "" {
			kind, text = line[0], line[1:]
		}
		switch kind {
		case Context:
			oldLeft--
			newLeft--
		case Add:
			newLeft--
			f.Added++
		case Del:
			oldLeft--
			f.Removed++
		default:
			return i, fmt.Errorf("unexpected line in hunk: %q", line)
		}
		last = kind
		h.Lines = append(h.Lines, Line{kind, text})
	}
	f.Hunks = append(f.Hunks, h)
	return i, nil
}

// headerPaths extracts the paths from the text after "diff --git ". jj never
// quotes paths, so "a/x y b/x y" is only unambiguous when both halves name the
// same file; renames and copies are corrected by their own header lines.
func headerPaths(rest string) (oldPath, newPath string) {
	if strings.HasPrefix(rest, `"`) {
		if q, err := strconv.QuotedPrefix(rest); err == nil {
			a := unquote(q)
			b := unquote(strings.TrimPrefix(rest[len(q):], " "))
			return strings.TrimPrefix(a, "a/"), strings.TrimPrefix(b, "b/")
		}
	}
	if n := len(rest); n%2 == 1 && rest[n/2] == ' ' {
		a, b := rest[:n/2], rest[n/2+1:]
		if strings.HasPrefix(a, "a/") && strings.HasPrefix(b, "b/") && a[2:] == b[2:] {
			return a[2:], b[2:]
		}
	}
	if a, b, ok := strings.Cut(rest, " b/"); ok {
		return strings.TrimPrefix(a, "a/"), b
	}
	return rest, rest
}

func sidePath(val, prefix string) (string, bool) {
	val = unquote(strings.TrimSuffix(val, "\t"))
	if val == "/dev/null" {
		return "", false
	}
	return strings.TrimPrefix(val, prefix), true
}

// unquote undoes git's C-style path quoting; unquoted input is returned as is.
func unquote(s string) string {
	if strings.HasPrefix(s, `"`) {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	return s
}
