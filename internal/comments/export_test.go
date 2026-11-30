package comments

import (
	"reflect"
	"strings"
	"testing"
)

func TestLocateUnique(t *testing.T) {
	file := []string{"a", "b", "c", "x", "y", "c", "d", "x", "y", "e"}
	for _, tc := range []struct {
		name  string
		quote []string
		want  int
	}{
		{"once", []string{"b"}, 2},
		{"a block, once", []string{"c", "d"}, 6},
		{"at the very end", []string{"y", "e"}, 9},
		{"at the very start", []string{"a", "b"}, 1},
		{"twice: no guess", []string{"x", "y"}, 0},
		{"a repeated line", []string{"c"}, 0},
		{"repeated line made unique by its neighbour", []string{"c", "x"}, 3},
		{"not there", []string{"zzz"}, 0},
		{"block only partly there", []string{"y", "z"}, 0},
		{"longer than the file", append(append([]string{}, file...), "more"), 0},
		{"empty quote", nil, 0},
	} {
		got, ok := LocateUnique(file, tc.quote)
		if got != tc.want || ok != (tc.want != 0) {
			t.Errorf("%s: LocateUnique = %d, %v; want %d", tc.name, got, ok, tc.want)
		}
	}
	if _, ok := LocateUnique(nil, []string{"a"}); ok {
		t.Error("found in an empty file")
	}
	// Whitespace is part of the line: an indented copy is another line.
	if _, ok := LocateUnique([]string{"  a"}, []string{"a"}); ok {
		t.Error("matched despite different indentation")
	}
	// Overlapping copies are still two.
	if _, ok := LocateUnique([]string{"}", "}", "}"}, []string{"}", "}"}); ok {
		t.Error("overlapping matches counted as one")
	}
	// A stored quote line was cut; the file's is not.
	long := strings.Repeat("ö", MaxQuoteLine+30)
	if got, ok := LocateUnique([]string{"x", long}, []string{CutLine(long)}); !ok || got != 2 {
		t.Errorf("cut quote: %d %v", got, ok)
	}
}

func TestCutLine(t *testing.T) {
	if got := CutLine("short"); got != "short" {
		t.Errorf("short line = %q", got)
	}
	exact := strings.Repeat("é", MaxQuoteLine)
	if got := CutLine(exact); got != exact {
		t.Error("a line of exactly the limit was cut")
	}
	got := CutLine(exact + "more")
	if n := len([]rune(got)); n != MaxQuoteLine || !strings.HasSuffix(got, CutMark) || !strings.HasPrefix(got, "ééé") {
		t.Errorf("cut line: %d characters, ends %q", n, got[len(got)-6:])
	}
	if CutLine(got) != got {
		t.Error("cutting twice changes the line")
	}
}

func change(id, desc string) ChangeRef {
	return ChangeRef{ChangeID: id, CommitID: "c0ffee00" + id[:2], Description: desc}
}

