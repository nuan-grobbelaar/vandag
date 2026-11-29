package contexts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vandag/tui/internal/serverstate"
)

func newStore(t *testing.T) Store {
	t.Helper()
	dir := t.TempDir()
	return Store{Path: filepath.Join(dir, "vandag", "contexts.json"), StatePath: filepath.Join(dir, "state.json")}
}

func writeFile(t *testing.T, s Store, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRoundTripAndPermissions(t *testing.T) {
	s := newStore(t)
	err := s.Update(func(f *File) error {
		if err := f.Add("home", "https://pb.example.com"); err != nil {
			return err
		}
		f.Contexts["work"] = Context{Kind: KindLocal}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(s.Path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", st, err)
	}
	if st, err := os.Stat(filepath.Dir(s.Path)); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("dir: %v %v", st, err)
	}
	f, err := s.Load()
	if err != nil || f.Derived {
		t.Fatalf("load: %+v %v", f, err)
	}
	if f.Current != "home" || len(f.Contexts) != 2 {
		t.Fatalf("file: %+v", f)
	}
	if c := f.Contexts["home"]; c.Kind != KindServer || c.Server != "https://pb.example.com" {
		t.Fatalf("home: %+v", c)
	}
	if c := f.Contexts["work"]; c.Kind != KindLocal || c.Server != "" {
		t.Fatalf("work: %+v", c)
	}
	if got := strings.Join(f.Names(), ","); got != "home,work" {
		t.Fatalf("names %q", got)
	}
	// no temp file is left behind
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(s.Path), ".contexts-*")); len(m) != 0 {
		t.Fatalf("temp files left: %v", m)
	}
}

func TestNameValidation(t *testing.T) {
	good := []string{"home", "a", "0", "work-2", strings.Repeat("a", 32)}
	bad := []string{"", "Home", "-home", "has space", "a/b", "..", "a_b", strings.Repeat("a", 33), "caf\u00e9", "x\x1b[31m", "a\n"}
	for _, n := range good {
		if err := ValidName(n); err != nil {
			t.Errorf("%q refused: %v", n, err)
		}
	}
	for _, n := range bad {
		err := ValidName(n)
		if err == nil {
			t.Errorf("%q accepted", n)
			continue
		}
		if strings.ContainsAny(err.Error(), "\x1b\n") {
			t.Errorf("error for %q carries raw control characters: %q", n, err)
		}
		if !strings.Contains(err.Error(), "lowercase letters, digits or hyphens") {
			t.Errorf("error does not state the rule: %v", err)
		}
	}
	s := newStore(t)
	if err := s.Update(func(f *File) error { return f.Add("Bad Name", "https://pb.example.com") }); err == nil {
		t.Fatal("Add accepted a bad name")
	}
	if _, err := os.Stat(s.Path); !os.IsNotExist(err) {
		t.Fatal("a refused change created the file")
	}
	// a bad name in the file is a load error
	writeFile(t, s, `{"version":1,"contexts":{"../evil":{"kind":"local"}}}`)
	if _, err := s.Load(); err == nil || !strings.Contains(err.Error(), s.Path) {
		t.Fatalf("bad name in file: %v", err)
	}
}

