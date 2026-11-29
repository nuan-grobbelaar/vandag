package writequeue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"vandag/tui/internal/domain"
)

func upd(id string) Entry {
	return Entry{Action: Update, RecordID: id, Data: map[string]any{"status": "done"}}
}

func ids(es []Entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, string(e.Action)+":"+e.Target())
	}
	return out
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestEnqueueListRemoveInOrder(t *testing.T) {
	q := NewMemory()
	a, _ := q.Enqueue(upd("a"))
	b, _ := q.Enqueue(Entry{Action: Create, TempID: "tmp-1", Data: map[string]any{"title": "x"}})
	_, _ = q.Enqueue(Entry{Action: Delete, RecordID: "c"})
	eq(t, ids(q.List()), []string{"update:a", "create:tmp-1", "delete:c"})
	if a.ID == "" || a.ID == b.ID || a.QueuedAt == 0 {
		t.Fatalf("ids/time not set: %+v %+v", a, b)
	}
	if h, _ := q.Head(); h.ID != a.ID {
		t.Fatalf("head = %+v", h)
	}
	if err := q.Remove(a.ID); err != nil {
		t.Fatal(err)
	}
	eq(t, ids(q.List()), []string{"create:tmp-1", "delete:c"})
	_ = q.Remove("nope") // not there: no error
	if q.Len() != 2 {
		t.Fatal(q.Len())
	}
}

func TestReplayOrderDoneRetryDrop(t *testing.T) {
	q := NewMemory()
	for _, id := range []string{"a", "b", "c", "d"} {
		_, _ = q.Enqueue(upd(id))
	}
	var seen []string
	res, err := q.Replay(context.Background(), func(_ context.Context, e Entry) Outcome {
		seen = append(seen, e.RecordID)
		switch e.RecordID {
		case "b":
			return Outcome{Verdict: Drop, Err: errors.New("404")}
		case "c":
			return Outcome{Verdict: Retry, Err: errors.New("offline")}
		}
		return Outcome{Verdict: Done}
	})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, seen, []string{"a", "b", "c"}) // oldest first; stops at the retry
	eq(t, ids(q.List()), []string{"update:c", "update:d"})
	if len(res) != 3 || res[1].Outcome.Verdict != Drop || res[2].Outcome.Verdict != Retry {
		t.Fatalf("results: %+v", res)
	}
	// next trigger: the rest goes through
	seen = nil
	_, _ = q.Replay(context.Background(), func(_ context.Context, e Entry) Outcome {
		seen = append(seen, e.RecordID)
		return Outcome{Verdict: Done}
	})
	eq(t, seen, []string{"c", "d"})
	if q.Len() != 0 {
		t.Fatal("queue should be empty")
	}
}

func TestReplayRemapsTempIDToServerID(t *testing.T) {
	q := NewMemory()
	_, _ = q.Enqueue(Entry{Action: Create, TempID: "tmp-1", Data: map[string]any{"title": "x"}})
	_, _ = q.Enqueue(upd("tmp-1"))
	_, _ = q.Enqueue(upd("other"))
	_, _ = q.Enqueue(Entry{Action: Delete, RecordID: "tmp-1"})
	var seen []string
	_, _ = q.Replay(context.Background(), func(_ context.Context, e Entry) Outcome {
		seen = append(seen, string(e.Action)+":"+e.Target())
		if e.Action == Create {
			return Outcome{Verdict: Done, NewID: "srv9"}
		}
		return Outcome{Verdict: Done}
	})
	eq(t, seen, []string{"create:tmp-1", "update:srv9", "update:other", "delete:srv9"})
}

func TestDroppedCreateTakesItsDependentsWithIt(t *testing.T) {
	q := NewMemory()
	_, _ = q.Enqueue(Entry{Action: Create, TempID: "tmp-1", Data: map[string]any{}})
	_, _ = q.Enqueue(upd("tmp-1"))
	_, _ = q.Enqueue(upd("other"))
	res, _ := q.Replay(context.Background(), func(_ context.Context, e Entry) Outcome {
		if e.Action == Create {
			return Outcome{Verdict: Drop, Err: errors.New("400")}
		}
		return Outcome{Verdict: Done}
	})
	if len(res[0].Dependents) != 1 || res[0].Dependents[0].RecordID != "tmp-1" {
		t.Fatalf("dependents: %+v", res[0].Dependents)
	}
	if q.Len() != 0 || len(res) != 2 { // create dropped (with update), then "other" done
		t.Fatalf("left %v, results %d", ids(q.List()), len(res))
	}
}