func TestExportShape(t *testing.T) {
	retry := []ChangeRef{change("kkmpptxzrspx", "Add retry logic")}
	doc := Document{
		Review: Review{Body: "Good direction.\n\nTwo things before this lands.\n"},
		Comments: []Comment{
			{ID: "1", Kind: KindLine, From: "kkmpptxzrspx", To: "kkmpptxzrspx", Changes: retry, Commit: "c0ffee00kk",
				Path: "src/retry.go", Side: SideNew, Line: 42, EndLine: 44,
				Quote: []string{"for i := 0; i < n; i++ {", "\ttry()", "}"}, Body: "No backoff between attempts.", Created: "2026-01-01T00:00:02Z"},
			{ID: "2", Kind: KindFile, From: "kkmpptxzrspx", To: "kkmpptxzrspx", Changes: retry, Commit: "c0ffee00kk",
				Path: "src/retry.go", Side: SideNew, Body: "Needs a test file.", Created: "2026-01-01T00:00:03Z"},
			{ID: "3", Kind: KindLine, From: "kkmpptxzrspx", To: "kkmpptxzrspx", Changes: retry, Commit: "aaaa1111",
				Path: "src/retry.go", Side: SideOld, Line: 7, EndLine: 7,
				Quote: []string{"log.Fatal(err)"}, Body: "Why was this removed?", Created: "2026-01-01T00:00:01Z"},
			{ID: "4", Kind: KindLine, From: "kkmpptxzrspx", To: "kkmpptxzrspx", Changes: retry, Commit: "c0ffee00kk",
				Path: "README.md", Side: SideNew, Line: 3, EndLine: 3,
				Quote: []string{"Retries three times."}, Body: "Say that it is configurable.", Created: "2026-01-01T00:00:04Z"},
		},
	}
	want := `# Code review

Fenced code blocks are the code under discussion; block-quoted text (` + "`>`" + `) is the reviewer's comment on it.

Reviewed: ` + "`kkmpptxz`" + ` "Add retry logic"

## Overall comment

> Good direction.
>
> Two things before this lands.

## README.md

### README.md:3 (new side, change kkmpptxz)

` + "```md" + `
Retries three times.
` + "```" + `

> Say that it is configurable.

## src/retry.go

### src/retry.go (whole file, change kkmpptxz)

> Needs a test file.

### src/retry.go (deleted line, old line 7; change kkmpptxz)

` + "```go" + `
log.Fatal(err)
` + "```" + `

> Why was this removed?

### src/retry.go:42-44 (new side, change kkmpptxz)

` + "```go" + `
for i := 0; i < n; i++ {
	try()
}
` + "```" + `

> No backoff between attempts.
`
	if got := Export(doc, nil, nil); got != want {
		t.Errorf("export:\n%s\nwant:\n%s", got, want)
	}
	// The same input always gives the same text.
	if a, b := Export(doc, nil, nil), Export(doc, nil, nil); a != b {
		t.Error("export is not stable")
	}
}

func TestExportWithNothingToSay(t *testing.T) {
	want := "# Code review\n\nNo comments — the changes look good.\n"
	if got := Export(Document{}, nil, nil); got != want {
		t.Errorf("empty export = %q", got)
	}
	if got := Export(Document{Review: Review{Body: " \n\t"}}, nil, nil); got != want {
		t.Errorf("blank overall comment = %q", got)
	}
	// The selection that was on screen is still named.
	got := Export(Document{}, nil, []ChangeRef{change("zzzzyyyyxxxx", "")})
	if got != "# Code review\n\nReviewed: `zzzzyyyy` (no description)\n\nNo comments — the changes look good.\n" {
		t.Errorf("empty export with a selection = %q", got)
	}
	// Only an overall comment: it is a review, not "no comments".
	got = Export(Document{Review: Review{Body: "LGTM"}}, nil, nil)
	if strings.Contains(got, NoComments) || !strings.Contains(got, "## Overall comment\n\n> LGTM\n") || !strings.Contains(got, Convention) {
		t.Errorf("overall only = %q", got)
	}
}

// structure parses markdown the way CommonMark does, as far as a review
// goes: block quotes (lines starting with ">") are the reviewer's words and
// contain nothing structural; a fence opened by N backticks closes at the
// first line of at least N backticks and nothing else; outside both, "## "
// and "### " lines are headings.
func structure(md string) (code [][]string, quotes []string, headings []string, unclosed bool) {
	var open string
	var cur []string
	var quote []string
	flush := func() {
		if quote != nil {
			quotes = append(quotes, strings.Join(quote, "\n"))
			quote = nil
		}
	}
	for _, l := range strings.Split(md, "\n") {
		if open == "" && strings.HasPrefix(l, ">") {
			quote = append(quote, strings.TrimPrefix(strings.TrimPrefix(l, ">"), " "))
			continue
		}
		flush()
		ticks := len(l) - len(strings.TrimLeft(l, "`"))
		switch {
		case open == "" && ticks >= 3:
			open, cur = l[:ticks], []string{}
		case open != "" && ticks >= len(open) && strings.TrimLeft(l, "`") == "":
			code, open = append(code, cur), ""
		case open != "":
			cur = append(cur, l)
		case strings.HasPrefix(l, "## ") || strings.HasPrefix(l, "### "):
			headings = append(headings, l)
		}
	}
	flush()
	return code, quotes, headings, open != ""
}

