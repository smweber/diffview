package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContentIsASkill(t *testing.T) {
	s := string(Content)
	front, _, ok := strings.Cut(strings.TrimPrefix(s, "---\n"), "\n---\n")
	if !strings.HasPrefix(s, "---\n") || !ok {
		t.Fatal("SKILL.md has no YAML frontmatter")
	}
	fields := map[string]string{}
	for _, line := range strings.Split(front, "\n") {
		k, v, _ := strings.Cut(line, ": ")
		fields[k] = v
	}
	if fields["name"] != Name {
		t.Errorf("name = %q, want %q", fields["name"], Name)
	}
	// The Agent Skills limits: what loaders reject or cut.
	if d := fields["description"]; d == "" || len(d) > 1024 {
		t.Errorf("description is %d bytes; want 1..1024", len(d))
	}
	for _, want := range []string{"diffview --wait", "run_in_background", "stderr", "Exit 130", "Outdated comments"} {
		if !strings.Contains(s, want) {
			t.Errorf("SKILL.md does not mention %q", want)
		}
	}
}

func TestInstall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills") // does not exist yet
	path, res, err := Install(dir)
	if err != nil || res != Created || path != filepath.Join(dir, "diffview", "SKILL.md") {
		t.Fatalf("first install: %s %v %v", path, res, err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(Content) {
		t.Error("installed file differs from the embedded one")
	}
	if _, res, err := Install(dir); err != nil || res != Unchanged {
		t.Errorf("second install: %v %v", res, err)
	}
	os.WriteFile(path, []byte("old version"), 0o644)
	if _, res, err := Install(dir); err != nil || res != Updated {
		t.Errorf("over an old copy: %v %v", res, err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(Content) {
		t.Error("old copy not replaced")
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("left behind: %v", entries)
	}
	if _, _, err := Install(""); err == nil {
		t.Error("empty dir accepted")
	}
}
