//go:build !unix

package localstore

// lockFile is a no-op where there is no flock (Windows): writes are then only
// safe within one process, as for the write queue.
func lockFile(path string) (unlock func(), err error) { return func() {}, nil }