func TestPersistsAcrossInstancesAndKeepsAllFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "q.json")
	q, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	prior := domain.Task{ID: "p1", Title: "Gone"}
	_, _ = q.Enqueue(Entry{Action: Update, RecordID: "s1", Data: map[string]any{"status": "done", "done_at": nil},
		Intent: &Intent{Kind: IntentToggle, Member: "m1", Done: true, At: "2025-11-26T10:00:00.000Z"},
		Undo:   map[string]any{"status": "open"}})
	_, _ = q.Enqueue(Entry{Action: Delete, RecordID: "p1", Prior: &prior})
	q2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	es := q2.List()
	if len(es) != 2 || es[0].Intent == nil || es[0].Intent.Member != "m1" || es[0].Undo["status"] != "open" ||
		es[0].Data["status"] != "done" || es[1].Prior == nil || es[1].Prior.Title != "Gone" {
		t.Fatalf("round trip lost data: %+v", es)
	}
	if _, ok := es[0].Data["done_at"]; !ok {
		t.Fatal("a null field must survive (done_at: null clears it)")
	}
}

func TestFileModesAndSymlink(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "vandag")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sub, "q.json")
	q, _ := Open(path)
	if _, err := q.Enqueue(upd("a")); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", st.Mode().Perm())
	}
	if st, _ := os.Stat(sub); st.Mode().Perm() != 0o755 {
		t.Fatalf("a directory we did not create must not be chmod-ed, got %v", st.Mode().Perm())
	}
	// no temp files left behind (the two lock files stay, empty)
	ents, _ := os.ReadDir(sub)
	if len(ents) != 2 {
		t.Fatalf("leftover files: %v", ents)
	}
	for _, e := range ents {
		if e.Name() != "q.json" && e.Name() != "q.json.lock" {
			t.Fatalf("unexpected file %s", e.Name())
		}
	}
	// a directory we do create is 0700
	fresh := filepath.Join(dir, "a", "b")
	qf, _ := Open(filepath.Join(fresh, "q.json"))
	_, _ = qf.Enqueue(upd("a"))
	if st, _ := os.Stat(fresh); st.Mode().Perm() != 0o700 {
		t.Fatalf("new dir mode %v", st.Mode().Perm())
	}
	// a symlinked queue file is written through
	real := filepath.Join(dir, "real.json")
	link := filepath.Join(dir, "link.json")
	if err := os.WriteFile(real, []byte(`{"version":1,"entries":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks")
	}
	ql, _ := Open(link)
	_, _ = ql.Enqueue(upd("z"))
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the symlink must survive")
	}
	if st, err := os.Stat(real); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("real file: %v %v", st, err)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o755 && st.Mode().Perm() != 0o700 {
		t.Fatalf("dir %v", st.Mode().Perm())
	}
}

func asideFiles(path string) []string {
	m, _ := filepath.Glob(path + ".corrupt-*")
	return m
}

func TestCorruptFileIsSetAsideAndQueueStartsEmpty(t *testing.T) {
	for name, content := range map[string]string{"garbage": "{not json", "wrong version": `{"version":99,"entries":[{"id":"x"}]}`} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "q.json")
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil { // a loose mode must not leak into the copy
				t.Fatal(err)
			}
			q, err := Open(path)
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("err = %v, want ErrCorrupt", err)
			}
			if q.Len() != 0 {
				t.Fatal("must start empty")
			}
			aside := asideFiles(path)
			if len(aside) != 1 {
				t.Fatalf("aside: %v", aside)
			}
			if b, err := os.ReadFile(aside[0]); err != nil || string(b) != content {
				t.Fatalf("the bad file must be kept: %v", err)
			}
			if st, _ := os.Stat(aside[0]); st.Mode().Perm() != 0o600 {
				t.Fatalf("aside file mode %v", st.Mode().Perm())
			}
			if _, err := os.Stat(path); err == nil {
				t.Fatal("the original must be gone")
			}
			if _, err := q.Enqueue(upd("a")); err != nil {
				t.Fatal(err)
			}
			q2, err := Open(path)
			if err != nil || q2.Len() != 1 {
				t.Fatalf("reopen: %v len %d", err, q2.Len())
			}
		})
	}
}

func TestSetAsideNeverOverwritesAndKeepsThree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	var contents []string
	for i := 0; i < 5; i++ {
		c := fmt.Sprintf("{bad %d", i)
		contents = append(contents, c)
		if err := os.WriteFile(path, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); !errors.Is(err, ErrCorrupt) {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	aside := asideFiles(path)
	if len(aside) != 3 {
		t.Fatalf("kept %d, want 3: %v", len(aside), aside)
	}
	sort.Strings(aside)
	for i, f := range aside { // the newest three, each with its own content
		b, _ := os.ReadFile(f)
		if string(b) != contents[2+i] {
			t.Fatalf("%s holds %q, want %q", f, b, contents[2+i])
		}
	}
}

func TestMidSessionCorruptionKeepsTheEntriesAndTellsOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	q, _ := Open(path)
	_, _ = q.Enqueue(upd("a"))
	_, _ = q.Enqueue(upd("b"))
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ids(q.List()); fmt.Sprint(got) != "[update:a update:b]" {
		t.Fatalf("a failed reload wiped the queue: %v", got)
	}
	if err := q.TakeError(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("TakeError = %v", err)
	}
	_ = q.List()
	if err := q.TakeError(); err != nil {
		t.Fatalf("must be told once, got %v", err)
	}
	if len(asideFiles(path)) != 0 {
		t.Fatal("mid-session the file is not moved aside")
	}
	if b, _ := os.ReadFile(path); string(b) != "{broken" {
		t.Fatal("List must not touch the file")
	}
	// the next change writes what we know back
	if _, err := q.Enqueue(upd("c")); err != nil && !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	q2, err := Open(path)
	if err != nil || fmt.Sprint(ids(q2.List())) != "[update:a update:b update:c]" {
		t.Fatalf("after repair: %v %v", err, ids(q2.List()))
	}
	// a vanished file is not "empty" either
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if q.Len() != 3 {
		t.Fatalf("a deleted file emptied the queue: %d", q.Len())
	}
}

func TestCancelRemovesACreateAndItsDependents(t *testing.T) {
	q := NewMemory()
	_, _ = q.Enqueue(Entry{Action: Create, TempID: "n1", Data: map[string]any{}})
	_, _ = q.Enqueue(upd("n1"))
	_, _ = q.Enqueue(upd("other"))
	_, _ = q.Enqueue(Entry{Action: Delete, RecordID: "n1"})
	rm, err := q.Cancel("n1")
	if err != nil || len(rm) != 3 {
		t.Fatalf("removed %d %v", len(rm), err)
	}
	eq(t, ids(q.List()), []string{"update:other"})
}

func TestSaveFailureStopsReplayAndKeepsTheEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	q, _ := Open(path)
	_, _ = q.Enqueue(upd("a"))
	_, _ = q.Enqueue(upd("b"))
	q.SaveHook = func() error { return errors.New("disk full") }
	sent := 0
	res, err := q.Replay(context.Background(), func(context.Context, Entry) Outcome { sent++; return Outcome{Verdict: Done} })
	if err == nil || sent != 1 || len(res) != 1 {
		t.Fatalf("err=%v sent=%d results=%d: the drain must stop when a Done cannot be saved", err, sent, len(res))
	}
	if q.Len() != 2 {
		t.Fatalf("entries: %d", q.Len())
	}
	q.SaveHook = nil
	_, _ = q.Replay(context.Background(), func(context.Context, Entry) Outcome { sent++; return Outcome{Verdict: Done} })
	if q.Len() != 0 || sent != 3 {
		t.Fatalf("len %d sent %d", q.Len(), sent)
	}
}

func TestMemoryQueueWritesNothing(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	q := NewMemory()
	_, _ = q.Enqueue(upd("a"))
	var files int
	_ = filepath.Walk(dir, func(string, os.FileInfo, error) error { files++; return nil })
	if files != 1 { // the root itself
		t.Fatalf("a memory queue touched the disk (%d entries)", files)
	}
}

func TestFileNameSeparatesServerAndUser(t *testing.T) {
	a, b, c := FileName("https://x", "u1"), FileName("https://x", "u2"), FileName("https://y", "u1")
	if a == b || a == c || b == c || FileName("https://x", "u1") != a {
		t.Fatal("file names must differ per server and user and be stable")
	}
	for _, n := range []string{a, b, c} {
		if filepath.Base(n) != n {
			t.Fatalf("not a bare file name: %s", n)
		}
	}
}

func TestConcurrentEnqueueKeepsEverything(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	q, _ := Open(path)
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := q.Enqueue(upd(fmt.Sprint("t", i))); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if q.Len() != 40 {
		t.Fatalf("len = %d", q.Len())
	}
	q2, _ := Open(path)
	if q2.Len() != 40 {
		t.Fatalf("persisted %d", q2.Len())
	}
}

func TestOnlyOneReplayAtATime(t *testing.T) {
	q := NewMemory()
	_, _ = q.Enqueue(upd("a"))
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(done)
		_, _ = q.Replay(context.Background(), func(context.Context, Entry) Outcome {
			once.Do(func() { close(started); <-release })
			return Outcome{Verdict: Done}
		})
	}()
	<-started
	if _, err := q.Replay(context.Background(), func(context.Context, Entry) Outcome {
		t.Error("the second replay must not send anything")
		return Outcome{Verdict: Done}
	}); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
	// Enqueue does not wait for the network
	if _, err := q.Enqueue(upd("b")); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	if q.Len() != 0 { // "b", queued mid-replay, was replayed too
		t.Fatalf("left: %v", ids(q.List()))
	}
}

func TestReplayStopsWhenContextEnds(t *testing.T) {
	q := NewMemory()
	_, _ = q.Enqueue(upd("a"))
	_, _ = q.Enqueue(upd("b"))
	ctx, cancel := context.WithCancel(context.Background())
	res, err := q.Replay(ctx, func(context.Context, Entry) Outcome {
		cancel()
		return Outcome{Verdict: Done}
	})
	if !errors.Is(err, context.Canceled) || len(res) != 1 || q.Len() != 1 {
		t.Fatalf("err=%v results=%d left=%d", err, len(res), q.Len())
	}
}

// Two handles on one file (what two processes are, to the lock): 300
// enqueues each at the same time, all 600 must survive.
func TestTwoHandlesEnqueueConcurrentlyWithoutLosingEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	a, _ := Open(path)
	b, _ := Open(path)
	var wg sync.WaitGroup
	for h, q := range []*Queue{a, b} {
		wg.Add(1)
		go func(h int, q *Queue) {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				if _, err := q.Enqueue(upd(fmt.Sprintf("h%d-%d", h, i))); err != nil {
					t.Error(err)
					return
				}
			}
		}(h, q)
	}
	wg.Wait()
	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	es := c.List()
	if len(es) != 600 {
		t.Fatalf("%d of 600 entries survived", len(es))
	}
	seen := map[string]bool{}
	last := map[string]int{"0": -1, "1": -1}
	for _, e := range es {
		seen[e.RecordID] = true
		var h, i int
		fmt.Sscanf(e.RecordID, "h%d-%d", &h, &i)
		k := fmt.Sprint(h)
		if i != last[k]+1 {
			t.Fatalf("handle %s's entries are out of order at %s", k, e.RecordID)
		}
		last[k] = i
	}
	if len(seen) != 600 {
		t.Fatal("duplicates")
	}
}

func TestReplayIsExclusiveAcrossHandles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	a, _ := Open(path)
	b, _ := Open(path)
	_, _ = a.Enqueue(upd("x"))
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(done)
		_, _ = a.Replay(context.Background(), func(context.Context, Entry) Outcome {
			once.Do(func() { close(started); <-release })
			return Outcome{Verdict: Done}
		})
	}()
	<-started
	if _, err := b.Replay(context.Background(), func(context.Context, Entry) Outcome {
		t.Error("another handle replayed the same entry")
		return Outcome{Verdict: Done}
	}); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
	if _, err := b.Enqueue(upd("y")); err != nil { // and the file lock is not held meanwhile
		t.Fatal(err)
	}
	close(release)
	<-done
}

func TestQueuedAtUsesClock(t *testing.T) {
	q := NewMemory()
	q.Now = func() time.Time { return time.UnixMilli(1234) }
	e, _ := q.Enqueue(upd("a"))
	if e.QueuedAt != 1234 {
		t.Fatal(e.QueuedAt)
	}
}

func TestSymlinkTargetDirectoryIsNeverChmoded(t *testing.T) {
	root := t.TempDir()
	other := filepath.Join(root, "dotfiles")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(other, 0o755)
	real := filepath.Join(other, "q.json")
	if err := os.WriteFile(real, []byte(`{"version":1,"entries":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(root, "cfg")
	_ = os.Mkdir(cfg, 0o700)
	link := filepath.Join(cfg, "q.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks")
	}
	q, _ := Open(link)
	if _, err := q.Enqueue(upd("a")); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(other); st.Mode().Perm() != 0o755 {
		t.Fatalf("the target's directory was chmod-ed to %v", st.Mode().Perm())
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("link replaced")
	}
	if st, _ := os.Stat(real); st.Mode().Perm() != 0o600 {
		t.Fatalf("written file mode %v", st.Mode().Perm())
	}
	// the lock files live next to the link, not in the target's directory
	if _, err := os.Stat(real + ".lock"); err == nil {
		t.Fatal("lock file created in the target's directory")
	}
}

func TestCancelRefusesACreateThatMayBeOnTheServer(t *testing.T) {
	q := NewMemory()
	_, _ = q.Enqueue(Entry{Action: Create, TempID: "n1", MaybeSent: true, Data: map[string]any{}})
	_, _ = q.Enqueue(upd("n1"))
	rm, err := q.Cancel("n1")
	if !errors.Is(err, ErrMaybeSent) || len(rm) != 0 || q.Len() != 2 {
		t.Fatalf("removed %d err %v len %d", len(rm), err, q.Len())
	}
}

func TestReplayMarksACreateBeforeSendingIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	q, _ := Open(path)
	_, _ = q.Enqueue(Entry{Action: Create, TempID: "n1", Data: map[string]any{}})
	_, _ = q.Replay(context.Background(), func(_ context.Context, e Entry) Outcome {
		// what a crash right here would leave on disk
		q2, _ := Open(path)
		if es := q2.List(); len(es) != 1 || !es[0].MaybeSent {
			t.Errorf("not marked before the send: %+v", es)
		}
		return Outcome{Verdict: Retry, Err: errors.New("x")}
	})
	if _, err := q.Cancel("n1"); !errors.Is(err, ErrMaybeSent) {
		t.Fatalf("a create that was attempted must not be cancellable: %v", err)
	}
}

