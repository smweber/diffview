package diff

import (
	"reflect"
	"strings"
	"testing"
)

func parseOne(t *testing.T, in string) File {
	t.Helper()
	files, err := Parse([]byte(in))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("got %d files, want 1", len(files))
	}
	return files[0]
}

func TestParseModified(t *testing.T) {
	f := parseOne(t, `diff --git a/big.txt b/big.txt
index 96cc558853..9631acc1fc 100644
--- a/big.txt
+++ b/big.txt
@@ -22,7 +22,7 @@ xx
 22
 23
 24
-25
+xx
 26
 27
 28
`)
	if f.Status != Modified || f.OldPath != "big.txt" || f.NewPath != "big.txt" {
		t.Errorf("status/paths = %q %q %q", f.Status, f.OldPath, f.NewPath)
	}
	if f.Added != 1 || f.Removed != 1 || f.Binary {
		t.Errorf("stats = +%d -%d binary=%v", f.Added, f.Removed, f.Binary)
	}
	if len(f.Hunks) != 1 {
		t.Fatalf("hunks = %d", len(f.Hunks))
	}
	h := f.Hunks[0]
	if h.OldStart != 22 || h.OldLines != 7 || h.NewStart != 22 || h.NewLines != 7 {
		t.Errorf("hunk header = %+v", h)
	}
	if len(h.Lines) != 8 || h.Lines[3] != (Line{Del, "25"}) || h.Lines[4] != (Line{Add, "xx"}) {
		t.Errorf("lines = %+v", h.Lines)
	}
	if f.OldNoEOL || f.NewNoEOL {
		t.Errorf("unexpected no-EOL flags")
	}
}

func TestParseAddedAndDeleted(t *testing.T) {
	files, err := Parse([]byte(`diff --git a/f.txt b/f.txt
deleted file mode 100644
index de980441c3..0000000000
--- a/f.txt
+++ /dev/null
@@ -1,3 +0,0 @@ a
-a
-b
-c
diff --git a/g.txt b/g.txt
new file mode 100755
index 0000000000..36ef1ba5a7
--- /dev/null
+++ b/g.txt
@@ -0,0 +1,3 @@ a
+a
+B
+c
\ No newline at end of file
`))
	if err != nil || len(files) != 2 {
		t.Fatalf("Parse: %v, %d files", err, len(files))
	}
	d, a := files[0], files[1]
	if d.Status != Deleted || d.OldPath != "f.txt" || d.NewPath != "" || d.OldMode != "100644" || d.Removed != 3 {
		t.Errorf("deleted = %+v", d)
	}
	if d.Path() != "f.txt" {
		t.Errorf("deleted Path() = %q", d.Path())
	}
	if a.Status != Added || a.OldPath != "" || a.NewPath != "g.txt" || a.NewMode != "100755" || a.Added != 3 {
		t.Errorf("added = %+v", a)
	}
	if !a.NewNoEOL || a.OldNoEOL {
		t.Errorf("added no-EOL flags = old %v new %v", a.OldNoEOL, a.NewNoEOL)
	}
}

func TestParseNoNewlineBothSides(t *testing.T) {
	f := parseOne(t, `diff --git a/q.txt b/q.txt
index e60c689370..01a8c231c8 100644
--- a/q.txt
+++ b/q.txt
@@ -1,2 +1,2 @@ q
 q
-"x
\ No newline at end of file
+"y
\ No newline at end of file
`)
	if !f.OldNoEOL || !f.NewNoEOL {
		t.Errorf("no-EOL flags = old %v new %v", f.OldNoEOL, f.NewNoEOL)
	}
	if len(f.Hunks[0].Lines) != 3 {
		t.Errorf("marker lines leaked into hunk: %+v", f.Hunks[0].Lines)
	}
}

func TestParseNoNewlineOnContextLine(t *testing.T) {
	f := parseOne(t, "diff --git a/q b/q\n--- a/q\n+++ b/q\n@@ -1,2 +1,2 @@\n-a\n+b\n z\n\\ No newline at end of file\n")
	if !f.OldNoEOL || !f.NewNoEOL {
		t.Errorf("no-EOL flags = old %v new %v", f.OldNoEOL, f.NewNoEOL)
	}
}

