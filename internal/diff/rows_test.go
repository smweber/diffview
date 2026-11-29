package diff

import (
	"reflect"
	"strings"
	"testing"
)

// fakeHL tags each line with the path so tests can see which side and file
// the highlighter was asked about.
func fakeHL(path, text string) []string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = "<" + path + ">" + l
	}
	return lines
}

func rowsFor(t *testing.T, in string) []Row {
	t.Helper()
	f := parseOne(t, in)
	return BuildRows(&f, fakeHL)
}

func TestRowsModified(t *testing.T) {
	rows := rowsFor(t, "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,4 +1,4 @@\n a\n-b\n+B\n c\n d\n")
	want := []Row{
		{Type: Eq, OldNo: 1, NewNo: 1, NewHTML: "<x>a"},
		{Type: DelRow, OldNo: 2, OldHTML: "<x>b"},
		{Type: AddRow, NewNo: 2, NewHTML: "<x>B"},
		{Type: Eq, OldNo: 3, NewNo: 3, NewHTML: "<x>c"},
		{Type: Eq, OldNo: 4, NewNo: 4, NewHTML: "<x>d"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %+v", rows)
	}
}

func TestRowsLineNumbersDrift(t *testing.T) {
	rows := rowsFor(t, "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -5,3 +5,4 @@\n a\n+n1\n+n2\n-o\n z\n@@ -20,1 +21,1 @@\n q\n")
	type nums struct {
		t    string
		o, n int
	}
	var got []nums
	for _, r := range rows {
		got = append(got, nums{r.Type, r.OldNo, r.NewNo})
	}
	want := []nums{{Eq, 5, 5}, {AddRow, 0, 6}, {AddRow, 0, 7}, {DelRow, 6, 0}, {Eq, 7, 8}, {Eq, 20, 21}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("numbers = %+v", got)
	}
}

func TestRowsAddedDeletedRenamed(t *testing.T) {
	rows := rowsFor(t, "diff --git a/n b/n\nnew file mode 100644\n--- /dev/null\n+++ b/n\n@@ -0,0 +1,2 @@\n+a\n+b\n")
	if len(rows) != 2 || rows[1] != (Row{Type: AddRow, NewNo: 2, NewHTML: "<n>b"}) {
		t.Errorf("added rows = %+v", rows)
	}
	rows = rowsFor(t, "diff --git a/o b/o\ndeleted file mode 100644\n--- a/o\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-a\n-b\n")
	if len(rows) != 2 || rows[0] != (Row{Type: DelRow, OldNo: 1, OldHTML: "<o>a"}) {
		t.Errorf("deleted rows = %+v", rows)
	}
	// Each side is highlighted under its own name, so a rename across
	// languages still colours both sides correctly.
	rows = rowsFor(t, "diff --git a/a.py b/b.go\nrename from a.py\nrename to b.go\n--- a/a.py\n+++ b/b.go\n@@ -1,2 +1,2 @@\n-x\n+y\n k\n")
	want := []Row{
		{Type: DelRow, OldNo: 1, OldHTML: "<a.py>x"},
		{Type: AddRow, NewNo: 1, NewHTML: "<b.go>y"},
		{Type: Eq, OldNo: 2, NewNo: 2, OldHTML: "<a.py>k", NewHTML: "<b.go>k"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("renamed rows = %+v", rows)
	}
}

func TestRowsNoHunks(t *testing.T) {
	for _, in := range []string{
		"diff --git a/run.sh b/run.sh\nold mode 100644\nnew mode 100755\n",
		"diff --git a/b b/b\nBinary files a/b and b/b differ\n",
		"diff --git a/e b/e\nnew file mode 100644\n",
	} {
		if rows := rowsFor(t, in); len(rows) != 0 {
			t.Errorf("rows = %+v, want none", rows)
		}
	}
}

func TestRowsShortHighlighterOutput(t *testing.T) {
	f := parseOne(t, "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n a\n-b\n+<c>\n")
	rows := BuildRows(&f, func(string, string) []string { return nil })
	if len(rows) != 3 || rows[0].NewHTML != "a" || rows[1].OldHTML != "b" || rows[2].NewHTML != "&lt;c&gt;" {
		t.Errorf("rows = %+v", rows)
	}
}

// A line-ending-only change produces del/add rows with identical HTML; the
// CR flags are the only difference, and no "\r" reaches the highlighter.
func TestRowsCRLF(t *testing.T) {
	f := parseOne(t, "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,3 +1,3 @@\n keep\r\n-conv\r\n+conv\n unix\n")
	rows := BuildRows(&f, func(path, text string) []string {
		if strings.Contains(text, "\r") {
			t.Errorf("highlighter saw a carriage return: %q", text)
		}
		return strings.Split(text, "\n")
	})
	want := []Row{
		{Type: Eq, OldNo: 1, NewNo: 1, NewHTML: "keep", OldCR: true, NewCR: true},
		{Type: DelRow, OldNo: 2, OldHTML: "conv", OldCR: true},
		{Type: AddRow, NewNo: 2, NewHTML: "conv"},
		{Type: Eq, OldNo: 3, NewNo: 3, NewHTML: "unix"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %+v", rows)
	}
}