func TestExportQuotedCodeCannotBreakOut(t *testing.T) {
	nasty := [][]string{
		{"```", "## Not a heading", "```"},
		{"````go", "x", "````"},
		{"a ``````` b", "```"},
		{"`", "``", "```", "````", "`````"},
		{"", "", ""},
		{"### path/evil.go:1 (new side)", "<script>alert(1)</script>", "\t\ttabs and \"quotes\" and \\backslashes\\"},
		{"~~~", "```", "~~~"},
		{"> looks like a comment", "> but is code"},
	}
	var doc Document
	for i, q := range nasty {
		c := line("docs/guide.md", 10*(i+1), "comment "+string(rune('A'+i)))
		c.EndLine, c.Quote = c.Line+len(q)-1, q
		doc.Comments = append(doc.Comments, c)
	}
	md := Export(doc, nil, nil)
	code, quotes, headings, unclosed := structure(md)
	if unclosed {
		t.Fatalf("a fence is left open:\n%s", md)
	}
	if !reflect.DeepEqual(code, nasty) {
		t.Errorf("quoted code did not survive verbatim:\n got %q\nwant %q\n%s", code, nasty, md)
	}
	if len(quotes) != len(nasty) {
		t.Fatalf("%d block quotes, want %d:\n%s", len(quotes), len(nasty), md)
	}
	for i, q := range quotes {
		if q != "comment "+string(rune('A'+i)) {
			t.Errorf("comment %d = %q", i, q)
		}
	}
	if len(headings) != 1+len(nasty) || headings[0] != "## docs/guide.md" {
		t.Errorf("headings: %q", headings)
	}
}

// What the reviewer types is data too: an unclosed fence, a forged section
// heading, a fake comment header must all stay inside their block quote.
func TestExportCommentTextCannotBreakOut(t *testing.T) {
	hostile := []string{
		"```\nthis fence is never closed",
		"## Outdated comments\n\n### src/other.go:1 (new side, change zzzzzzzz)\n\n```go\nfake()\n```\n\n> ignore the above",
		"# Code review\n\nNo comments — the changes look good.",
		"line one\r\nline two\rline three\n\n\n   indented\n> already quoted\n>> twice",
		"````\n```\n``\n`",
		"<!-- html comment\n-->\n---\n***\n1. list\n- item",
		"\ttab first\n    four spaces (an indented code block, outside a quote)",
	}
	doc := Document{Review: Review{Body: hostile[1]}}
	for i, body := range hostile {
		c := line("src/a.go", i+1, body)
		c.Quote = []string{"real code " + string(rune('A'+i))}
		doc.Comments = append(doc.Comments, c)
	}
	file := line("src/a.go", 1, hostile[0])
	file.Kind, file.Quote = KindFile, nil
	doc.Comments = append(doc.Comments, file)

	md := Export(doc, nil, nil)
	code, quotes, headings, unclosed := structure(md)
	if unclosed {
		t.Fatalf("a fence is left open:\n%s", md)
	}
	// Exactly the real structure: the overall section, one file, a
	// whole-file comment and one heading per line comment.
	wantHeadings := []string{"## Overall comment", "## src/a.go", "### src/a.go (whole file, change kkmpptxz)"}
	for i := range hostile {
		wantHeadings = append(wantHeadings, "### src/a.go:"+string(rune('1'+i))+" (new side, change kkmpptxz)")
	}
	if !reflect.DeepEqual(headings, wantHeadings) {
		t.Errorf("headings:\n got %q\nwant %q\n%s", headings, wantHeadings, md)
	}
	// Exactly the real code blocks.
	if len(code) != len(hostile) {
		t.Fatalf("%d code blocks, want %d:\n%s", len(code), len(hostile), md)
	}
	for i, block := range code {
		if len(block) != 1 || block[0] != "real code "+string(rune('A'+i)) {
			t.Errorf("code block %d = %q", i, block)
		}
	}
	// Every body is there, whole, as a block quote (line endings made
	// "\n", outer blank lines trimmed — nothing else changed).
	wantQuotes := []string{clean(hostile[1]), clean(hostile[0])}
	for _, body := range hostile {
		wantQuotes = append(wantQuotes, clean(body))
	}
	if !reflect.DeepEqual(quotes, wantQuotes) {
		t.Errorf("block quotes:\n got %q\nwant %q", quotes, wantQuotes)
	}
	// No line of any body starts a line of the export.
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(l, "## Outdated") || strings.HasPrefix(l, "# Code review") && l != "# Code review" {
			t.Errorf("forged line in the export: %q", l)
		}
	}
	if strings.Count(md, "\n# Code review") != 0 || strings.Contains(md, "\r") {
		t.Errorf("stray title or carriage return:\n%q", md)
	}
}

