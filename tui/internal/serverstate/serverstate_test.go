package serverstate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveLoadAndPermissions(t *testing.T) {
	p := filepath.Join(t.TempDir(), "vandag", "state.json")
	s := Store{Path: p}
	if s.Load() != "" {
		t.Fatal("missing file must read as empty")
	}
	if err := s.Save("https://a.example.com"); err != nil {
		t.Fatal(err)
	}
	if s.Load() != "https://a.example.com" {
		t.Fatal(s.Load())
	}
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file %v %v", st, err)
	}
	if st, _ := os.Stat(filepath.Dir(p)); st.Mode().Perm() != 0o700 {
		t.Fatalf("dir %v", st.Mode().Perm())
	}
	if err := os.WriteFile(p, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s.Load() != "" {
		t.Fatal("corrupt reads as empty")
	}
	if err := s.Save("https://b.example.com"); err != nil || s.Load() != "https://b.example.com" {
		t.Fatalf("corrupt file is replaced: %v", err)
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".state-*")); len(m) != 0 {
		t.Fatalf("temp files left: %v", m)
	}
}