func TestPeekHasNoSideEffects(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "a", "b", "queue.json")
	if n := Peek(missing); n != 0 {
		t.Errorf("missing: %d", n)
	}
	if _, err := os.Stat(filepath.Join(dir, "a")); !os.IsNotExist(err) {
		t.Error("Peek created a directory")
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := Peek(bad); n != 0 {
		t.Errorf("corrupt: %d", n)
	}
	if b, _ := os.ReadFile(bad); string(b) != "{nope" {
		t.Error("corrupt file changed")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("files appeared: %v", ents)
	}
	good := filepath.Join(dir, "good.json")
	q, err := Open(good)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = q.Enqueue(Entry{Action: Delete, RecordID: "x"})
	_, _ = q.Enqueue(Entry{Action: Delete, RecordID: "y"})
	before, _ := os.ReadDir(dir)
	if n := Peek(good); n != 2 || len(PeekEntries(good)) != 2 || PeekEntries(good)[0].RecordID != "x" {
		t.Errorf("good: %d", n)
	}
	if after, _ := os.ReadDir(dir); len(after) != len(before) {
		t.Error("Peek left files")
	}
	if Peek("") != 0 {
		t.Error("empty path")
	}
}

func TestDiscardRemovesTheQueueFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vandag", "queue.json")
	if n, err := Discard(path, false); n != 0 || err != nil { // nothing there
		t.Fatal(n, err)
	}
	if _, err := Discard("", true); err != nil {
		t.Fatal(err)
	}
	q, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := Discard(path, false); n != 0 || err != nil { // an empty queue goes quietly
		t.Fatal(n, err)
	}
	q, _ = Open(path)
	if _, err := q.Enqueue(upd("a")); err != nil {
		t.Fatal(err)
	}
	if n, err := Discard(path, false); n != 1 || !errors.Is(err, ErrNotEmpty) {
		t.Fatalf("without force: %d %v", n, err)
	}
	if Peek(path) != 1 {
		t.Fatal("a refused Discard deleted the queue")
	}
	if n, err := Discard(path, true); n != 1 || err != nil {
		t.Fatalf("force: %d %v", n, err)
	}
	for _, p := range []string{path, path + ".lock"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s left behind: %v", p, err)
		}
	}
}