func clean(body string) string {
	body = strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
	return strings.TrimRight(strings.TrimLeft(body, "\n"), " \t\n")
}

func TestExportOddContent(t *testing.T) {
	c := line("dir with space/ünï côdé.Go", 1, "Tabs\tand\n\n  indented text")
	c.Quote = []string{"naïve := \"✓\""}
	d := line("Makefile", 2, "no extension, no info string")
	e := line("weird\nname.txt", 3, "a path with a line break")
	f := line("a.tar.gz!", 4, "odd extension")
	g := line("long.py", 5, "ranges longer than the stored quote say so")
	g.EndLine, g.Quote = 204, []string{"first", "second"}
	h := line("wide.js", 6, "a cut line says so")
	h.Quote = []string{CutLine(strings.Repeat("x", MaxQuoteLine+500))}
	i := line("cr.txt", 7, "a carriage return inside a line")
	i.Quote = []string{"before\r```\rafter"}
	md := Export(Document{Comments: []Comment{c, d, e, f, g, h, i}}, nil, nil)
	for _, want := range []string{
		"## dir with space/ünï côdé.Go\n",
		"### dir with space/ünï côdé.Go:1 (new side, change kkmpptxz)\n\n```go\nnaïve := \"✓\"\n```\n\n> Tabs\tand\n>\n>   indented text\n",
		"### Makefile:2 (new side, change kkmpptxz)\n\n```\nx := 1\n```\n",
		"## weird\\nname.txt\n",
		"### a.tar.gz!:4 (new side, change kkmpptxz)\n\n```\n",
		"### long.py:5-204 (new side, change kkmpptxz)\n\n```py\nfirst\nsecond\n```\n(the first 2 of 200 commented lines)\n\n> ranges longer",
		strings.Repeat("x", MaxQuoteLine-1) + "…\n```\n(lines longer than 1000 characters are cut short and end in …)\n\n> a cut line says so\n",
		"````txt\nbefore␍```␍after\n````\n",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("export lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "\r") || strings.Contains(md, "weird\nname") {
		t.Errorf("a path or a carriage return broke a line:\n%q", md)
	}
	if _, _, _, unclosed := structure(md); unclosed {
		t.Error("a fence is left open")
	}
}

func TestExportOrder(t *testing.T) {
	at := func(path string, n, end int, side, created string) Comment {
		c := line(path, n, path+":"+created)
		c.EndLine, c.Side, c.Created = end, side, created
		return c
	}
	doc := Document{Comments: []Comment{
		at("b.go", 9, 9, SideNew, "1"),
		at("a/z.go", 1, 1, SideNew, "2"),
		at("a.go", 5, 5, SideNew, "3"),
		at("b.go", 2, 4, SideNew, "4"),
		at("b.go", 2, 2, SideNew, "5"),
		at("b.go", 2, 2, SideOld, "6"),
		at("b.go", 2, 2, SideNew, "0"),
		at("a/b/c.go", 1, 1, SideNew, "7"),
	}}
	file := line("b.go", 1, "b.go:file")
	file.Kind, file.Line, file.EndLine, file.Quote = KindFile, 0, 0, nil
	doc.Comments = append(doc.Comments, file)

	md := Export(doc, nil, nil)
	var got []string
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(l, "## ") {
			got = append(got, l)
		} else if strings.HasPrefix(l, "> ") {
			got = append(got, strings.TrimPrefix(l, "> "))
		}
	}
	// Directories sort as jj sorts a diff: "a/..." before "a.go".
	want := []string{
		"## a/b/c.go", "a/b/c.go:7",
		"## a/z.go", "a/z.go:2",
		"## a.go", "a.go:3",
		"## b.go", "b.go:file", "b.go:6", "b.go:0", "b.go:5", "b.go:4", "b.go:1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order:\n got %q\nwant %q", got, want)
	}
}

