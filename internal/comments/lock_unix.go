//go:build unix

package comments

import (
	"os"
	"path/filepath"
	"syscall"
)

// lockDir takes an exclusive advisory lock on <dir>/lock, waiting for
// another diffview process that holds it, and returns the function that
// releases it. The lock is what makes a read-modify-write of comments.json
// safe when two diffviews serve the same workspace (one left running in the
// background, one started with --wait). If the lock cannot be taken the
// write goes ahead unlocked, as it would on a platform without flock: the
// atomic rename still keeps the file whole.
func lockDir(dir string) (unlock func()) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return func() {}
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return func() {}
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return func() {}
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}
}