// A queue file that cannot be read is not "empty": Discard keeps it unless forced.
func TestDiscardKeepsAnUnreadableQueueUnlessForced(t *testing.T) {
	for name, body := range map[string]string{
		"corrupt":       "{nope",
		"newer version": `{"version":99,"entries":[{"action":"delete","record_id":"x"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "queue.json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Discard(path, false); !errors.Is(err, ErrUnreadable) {
				t.Fatalf("err = %v", err)
			}
			if got, _ := os.ReadFile(path); string(got) != body {
				t.Fatal("the unreadable file was changed")
			}
			if _, err := Discard(path, true); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("force did not delete it")
			}
		})
	}
	// and a file that cannot be read at all (a directory in its place)
	dir := filepath.Join(t.TempDir(), "queue.json")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Discard(dir, false); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("directory: %v", err)
	}
}

// The check and the delete are one step under the file lock: entries another
// process writes while Discard waits for the lock are seen, not deleted.
func TestDiscardChecksUnderTheLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.json")
	if q, err := Open(path); err != nil { // an empty queue file
		t.Fatal(err)
	} else if _, err := q.Enqueue(upd("a")); err != nil {
		t.Fatal(err)
	} else if err := q.Remove(q.List()[0].ID); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockFile(path+".lock", true) // another process, mid-write
	if err != nil {
		t.Fatal(err)
	}
	type res struct {
		n   int
		err error
	}
	done := make(chan res, 1)
	go func() { n, err := Discard(path, false); done <- res{n, err} }()
	select {
	case r := <-done:
		t.Fatalf("Discard did not wait for the lock: %+v", r)
	case <-time.After(150 * time.Millisecond):
	}
	body := `{"version":1,"entries":[{"id":"e1","action":"delete","record_id":"x"}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	unlock()
	if r := <-done; r.n != 1 || !errors.Is(r.err, ErrNotEmpty) {
		t.Fatalf("%+v", r)
	}
	if Peek(path) != 1 {
		t.Fatal("the entry queued while Discard waited was deleted")
	}
}

// After Close nothing can write the file again, so a Discard that follows it
// stays done: the in-memory entries cannot come back through a later change.
func TestClosedQueueNeverRecreatesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.json")
	q, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := q.Enqueue(upd("a"))
	q.Close()
	if _, err := Discard(path, true); err != nil {
		t.Fatal(err)
	}
	if err := q.Remove(e.ID); !errors.Is(err, ErrClosed) {
		t.Fatalf("Remove after Close: %v", err)
	}
	if _, err := q.Enqueue(upd("b")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Enqueue after Close: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the queue file came back: %v", err)
	}
}

func TestCloseWaitsForARunningReplay(t *testing.T) {
	q, err := Open(filepath.Join(t.TempDir(), "queue.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = q.Enqueue(upd("a"))
	inFlight, release := make(chan struct{}), make(chan struct{})
	replayed := make(chan struct{})
	go func() {
		defer close(replayed)
		_, _ = q.Replay(context.Background(), func(context.Context, Entry) Outcome {
			close(inFlight)
			<-release
			return Outcome{Verdict: Done}
		})
	}()
	<-inFlight
	closed := make(chan struct{})
	go func() { q.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close returned while a replay was in flight")
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	<-closed
	<-replayed
}