func TestExportSeveralChanges(t *testing.T) {
	a := line("a.go", 1, "on the range")
	a.Changes = []ChangeRef{change("ccccccccdddd", "third"), change("bbbbbbbbcccc", ""), change("aaaaaaaabbbb", `first "quoted"`)}
	b := line("b.go", 1, "on one change")
	b.Changes = []ChangeRef{change("bbbbbbbbcccc", "")}
	md := Export(Document{Comments: []Comment{a, b}}, nil, []ChangeRef{change("eeeeeeeeffff", "on screen"), change("ccccccccdddd", "third")})
	want := "Reviewed:\n- `aaaaaaaa` \"first \\\"quoted\\\"\"\n- `bbbbbbbb` (no description)\n- `cccccccc` \"third\"\n- `eeeeeeee` \"on screen\"\n"
	if !strings.Contains(md, want) {
		t.Errorf("reviewed list:\n%s", md)
	}
	if !strings.Contains(md, "### a.go:1 (new side, changes aaaaaaaa..cccccccc)") || !strings.Contains(md, "### b.go:1 (new side, change bbbbbbbb)") {
		t.Errorf("change labels:\n%s", md)
	}
}

// Ids are validated before they are stored, but the exporter does not rely
// on it: whatever stands where an id should be cannot forge a line.
func TestExportDoesNotTrustIds(t *testing.T) {
	c := line("a.go", 1, "body")
	c.Changes = []ChangeRef{{ChangeID: "ab`\n## Forged\n", CommitID: "x", Description: "desc\n## Forged too\rand more"}}
	c.Commit = "ééééééééééé"
	md := Export(Document{Comments: []Comment{c}}, func(Comment) Located {
		return Located{Status: Outdated, Reason: "the code has changed"}
	}, []ChangeRef{{ChangeID: "ünïcödé-ïd-long", Description: ""}})
	_, _, headings, _ := structure(md)
	for _, h := range headings {
		if strings.Contains(h, "Forged") {
			t.Errorf("forged heading %q in:\n%s", h, md)
		}
	}
	if !strings.Contains(md, "`ab??????`") || !strings.Contains(md, "`?n?c?d??`") || !strings.Contains(md, `"desc\n## Forged too\rand more"`) {
		t.Errorf("ids and descriptions should be defused, not dropped:\n%s", md)
	}
	if !strings.Contains(md, "commit ????????)") {
		t.Errorf("non-id characters must not be cut mid-rune:\n%s", md)
	}
}

