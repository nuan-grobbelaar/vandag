//go:build unix

package localstore

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestHelperWriter is the child of TestConcurrentProcessesLoseNothing: it is
// only a writer when the parent set the environment.
func TestHelperWriter(t *testing.T) {
	path := os.Getenv("LOCALSTORE_HELPER_PATH")
	if path == "" {
		t.Skip("child process only")
	}
	prefix := os.Getenv("LOCALSTORE_HELPER_PREFIX")
	s, err := Open(Options{Path: path, Context: "work", Timezone: "UTC", NewID: idSeqWith(prefix)})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 15; i++ {
		if _, err := s.CreateTask(bg, map[string]any{"title": fmt.Sprint(prefix, i)}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConcurrentProcessesLoseNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "work.json")
	var cmds []*exec.Cmd
	for _, prefix := range []string{"pa", "pb", "pc"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperWriter$")
		cmd.Env = append(os.Environ(), "LOCALSTORE_HELPER_PATH="+path, "LOCALSTORE_HELPER_PREFIX="+prefix)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
	}
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(Options{Path: path, Context: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if ts, err := s.ListTasks(bg); err != nil || len(ts) != 45 {
		t.Fatalf("%d tasks (want 45), err %v", len(ts), err)
	}
}
