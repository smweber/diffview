//go:build !unix

package comments

// lockDir is a no-op where there is no flock: one process is still safe
// (the store's mutex), two can lose each other's latest write.
func lockDir(dir string) (unlock func()) { return func() {} }
