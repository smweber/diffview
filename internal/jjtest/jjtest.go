// Package jjtest builds a small throwaway jj repo for tests.
package jjtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// NewRepo creates a jj repo in a temp dir and returns its root. It skips the
// test when jj is not installed. History, oldest first:
//
//	first:  a.txt, sub/b.txt, "sp ace.txt", bin.dat
//	second: edits a.txt, adds c.go, changes bin.dat   (bookmark "mark")
//	@:      edits sub/b.txt — written to disk but not yet snapshotted
func NewRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("jj"); err != nil {
		t.Skip("jj not installed")
	}
	dir := t.TempDir()
	// Keep the user's jj config out of the test.
	cfg := filepath.Join(t.TempDir(), "config.toml")
	Write(t, cfg, "[user]\nname = \"Test User\"\nemail = \"test@example.com\"\n")
	t.Setenv("JJ_CONFIG", cfg)

	jj := func(args ...string) {
		t.Helper()
		cmd := exec.Command("jj", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("jj %v: %v\n%s", args, err, out)
		}
	}
	jj("git", "init", ".")
	Write(t, filepath.Join(dir, "a.txt"), "one\ntwo\nthree\n")
	Write(t, filepath.Join(dir, "sub", "b.txt"), "b\n")
	Write(t, filepath.Join(dir, "sp ace.txt"), "space\n")
	Write(t, filepath.Join(dir, "bin.dat"), "\x00\x01\x02")
	jj("commit", "-m", "first\n\nbody text")
	Write(t, filepath.Join(dir, "a.txt"), "one\n2\nthree\n")
	Write(t, filepath.Join(dir, "c.go"), "package c\n")
	Write(t, filepath.Join(dir, "bin.dat"), "\x00\x05")
	jj("bookmark", "create", "mark", "-r", "@")
	jj("commit", "-m", "second")
	Write(t, filepath.Join(dir, "sub", "b.txt"), "b changed\n")
	return dir
}

func Write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
