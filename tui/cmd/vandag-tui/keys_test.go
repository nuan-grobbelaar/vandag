package main

// `vandag-tui keys` and the keys file's way into the TUI (§12). Every file is
// under a temp dir.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vandag/tui/internal/keysfile"
	"vandag/tui/internal/ui"
	"vandag/tui/internal/ui/demo"
	"vandag/tui/internal/ui/keymap"
)

func keysDeps(t *testing.T) tuiDeps {
	t.Helper()
	return tuiDeps{keysPath: filepath.Join(t.TempDir(), "cfg", "vandag", "keys.json")}
}

func runKeys(d tuiDeps, args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = d.keysCmd(args, &o, &e)
	return code, o.String(), e.String()
}

func writeKeys(t *testing.T, d tuiDeps, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(d.keysPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.keysPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestKeysListsEveryActionWithItsDefault(t *testing.T) {
	d := keysDeps(t)
	code, out, errOut := runKeys(d)
	if code != 0 || errOut != "" {
		t.Fatalf("%d %q", code, errOut)
	}
	if !strings.Contains(out, d.keysPath) || !strings.Contains(out, "not there") {
		t.Errorf("no file line:\n%s", out)
	}
	for _, a := range keymap.Actions() {
		if !strings.Contains(out, a.Name) || !strings.Contains(out, a.Desc) {
			t.Errorf("%s is not listed", a.Name)
		}
	}
	if strings.Contains(out, "*") || strings.Contains(out, "ignored") {
		t.Errorf("a clean run marks something:\n%s", out)
	}
	if !strings.Contains(out, "space") || !strings.Contains(out, "ctrl+c") {
		t.Errorf("keys are not written the way the footer writes them:\n%s", out)
	}
	if _, err := os.Stat(d.keysPath); err == nil {
		t.Error("listing created the file")
	}
}

func TestKeysMarksOverridesAndProblems(t *testing.T) {
	d := keysDeps(t)
	writeKeys(t, d, `{"version":1,"bindings":{"add":["n"],"top":[],"nosuch":["x"],"toggle":["e"]}}`)
	code, out, _ := runKeys(d)
	if code != 0 {
		t.Fatalf("a file with ignored bindings is still exit 0, got %d", code)
	}
	for _, want := range []string{"*add", "n  ", "(none)", "ignored (2)", "nosuch: unknown action", `toggle: key "e" is also edit`} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "*toggle") || strings.Contains(out, "*edit") {
		t.Errorf("an ignored binding is marked as set:\n%s", out)
	}
}

// Whatever the file holds, what `keys` prints has no control or bidi characters.
func TestKeysOutputIsSanitised(t *testing.T) {
	d := keysDeps(t)
	writeKeys(t, d, "{\"version\":1,\"bindings\":{\"evil\\u001b[31m\\u202eaction\":[\"x\"],\"add\":[\"\\u0085\"],\"edit\":[\"\\u202e\"],\"top\":[\"\\u009b\"]}}")
	code, out, _ := runKeys(d)
	if code != 0 {
		t.Fatalf("code %d", code)
	}
	for _, r := range out {
		if r == 0x1b || r == 0x9b || r == 0x85 || r == 0x202e || (r < 0x20 && r != '\n' && r != '\t') {
			t.Fatalf("output has %U:\n%q", r, out)
		}
	}
	if !strings.Contains(out, "ignored (4)") {
		t.Errorf("not all four were ignored:\n%s", out)
	}
}

func TestKeysUnreadableFileExits1WithTheDefaults(t *testing.T) {
	d := keysDeps(t)
	writeKeys(t, d, `{"version":1,`)
	code, out, _ := runKeys(d)
	if code != 1 || !strings.Contains(out, "not valid JSON") || !strings.Contains(out, "every key is the default") || !strings.Contains(out, "all-tasks") {
		t.Errorf("%d\n%s", code, out)
	}
	writeKeys(t, d, `{"version":9,"bindings":{}}`)
	if code, out, _ := runKeys(d); code != 1 || !strings.Contains(out, "version 9") {
		t.Errorf("%d\n%s", code, out)
	}
}

func TestKeysPath(t *testing.T) {
	d := keysDeps(t)
	if code, out, _ := runKeys(d, "path"); code != 0 || strings.TrimSpace(out) != d.keysPath {
		t.Errorf("%d %q", code, out)
	}
	if code, _, errOut := runKeys(d, "path", "extra"); code != 2 || errOut == "" {
		t.Errorf("%d %q", code, errOut)
	}
	if p, err := keysfile.DefaultPath(); err == nil {
		if got := (tuiDeps{}).keysFile(); got != p {
			t.Errorf("default = %q, want %q", got, p)
		}
	}
}

func TestKeysInitWritesAtomicallyAndRefusesToOverwrite(t *testing.T) {
	d := keysDeps(t)
	code, out, errOut := runKeys(d, "init")
	if code != 0 || errOut != "" || !strings.Contains(out, d.keysPath) {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if fi, err := os.Stat(d.keysPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("file: %v %v", fi, err)
	}
	if di, err := os.Stat(filepath.Dir(d.keysPath)); err != nil || di.Mode().Perm() != 0o700 {
		t.Errorf("dir: %v %v", di, err)
	}
	// the starter is a valid file that changes nothing
	if res := keysfile.Load(d.keysPath); res.Err != nil || len(res.Problems) != 0 || res.Notice() != "" {
		t.Errorf("%+v", res)
	}
	if code, out, _ := runKeys(d); code != 0 || strings.Contains(out, "*") {
		t.Errorf("the starter file marks overrides:\n%s", out)
	}
	// a second init refuses and leaves the user's edit alone
	writeKeys(t, d, `{"version":1,"bindings":{"add":["n"]}}`)
	code, out, errOut = runKeys(d, "init")
	if code != 1 || !strings.Contains(errOut, "already exists") || !strings.Contains(errOut, "--force") || out != "" {
		t.Errorf("%d %q %q", code, out, errOut)
	}
	if got, _ := os.ReadFile(d.keysPath); !strings.Contains(string(got), `"n"`) {
		t.Error("a refused init changed the file")
	}
	if code, _, errOut := runKeys(d, "init", "--force"); code != 0 {
		t.Errorf("--force: %d %q", code, errOut)
	}
	if got, _ := os.ReadFile(d.keysPath); !strings.Contains(string(got), `"add": ["a"]`) {
		t.Errorf("--force did not write the defaults:\n%s", got)
	}
	if code, _, _ := runKeys(d, "init", "stray"); code != 2 {
		t.Errorf("stray argument: %d", code)
	}
	if code, _, errOut := runKeys(d, "bogus"); code != 2 || !strings.Contains(errOut, "bogus") {
		t.Errorf("unknown: %d %q", code, errOut)
	}
}

func TestKeysIsInUsageAndDispatch(t *testing.T) {
	var u bytes.Buffer
	usage(&u)
	if !strings.Contains(u.String(), "keys [init [--force] | path]") {
		t.Errorf("usage lacks keys:\n%s", u.String())
	}
	var o, e bytes.Buffer
	if code := run([]string{"keys", "help"}, &o, &e); code != 0 || !strings.Contains(o.String(), "keys init") {
		t.Errorf("%d %q %q", code, o.String(), e.String())
	}
}

// The TUI reads the file once, hands the checked bindings to the UI and says
// what it ignored on the first screen only.
func TestKeysReachTheUIAndOneNoticeIsShown(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	var got ui.Config
	var errOut bytes.Buffer
	d := keysDeps(t)
	d.start = func(cfg ui.Config) error { got = cfg; return nil }

	writeKeys(t, d, `{"version":1,"bindings":{"add":["n"],"nosuch":["x"],"toggle":["e"]}}`)
	if code := runTUIWith([]string{"--demo"}, &errOut, d); code != 0 {
		t.Fatalf("%d %q", code, errOut.String())
	}
	if got.Notice != "keys.json: ignored 2 bindings — see vandag-tui keys" {
		t.Errorf("notice = %q", got.Notice)
	}
	if k := got.Keys.KeysFor("add"); len(k) != 1 || k[0] != "n" {
		t.Errorf("add = %v", k)
	}
	if k := got.Keys.KeysFor("toggle"); len(k) != 1 || k[0] != " " {
		t.Errorf("toggle = %v: the clashing binding was used", k)
	}
	if got.Me != demo.Me {
		t.Error("not the demo")
	}

	// no file: no notice and the defaults
	got = ui.Config{}
	d.keysPath = filepath.Join(t.TempDir(), "none.json")
	if code := runTUIWith([]string{"--demo"}, &errOut, d); code != 0 || got.Notice != "" || got.Keys.Overridden("add") {
		t.Errorf("%d notice %q", code, got.Notice)
	}

	// a corrupt file still starts the program
	d.keysPath = filepath.Join(t.TempDir(), "keys.json")
	writeKeys(t, d, `not json`)
	if code := runTUIWith([]string{"--demo"}, &errOut, d); code != 0 || !strings.Contains(got.Notice, "using the default keys") {
		t.Errorf("%d notice %q", code, got.Notice)
	}
}

func TestKeysNoticeJoinsAnExistingOneAndGoesToConnect(t *testing.T) {
	cfg := withKeysNotice(ui.Config{Notice: "offline queue: x"}, "keys.json: ignored 1 binding")
	if cfg.Notice != "offline queue: x; keys.json: ignored 1 binding" {
		t.Errorf("%q", cfg.Notice)
	}
	if cfg := withKeysNotice(ui.Config{}, ""); cfg.Notice != "" {
		t.Errorf("%q", cfg.Notice)
	}
	c := withKeysNotice(ui.Config{ConnectFirst: true, Connect: &ui.Connector{Notice: "signed out"}}, "K")
	if c.Connect.Notice != "signed out; K" || c.Notice != "" {
		t.Errorf("%q %q", c.Connect.Notice, c.Notice)
	}
}

// A real program run does not read keys from the real config dir in tests: the
// helper above always sets keysPath. This is the local-context path through
// session, which is not the demo's.
func TestKeysOnALocalContextSession(t *testing.T) {
	d := localDeps(t)
	runCtx(d, "add", "work", "--local")
	writeKeys(t, d, `{"version":1,"bindings":{"help":["f1"]}}`)
	var got ui.Config
	var errOut bytes.Buffer
	d.start = func(cfg ui.Config) error { got = cfg; return nil }
	if code := runTUIWith([]string{"--context", "work"}, &errOut, d); code != 0 {
		t.Fatalf("%d %q", code, errOut.String())
	}
	if k := got.Keys.KeysFor("help"); len(k) != 1 || k[0] != "f1" || got.Notice != "" {
		t.Errorf("help = %v, notice %q", k, got.Notice)
	}
}