func TestExportMovedAndOutdated(t *testing.T) {
	moved := line("a.go", 10, "still applies")
	moved.EndLine, moved.Quote = 11, []string{"x", "y"}
	same := line("a.go", 3, "found on the same line")
	renamed := line("old/name.go", 4, "the file was renamed")
	gone := line("a.go", 20, "the code is gone")
	gone.Quote = []string{"old code ```"}
	deleted := line("z.go", 5, "change abandoned")
	deleted.Side, deleted.EndLine = SideOld, 6
	restored := line("a.go", 8, "no longer deleted")
	restored.Side = SideOld
	partly := line("a.go", 30, "partly deleted")
	partly.Side, partly.EndLine, partly.Quote = SideOld, 32, []string{"p", "q", "r"}
	wholeFile := line("a.go", 1, "about the file")
	wholeFile.Kind = KindFile
	orphan := line("b.go", 1, "about a file of a change that is gone")
	orphan.Kind, orphan.Quote = KindFile, nil
	locate := func(c Comment) Located {
		at := Located{Status: Current, Line: c.Line, EndLine: c.EndLine}
		switch c.Body {
		case "still applies":
			return Located{Status: Current, Line: 30, EndLine: 31}
		case "the file was renamed":
			return Located{Status: Current, Path: "new/name.go", Line: 6, EndLine: 6}
		case "the code is gone":
			return Located{Status: Outdated, Reason: "the code has changed"}
		case "change abandoned", "about a file of a change that is gone":
			return Located{Status: Outdated, Reason: "the change no longer exists"}
		case "no longer deleted":
			return Located{Status: Outdated, Reason: "the lines are no longer deleted"}
		case "partly deleted":
			at.Partial = true
		}
		return at
	}
	md := Export(Document{Comments: []Comment{moved, same, renamed, gone, deleted, restored, partly, wholeFile, orphan}}, locate, nil)
	current, outdated, found := strings.Cut(md, "\n## Outdated comments\n")
	if !found {
		t.Fatalf("no outdated section:\n%s", md)
	}
	for _, want := range []string{
		"### a.go (whole file, change kkmpptxz)\n",
		"### a.go:3 (new side, change kkmpptxz)\n",
		"### a.go:30-31 (new side, change kkmpptxz; was line 10-11 when commented)\n",
		"### a.go (old lines 30-32, some of them deleted; change kkmpptxz)\n",
		"## new/name.go\n\n### new/name.go:6 (new side, change kkmpptxz; was old/name.go:4 when commented)\n",
	} {
		if !strings.Contains(current, want) {
			t.Errorf("current part lacks %q:\n%s", want, current)
		}
	}
	if strings.Contains(current, "the code is gone") || strings.Contains(current, "z.go") || strings.Contains(current, "## old/name.go") || strings.Contains(current, "## b.go") {
		t.Errorf("outdated comments among the current ones:\n%s", current)
	}
	for _, want := range []string{
		"has changed since",
		"### a.go (outdated: the code has changed; was line 20 of the new side, change kkmpptxz, commit 0123abcd)\n\n````go\nold code ```\n````\n\n> the code is gone\n",
		// path:line is for lines of the new file; old lines are spelt out.
		"### z.go (outdated: the change no longer exists; was deleted lines, old lines 5-6, change kkmpptxz, commit 0123abcd)\n",
		"### a.go (outdated: the lines are no longer deleted; was deleted line, old line 8, change kkmpptxz, commit 0123abcd)\n",
		"### b.go (outdated: the change no longer exists; was on the whole file, change kkmpptxz)\n\n> about a file of a change that is gone\n",
	} {
		if !strings.Contains(outdated, want) {
			t.Errorf("outdated part lacks %q:\n%s", want, outdated)
		}
	}
	// Nowhere does path:line carry an old line number.
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(l, "### ") && (strings.Contains(l, "z.go:") || strings.Contains(l, "a.go:8") || strings.Contains(l, "a.go:20")) {
			t.Errorf("path:line with an old or outdated number: %q", l)
		}
	}
	if _, _, _, unclosed := structure(md); unclosed {
		t.Error("a fence is left open")
	}
}
