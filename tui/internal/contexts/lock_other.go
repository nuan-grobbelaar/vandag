//go:build !unix

package contexts

// lockFile is a no-op where there is no flock (Windows): updates are then only
// safe within one process, as for the write queue.
func lockFile(path string) (unlock func(), err error) { return func() {}, nil }
