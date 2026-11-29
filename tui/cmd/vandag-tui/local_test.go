package main

// Step 2 of §11 at the command line (§11.8): `context add --local`, the TUI
// and the MCP server on a local context, and login/logout refusing one. Every
// file is under a temp dir; the token store is a trap that fails the test if
// it is touched.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"vandag/tui/internal/authstore"
	"vandag/tui/internal/contexts"
	"vandag/tui/internal/localstore"
	"vandag/tui/internal/ui"
)

// trapStore fails the test on any use: a local context has no sign-in.
type trapStore struct{ t *testing.T }

func (s trapStore) Load(string) (authstore.Creds, error) {
	s.t.Helper()
	s.t.Error("the token store was read")
	return authstore.Creds{}, authstore.ErrNotFound
}
func (s trapStore) Save(authstore.Creds) error { s.t.Error("the token store was written"); return nil }
func (s trapStore) Delete(string) error        { s.t.Error("the token store was changed"); return nil }

func localDeps(t *testing.T) tuiDeps {
	t.Helper()
	d := ctxDeps(t)
	d.store = trapStore{t}
	d.now = func() time.Time { return time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC) }
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	return d
}

func localFile(d tuiDeps, name string) string { return filepath.Join(d.localDir, name+".json") }

func TestContextAddLocal(t *testing.T) {
	d := localDeps(t)
	code, out, errOut := runCtx(d, "add", "work", "--local", "--name", "Sam", "--timezone", "Europe/London")
	if code != 0 || !strings.Contains(out, "Added local context work") || !strings.Contains(out, localFile(d, "work")) {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	f, err := d.contextStore().Load()
	if err != nil {
		t.Fatal(err)
	}
	c := f.Contexts["work"]
	if c.Kind != contexts.KindLocal || c.Name != "Sam" || c.Timezone != "Europe/London" || c.Server != "" || f.Current != "work" {
		t.Fatalf("context: %+v current %q", c, f.Current)
	}
	var raw struct {
		Contexts map[string]map[string]string `json:"contexts"`
	}
	data, _ := os.ReadFile(d.contextsPath)
	if err := json.Unmarshal(data, &raw); err != nil || raw.Contexts["work"]["kind"] != "local" || raw.Contexts["work"]["name"] != "Sam" {
		t.Fatalf("file: %s", data)
	}
	if _, err := os.Stat(d.localDir); !os.IsNotExist(err) {
		t.Fatalf("adding a context created the tasks directory: %v", err)
	}
	// defaults: no name or zone are written
	if code, _, _ := runCtx(d, "add", "plain", "--local"); code != 0 {
		t.Fatal("add plain")
	}
	if data, _ := os.ReadFile(d.contextsPath); strings.Contains(string(data), `"plain": {
      "kind": "local",
      "name"`) || strings.Contains(string(data), "timezone\": \"\"") {
		t.Fatalf("empty settings written: %s", data)
	}
	// the list shows the kind and the file
	_, list, _ := runCtx(d)
	if !strings.Contains(list, "* work") || !strings.Contains(list, "local") || !strings.Contains(list, localFile(d, "work")) {
		t.Fatalf("list:\n%s", list)
	}
}

func TestContextAddLocalRefusals(t *testing.T) {
	d := localDeps(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"add", "work", "--local", "--server", "https://pb.example.com"}, "cannot be combined"},
		{[]string{"add", "work", "--local", "--timezone", "Mars/Base"}, "not a time zone"},
		{[]string{"add", "work", "--local", "--timezone", "Local"}, "not a time zone"},
		{[]string{"add", "work", "--local", "--timezone", ""}, "not a time zone"},
		{[]string{"add", "work", "--local", "--name", "   "}, "--name must be"},
		{[]string{"add", "work", "--local", "--name", ""}, "--name must be"},
		{[]string{"add", "work", "--local", "--name", "bad\x1bname"}, "--name must be"},
		{[]string{"add", "work", "--local", "--name", strings.Repeat("x", 65)}, "--name must be"},
		{[]string{"add", "work", "--name", "Sam"}, "only go with --local"},
		{[]string{"add", "work", "--timezone", "Europe/London"}, "only go with --local"},
		{[]string{"add", "work"}, "--server URL or --local"},
		{[]string{"add", "Bad Name", "--local"}, "lowercase letters"},
	} {
		code, out, errOut := runCtx(d, c.args...)
		if code != 2 || !strings.Contains(errOut, c.want) || out != "" {
			t.Errorf("%q: %d %q %q", c.args, code, out, errOut)
		}
	}
	if _, err := os.Stat(d.contextsPath); !os.IsNotExist(err) {
		t.Fatal("a refused add wrote the file")
	}
	runCtx(d, "add", "work", "--local")
	if code, _, errOut := runCtx(d, "add", "work", "--local"); code != 1 || !strings.Contains(errOut, "already exists") {
		t.Fatalf("duplicate: %d %q", code, errOut)
	}
}

