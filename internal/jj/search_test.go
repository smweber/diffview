package jj

import (
	"bufio"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/smweber/diffview/internal/jjtest"
)

func TestParseHit(t *testing.T) {
	cases := []struct {
		in   string
		want SearchHit
		ok   bool
	}{
		{"a.go:3:func x() {", SearchHit{"a.go", 3, "func x() {"}, true},
		{"dir/sp ace.txt:12:", SearchHit{"dir/sp ace.txt", 12, ""}, true},
		{"we:ird name.txt:2:a:5:b", SearchHit{"we:ird name.txt", 2, "a:5:b"}, true},
		{"a.go:x:3:text", SearchHit{"a.go:x", 3, "text"}, true},
		{"a.go:0:text", SearchHit{}, false},
		{"no colon at all", SearchHit{}, false},
		{":3:text", SearchHit{}, false},
		{"a.go:3", SearchHit{}, false},
		{"", SearchHit{}, false},
	}
	for _, c := range cases {
		got, ok := parseHit([]byte(c.in))
		if ok != c.ok || got != c.want {
			t.Errorf("parseHit(%q) = %+v, %v; want %+v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestReadLineKeepsABoundedPrefix(t *testing.T) {
	long := strings.Repeat("x", 200_000)
	br := bufio.NewReaderSize(strings.NewReader("short\n"+long+"\nlast"), 16)
	for i, want := range []struct {
		line string
		n    int
	}{{"short", 6}, {long[:100], len(long) + 1}, {"last", 4}} {
		line, n, _ := readLine(br, 100)
		if string(line) != want.line || n != want.n {
			t.Errorf("line %d: got %d bytes (consumed %d), want %d (%d)", i, len(line), n, len(want.line), want.n)
		}
	}
}

func TestReadHitsStopsAtLimits(t *testing.T) {
	in := strings.Repeat("f.go:1:hit\n", 50)
	hits, truncated, err := readHits(strings.NewReader(in), SearchLimits{Hits: 10})
	if err != nil || !truncated || len(hits) != 10 {
		t.Errorf("hit cap: %d hits, truncated %v, err %v", len(hits), truncated, err)
	}
	hits, truncated, _ = readHits(strings.NewReader(in), SearchLimits{Bytes: 25})
	if !truncated || len(hits) != 3 {
		t.Errorf("byte cap: %d hits, truncated %v", len(hits), truncated)
	}
	hits, truncated, _ = readHits(strings.NewReader(in), SearchLimits{Hits: 100})
	if truncated || len(hits) != 50 {
		t.Errorf("no cap reached: %d hits, truncated %v", len(hits), truncated)
	}
}

func TestSearchARevision(t *testing.T) {
	repo := newRepo(t)
	root := repo.Root
	jjtest.Write(t, filepath.Join(root, "lib", "util.go"), "package lib\n\nfunc münze(n int) int { return n }\n\nvar total = münze(2) // münzen\n")
	jjtest.Write(t, filepath.Join(root, "we:ird name.txt"), "calls münze twice: münze\n")
	jjtest.Write(t, filepath.Join(root, "blob.bin"), "münze\x00münze\n")
	jjIn(t, root, "commit", "-m", "third")
	// A later edit, not snapshotted: a search of the commit must not see it.
	jjtest.Write(t, filepath.Join(root, "lib", "util.go"), "package lib\n\n// münze is gone\n")

	hits, truncated, err := repo.Search(ctx, "@-", `\bmünze\b`, DefaultSearchLimits)
	if err != nil || truncated {
		t.Fatalf("Search: %v (truncated %v)", err, truncated)
	}
	want := []SearchHit{
		{"lib/util.go", 3, "func münze(n int) int { return n }"},
		{"lib/util.go", 5, "var total = münze(2) // münzen"},
		{"we:ird name.txt", 1, "calls münze twice: münze"},
	}
	if !reflect.DeepEqual(hits, want) {
		t.Errorf("hits = %+v\nwant %+v", hits, want)
	}

	// The revision before has none of it; no match is not an error.
	hits, _, err = repo.Search(ctx, "@--", `\bmünze\b`, DefaultSearchLimits)
	if err != nil || len(hits) != 0 {
		t.Errorf("older revision: %v, %v", hits, err)
	}

	// Caps stop jj early and say so.
	hits, truncated, err = repo.Search(ctx, "@-", `\bmünze\b`, SearchLimits{Hits: 1, Timeout: 10 * time.Second})
	if err != nil || !truncated || len(hits) != 1 {
		t.Errorf("capped: %v, truncated %v, err %v", hits, truncated, err)
	}

	// Errors are jj's: a revision that does not exist, a bad pattern.
	if _, _, err := repo.Search(ctx, "kkkkkkkkkkkk", "x", DefaultSearchLimits); err == nil {
		t.Error("no error for a missing revision")
	}
	if _, _, err := repo.Search(ctx, "@-", "(", DefaultSearchLimits); err == nil {
		t.Error("no error for a bad pattern")
	}
}
