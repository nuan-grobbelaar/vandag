package cache

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vandag/tui/internal/domain"
)

func snap() Snapshot {
	return Snapshot{
		Members:   []domain.Member{{ID: "m1", Name: "Alex"}},
		Tasks:     []domain.Task{{ID: "t1", Title: "Test", Assignee: []string{"m1"}, Status: domain.StatusOpen, CompletedBy: []domain.Completion{{Member: "m1", DoneAt: "x"}}}},
		Household: domain.Household{ID: "h1", Timezone: "Europe/Amsterdam"},
		Me:        "m1",
	}
}

func TestRoundTrip(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "d", "c.json"))
	if _, err := s.Load(); !errors.Is(err, ErrNone) {
		t.Fatalf("empty: %v", err)
	}
	if err := s.Save(snap()); err != nil {
		t.Fatal(err)
	}
	got, err := New(s.Path).Load() // a fresh instance: it is on disk
	if err != nil {
		t.Fatal(err)
	}
	if got.Me != "m1" || got.Household.Timezone != "Europe/Amsterdam" || len(got.Members) != 1 ||
		len(got.Tasks) != 1 || got.Tasks[0].CompletedBy[0].Member != "m1" || got.SavedAt.IsZero() {
		t.Fatalf("round trip: %+v", got)
	}
}

func TestExpiredCacheIsNotUsed(t *testing.T) {
	now := time.Date(2025, 11, 26, 10, 0, 0, 0, time.UTC)
	s := New(filepath.Join(t.TempDir(), "c.json"))
	s.Now = func() time.Time { return now }
	if err := s.Save(snap()); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return now.Add(MaxAge - time.Hour) }
	if _, err := s.Load(); err != nil {
		t.Fatalf("still fresh: %v", err)
	}
	s.Now = func() time.Time { return now.Add(MaxAge + time.Hour) }
	if _, err := s.Load(); !errors.Is(err, ErrExpired) {
		t.Fatalf("err = %v, want ErrExpired", err)
	}
}

func TestCorruptCacheIsNotUsed(t *testing.T) {
	for name, content := range map[string]string{
		"garbage":       "{nope",
		"empty":         "",
		"wrong version": `{"version":7,"savedAt":"2025-11-26T10:00:00Z","members":[{"id":"m"}]}`,
		"no timestamp":  `{"version":1,"members":[{"id":"m"}]}`,
	} {
		p := filepath.Join(t.TempDir(), "c.json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(p).Load(); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: err = %v, want ErrCorrupt", name, err)
		}
	}
	// and a good save replaces a corrupt file
	p := filepath.Join(t.TempDir(), "c.json")
	_ = os.WriteFile(p, []byte("{nope"), 0o600)
	s := New(p)
	if err := s.Save(snap()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err != nil {
		t.Fatal(err)
	}
}

func TestFileModesAndNoLeftovers(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "vandag-tui")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s := New(filepath.Join(dir, "c.json"))
	_ = s.Save(snap())
	_ = s.Save(snap())
	if st, _ := os.Stat(s.Path); st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", st.Mode().Perm())
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o755 {
		t.Fatalf("an existing dir must not be chmod-ed, got %v", st.Mode().Perm())
	}
	fresh := filepath.Join(root, "x", "y")
	_ = New(filepath.Join(fresh, "c.json")).Save(snap())
	if st, _ := os.Stat(fresh); st.Mode().Perm() != 0o700 {
		t.Fatalf("new dir mode %v", st.Mode().Perm())
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("leftovers: %v", ents)
	}
}

func TestSeparatePerServerAndUser(t *testing.T) {
	a, b, c := FileName("https://x", "u1"), FileName("https://x", "u2"), FileName("https://y", "u1")
	if a == b || a == c || b == c {
		t.Fatal("must differ")
	}
	dir := t.TempDir()
	sa, sb := New(filepath.Join(dir, a)), New(filepath.Join(dir, b))
	_ = sa.Save(snap())
	if _, err := sb.Load(); !errors.Is(err, ErrNone) {
		t.Fatalf("another user's cache must not be visible: %v", err)
	}
}

func TestSymlinkedCacheKeepsItsLinkAndTargetDirectory(t *testing.T) {
	root := t.TempDir()
	other := filepath.Join(root, "dotfiles")
	_ = os.Mkdir(other, 0o755)
	_ = os.Chmod(other, 0o755)
	real := filepath.Join(other, "c.json")
	_ = os.WriteFile(real, []byte("{}"), 0o644)
	link := filepath.Join(root, "c.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks")
	}
	s := New(link)
	if err := s.Save(snap()); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(other); st.Mode().Perm() != 0o755 {
		t.Fatalf("target dir chmod-ed to %v", st.Mode().Perm())
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("link replaced")
	}
	if _, err := s.Load(); err != nil {
		t.Fatal(err)
	}
}

func TestClosedStoreNeverWritesTheFileAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c", "cache.json")
	s := New(path)
	s.Close()
	if err := s.Save(Snapshot{Me: "m1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a closed store wrote its file: %v", err)
	}
}
