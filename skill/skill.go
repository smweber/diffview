// Package skill holds the agent skill that teaches coding agents to hand
// their changes to diffview for review (SKILL.md, in the Agent Skills
// format). It is embedded in the binary, so every build can install the
// skill that matches it: `diffview --install-skill`.
package skill

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"
)

// Name is the skill's directory name and its frontmatter name.
const Name = "diffview"

//go:embed SKILL.md
var Content []byte

// DefaultDir is where Claude Code looks for a user's skills.
func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "skills"), nil
}

// Result says what Install did.
type Result int

const (
	Created Result = iota
	Updated
	Unchanged
)

// Install writes SKILL.md into <dir>/diffview/, creating the directories.
// An existing copy is replaced: the skill belongs to diffview, and the one
// matching this binary is the right one.
func Install(dir string) (path string, res Result, err error) {
	if dir == "" {
		return "", 0, errors.New("no skills directory")
	}
	path = filepath.Join(dir, Name, "SKILL.md")
	old, err := os.ReadFile(path)
	switch {
	case err == nil && string(old) == string(Content):
		return path, Unchanged, nil
	case err == nil:
		res = Updated
	case errors.Is(err, os.ErrNotExist):
		res = Created
	default:
		return path, 0, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, 0, err
	}
	// Written beside and renamed, so a reader never sees half a file.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".SKILL.md.*")
	if err != nil {
		return path, 0, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(Content); err != nil {
		tmp.Close()
		return path, 0, err
	}
	if err := tmp.Close(); err != nil {
		return path, 0, err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return path, 0, err
	}
	return path, res, os.Rename(tmp.Name(), path)
}
