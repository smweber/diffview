package comments

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// NoComments is the whole body of a review that says nothing.
const NoComments = "No comments — the changes look good."

// Convention is the line near the top of every review that tells its reader
// how to tell the code from what was said about it.
const Convention = "Fenced code blocks are the code under discussion; block-quoted text (`>`) is the reviewer's comment on it."

// Where a comment's code is now.
const (
	Current  = "current"  // the commented lines are unchanged (they may have moved)
	Outdated = "outdated" // they were edited or removed, or cannot be found
)

// Located says where a comment's code is today, as worked out by the
// caller (the server maps the commented lines through the diff between the
// commit commented on and the commit the change is now).
type Located struct {
	Status string
	// For Current: where the lines are now, and under which path if the
	// file was renamed since ("" = the comment's own).
	Path          string
	Line, EndLine int
	// For Current, old side: only some of the lines are deleted lines.
	Partial bool
	// For Outdated: why, as a short clause ("the change no longer exists").
	Reason string
}

// Locator says where a comment's code is today. Export works without one
// (everything is where it was).
type Locator func(Comment) Located

// LocateUnique finds quote as a block of consecutive lines in lines and
// returns the 1-based line it starts at — but only if it is there exactly
// once. Text alone cannot tell two copies of "return err" apart, so with
// several matches the answer is "not found", never a guess. This is the
// fallback for when the lines cannot be followed through a diff; the page
// uses the same rule for unsaved drafts (locateUnique in web/js/anchor.js).
func LocateUnique(lines, quote []string) (line int, ok bool) {
	if len(quote) == 0 || len(quote) > len(lines) {
		return 0, false
	}
	found := 0
	for start := 0; start+len(quote) <= len(lines); start++ {
		match := true
		for i, q := range quote {
			if CutLine(lines[start+i]) != q {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		if found != 0 {
			return 0, false
		}
		found = start + 1
	}
	return found, found != 0
}

// Export renders the review as markdown for a coding agent. The shape:
//
//	# Code review
//
//	Fenced code blocks are the code under discussion; block-quoted text ...
//
//	Reviewed: `<change id>` "<description>"        (a list when several)
//
//	## Overall comment
//
//	> ...
//
//	## path/to/file.go
//
//	### path/to/file.go (whole file, change <id>)
//
//	> ...
//
//	### path/to/file.go:42-45 (new side, change <id>)
//
//	```go
//	<the commented lines, verbatim>
//	```
//
//	> <comment>
//
//	## Outdated comments
//	...
//
// Everything the reviewer typed is block-quoted, line by line, so nothing
// in it — an unclosed fence, a line that looks like a heading — can change
// the structure around it. Quoted code carries no line-number prefix: the
// heading has the numbers, and the lines stay exactly as in the file, so
// they can be searched for and copied. `path:line` always names lines of
// the new file as it is now; comments on deleted lines say so and give the
// old number instead.
//
// Files come in the order jj lists them in a diff (by path, one component
// at a time), comments within a file by line. extra names changes that
// were reviewed but may have no comment (the selection on screen when the
// review was finished); they are listed after the commented ones.
func Export(doc Document, locate Locator, extra []ChangeRef) string {
	var b strings.Builder
	b.WriteString("# Code review\n")

	type placed struct {
		c   Comment
		loc Located
	}
	var current, outdated []placed
	for _, c := range doc.Comments {
		loc := Located{Status: Current, Line: c.Line, EndLine: c.EndLine}
		if locate != nil {
			loc = locate(c)
		}
		if loc.Path == "" {
			loc.Path = c.Path
		}
		if loc.Status == Outdated {
			outdated = append(outdated, placed{c, loc})
		} else {
			current = append(current, placed{c, loc})
		}
	}

	// Which changes this review is about, in the order first met.
	var reviewed []ChangeRef
	seen := map[string]bool{}
	note := func(refs []ChangeRef) {
		// Stored newest first; a reader expects history order.
		for i := len(refs) - 1; i >= 0; i-- {
			if r := refs[i]; r.ChangeID != "" && !seen[r.ChangeID] {
				seen[r.ChangeID] = true
				reviewed = append(reviewed, r)
			}
		}
	}
	for _, c := range doc.Comments {
		note(c.Changes)
	}
	note(extra)

	overall := strings.TrimSpace(doc.Review.Body)
	nothing := len(doc.Comments) == 0 && overall == ""
	if !nothing {
		b.WriteString("\n" + Convention + "\n")
	}
	switch len(reviewed) {
	case 0:
	case 1:
		fmt.Fprintf(&b, "\nReviewed: %s\n", changeLine(reviewed[0]))
	default:
		b.WriteString("\nReviewed:\n")
		for _, r := range reviewed {
			fmt.Fprintf(&b, "- %s\n", changeLine(r))
		}
	}
	if nothing {
		b.WriteString("\n" + NoComments + "\n")
		return b.String()
	}
	if overall != "" {
		b.WriteString("\n## Overall comment\n\n" + blockquote(overall))
	}

	sort.SliceStable(current, func(i, j int) bool {
		a, z := current[i], current[j]
		if a.loc.Path != z.loc.Path {
			return pathLess(a.loc.Path, z.loc.Path)
		}
		if (a.c.Kind == KindFile) != (z.c.Kind == KindFile) {
			return a.c.Kind == KindFile // whole-file comments first
		}
		if a.loc.Line != z.loc.Line {
			return a.loc.Line < z.loc.Line
		}
		if a.loc.EndLine != z.loc.EndLine {
			return a.loc.EndLine < z.loc.EndLine
		}
		if a.c.Side != z.c.Side {
			return a.c.Side == SideOld // what was removed, then what replaced it
		}
		return a.c.Created < z.c.Created
	})
	file := "\x00"
	for _, p := range current {
		if p.loc.Path != file {
			file = p.loc.Path
			fmt.Fprintf(&b, "\n## %s\n", oneLine(file))
		}
		writeComment(&b, p.c, p.loc)
	}

	if len(outdated) > 0 {
		sort.SliceStable(outdated, func(i, j int) bool {
			a, z := outdated[i].c, outdated[j].c
			if a.Path != z.Path {
				return pathLess(a.Path, z.Path)
			}
			if a.Line != z.Line {
				return a.Line < z.Line
			}
			return a.Created < z.Created
		})
		b.WriteString("\n## Outdated comments\n\n" +
			"The code these comments were written on has changed since. The quoted lines and line\n" +
			"numbers are as they were when the comment was made; check whether each still applies.\n")
		for _, p := range outdated {
			writeComment(&b, p.c, p.loc)
		}
	}
	return b.String()
}

// blockquote renders text the reviewer typed: every line behind "> " (an
// empty one as ">"), otherwise verbatim, followed by nothing else. Inside a
// block quote a fence or a "#" cannot reach the document around it.
func blockquote(text string) string {
	var b strings.Builder
	// Blank lines around the text go; indentation, also the first line's, stays.
	text = strings.TrimRight(strings.TrimLeft(newlines(text), "\n"), " \t\n")
	for _, l := range strings.Split(text, "\n") {
		if l == "" {
			b.WriteString(">\n")
		} else {
			b.WriteString("> " + l + "\n")
		}
	}
	return b.String()
}

func changeLine(r ChangeRef) string {
	if r.Description == "" {
		return fmt.Sprintf("`%s` (no description)", short(r.ChangeID))
	}
	// %q keeps it on one line whatever it contains.
	return fmt.Sprintf("`%s` %q", short(r.ChangeID), r.Description)
}

// short cuts an id to eight characters. Ids are validated before they are
// stored, but an archive read back from disk is only trusted so far:
// whatever is here goes into a heading, so it is kept to id characters.
func short(id string) string {
	var b strings.Builder
	n := 0
	for _, r := range id {
		if n == 8 {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == ',' {
			b.WriteRune(r)
		} else {
			b.WriteRune('?')
		}
		n++
	}
	return b.String()
}

// changeLabel names the selection a comment was made in.
func changeLabel(c Comment) string {
	switch n := len(c.Changes); {
	case n == 0:
		return "change " + short(c.To)
	case n == 1:
		return "change " + short(c.Changes[0].ChangeID)
	default:
		return "changes " + short(c.Changes[n-1].ChangeID) + ".." + short(c.Changes[0].ChangeID)
	}
}

func lineRange(from, to int) string {
	if to <= from {
		return fmt.Sprint(from)
	}
	return fmt.Sprintf("%d-%d", from, to)
}

// oneLine makes a path or description safe to stand in a heading or a list
// item: line breaks become visible escapes.
func oneLine(p string) string {
	return strings.NewReplacer("\n", `\n`, "\r", `\r`).Replace(p)
}

// oldLines words a place on the old side: "deleted line, old line 7".
func oldLines(from, to int, partial bool) string {
	switch {
	case partial:
		return "old lines " + lineRange(from, to) + ", some of them deleted"
	case to > from:
		return "deleted lines, old lines " + lineRange(from, to)
	default:
		return "deleted line, old line " + lineRange(from, to)
	}
}

func writeComment(b *strings.Builder, c Comment, loc Located) {
	p := oneLine(loc.Path)
	renamed := ""
	if loc.Path != c.Path {
		renamed = "; the file was " + oneLine(c.Path) + " when commented"
	}
	b.WriteString("\n### ")
	switch {
	case loc.Status == Outdated && c.Kind == KindFile:
		fmt.Fprintf(b, "%s (outdated: %s; was on the whole file, %s)", oneLine(c.Path), orDefault(loc.Reason, "the change was rewritten"), changeLabel(c))
	case loc.Status == Outdated && c.Side == SideOld:
		// No path:line here: that form is kept for lines of the new file.
		fmt.Fprintf(b, "%s (outdated: %s; was %s, %s, commit %s)", oneLine(c.Path), orDefault(loc.Reason, "the code has changed"),
			oldLines(c.Line, c.EndLine, false), changeLabel(c), short(c.Commit))
	case loc.Status == Outdated:
		fmt.Fprintf(b, "%s (outdated: %s; was line %s of the new side, %s, commit %s)", oneLine(c.Path), orDefault(loc.Reason, "the code has changed"),
			lineRange(c.Line, c.EndLine), changeLabel(c), short(c.Commit))
	case c.Kind == KindFile:
		fmt.Fprintf(b, "%s (whole file, %s%s)", p, changeLabel(c), renamed)
	case c.Side == SideOld:
		// The lines are not in the new file, so there is no path:line.
		fmt.Fprintf(b, "%s (%s; %s%s)", p, oldLines(loc.Line, loc.EndLine, loc.Partial), changeLabel(c), renamed)
	default:
		fmt.Fprintf(b, "%s:%s (new side, %s", p, lineRange(loc.Line, loc.EndLine), changeLabel(c))
		if loc.Line != c.Line && loc.Path == c.Path {
			fmt.Fprintf(b, "; was line %s when commented", lineRange(c.Line, c.EndLine))
		} else if loc.Path != c.Path {
			fmt.Fprintf(b, "; was %s:%s when commented", oneLine(c.Path), lineRange(c.Line, c.EndLine))
		}
		b.WriteString(")")
	}
	b.WriteString("\n\n")
	if len(c.Quote) > 0 {
		fence := fenceFor(c.Quote)
		b.WriteString(fence + fenceLang(c.Path) + "\n")
		cut := false
		for _, q := range c.Quote {
			cut = cut || (strings.HasSuffix(q, CutMark) && utf8.RuneCountInString(q) == MaxQuoteLine)
			// A carriage return inside a line would be a line break to
			// some markdown readers — and what follows it could then close
			// the fence. It is shown instead.
			b.WriteString(strings.ReplaceAll(q, "\r", "␍") + "\n")
		}
		b.WriteString(fence + "\n")
		if total := c.EndLine - c.Line + 1; total > len(c.Quote) {
			fmt.Fprintf(b, "(the first %d of %d commented lines)\n", len(c.Quote), total)
		}
		if cut {
			fmt.Fprintf(b, "(lines longer than %d characters are cut short and end in %s)\n", MaxQuoteLine, CutMark)
		}
		b.WriteString("\n")
	}
	b.WriteString(blockquote(c.Body))
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// fenceFor returns a backtick fence longer than any run of backticks in the
// quoted lines, so nothing in them can close the block.
func fenceFor(lines []string) string {
	longest := 0
	for _, l := range lines {
		run := 0
		for _, r := range l {
			if r == '`' {
				run++
				longest = max(longest, run)
			} else {
				run = 0
			}
		}
	}
	return strings.Repeat("`", max(3, longest+1))
}

var langRe = regexp.MustCompile(`^[A-Za-z0-9+#_-]{1,16}$`)

// fenceLang is the info string of a code fence: the file's extension, which
// is what a reader of markdown recognises ("go", "py", "ex"). Nothing when
// the name has no usable one.
func fenceLang(p string) string {
	ext := strings.TrimPrefix(path.Ext(p), ".")
	if !langRe.MatchString(ext) {
		return ""
	}
	return strings.ToLower(ext)
}

// pathLess orders paths the way jj orders the files of a diff: component by
// component, so "a/b.go" comes before "a.go" exactly when jj says so.
func pathLess(a, b string) bool {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] != bs[i] {
			return as[i] < bs[i]
		}
	}
	return len(as) < len(bs)
}
