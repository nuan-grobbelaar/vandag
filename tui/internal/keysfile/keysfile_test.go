package keysfile

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"vandag/tui/internal/ui/keymap"
)

func write(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "vandag", "keys.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAbsentFileIsTheDefaultsWithoutANotice(t *testing.T) {
	r := Load(filepath.Join(t.TempDir(), "nope", "keys.json"))
	if r.Exists || r.Err != nil || len(r.Problems) != 0 || r.Notice() != "" {
		t.Errorf("%+v", r)
	}
	if r2 := Load(""); r2.Err != nil || r2.Notice() != "" {
		t.Errorf("no path: %+v", r2)
	}
	if got := r.Config.KeysFor("add"); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("add = %v", got)
	}
}

func TestPartialOverridesChangeOnlyWhatIsListed(t *testing.T) {
	r := Load(write(t, `{"version":1,"bindings":{"add":["n"],"top":[],"quit":["x"]}}`))
	if r.Err != nil || len(r.Problems) != 0 || r.Notice() != "" {
		t.Fatalf("%+v", r)
	}
	for name, want := range map[string][]string{"add": {"n"}, "top": {}, "quit": {"x", "ctrl+c"}, "edit": {"e"}, "bottom": {"G", "end"}} {
		if got := r.Config.KeysFor(name); len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	if !r.Config.Overridden("add") || r.Config.Overridden("edit") {
		t.Error("Overridden is wrong")
	}
}

func TestBadBindingsAreIgnoredWithOneNotice(t *testing.T) {
	r := Load(write(t, `{"version":1,"bindings":{
		"add":["n"],
		"nosuch":["x"],
		"edit":["bogus-key"],
		"claim":"c",
		"toggle":["e"]
	}}`))
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if len(r.Problems) != 4 {
		t.Fatalf("problems = %v", r.Problems)
	}
	if got := r.Notice(); got != "keys.json: ignored 4 bindings — see vandag-tui keys" {
		t.Errorf("notice = %q", got)
	}
	if !r.Config.Overridden("add") || r.Config.Overridden("edit") || r.Config.Overridden("claim") || r.Config.Overridden("toggle") {
		t.Error("the good one must stay, the bad ones must not apply")
	}
	one := Load(write(t, `{"version":1,"bindings":{"nosuch":["x"]}}`))
	if one.Notice() != "keys.json: ignored 1 binding — see vandag-tui keys" {
		t.Errorf("notice = %q", one.Notice())
	}
}

func TestWholeFileProblemsFallBackToDefaults(t *testing.T) {
	for name, content := range map[string]string{
		"corrupt":       `{"version":1,"bindings":{`,
		"not an object": `[1,2]`,
		"wrong version": `{"version":2,"bindings":{"add":["n"]}}`,
		"no version":    `{"bindings":{"add":["n"]}}`,
		"empty":         ``,
	} {
		t.Run(name, func(t *testing.T) {
			r := Load(write(t, content))
			if r.Err == nil {
				t.Fatal("no error")
			}
			if r.Config.Overridden("add") {
				t.Error("part of a bad file was used")
			}
			n := r.Notice()
			if !strings.HasPrefix(n, "keys.json: ") || !strings.Contains(n, "using the default keys") || !strings.Contains(n, "vandag-tui keys") {
				t.Errorf("notice = %q", n)
			}
		})
	}
	// A directory where the file should be: unreadable, not absent.
	dir := t.TempDir()
	if r := Load(dir); r.Err == nil || !r.Exists {
		t.Errorf("a directory: %+v", r)
	}
}

func TestStarterRoundTripsToTheDefaults(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a", "b", "keys.json")
	if err := Init(p, false); err != nil {
		t.Fatal(err)
	}
	r := Load(p)
	if r.Err != nil || len(r.Problems) != 0 {
		t.Fatalf("%+v", r)
	}
	for _, a := range keymap.Actions() {
		if !reflect.DeepEqual(r.Config.KeysFor(a.Name), keymap.Config{}.KeysFor(a.Name)) {
			t.Errorf("%s: %v != default %v", a.Name, r.Config.KeysFor(a.Name), a.Keys)
		}
	}
	data, _ := os.ReadFile(p)
	for _, a := range keymap.Actions() {
		if !strings.Contains(string(data), `"`+a.Name+`"`) {
			t.Errorf("starter lacks %s", a.Name)
		}
	}
}

func TestInitPermissionsRefusalAndForce(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "cfg", "vandag", "keys.json")
	if err := Init(p, false); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, %v", fi.Mode(), err)
	}
	di, err := os.Stat(filepath.Dir(p))
	if err != nil || di.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v, %v", di.Mode(), err)
	}
	if err := os.WriteFile(p, []byte(`{"version":1,"bindings":{"add":["n"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Init(p, false); !errors.Is(err, ErrExists) {
		t.Errorf("overwrite without --force: %v", err)
	}
	if data, _ := os.ReadFile(p); !strings.Contains(string(data), `"n"`) {
		t.Error("the file was touched by a refused init")
	}
	if err := Init(p, true); err != nil {
		t.Fatal(err)
	}
	if r := Load(p); r.Config.Overridden("add") || r.Config.KeysFor("add")[0] != "a" {
		t.Error("--force did not write the defaults")
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
	if err := Init("", false); err == nil {
		t.Error("init with no path")
	}
}

func TestDefaultPathIsUnderTheVandagConfigDir(t *testing.T) {
	p, err := DefaultPath()
	if err != nil {
		t.Skip(err)
	}
	if filepath.Base(p) != "keys.json" || filepath.Base(filepath.Dir(p)) != "vandag" {
		t.Errorf("path = %s", p)
	}
}

func TestOversizedFileIsRefusedWithoutReadingItAll(t *testing.T) {
	big := `{"version":1,"bindings":{"add":["n"]},"pad":"` + strings.Repeat("x", MaxSize) + `"}`
	r := Load(write(t, big))
	if r.Err == nil || !strings.Contains(r.Err.Error(), "too large") || r.Config.Overridden("add") {
		t.Errorf("%+v", r)
	}
	if n := r.Notice(); !strings.Contains(n, "too large") || !strings.Contains(n, "default keys") {
		t.Errorf("notice %q", n)
	}
	// just under the cap still loads
	ok := `{"version":1,"bindings":{"add":["n"]},"pad":"` + strings.Repeat("x", MaxSize-200) + `"}`
	if r := Load(write(t, ok)); r.Err != nil || !r.Config.Overridden("add") {
		t.Errorf("%+v", r)
	}
}

func TestInitMakesAnExistingLooseDirectoryPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vandag")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Init(filepath.Join(dir, "keys.json"), false); err != nil {
		t.Fatal(err)
	}
	if di, _ := os.Stat(dir); di.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v", di.Mode().Perm())
	}
}