func TestLoadErrorsNameTheFileAndNeverRewriteIt(t *testing.T) {
	cases := map[string]string{
		"unknown kind":        `{"version":1,"contexts":{"a":{"kind":"cloud","server":"https://x.example.com"}}}`,
		"missing server":      `{"version":1,"contexts":{"a":{"kind":"server"}}}`,
		"unknown version":     `{"version":2,"contexts":{}}`,
		"no version":          `{"contexts":{}}`,
		"not json":            `{nope`,
		"current is unknown":  `{"version":1,"current":"zzz","contexts":{"a":{"kind":"local"}}}`,
		"server not a string": `{"version":1,"contexts":{"a":{"kind":"server","server":5}}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			writeFile(t, s, body)
			if _, err := s.Load(); err == nil || !strings.Contains(err.Error(), s.Path) {
				t.Fatalf("err = %v, want one naming %s", err, s.Path)
			}
			err := s.Update(func(f *File) error { return f.Add("new", "https://pb.example.com") })
			if err == nil {
				t.Fatal("Update on a bad file succeeded")
			}
			if got, _ := os.ReadFile(s.Path); string(got) != body {
				t.Fatalf("bad file was rewritten:\n%s", got)
			}
		})
	}
}

func TestDerivedDefaultAndReadNeverCreatesTheFile(t *testing.T) {
	s := newStore(t)
	f, err := s.Load()
	if err != nil || !f.Derived || len(f.Contexts) != 0 || f.Current != "" {
		t.Fatalf("empty: %+v %v", f, err)
	}
	if err := (serverstate.Store{Path: s.StatePath}).Save("https://last.example.com"); err != nil {
		t.Fatal(err)
	}
	f, err = s.Load()
	if err != nil || !f.Derived || f.Current != DefaultName {
		t.Fatalf("derived: %+v %v", f, err)
	}
	if c := f.Contexts[DefaultName]; c.Kind != KindServer || c.Server != "https://last.example.com" {
		t.Fatalf("default: %+v", c)
	}
	if _, err := os.Stat(s.Path); !os.IsNotExist(err) {
		t.Fatalf("Load created the file: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(s.Path)); !os.IsNotExist(err) {
		t.Fatalf("Load created the directory: %v", err)
	}
	// the first write keeps the derived default and leaves it current
	if err := s.Update(func(f *File) error { return f.Add("work", "https://work.example.com") }); err != nil {
		t.Fatal(err)
	}
	f, _ = s.Load()
	if f.Derived || f.Current != DefaultName || len(f.Contexts) != 2 || f.Contexts[DefaultName].Server != "https://last.example.com" {
		t.Fatalf("after write: %+v", f)
	}
	// once the file exists serverstate no longer matters
	if err := (serverstate.Store{Path: s.StatePath}).Save("https://other.example.com"); err != nil {
		t.Fatal(err)
	}
	if f, _ = s.Load(); f.Contexts[DefaultName].Server != "https://last.example.com" {
		t.Fatalf("file ignored: %+v", f)
	}
}

func TestUnknownFieldsArePreservedOnRewrite(t *testing.T) {
	s := newStore(t)
	writeFile(t, s, `{"version":1,"current":"home","future":{"a":[1,2]},"contexts":{
	  "home":{"kind":"server","server":"https://pb.example.com","household":"hh0000000000001","note":"x"},
	  "work":{"kind":"local"}}}`)
	if err := s.Update(func(f *File) error {
		if err := f.Add("other", "https://o.example.com"); err != nil {
			return err
		}
		return f.Set("home", "https://pb2.example.com") // an update keeps the context's extras
	}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(s.Path)
	if strings.Contains(string(got), "hh0000000000001") {
		t.Errorf("a space belongs to its server: it must go when the server changes:\n%s", got)
	}
	for _, want := range []string{`"note": "x"`, `"future"`, `"https://pb2.example.com"`, `"other"`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("rewritten file lost %s:\n%s", want, got)
		}
	}
	if f, err := s.Load(); err != nil || f.Current != "home" {
		t.Fatalf("reload: %+v %v", f, err)
	}
}

func TestMutations(t *testing.T) {
	f := File{Contexts: map[string]Context{}}
	if err := f.Add("home", "https://pb.example.com"); err != nil {
		t.Fatal(err)
	}
	if f.Current != "home" {
		t.Fatalf("first context is not current: %q", f.Current)
	}
	if err := f.Add("home", "https://x.example.com"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate add: %v", err)
	}
	if err := f.Add("work", ""); err == nil {
		t.Fatal("empty server accepted")
	}
	_ = f.Add("work", "https://pb.example.com")
	if f.Current != "home" {
		t.Fatalf("a later add changed current: %q", f.Current)
	}
	if err := f.Use("nope"); err == nil || !strings.Contains(err.Error(), "home, work") {
		t.Fatalf("use unknown must list the names: %v", err)
	}
	if err := f.Remove("home"); err == nil || !strings.Contains(err.Error(), "current") {
		t.Fatalf("removing current: %v", err)
	}
	if got := f.OnServer("https://pb.example.com", "home"); len(got) != 1 || got[0] != "work" {
		t.Fatalf("OnServer: %v", got)
	}
	if err := f.Use("work"); err != nil {
		t.Fatal(err)
	}
	if err := f.Remove("home"); err != nil {
		t.Fatal(err)
	}
	if f.FreeName("work") != "work-2" || f.FreeName("fresh") != "fresh" {
		t.Fatalf("FreeName: %q %q", f.FreeName("work"), f.FreeName("fresh"))
	}
	if _, err := (File{}).Lookup("x"); err == nil || !strings.Contains(err.Error(), "none are defined") {
		t.Fatalf("empty lookup: %v", err)
	}
}

func TestSymlinkedFileIsWrittenThrough(t *testing.T) {
	s := newStore(t)
	real := filepath.Join(t.TempDir(), "real.json")
	if err := os.WriteFile(real, []byte(`{"version":1,"contexts":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, s.Path); err != nil {
		t.Skip("no symlinks:", err)
	}
	if err := s.Update(func(f *File) error { return f.Add("home", "https://pb.example.com") }); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(s.Path); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink replaced: %v %v", st, err)
	}
	if got, _ := os.ReadFile(real); !strings.Contains(string(got), "home") {
		t.Fatalf("real file not updated: %s", got)
	}
}

