//go:build unix

package keysfile

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestOnlyRegularFilesAreRead(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "keys.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip(err)
	}
	done := make(chan Result, 1)
	go func() { done <- Load(fifo) }() // must not block on open
	select {
	case r := <-done:
		if r.Err == nil || !strings.Contains(r.Err.Error(), "regular") {
			t.Errorf("%+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load blocked on a FIFO")
	}
	if r := Load("/dev/zero"); r.Err == nil {
		t.Error("/dev/zero was read")
	}
	// a symlink to a regular file is followed
	real := write(t, `{"version":1,"bindings":{"add":["n"]}}`)
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if r := Load(link); r.Err != nil || !r.Config.Overridden("add") {
		t.Errorf("symlink: %+v", r)
	}
	// ... and a symlink to a FIFO is not
	flink := filepath.Join(dir, "flink.json")
	if err := os.Symlink(fifo, flink); err != nil {
		t.Fatal(err)
	}
	if r := Load(flink); r.Err == nil {
		t.Error("symlink to a FIFO was read")
	}
}
