//go:build !unix

package writequeue

// lockFile is a no-op where there is no flock (Windows): the queue is then
// only safe within one process, and two vandag-tui processes on the same
// user and server can overwrite each other's entries or replay the same one
// (a create is idempotent, so it is not duplicated; an update is re-sent).
func lockFile(path string, wait bool) (unlock func(), err error) {
	return func() {}, nil
}