func TestSetRefusesToTurnALocalContextIntoAServerOne(t *testing.T) {
	f := File{Contexts: map[string]Context{"work": {Kind: KindLocal}}}
	if err := f.Set("work", "https://pb.example.com"); err == nil || !strings.Contains(err.Error(), "local") {
		t.Fatalf("err = %v", err)
	}
}

func TestNoConfigDirIsDerivedOnReadAndAnErrorOnWrite(t *testing.T) {
	s := Store{}
	if f, err := s.Load(); err != nil || !f.Derived {
		t.Fatalf("%+v %v", f, err)
	}
	if err := s.Update(func(f *File) error { return f.Add("a", "https://pb.example.com") }); err == nil {
		t.Fatal("write without a path succeeded")
	}
}

func TestOnlyTheFirstContextOfAnEmptyFileBecomesCurrent(t *testing.T) {
	// contexts exist but none is current (a hand-edited file): a new one is not made current
	f := File{Contexts: map[string]Context{"a": {Kind: KindLocal}}}
	if err := f.Set("b", "https://pb.example.com"); err != nil {
		t.Fatal(err)
	}
	if f.Current != "" {
		t.Fatalf("current = %q", f.Current)
	}
	empty := File{Contexts: map[string]Context{}}
	_ = empty.Set("first", "https://pb.example.com")
	if empty.Current != "first" {
		t.Fatalf("current = %q", empty.Current)
	}
}