func TestContextRmLocalKeepsTheTasksFile(t *testing.T) {
	d := localDeps(t)
	runCtx(d, "add", "home", "--server", "https://pb.example.com")
	runCtx(d, "add", "work", "--local")
	if err := os.MkdirAll(d.localDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localFile(d, "work"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCtx(d, "rm", "work")
	if code != 0 || !strings.Contains(out, "tasks file is kept") || !strings.Contains(out, localFile(d, "work")) {
		t.Fatalf("rm: %d %q", code, out)
	}
	if _, err := os.Stat(localFile(d, "work")); err != nil {
		t.Fatal("rm deleted the tasks file")
	}
}

func TestTUIStartsOnALocalContext(t *testing.T) {
	d := localDeps(t)
	runCtx(d, "add", "work", "--local", "--name", "Sam", "--timezone", "Europe/London")
	cfg, code, stderr := startOnly(t, []string{"--context", "work"}, d)
	if code != 0 {
		t.Fatalf("%d %q", code, stderr)
	}
	if cfg.ConnectFirst || cfg.Connect != nil || cfg.Realtime != nil || cfg.Refresh != nil || cfg.Cache != nil || cfg.Queue != nil {
		t.Fatalf("a local start has no sign-in machinery: %+v", cfg)
	}
	if cfg.Load == nil || cfg.Write == nil || cfg.Changed == nil || cfg.TickEvery != localTick || cfg.Seen == nil ||
		cfg.Contexts == nil || cfg.Contexts.LocalFile != localFile(d, "work") || cfg.Contexts.Name != "work" {
		t.Fatalf("config: %+v", cfg)
	}
	data, err := cfg.Load(context.Background())
	if err != nil || data.Household.Name != "work" || data.Household.Timezone != "Europe/London" ||
		len(data.Members) != 1 || data.Members[0].Name != "Sam" || data.Members[0].ID != cfg.Me {
		t.Fatalf("load: %+v %v", data, err)
	}
	if _, err := os.Stat(d.localDir); !os.IsNotExist(err) {
		t.Fatal("starting and loading created the tasks file")
	}
	// a write through the config's writer creates it and shows as a change
	if cfg.Changed() {
		t.Fatal("changed before anything was written")
	}
	task, err := cfg.Write.CreateTask(context.Background(), map[string]any{"title": "Buy milk"})
	if err != nil || task.CreatedBy != cfg.Me {
		t.Fatalf("create: %+v %v", task, err)
	}
	if fi, err := os.Stat(localFile(d, "work")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", fi, err)
	}
	if !cfg.Changed() {
		t.Fatal("the write was not noticed")
	}
	if _, err := cfg.Load(context.Background()); err != nil || cfg.Changed() {
		t.Fatalf("after a load: %v changed %v", err, cfg.Changed())
	}
}

func TestTUILocalStartErrors(t *testing.T) {
	d := localDeps(t)
	runCtx(d, "add", "work", "--local")
	if err := os.MkdirAll(d.localDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"corrupt": `{"version":1,`, "newer": `{"version":2}`} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(localFile(d, "work"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			var errOut bytes.Buffer
			d.start = func(_ ui.Config) error { t.Fatal("started on a bad file"); return nil }
			if code := runTUIWith([]string{"--context", "work"}, &errOut, d); code != 1 || !strings.Contains(errOut.String(), localFile(d, "work")) {
				t.Fatalf("%d %q", code, errOut.String())
			}
			if got, _ := os.ReadFile(localFile(d, "work")); string(got) != body {
				t.Fatal("the bad file was changed")
			}
		})
	}
	// a bad time zone in contexts.json is an error naming the context
	writeContexts(t, d, `{"version":1,"contexts":{"work":{"kind":"local","timezone":"Mars/Base"}}}`)
	_, code, stderr := startOnly(t, []string{"--context", "work"}, d)
	if code != 1 || !strings.Contains(stderr, `context "work": unknown time zone`) {
		t.Fatalf("%d %q", code, stderr)
	}
}

func TestTUISwitchesBetweenServerAndLocal(t *testing.T) {
	d := localDeps(t)
	runCtx(d, "add", "work", "--local")
	runCtx(d, "add", "home", "--server", "https://pb.example.com")
	runCtx(d, "use", "work")
	cfg, code, _ := startOnly(t, nil, d) // current
	if code != 0 || cfg.Contexts.LocalFile == "" {
		t.Fatalf("current local: %d %+v", code, cfg.Contexts)
	}
	rows := cfg.Contexts.Rows()
	if len(rows) != 2 || rows[1].Kind != "local" && rows[0].Kind != "local" {
		t.Fatalf("rows: %+v", rows)
	}
}

func TestLoginAndLogoutRefuseALocalContext(t *testing.T) {
	d := localDeps(t)
	runCtx(d, "add", "work", "--local")
	for _, args := range [][]string{{}, {"--context", "work"}} { // current, and by name
		var out, errOut bytes.Buffer
		if code := d.loginCmd(context.Background(), args, &out, &errOut); code != 1 || out.Len() != 0 ||
			errOut.String() != "login: context \"work\" is local: there is nothing to sign in to\n" {
			t.Errorf("login %v: %d %q %q", args, code, out.String(), errOut.String())
		}
		out.Reset()
		errOut.Reset()
		if code := d.logoutCmd(args, &out, &errOut); code != 1 || out.Len() != 0 ||
			errOut.String() != "logout: context \"work\" is local: there is nothing to sign out of\n" {
			t.Errorf("logout %v: %d %q %q", args, code, out.String(), errOut.String())
		}
	}
}

func localMCP(t *testing.T, d tuiDeps, extra ...string) (cs *mcp.ClientSession, run func(name string, args map[string]any) (string, bool)) {
	t.Helper()
	cl, _, _ := startMCP(t, append([]string{"--context", "work"}, extra...), d)
	return cl, func(name string, args map[string]any) (string, bool) { return toolText(t, cl, name, args) }
}

func TestMCPOnALocalContext(t *testing.T) {
	d := localDeps(t)
	runCtx(d, "add", "work", "--local", "--name", "Sam", "--timezone", "Europe/London")
	cs, call := localMCP(t, d)
	_ = cs

	msg, isErr := call("whoami", nil)
	if isErr || !strings.Contains(msg, `"name":"Sam"`) || !strings.Contains(msg, `"timezone":"Europe/London"`) ||
		!strings.Contains(msg, `"today":"2026-11-26"`) || !strings.Contains(msg, `"name":"work"`) || strings.Contains(msg, "queued_writes\":1") {
		t.Fatalf("whoami: %v %s", isErr, msg)
	}
	if _, err := os.Stat(d.localDir); !os.IsNotExist(err) {
		t.Fatal("reading created the file")
	}
	if msg, isErr := call("today", nil); isErr || strings.Contains(msg, "error") {
		t.Fatalf("empty today: %v %s", isErr, msg)
	}

	msg, isErr = call("add_task", map[string]any{"title": "Dentist", "date": "today", "time": "14:30"})
	if isErr || !strings.Contains(msg, `"status":"done"`) || !strings.Contains(msg, "Dentist") {
		t.Fatalf("add_task: %v %s", isErr, msg)
	}
	var added struct {
		Task struct{ ID string }
	}
	if err := json.Unmarshal([]byte(msg), &added); err != nil || len(added.Task.ID) != 15 {
		t.Fatalf("id: %s", msg)
	}
	if fi, err := os.Stat(localFile(d, "work")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file not created 0600: %v %v", fi, err)
	}
	if msg, _ := call("today", nil); !strings.Contains(msg, "Dentist") || !strings.Contains(msg, "14:30") {
		t.Fatalf("today: %s", msg)
	}
	if msg, isErr := call("edit_task", map[string]any{"id": added.Task.ID, "title": "Dentist (moved)"}); isErr || !strings.Contains(msg, "moved") {
		t.Fatalf("edit: %v %s", isErr, msg)
	}
	if msg, isErr := call("complete", map[string]any{"id": added.Task.ID}); isErr || !strings.Contains(msg, `"status":"done"`) {
		t.Fatalf("complete: %v %s", isErr, msg)
	}
	if msg, isErr := call("list_tasks", map[string]any{"include_done": true}); isErr || !strings.Contains(msg, "moved") {
		t.Fatalf("list: %v %s", isErr, msg)
	}
	// the file really holds it (the TUI would see it)
	st, err := localstore.Open(localstore.Options{Path: localFile(d, "work"), Context: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetTask(context.Background(), added.Task.ID); err != nil || got.Title != "Dentist (moved)" || got.Status != "done" {
		t.Fatalf("file: %+v %v", got, err)
	}
	if msg, isErr := call("delete_task", map[string]any{"id": added.Task.ID}); isErr {
		t.Fatalf("delete: %s", msg)
	}
	if _, err := st.GetTask(context.Background(), added.Task.ID); err == nil {
		t.Fatal("delete not saved")
	}
	if msg, isErr := call("get_task", map[string]any{"id": added.Task.ID}); !isErr || !strings.Contains(msg, "no such task") {
		t.Fatalf("get after delete: %v %s", isErr, msg)
	}
}

func TestMCPSeesChangesFromAnotherProcess(t *testing.T) {
	d := localDeps(t)
	runCtx(d, "add", "work", "--local", "--timezone", "UTC")
	_, call := localMCP(t, d)
	call("add_task", map[string]any{"title": "First"})
	other, err := localstore.Open(localstore.Options{Path: localFile(d, "work"), Context: "work", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.CreateTask(context.Background(), map[string]any{"title": "Added by the TUI", "assignee": []string{other.Me().ID}}); err != nil {
		t.Fatal(err)
	}
	if msg, _ := call("list_tasks", nil); !strings.Contains(msg, "Added by the TUI") || !strings.Contains(msg, "First") {
		t.Fatalf("list: %s", msg)
	}
}

func TestMCPReadOnlyOnALocalContextCreatesNothing(t *testing.T) {
	d := localDeps(t)
	runCtx(d, "add", "work", "--local")
	cs, call := localMCP(t, d, "--read-only")
	_ = cs
	if n := toolCount(t, cs); n != 6 {
		t.Fatalf("%d tools", n)
	}
	for _, tool := range []string{"whoami", "list_members", "today", "list_tasks", "updates"} {
		if msg, isErr := call(tool, nil); isErr {
			t.Errorf("%s: %s", tool, msg)
		}
	}
	if _, err := os.Stat(d.localDir); !os.IsNotExist(err) {
		t.Fatal("a read-only server created the tasks directory")
	}
	if _, err := os.Stat(localFile(d, "work")); !os.IsNotExist(err) {
		t.Fatal("a read-only server created the tasks file")
	}
}

func TestMCPOnABadLocalFileSaysSoAndLeavesItAlone(t *testing.T) {
	d := localDeps(t)
	runCtx(d, "add", "work", "--local")
	if err := os.MkdirAll(d.localDir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"version":9}`
	if err := os.WriteFile(localFile(d, "work"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, call := localMCP(t, d)
	for _, tool := range []string{"whoami", "today"} {
		if msg, isErr := call(tool, nil); !isErr || !strings.Contains(msg, "work.json") {
			t.Errorf("%s: %v %s", tool, isErr, msg)
		}
	}
	if msg, isErr := call("add_task", map[string]any{"title": "x"}); !isErr || !strings.Contains(msg, "work.json") {
		t.Errorf("add: %v %s", isErr, msg)
	}
	if got, _ := os.ReadFile(localFile(d, "work")); string(got) != body {
		t.Fatal("the bad file was changed")
	}
}

func TestLocalTimezoneLocalInContextsFileIsRefused(t *testing.T) {
	d := localDeps(t)
	writeContexts(t, d, `{"version":1,"contexts":{"work":{"kind":"local","timezone":"Local"}}}`)
	_, code, stderr := startOnly(t, []string{"--context", "work"}, d)
	if code != 1 || !strings.Contains(stderr, `context "work": unknown time zone "Local"`) {
		t.Fatalf("%d %q", code, stderr)
	}
}

// Errors name files, and a path can hold anything: nothing from it may reach
// the terminal as an escape sequence.
func TestStartErrorsAreSanitised(t *testing.T) {
	d := localDeps(t)
	d.localDir = filepath.Join(t.TempDir(), "evil\x1b]0;pwned\x07dir")
	runCtx(d, "add", "work", "--local")
	if err := os.MkdirAll(d.localDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localFile(d, "work"), []byte(`{"version":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	d.start = func(ui.Config) error { t.Fatal("started"); return nil }
	if code := runTUIWith([]string{"--context", "work"}, &errOut, d); code != 1 || !strings.Contains(errOut.String(), "unsupported version") {
		t.Fatalf("%d %q", code, errOut.String())
	}
	if strings.ContainsAny(errOut.String(), "\x1b\x07") {
		t.Fatalf("control characters reached stderr: %q", errOut.String())
	}
	errOut.Reset()
	if code := runMCPWith(context.Background(), []string{"--context", "nope\x1b"}, nopCloser(), &bytes.Buffer{}, &errOut, d); code == 0 || strings.ContainsAny(errOut.String(), "\x1b\x07") {
		t.Fatalf("mcp: %d %q", code, errOut.String())
	}
}
