package authstore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

const testServer = "https://vandag.example.com"

func TestKeyringRoundTrip(t *testing.T) {
	keyring.MockInit()
	s := keyringStore{}

	if _, err := s.Load(testServer); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load before save: err = %v, want ErrNotFound", err)
	}
	if err := s.Save(Creds{Server: testServer, Token: "tok-1"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := s.Load(testServer)
	if err != nil || got.Token != "tok-1" || got.Server != testServer {
		t.Fatalf("Load = (%+v, %v), want token tok-1", got, err)
	}
	if err := s.Delete(testServer); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Load(testServer); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load after delete: err = %v, want ErrNotFound", err)
	}
	if err := s.Delete(testServer); err != nil {
		t.Fatalf("Delete of absent item: %v", err)
	}
}

func TestFileRoundTrip(t *testing.T) {
	f := NewFileStore(filepath.Join(t.TempDir(), "auth.json"))

	for _, c := range []Creds{
		{Server: "https://a.example", Token: "tok-a"},
		{Server: "https://b.example", Token: "tok-b"},
	} {
		if err := f.Save(c); err != nil {
			t.Fatalf("Save(%s): %v", c.Server, err)
		}
	}
	for server, want := range map[string]string{"https://a.example": "tok-a", "https://b.example": "tok-b"} {
		got, err := f.Load(server)
		if err != nil || got.Token != want || got.Server != server {
			t.Fatalf("Load(%s) = (%+v, %v), want %s", server, got, err, want)
		}
	}

	if err := f.Delete("https://a.example"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := f.Load("https://a.example"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load deleted: err = %v, want ErrNotFound", err)
	}
	if got, err := f.Load("https://b.example"); err != nil || got.Token != "tok-b" {
		t.Fatalf("other server lost after delete: (%+v, %v)", got, err)
	}
}

func TestFileWrittenPermissions(t *testing.T) {
	// A missing subdirectory forces Save to create it.
	path := filepath.Join(t.TempDir(), "vandag", "auth.json")
	f := NewFileStore(path)
	if err := f.Save(Creds{Server: testServer, Token: "tok"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Fatalf("file perm = %04o, want 0600", got)
	}
	di, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if got := di.Mode().Perm(); got != 0o700 {
		t.Fatalf("dir perm = %04o, want 0700", got)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if e.Name() != "auth.json" {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

func TestFileRefusesLoosePermissions(t *testing.T) {
	tests := []struct {
		name    string
		perm    fs.FileMode
		wantErr bool
	}{
		{"0644 refused", 0o644, true},
		{"0640 refused", 0o640, true},
		{"0620 refused", 0o620, true},
		{"0666 refused", 0o666, true},
		{"0600 accepted", 0o600, false},
		{"0400 accepted", 0o400, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "auth.json")
			seed := NewFileStore(path)
			if err := seed.Save(Creds{Server: testServer, Token: "tok"}); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, tt.perm); err != nil {
				t.Fatal(err)
			}
			f := NewFileStore(path)
			got, err := f.Load(testServer)
			if tt.wantErr {
				if err == nil || errors.Is(err, ErrNotFound) {
					t.Fatalf("Load: err = %v, want refusal", err)
				}
				if got.Token != "" {
					t.Fatal("token returned from a refused file")
				}
				if strings.Contains(err.Error(), "tok") {
					t.Fatalf("error leaks token: %v", err)
				}
				if err := f.Save(Creds{Server: testServer, Token: "new"}); err == nil {
					t.Fatal("Save accepted a loose file")
				}
				if err := f.Delete(testServer); err == nil {
					t.Fatal("Delete accepted a loose file")
				}
				return
			}
			if err != nil || got.Token != "tok" {
				t.Fatalf("Load = (%+v, %v), want token", got, err)
			}
		})
	}
}

func TestNotFound(t *testing.T) {
	keyring.MockInit()
	tests := []struct {
		name  string
		store Store
	}{
		{"keyring empty", keyringStore{}},
		{"file absent", NewFileStore(filepath.Join(t.TempDir(), "missing.json"))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.store.Load(testServer); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Load = %v, want ErrNotFound", err)
			}
		})
	}

	t.Run("file has other server only", func(t *testing.T) {
		f := NewFileStore(filepath.Join(t.TempDir(), "auth.json"))
		if err := f.Save(Creds{Server: "https://other.example", Token: "tok"}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Load(testServer); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Load = %v, want ErrNotFound", err)
		}
	})
}