// Update takes a file lock around read-modify-write, so another process cannot
// slip a change in between (and be overwritten by it).
func TestUpdateHoldsAFileLock(t *testing.T) {
	s := newStore(t)
	if err := s.Update(func(f *File) error { return f.Add("home", "https://pb.example.com") }); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockFile(s.Path + ".lock") // another process, mid-update
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Update(func(f *File) error { return f.Add("work", "https://work.example.com") }) }()
	select {
	case err := <-done:
		t.Fatalf("Update did not wait for the file lock: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	// the other process writes its change, then lets go: ours must build on it
	writeFile(t, s, `{"version":1,"current":"home","contexts":{"home":{"kind":"server","server":"https://pb.example.com"},"theirs":{"kind":"local"}}}`)
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	f, err := s.Load()
	if err != nil || len(f.Contexts) != 3 {
		t.Fatalf("a change was lost: %+v %v", f.Names(), err)
	}
}

func TestAddLocalKeepsNameAndTimezoneAndUnknownFields(t *testing.T) {
	s := newStore(t)
	writeFile(t, s, `{"version":1,"contexts":{"old":{"kind":"local","name":"Sam","timezone":"Asia/Tokyo","future":{"x":1}}}}`)
	err := s.Update(func(f *File) error {
		if err := f.AddLocal("work", "Alex", "Europe/London"); err != nil {
			return err
		}
		if err := f.AddLocal("work", "", ""); err == nil {
			t.Error("a duplicate local context was accepted")
		}
		return f.AddLocal("Bad Name", "", "")
	})
	if err == nil {
		t.Fatal("a bad name was accepted")
	}
	if err := s.Update(func(f *File) error { return f.AddLocal("work", "Alex", "Europe/London") }); err != nil {
		t.Fatal(err)
	}
	f, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c := f.Contexts["work"]; c.Kind != KindLocal || c.Name != "Alex" || c.Timezone != "Europe/London" || c.Server != "" {
		t.Fatalf("work: %+v", c)
	}
	if c := f.Contexts["old"]; c.Name != "Sam" || c.Timezone != "Asia/Tokyo" {
		t.Fatalf("old: %+v", c)
	}
	if data, _ := os.ReadFile(s.Path); !strings.Contains(string(data), `"future"`) {
		t.Fatalf("an unknown field was lost: %s", data)
	}
	if f.Current != "" { // the first context of an empty file only
		t.Fatalf("current %q", f.Current)
	}
	empty := File{}
	if err := empty.AddLocal("solo", "", ""); err != nil || empty.Current != "solo" {
		t.Fatalf("first local: %v current %q", err, empty.Current)
	}
}

func TestHouseholdIsKeptWhileTheServerStaysAndSetHouseholdKeepsTheRest(t *testing.T) {
	s := newStore(t)
	writeFile(t, s, `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"https://pb.example.com","note":"x"},
	  "work":{"kind":"local"}}}`)
	if err := s.Update(func(f *File) error { return f.SetSpace("home", "hh0000000000002") }); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(f *File) error { return f.Set("home", "https://pb.example.com") }); err != nil {
		t.Fatal(err)
	}
	f, err := s.Load()
	if err != nil || f.Contexts["home"].Space != "hh0000000000002" || f.Current != "home" {
		t.Fatalf("%+v %v", f, err)
	}
	raw, _ := os.ReadFile(s.Path)
	if !strings.Contains(string(raw), `"note": "x"`) {
		t.Fatalf("lost the other fields:\n%s", raw)
	}
	// Clearing, and the refusals.
	if err := s.Update(func(f *File) error { return f.SetSpace("home", "") }); err != nil {
		t.Fatal(err)
	}
	if f, _ = s.Load(); f.Contexts["home"].Space != "" {
		t.Fatal("not cleared")
	}
	for name, fn := range map[string]func(*File) error{
		"bad id":  func(f *File) error { return f.SetSpace("home", "nope") },
		"local":   func(f *File) error { return f.SetSpace("work", "hh0000000000002") },
		"unknown": func(f *File) error { return f.SetSpace("zzz", "hh0000000000002") },
	} {
		if err := s.Update(fn); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestBadSpaceInTheFileIsALoadError(t *testing.T) {
	// The new key and v0.3.0's old name are checked the same way.
	for _, key := range []string{"space", "household"} {
		for name, body := range map[string]string{
			"server id": `{"version":1,"contexts":{"home":{"kind":"server","server":"https://pb.example.com","` + key + `":"short"}}}`,
			"local":     `{"version":1,"contexts":{"work":{"kind":"local","` + key + `":"hh0000000000002"}}}`,
			"not text":  `{"version":1,"contexts":{"home":{"kind":"server","server":"https://pb.example.com","` + key + `":5}}}`,
		} {
			s := newStore(t)
			writeFile(t, s, body)
			if _, err := s.Load(); err == nil || !strings.Contains(err.Error(), s.Path) {
				t.Errorf("%s %s: want a load error naming the file, got %v", key, name, err)
			}
		}
	}
}

func TestOldHouseholdKeyIsReadAndRewrittenAsSpace(t *testing.T) {
	const id = "hh0000000000001"
	old := `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"https://pb.example.com","household":"` + id + `","note":"x"},
	  "work":{"kind":"local"}}}`

	// reading accepts the old name
	s := newStore(t)
	writeFile(t, s, old)
	f, err := s.Load()
	if err != nil || f.Contexts["home"].Space != id {
		t.Fatalf("old key not read: %+v %v", f.Contexts["home"], err)
	}
	// reading alone never rewrites the file
	if raw, _ := os.ReadFile(s.Path); !strings.Contains(string(raw), `"household"`) {
		t.Fatal("Load rewrote the file")
	}
	// any rewrite writes the new key and drops the old one, keeping the value
	if err := s.Update(func(f *File) error { return f.Add("other", "https://o.example.com") }); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(s.Path)
	if strings.Contains(string(raw), `"household"`) || !strings.Contains(string(raw), `"space": "`+id+`"`) || !strings.Contains(string(raw), `"note": "x"`) {
		t.Fatalf("rewrite should say space, not household:\n%s", raw)
	}
	if f, err = s.Load(); err != nil || f.Contexts["home"].Space != id {
		t.Fatalf("reload: %+v %v", f.Contexts["home"], err)
	}

	// both keys, same value: fine, written once as space
	s = newStore(t)
	writeFile(t, s, `{"version":1,"contexts":{"home":{"kind":"server","server":"https://pb.example.com","space":"`+id+`","household":"`+id+`"}}}`)
	if err := s.Update(func(f *File) error { return f.Add("x", "https://x.example.com") }); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(s.Path)
	if strings.Contains(string(raw), `"household"`) || strings.Count(string(raw), `"space"`) != 1 {
		t.Fatalf("both keys, same value:\n%s", raw)
	}

	// both keys, different values: a load error that names the file, never a guess
	s = newStore(t)
	writeFile(t, s, `{"version":1,"contexts":{"home":{"kind":"server","server":"https://pb.example.com","space":"`+id+`","household":"hh0000000000002"}}}`)
	before, _ := os.ReadFile(s.Path)
	_, err = s.Load()
	if err == nil || !strings.Contains(err.Error(), s.Path) || !strings.Contains(err.Error(), "space") || !strings.Contains(err.Error(), "household") {
		t.Fatalf("want a conflict error naming the file, got %v", err)
	}
	if err := s.Update(func(f *File) error { return nil }); err == nil {
		t.Error("Update must refuse a conflicting file too")
	}
	if after, _ := os.ReadFile(s.Path); string(after) != string(before) {
		t.Error("a conflicting file must not be rewritten")
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"Home":                         "home",
		"My Home!":                     "my-home",
		"  --Work  trips--  ":          "work-trips",
		"pb.example.com":               "pb-example-com",
		"localhost:8090":               "localhost-8090",
		"Ünïcode café":                 "n-code-caf",
		"!!!":                          "",
		"":                             "",
		strings.Repeat("a", 40):        strings.Repeat("a", SlugMax),
		strings.Repeat("a", 27) + " b": strings.Repeat("a", 27),
	} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
		if got := Slug(in); got != "" && ValidName(got) != nil {
			t.Errorf("Slug(%q) = %q is not a valid name", in, got)
		}
	}
}

func TestFreeIn(t *testing.T) {
	taken := map[string]bool{"a": true, "a-2": true, "a-3": true}
	free := func(n string) bool { return taken[n] }
	if got := FreeIn("a", free); got != "a-4" {
		t.Fatalf("got %q", got)
	}
	if got := FreeIn("b", free); got != "b" {
		t.Fatalf("got %q", got)
	}
	f := File{Contexts: map[string]Context{"x": {}, "x-2": {}}}
	if got := f.FreeName("x"); got != "x-3" {
		t.Fatalf("FreeName %q", got)
	}
	// a 28 character base still has room for the longest suffix
	long := strings.Repeat("a", SlugMax)
	if n := FreeIn(long, func(s string) bool { return s == long || strings.HasSuffix(s, "-2") }); ValidName(n) != nil {
		t.Fatalf("%q", n)
	}
}

func TestUpdateRefusesASecondContextForTheSameServerAndSpace(t *testing.T) {
	s := newStore(t)
	const srv, spA, spB = "https://pb.example.com", "aaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbb"
	if err := s.Update(func(f *File) error { return f.Add("home", srv) }); err != nil {
		t.Fatal(err)
	}
	// same server, both with no space: refused, and nothing written
	err := s.Update(func(f *File) error { return f.Add("again", srv) })
	if err == nil || !strings.Contains(err.Error(), `"again"`) || !strings.Contains(err.Error(), srv) {
		t.Fatalf("duplicate allowed: %v", err)
	}
	if f, _ := s.Load(); len(f.Contexts) != 1 {
		t.Fatalf("a refused update was written: %+v", f.Contexts)
	}
	// a different space on the same server is a different context; adding
	// it in two steps (no space for a moment) must not trip the check
	if err := s.Update(func(f *File) error {
		if err := f.SetSpace("home", spA); err != nil {
			return err
		}
		if err := f.Add("work", srv); err != nil {
			return err
		}
		return f.SetSpace("work", spB)
	}); err != nil {
		t.Fatalf("two spaces on one server: %v", err)
	}
	// pointing work at home's space is refused
	if err := s.Update(func(f *File) error { return f.SetSpace("work", spA) }); err == nil || !strings.Contains(err.Error(), "same space") {
		t.Fatalf("same space allowed: %v", err)
	}
	if f, _ := s.Load(); f.Contexts["work"].Space != spB {
		t.Fatalf("work changed: %+v", f.Contexts["work"])
	}
	// local contexts never count
	if err := s.Update(func(f *File) error { return f.AddLocal("solo", "", "") }); err != nil {
		t.Fatal(err)
	}
}

func TestDuplicatesAlreadyInTheFileStillLoadAndUpdate(t *testing.T) {
	s := newStore(t)
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"https://pb.example.com"},
	  "kids":{"kind":"server","server":"https://pb.example.com"}}}`
	if err := os.WriteFile(s.Path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err != nil {
		t.Fatalf("an older file with duplicates must load: %v", err)
	}
	// unrelated changes still work, and removing one tidies it
	if err := s.Update(func(f *File) error { return f.AddLocal("solo", "", "") }); err != nil {
		t.Fatalf("unrelated update: %v", err)
	}
	if err := s.Update(func(f *File) error { return f.Remove("kids") }); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if f, _ := s.Load(); f.Contexts["kids"].Kind != "" {
		t.Fatalf("kids still there: %+v", f.Contexts)
	}
}

func TestDuplicateOf(t *testing.T) {
	f := File{Contexts: map[string]Context{
		"home": {Kind: KindServer, Server: "https://a.example.com"},
		"work": {Kind: KindServer, Server: "https://a.example.com", Space: "bbbbbbbbbbbbbbb"},
		"solo": {Kind: KindLocal},
	}}
	if n, ok := f.DuplicateOf("new", "https://a.example.com", ""); !ok || n != "home" {
		t.Fatalf("got %q %v", n, ok)
	}
	if n, ok := f.DuplicateOf("home", "https://a.example.com", ""); ok {
		t.Fatalf("a context duplicates itself: %q", n)
	}
	if _, ok := f.DuplicateOf("new", "https://b.example.com", ""); ok {
		t.Fatal("other server matched")
	}
}