func TestParseNoNewlineOldOnly(t *testing.T) {
	f := parseOne(t, "diff --git a/q b/q\n--- a/q\n+++ b/q\n@@ -1,1 +1,1 @@\n-a\n\\ No newline at end of file\n+a\n")
	if !f.OldNoEOL || f.NewNoEOL {
		t.Errorf("no-EOL flags = old %v new %v", f.OldNoEOL, f.NewNoEOL)
	}
}

func TestParseRenameWithEdits(t *testing.T) {
	f := parseOne(t, `diff --git a/big.txt b/huge file.txt
rename from big.txt
rename to huge file.txt
index 9631acc1fc..fb1a1fed75 100644
--- a/big.txt
+++ b/huge file.txt
@@ -1,3 +1,3 @@
 1
-2
+two
 3
`)
	if f.Status != Renamed || f.OldPath != "big.txt" || f.NewPath != "huge file.txt" {
		t.Errorf("rename = %q %q %q", f.Status, f.OldPath, f.NewPath)
	}
	if f.Added != 1 || f.Removed != 1 {
		t.Errorf("stats = +%d -%d", f.Added, f.Removed)
	}
}

func TestParsePureRenameAndCopy(t *testing.T) {
	files, err := Parse([]byte(`diff --git a/run.sh b/run2.sh
rename from run.sh
rename to run2.sh
diff --git a/a.txt b/b.txt
copy from a.txt
copy to b.txt
`))
	if err != nil || len(files) != 2 {
		t.Fatalf("Parse: %v, %d files", err, len(files))
	}
	if f := files[0]; f.Status != Renamed || f.OldPath != "run.sh" || f.NewPath != "run2.sh" || len(f.Hunks) != 0 {
		t.Errorf("rename = %+v", f)
	}
	if f := files[1]; f.Status != Copied || f.OldPath != "a.txt" || f.NewPath != "b.txt" {
		t.Errorf("copy = %+v", f)
	}
}

func TestParseBinary(t *testing.T) {
	files, err := Parse([]byte(`diff --git a/bin.dat b/bin.dat
index 8352675d67..00ffac900d 100644
Binary files a/bin.dat and b/bin.dat differ
diff --git a/new.png b/new.png
new file mode 100644
index 0000000000..00ffac900d
Binary files /dev/null and b/new.png differ
`))
	if err != nil || len(files) != 2 {
		t.Fatalf("Parse: %v, %d files", err, len(files))
	}
	if f := files[0]; !f.Binary || f.Status != Modified || f.NewPath != "bin.dat" || f.OldPath != "bin.dat" {
		t.Errorf("binary = %+v", f)
	}
	if f := files[1]; !f.Binary || f.Status != Added || f.NewPath != "new.png" || f.OldPath != "" {
		t.Errorf("binary added = %+v", f)
	}
}

func TestParseModeOnly(t *testing.T) {
	f := parseOne(t, `diff --git a/run.sh b/run.sh
old mode 100644
new mode 100755
`)
	if f.Status != Modified || f.OldMode != "100644" || f.NewMode != "100755" || f.NewPath != "run.sh" || len(f.Hunks) != 0 {
		t.Errorf("mode-only = %+v", f)
	}
}

func TestParseEmptyFiles(t *testing.T) {
	files, err := Parse([]byte(`diff --git a/empty2.txt b/empty2.txt
new file mode 100644
index 0000000000..e69de29bb2
diff --git a/gone.txt b/gone.txt
deleted file mode 100644
index e69de29bb2..0000000000
`))
	if err != nil || len(files) != 2 {
		t.Fatalf("Parse: %v, %d files", err, len(files))
	}
	if f := files[0]; f.Status != Added || f.NewPath != "empty2.txt" || f.OldPath != "" || len(f.Hunks) != 0 {
		t.Errorf("empty added = %+v", f)
	}
	if f := files[1]; f.Status != Deleted || f.OldPath != "gone.txt" || f.NewPath != "" {
		t.Errorf("empty deleted = %+v", f)
	}
}