func TestFileDeleteAbsentIsNoop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	f := NewFileStore(path)
	if err := f.Delete(testServer); err != nil {
		t.Fatalf("Delete on absent file: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Delete created a file: %v", err)
	}
}

func TestSaveRejectsEmptyFields(t *testing.T) {
	keyring.MockInit()
	tests := []Creds{{Server: "", Token: "t"}, {Server: testServer, Token: ""}}
	for _, c := range tests {
		if err := (keyringStore{}).Save(c); err == nil {
			t.Errorf("keyring Save(%+v) accepted", c)
		}
		if err := NewFileStore(filepath.Join(t.TempDir(), "a.json")).Save(c); err == nil {
			t.Errorf("file Save(%+v) accepted", c)
		}
	}
}

func TestCorruptFileDoesNotLeakContents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte(`{"servers": {"x": "SECRET-TOKEN-ABC"`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := NewFileStore(path).Load(testServer)
	if err == nil {
		t.Fatal("expected error for corrupt file")
	}
	if strings.Contains(err.Error(), "SECRET-TOKEN") {
		t.Fatalf("error leaks file contents: %v", err)
	}
}

func TestConstructorFallback(t *testing.T) {
	tests := []struct {
		name     string
		setup    func()
		wantFile bool
	}{
		{"keychain usable", keyring.MockInit, false},
		{"keychain errors", func() { keyring.MockInitWithError(errors.New("no secret service")) }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.setup()
			path := filepath.Join(t.TempDir(), "auth.json")
			s := newWithPath(path)
			_, isFile := s.(*FileStore)
			if isFile != tt.wantFile {
				t.Fatalf("store type = %T, wantFile = %v", s, tt.wantFile)
			}
			if isFile {
				if err := s.Save(Creds{Server: testServer, Token: "tok"}); err != nil {
					t.Fatalf("fallback Save: %v", err)
				}
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("fallback did not write %s: %v", path, err)
				}
			}
		})
	}
	keyring.MockInit()
}

func TestDefaultPath(t *testing.T) {
	p, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p) != "auth.json" || filepath.Base(filepath.Dir(p)) != "vandag" {
		t.Fatalf("DefaultPath = %s, want .../vandag/auth.json", p)
	}
}

func TestFileStoreLeavesAnExistingDirectoryAlone(t *testing.T) {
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
	if err := NewFileStore(filepath.Join(dir, "auth.json")).Save(Creds{Server: "https://x.example", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o755 {
		t.Errorf("dir mode %v: a directory we did not create must not be chmod-ed", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Join(dir, "auth.json")); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v", fi.Mode().Perm())
	}
	// a fresh directory is created 0700
	fresh := filepath.Join(t.TempDir(), "new", "vandag")
	if err := NewFileStore(filepath.Join(fresh, "auth.json")).Save(Creds{Server: "https://x.example", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(fresh); fi.Mode().Perm() != 0o700 {
		t.Errorf("new dir mode %v, want 0700", fi.Mode().Perm())
	}
}

// A symlinked auth file: the link is replaced by the new file and the old
// target's directory is never touched.
func TestFileStoreNeverChmodsASymlinkTargetsDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	root := t.TempDir()
	other := filepath.Join(root, "dotfiles")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(other, 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(other, "auth.json")
	if err := os.WriteFile(real, []byte(`{"servers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(root, "config")
	if err := os.Mkdir(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(cfg, "auth.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("cannot symlink:", err)
	}
	if err := NewFileStore(link).Save(Creds{Server: "https://x.example", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(other); fi.Mode().Perm() != 0o755 {
		t.Errorf("the link target's directory was chmod-ed to %v", fi.Mode().Perm())
	}
}
