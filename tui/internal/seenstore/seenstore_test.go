package seenstore

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRoundTripPerServerAndUser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cfg", "vandag", "seen.json")
	a := New(path, "https://a.example", "u1")
	if ms, err := a.LastSeen(); ms != 0 || err != nil {
		t.Fatalf("missing file: %d, %v", ms, err)
	}
	if err := a.SetLastSeen(111); err != nil {
		t.Fatal(err)
	}
	b := New(path, "https://b.example", "u1")
	c := New(path, "https://a.example", "u2")
	for _, s := range []*Scope{b, c} {
		if ms, _ := s.LastSeen(); ms != 0 {
			t.Errorf("%+v sees another scope's time: %d", s, ms)
		}
	}
	if err := b.SetLastSeen(222); err != nil {
		t.Fatal(err)
	}
	if err := a.SetLastSeen(333); err != nil { // overwrite, keeping b's
		t.Fatal(err)
	}
	if ms, _ := New(path, "https://a.example", "u1").LastSeen(); ms != 333 {
		t.Errorf("a = %d", ms)
	}
	if ms, _ := New(path, "https://b.example", "u1").LastSeen(); ms != 222 {
		t.Errorf("b = %d", ms)
	}
}

func TestFileAndDirectoryModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix modes")
	}
	dir := filepath.Join(t.TempDir(), "vandag")
	path := filepath.Join(dir, "seen.json")
	if err := New(path, "s", "u").SetLastSeen(5); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode().Perm())
	}
	// an update keeps the mode and leaves no temp file behind
	if err := New(path, "s", "u").SetLastSeen(6); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode after update %v", fi.Mode().Perm())
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("leftovers: %v", ents)
	}
}

func TestCorruptFileIsIgnoredAndReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seen.json")
	for _, junk := range []string{"{not json", "", "[]", `{"entries": "x"}`, "\x00\x01"} {
		if err := os.WriteFile(path, []byte(junk), 0o600); err != nil {
			t.Fatal(err)
		}
		s := New(path, "s", "u")
		ms, _ := s.LastSeen()
		if ms != 0 {
			t.Errorf("%q: LastSeen = %d", junk, ms)
		}
		if err := s.SetLastSeen(42); err != nil {
			t.Fatalf("%q: SetLastSeen: %v", junk, err)
		}
		if ms, err := s.LastSeen(); ms != 42 || err != nil {
			t.Errorf("%q: after set: %d, %v", junk, ms, err)
		}
	}
}

func TestCorruptErrorDoesNotEchoTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seen.json")
	_ = os.WriteFile(path, []byte("SECRET-ish{"), 0o600)
	_, err := New(path, "s", "u").LastSeen()
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("err = %v", err)
	}
}

func TestDefaultPathIsUnderTheVandagConfigDir(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x/cfg")
	t.Setenv("HOME", "/x/home")
	p, err := DefaultPath()
	if err != nil || filepath.Base(p) != "seen.json" || filepath.Base(filepath.Dir(p)) != "vandag" {
		t.Errorf("%q, %v", p, err)
	}
	if filepath.Base(p) == "auth.json" {
		t.Error("must not be the auth file")
	}
}

func TestExistingLooseDirectoryIsLeftAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix modes")
	}
	dir := filepath.Join(t.TempDir(), "vandag")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := New(filepath.Join(dir, "seen.json"), "s", "u").SetLastSeen(1); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o755 {
		t.Errorf("dir mode %v: a directory we did not create must not be chmod-ed", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Join(dir, "seen.json")); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v", fi.Mode().Perm())
	}
}

func TestSymlinkedFileKeepsItsLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	root := t.TempDir()
	real := filepath.Join(root, "dotfiles", "seen.json")
	link := filepath.Join(root, "config", "seen.json")
	_ = os.MkdirAll(filepath.Dir(real), 0o755)
	_ = os.Chmod(filepath.Dir(real), 0o755)
	_ = os.MkdirAll(filepath.Dir(link), 0o700)
	if err := os.WriteFile(real, []byte(`{"version":1,"entries":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip("cannot symlink here:", err)
	}
	s := New(link, "s", "u")
	if err := s.SetLastSeen(77); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link was replaced by a regular file: %v %v", fi, err)
	}
	if ms, _ := New(real, "s", "u").LastSeen(); ms != 77 {
		t.Errorf("the target was not updated: %d", ms)
	}
	if ms, _ := s.LastSeen(); ms != 77 {
		t.Errorf("reading through the link: %d", ms)
	}
	if fi, _ := os.Stat(real); fi.Mode().Perm() != 0o600 {
		t.Errorf("target mode %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(real)); fi.Mode().Perm() != 0o755 {
		t.Errorf("the target's directory mode changed to %v", fi.Mode().Perm())
	}
}

func TestForgetRemovesOnlyThisScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vandag", "seen.json")
	a, b := New(path, "https://a.example", "u1"), New(path, "https://b.example", "u1")
	if err := New(path, "https://zzz.example", "u9").Forget(); err != nil { // no file yet
		t.Fatal(err)
	}
	_ = a.SetLastSeen(111)
	_ = b.SetLastSeen(222)
	if err := a.Forget(); err != nil {
		t.Fatal(err)
	}
	if ms, _ := a.LastSeen(); ms != 0 {
		t.Errorf("a not forgotten: %d", ms)
	}
	if ms, _ := b.LastSeen(); ms != 222 {
		t.Errorf("b lost: %d", ms)
	}
	if err := b.Forget(); err != nil { // the last entry: the file goes
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file left after the last entry: %v", err)
	}
	// a corrupt file holds nothing of ours and is left alone
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Forget(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "{nope" {
		t.Errorf("corrupt file touched: %q", got)
	}
}