// jj does not quote paths, so the header is only splittable because both halves match.
func TestParseAwkwardPaths(t *testing.T) {
	files, err := Parse([]byte("diff --git a/sp ace b/x.txt b/sp ace b/x.txt\nold mode 100644\nnew mode 100755\n" +
		"diff --git a/qu\"ote.txt b/qu\"ote.txt\n--- a/qu\"ote.txt\n+++ b/qu\"ote.txt\n@@ -1,1 +1,1 @@\n-a\n+b\n" +
		"diff --git \"a/t\\303\\251.txt\" \"b/t\\303\\251.txt\"\n--- \"a/t\\303\\251.txt\"\n+++ \"b/t\\303\\251.txt\"\n@@ -1 +1 @@\n-a\n+b\n"))
	if err != nil || len(files) != 3 {
		t.Fatalf("Parse: %v, %d files", err, len(files))
	}
	want := []string{"sp ace b/x.txt", `qu"ote.txt`, "té.txt"}
	for i, f := range files {
		if f.NewPath != want[i] || f.OldPath != want[i] {
			t.Errorf("file %d paths = %q %q, want %q", i, f.OldPath, f.NewPath, want[i])
		}
	}
}

func TestParseTrickyContent(t *testing.T) {
	// Removed/added lines that look like headers must stay content; a blank
	// line inside a hunk is an empty context line.
	f := parseOne(t, "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,4 +1,4 @@\n--- a/y\n+++ b/y\n\n-diff --git a/q b/q\n+@@ -1 +1 @@\n keep\r\n")
	h := f.Hunks[0]
	want := []Line{{Del, "-- a/y"}, {Add, "++ b/y"}, {Context, ""}, {Del, "diff --git a/q b/q"}, {Add, "@@ -1 +1 @@"}, {Context, "keep\r"}}
	if !reflect.DeepEqual(h.Lines, want) {
		t.Errorf("lines = %+v", h.Lines)
	}
}

func TestParseMultipleHunksAndOmittedCounts(t *testing.T) {
	f := parseOne(t, "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -3 +3 @@ fn\n-a\n+b\n@@ -10,2 +10,3 @@\n c\n+d\n e\n")
	if len(f.Hunks) != 2 {
		t.Fatalf("hunks = %d", len(f.Hunks))
	}
	if h := f.Hunks[0]; h.OldLines != 1 || h.NewLines != 1 || h.OldStart != 3 {
		t.Errorf("hunk 0 = %+v", h)
	}
	if h := f.Hunks[1]; h.NewLines != 3 || len(h.Lines) != 3 {
		t.Errorf("hunk 1 = %+v", h)
	}
	if f.Added != 2 || f.Removed != 1 {
		t.Errorf("stats = +%d -%d", f.Added, f.Removed)
	}
}

func TestParseEmptyAndGarbage(t *testing.T) {
	if files, err := Parse(nil); err != nil || len(files) != 0 {
		t.Errorf("empty input: %v %v", files, err)
	}
	_, err := Parse([]byte("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n a\n"))
	if err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Errorf("truncated hunk: err = %v", err)
	}
}

// The index line identifies both sides' content; the server hashes it into
// each file's "sig".
func TestParseKeepsIndexLine(t *testing.T) {
	files, err := Parse([]byte("diff --git a/a.txt b/a.txt\n" +
		"index 1111111111..2222222222 100644\n" +
		"--- a/a.txt\n+++ b/a.txt\n@@ -1,1 +1,1 @@\n-index 9..9\n+new\n" +
		"diff --git a/old.txt b/new.txt\nrename from old.txt\nrename to new.txt\n"))
	if err != nil || len(files) != 2 {
		t.Fatalf("files = %+v, err %v", files, err)
	}
	if files[0].Index != "1111111111..2222222222 100644" {
		t.Errorf("index = %q", files[0].Index)
	}
	if files[1].Index != "" {
		t.Errorf("pure rename index = %q", files[1].Index)
	}
}
