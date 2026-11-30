package main

// Step 1 of §11 at the command line: how a context is chosen (§11.2) and the
// `context`, `login` and `logout` subcommands (§11.3). Every file is under a
// temp dir; the auth store is in memory or a file there; the only server is an
// httptest one.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vandag/tui/internal/authstore"
	"vandag/tui/internal/cache"
	"vandag/tui/internal/contexts"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/seenstore"
	"vandag/tui/internal/serverstate"
	"vandag/tui/internal/ui"
	"vandag/tui/internal/writequeue"
)

// ctxDeps is a tuiDeps whose every file is under a fresh temp dir.
func ctxDeps(t *testing.T) tuiDeps {
	t.Helper()
	dir := t.TempDir()
	return tuiDeps{store: newMemStore("", ""), newClient: pbapi.New,
		contextsPath: filepath.Join(dir, "vandag", "contexts.json"), statePath: filepath.Join(dir, "state.json"),
		queuePath: filepath.Join(dir, "queue.json"), cachePath: filepath.Join(dir, "cache.json"),
		seenPath: filepath.Join(dir, "seen.json"), localDir: filepath.Join(dir, "local"),
		keysPath: filepath.Join(dir, "vandag", "keys.json")}
}

func writeContexts(t *testing.T, d tuiDeps, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(d.contextsPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.contextsPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const twoContexts = `{"version":1,"current":"home","contexts":{
  "home":{"kind":"server","server":"https://pb.example.com"},
  "work":{"kind":"server","server":"https://work.example.com"},
  "solo":{"kind":"local"}}}`

func TestResolutionPrecedence(t *testing.T) {
	type want struct {
		name, base, prefill string
		err                 string // substring; "" = none
		code                int    // exit code when err != ""
	}
	tests := []struct {
		name  string
		file  string // contexts file body; "" = none
		state string // last server; "" = none
		req   ctxRequest
		want  want
	}{
		{"--server beats the file", twoContexts, "", ctxRequest{Server: "https://flag.example.com/", ServerSrc: "--server"},
			want{base: "https://flag.example.com", prefill: "https://flag.example.com"}},
		{"$VANDAG_SERVER beats current", twoContexts, "", ctxRequest{Server: "https://env.example.com", ServerSrc: "VANDAG_SERVER"},
			want{base: "https://env.example.com", prefill: "https://env.example.com"}},
		{"--server and --context are a usage error", twoContexts, "", ctxRequest{Server: "https://a.example.com", ServerSrc: "--server", Context: "work", ContextSrc: "--context"},
			want{err: "--server and --context cannot be combined", code: 2}},
		{"--context beats $VANDAG_SERVER", twoContexts, "", ctxRequest{Server: "https://a.example.com", ServerSrc: "VANDAG_SERVER", Context: "work", ContextSrc: "--context"},
			want{name: "work", base: "https://work.example.com", prefill: "https://work.example.com"}},
		{"--server beats $VANDAG_CONTEXT", twoContexts, "", ctxRequest{Server: "https://a.example.com", ServerSrc: "--server", Context: "work", ContextSrc: "VANDAG_CONTEXT"},
			want{base: "https://a.example.com", prefill: "https://a.example.com"}},
		{"the two variables together are a usage error", twoContexts, "", ctxRequest{Server: "https://a.example.com", ServerSrc: "VANDAG_SERVER", Context: "work", ContextSrc: "VANDAG_CONTEXT"},
			want{err: "$VANDAG_SERVER and $VANDAG_CONTEXT cannot be combined", code: 2}},
		{"an unusable --server is a usage error", twoContexts, "", ctxRequest{Server: "http://example.com", ServerSrc: "--server"},
			want{err: "--server must use https", code: 2}},
		{"--context beats current", twoContexts, "", ctxRequest{Context: "work", ContextSrc: "--context"},
			want{name: "work", base: "https://work.example.com", prefill: "https://work.example.com"}},
		{"$VANDAG_CONTEXT beats current", twoContexts, "", ctxRequest{Context: "work", ContextSrc: "VANDAG_CONTEXT"},
			want{name: "work", base: "https://work.example.com", prefill: "https://work.example.com"}},
		{"an unknown context lists the known ones", twoContexts, "", ctxRequest{Context: "nope", ContextSrc: "--context"},
			want{err: "known contexts: home, solo, work", code: 1}},
		{"a bad name is refused with the rule", twoContexts, "", ctxRequest{Context: "../x", ContextSrc: "--context"},
			want{err: "lowercase letters, digits or hyphens", code: 1}},
		{"a local context opens on its file", twoContexts, "", ctxRequest{Context: "solo", ContextSrc: "--context"},
			want{name: "solo"}},
		{"current from the file", twoContexts, "https://last.example.com", ctxRequest{},
			want{name: "home", base: "https://pb.example.com", prefill: "https://pb.example.com"}},
		{"a local current opens on its file", `{"version":1,"current":"solo","contexts":{"solo":{"kind":"local"}}}`, "", ctxRequest{},
			want{name: "solo"}},
		{"a local context with an unknown time zone is an error naming the context",
			`{"version":1,"contexts":{"solo":{"kind":"local","timezone":"Mars/Base"}}}`, "", ctxRequest{Context: "solo", ContextSrc: "--context"},
			want{err: `context "solo": unknown time zone "Mars/Base"`, code: 1}},
		{"derived default from the last server", "", "https://last.example.com", ctxRequest{},
			want{name: "default", base: "https://last.example.com", prefill: "https://last.example.com"}},
		{"derived default that is not usable only prefills", "", "http://insecure.example.com", ctxRequest{},
			want{name: "default", prefill: "http://insecure.example.com"}},
		{"a current whose server is not usable only prefills",
			`{"version":1,"current":"a","contexts":{"a":{"kind":"server","server":"http://insecure.example.com"}}}`, "", ctxRequest{},
			want{name: "a", prefill: "http://insecure.example.com"}},
		{"the same one asked for by name is an error",
			`{"version":1,"current":"a","contexts":{"a":{"kind":"server","server":"http://insecure.example.com"}}}`, "", ctxRequest{Context: "a", ContextSrc: "--context"},
			want{err: "must use https", code: 1}},
		{"nothing at all: an empty field", "", "", ctxRequest{}, want{}},
		{"a file with no current falls back to the remembered server for the field only",
			`{"version":1,"contexts":{}}`, "https://last.example.com", ctxRequest{}, want{prefill: "https://last.example.com"}},
		{"a bad file is an error that names it", `{"version":9}`, "", ctxRequest{}, want{err: "contexts.json", code: 1}},
		{"an ad-hoc server does not depend on a bad file", `{"version":9}`, "", ctxRequest{Server: "https://a.example.com", ServerSrc: "--server"},
			want{base: "https://a.example.com", prefill: "https://a.example.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := ctxDeps(t)
			if tt.file != "" {
				writeContexts(t, d, tt.file)
			}
			if tt.state != "" {
				if err := (serverstate.Store{Path: d.statePath}).Save(tt.state); err != nil {
					t.Fatal(err)
				}
			}
			got, err := d.resolveContext(tt.req)
			if tt.want.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.want.err) {
					t.Fatalf("err = %v, want containing %q", err, tt.want.err)
				}
				if exitCode(err) != tt.want.code {
					t.Fatalf("exit code %d, want %d", exitCode(err), tt.want.code)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Name != tt.want.name || got.Base != tt.want.base || got.Prefill != tt.want.prefill {
				t.Fatalf("got name=%q base=%q prefill=%q, want %+v", got.Name, got.Base, got.Prefill, tt.want)
			}
			// resolving never creates the file
			if tt.file == "" {
				if _, err := os.Stat(d.contextsPath); !os.IsNotExist(err) {
					t.Fatalf("resolution created the contexts file: %v", err)
				}
			}
		})
	}
}

// The TUI and mcp read --context and $VANDAG_CONTEXT, and exit 2 on a server
// together with a context.
func TestContextFlagOnTheTUI(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	d := ctxDeps(t)
	writeContexts(t, d, twoContexts)

	cfg, code, _ := startOnly(t, []string{"--context", "work"}, d)
	if code != 0 || cfg.Connect.Server != "https://work.example.com" || cfg.Contexts.Name != "work" {
		t.Fatalf("--context: %d %+v", code, cfg.Connect)
	}
	t.Setenv("VANDAG_CONTEXT", "work")
	cfg, _, _ = startOnly(t, nil, d)
	if cfg.Contexts.Name != "work" {
		t.Fatalf("$VANDAG_CONTEXT: %q", cfg.Contexts.Name)
	}
	cfg, _, _ = startOnly(t, []string{"--context", "home"}, d) // the flag beats the variable
	if cfg.Contexts.Name != "home" {
		t.Fatalf("flag vs env: %q", cfg.Contexts.Name)
	}
	t.Setenv("VANDAG_CONTEXT", "")

	_, code, stderr := startOnly(t, []string{"--server", "https://a.example.com", "--context", "work"}, d)
	if code != 2 || !strings.Contains(stderr, "cannot be combined") {
		t.Fatalf("both: %d %q", code, stderr)
	}
	_, code, stderr = startOnly(t, []string{"--context", "nope"}, d)
	if code != 1 || !strings.Contains(stderr, "known contexts") {
		t.Fatalf("unknown: %d %q", code, stderr)
	}
	cfg, code, _ = startOnly(t, []string{"--context", "solo"}, d)
	if code != 0 || cfg.Connect != nil || cfg.ConnectFirst || cfg.Contexts.Name != "solo" {
		t.Fatalf("local: %d %+v", code, cfg)
	}
}

func TestContextFlagOnMCP(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	api := newMCPAPI(t)
	d := mcpDeps(t.TempDir(), newMemStore(api.srv.URL, fakeJWT(mcpUser)))
	writeContexts(t, d, `{"version":1,"current":"other","contexts":{
	  "other":{"kind":"server","server":"https://other.example.com"},
	  "home":{"kind":"server","server":"`+api.srv.URL+`"},
	  "solo":{"kind":"local"}}}`)
	cs, _, _ := startMCP(t, []string{"--context", "home"}, d)
	if msg, isErr := toolText(t, cs, "whoami", nil); isErr || !strings.Contains(msg, "Alex") {
		t.Fatalf("--context home: %v %s", isErr, msg)
	}
	// the usage and error exits
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--context", "home", "--server", api.srv.URL}, 2, "cannot be combined"},
		{[]string{"--context", "nope"}, 1, "known contexts: home, other, solo"},
	} {
		var out, errOut bytes.Buffer
		code := runMCPWith(context.Background(), c.args, nopCloser(), &out, &errOut, d)
		if code != c.code || !strings.Contains(errOut.String(), c.want) || out.Len() != 0 {
			t.Errorf("%v: code %d stdout %q stderr %q", c.args, code, out.String(), errOut.String())
		}
	}
}

// ---- `context` --------------------------------------------------------------

func runCtx(d tuiDeps, args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = d.contextCmd(args, &o, &e)
	return code, o.String(), e.String()
}

func TestContextList(t *testing.T) {
	d := ctxDeps(t)
	code, out, _ := runCtx(d)
	if code != 0 || !strings.Contains(out, "No contexts yet") {
		t.Fatalf("empty: %d %q", code, out)
	}
	if _, err := os.Stat(d.contextsPath); !os.IsNotExist(err) {
		t.Fatalf("listing created the file: %v", err)
	}
	// derived default
	if err := (serverstate.Store{Path: d.statePath}).Save("https://last.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := runCtx(d); !strings.Contains(out, "* default") || !strings.Contains(out, "https://last.example.com") || !strings.Contains(out, "last server you signed in to") {
		t.Fatalf("derived: %q", out)
	}
	if _, err := os.Stat(d.contextsPath); !os.IsNotExist(err) {
		t.Fatalf("listing created the file: %v", err)
	}
	writeContexts(t, d, twoContexts)
	_, out, _ = runCtx(d)
	for _, want := range []string{"* home", "server  https://pb.example.com", "  work", "  solo", "local"} {
		if !strings.Contains(out, want) {
			t.Errorf("list lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "* work") || strings.Contains(out, "last server") {
		t.Errorf("list:\n%s", out)
	}
	// a bad file is one line naming the file, exit 1
	writeContexts(t, d, `{"version":3}`)
	if code, _, errOut := runCtx(d); code != 1 || !strings.Contains(errOut, d.contextsPath) || strings.Count(errOut, "\n") != 1 {
		t.Fatalf("bad file: %d %q", code, errOut)
	}
}

func TestContextAddUseRm(t *testing.T) {
	d := ctxDeps(t)
	load := func() contexts.File {
		f, err := d.contextStore().Load()
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	if code, out, errOut := runCtx(d, "add", "home", "--server", "https://pb.example.com/"); code != 0 || !strings.Contains(out, "Added context home") {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	if st, err := os.Stat(d.contextsPath); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", st, err)
	}
	if f := load(); f.Current != "home" || f.Contexts["home"].Server != "https://pb.example.com" {
		t.Fatalf("after add: %+v", f)
	}
	// flags may come before the name too
	if code, _, errOut := runCtx(d, "add", "--server", "https://work.example.com", "work"); code != 0 {
		t.Fatalf("add flags first: %d %q", code, errOut)
	}
	if f := load(); f.Current != "home" || len(f.Contexts) != 2 {
		t.Fatalf("a second add changed current: %+v", f)
	}
	if code, out, _ := runCtx(d, "use", "work"); code != 0 || !strings.Contains(out, "Current context: work") || load().Current != "work" {
		t.Fatalf("use: %d %q", code, out)
	}
	code, out, errOut := runCtx(d, "rm", "work")
	if code != 1 || !strings.Contains(errOut, "current") || len(load().Contexts) != 2 || out != "" {
		t.Fatalf("rm current: %d %q %q", code, out, errOut)
	}
	code, out, _ = runCtx(d, "rm", "home")
	if code != 0 || !strings.Contains(out, "Removed context home") || !strings.Contains(out, "still signed in") || len(load().Contexts) != 1 {
		t.Fatalf("rm: %d %q", code, out)
	}
}

func TestContextSubcommandErrors(t *testing.T) {
	d := ctxDeps(t)
	writeContexts(t, d, twoContexts)
	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"add without a name", []string{"add", "--server", "https://a.example.com"}, 2, "needs a context NAME"},
		{"add without a server", []string{"add", "x"}, 2, "needs --server"},
		{"add with a bad name", []string{"add", "Bad_Name", "--server", "https://a.example.com"}, 2, "lowercase letters, digits or hyphens"},
		{"add with an escape in the name", []string{"add", "x\x1b[2J", "--server", "https://a.example.com"}, 2, `"x\x1b[2J"`},
		{"add with a plain-http server", []string{"add", "x", "--server", "http://example.com"}, 2, "must use https"},
		{"add with a bad scheme", []string{"add", "x", "--server", "ftp://example.com"}, 2, "--server"},
		{"add a name that exists", []string{"add", "home", "--server", "https://a.example.com"}, 1, "already exists"},
		{"use an unknown name", []string{"use", "nope"}, 1, "known contexts: home, solo, work"},
		{"rm an unknown name", []string{"rm", "nope"}, 1, "known contexts"},
		{"use without a name", []string{"use"}, 2, "needs a context NAME"},
		{"extra argument", []string{"use", "home", "extra"}, 2, "unexpected argument"},
		{"unknown subcommand", []string{"frobnicate"}, 2, "unknown context command"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, _ := os.ReadFile(d.contextsPath)
			code, out, errOut := runCtx(d, tt.args...)
			if code != tt.code || !strings.Contains(errOut, tt.want) || out != "" {
				t.Fatalf("code %d (want %d) stdout %q stderr %q (want containing %q)", code, tt.code, out, errOut, tt.want)
			}
			if strings.Contains(errOut, "\x1b") {
				t.Errorf("a raw escape reached stderr: %q", errOut)
			}
			if after, _ := os.ReadFile(d.contextsPath); !bytes.Equal(before, after) {
				t.Fatal("a failed command changed the file")
			}
		})
	}
	// and the dispatcher knows the command
	var out, errOut bytes.Buffer
	if code := run([]string{"context", "frobnicate"}, &out, &errOut); code != 2 {
		t.Errorf("run context: %d", code)
	}
}

// ---- login --------------------------------------------------------------------

func runLogin(t *testing.T, d tuiDeps, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	code = d.loginCmd(context.Background(), args, &o, &e)
	return code, o.String(), e.String()
}

func loginDeps2(t *testing.T) (tuiDeps, *fakeAPI, *authstore.FileStore) {
	t.Helper()
	d := ctxDeps(t)
	api := newFakeAPI(t, tokenReply{})
	store := authstore.NewFileStore(filepath.Join(t.TempDir(), "auth.json"))
	d.store = store
	d.open = (&recordingOpener{}).open
	return d, api, store
}

func TestLoginWithServerAndContextCreatesAndSelectsIt(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	d, api, store := loginDeps2(t)
	writeContexts(t, d, `{"version":1,"current":"home","contexts":{"home":{"kind":"server","server":"https://pb.example.com","household":"hh0000000000001"}}}`)

	code, out, errOut := runLogin(t, d, "--context", "work", "--server", api.srv.URL)
	if code != 0 {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if strings.Contains(out+errOut, testToken) {
		t.Fatal("token printed")
	}
	if c, err := store.Load(api.srv.URL); err != nil || c.Token != testToken {
		t.Fatalf("token not saved: %v", err)
	}
	f, err := d.contextStore().Load()
	if err != nil || f.Current != "work" || f.Contexts["work"].Server != api.srv.URL || len(f.Contexts) != 2 {
		t.Fatalf("file: %+v %v", f, err)
	}
	if raw, _ := os.ReadFile(d.contextsPath); !strings.Contains(string(raw), "hh0000000000001") {
		t.Fatal("another context's space was lost")
	}
}

func TestLoginUpdatesAnExistingContext(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	d, api, _ := loginDeps2(t)
	writeContexts(t, d, `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"https://pb.example.com"},
	  "work":{"kind":"server","server":"https://old.example.com"}}}`)
	if code, _, errOut := runLogin(t, d, "--context", "work", "--server", api.srv.URL); code != 0 {
		t.Fatalf("%d %q", code, errOut)
	}
	f, _ := d.contextStore().Load()
	if f.Current != "work" || f.Contexts["work"].Server != api.srv.URL {
		t.Fatalf("%+v", f)
	}
}

func TestLoginWithOnlyAServerAddsDefault(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	// no file at all: `default` on that server, current
	d, api, _ := loginDeps2(t)
	if code, out, errOut := runLogin(t, d, "--server", api.srv.URL); code != 0 || !strings.Contains(out, "Signed in as pat@example.com") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	f, err := d.contextStore().Load()
	if err != nil || f.Derived || f.Current != "default" || f.Contexts["default"].Server != api.srv.URL {
		t.Fatalf("no file: %+v %v", f, err)
	}
	// a second sign-in to the same server adds nothing
	before, _ := os.ReadFile(d.contextsPath)
	if code, _, _ := runLogin(t, d, "--server", api.srv.URL); code != 0 {
		t.Fatal(code)
	}
	if after, _ := os.ReadFile(d.contextsPath); !bytes.Equal(before, after) {
		t.Fatalf("rewritten:\n%s", after)
	}
	// default is taken by another server: default-2, and it becomes current
	d, api, _ = loginDeps2(t)
	writeContexts(t, d, `{"version":1,"current":"default","contexts":{"default":{"kind":"server","server":"https://pb.example.com"}}}`)
	if code, _, errOut := runLogin(t, d, "--server", api.srv.URL); code != 0 {
		t.Fatalf("%d %q", code, errOut)
	}
	if f, _ := d.contextStore().Load(); f.Current != "default-2" || f.Contexts["default-2"].Server != api.srv.URL || len(f.Contexts) != 2 {
		t.Fatalf("%+v", f)
	}
	// a named context already on the server: no default, current untouched
	d, api, _ = loginDeps2(t)
	writeContexts(t, d, `{"version":1,"current":"other","contexts":{"other":{"kind":"server","server":"https://o.example.com"},"mine":{"kind":"server","server":"`+api.srv.URL+`"}}}`)
	before, _ = os.ReadFile(d.contextsPath)
	if code, _, _ := runLogin(t, d, "--server", api.srv.URL); code != 0 {
		t.Fatal(code)
	}
	if after, _ := os.ReadFile(d.contextsPath); !bytes.Equal(before, after) {
		t.Fatalf("rewritten:\n%s", after)
	}
}

func TestLoginWithOnlyAContextUsesItsServer(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	d, api, store := loginDeps2(t)
	writeContexts(t, d, `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"https://pb.example.com"},
	  "work":{"kind":"server","server":"`+api.srv.URL+`"}}}`)
	before, _ := os.ReadFile(d.contextsPath)
	if code, _, errOut := runLogin(t, d, "--context", "work"); code != 0 {
		t.Fatalf("%d %q", code, errOut)
	}
	if _, err := store.Load(api.srv.URL); err != nil {
		t.Fatalf("not signed in to the context's server: %v", err)
	}
	if after, _ := os.ReadFile(d.contextsPath); !bytes.Equal(before, after) {
		t.Fatal("--context alone must not rewrite the file")
	}
	// with neither flag, the current context
	d2, api2, store2 := loginDeps2(t)
	writeContexts(t, d2, `{"version":1,"current":"work","contexts":{"work":{"kind":"server","server":"`+api2.srv.URL+`"}}}`)
	if code, _, errOut := runLogin(t, d2); code != 0 {
		t.Fatalf("%d %q", code, errOut)
	}
	if _, err := store2.Load(api2.srv.URL); err != nil {
		t.Fatalf("current context: %v", err)
	}
}

func TestLoginErrors(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	d, api, store := loginDeps2(t)
	writeContexts(t, d, twoContexts)
	before, _ := os.ReadFile(d.contextsPath)
	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"unknown context", []string{"--context", "nope"}, 1, "known contexts: home, solo, work"},
		{"local context", []string{"--context", "solo"}, 1, `login: context "solo" is local: there is nothing to sign in to`},
		{"local context with a server is refused before signing in", []string{"--context", "solo", "--server", api.srv.URL}, 1, "local context"},
		{"bad name", []string{"--context", "Bad Name", "--server", api.srv.URL}, 2, "lowercase letters, digits or hyphens"},
		{"plain http server", []string{"--context", "x", "--server", "http://example.com"}, 2, "must use https"},
		{"extra argument", []string{"stray"}, 2, "unexpected argument"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, out, errOut := runLogin(t, d, tt.args...)
			if code != tt.code || !strings.Contains(errOut, tt.want) || strings.Contains(out, "Signed in") {
				t.Fatalf("code %d (want %d) out %q err %q", code, tt.code, out, errOut)
			}
			if _, err := store.Load(api.srv.URL); err == nil {
				t.Fatal("a token was saved")
			}
			if after, _ := os.ReadFile(d.contextsPath); !bytes.Equal(before, after) {
				t.Fatal("the file changed")
			}
		})
	}
	// a failed sign-in leaves the file alone
	denied := newFakeAPI(t, tokenReply{status: 400, code: "access_denied"})
	code, _, errOut := runLogin(t, d, "--context", "fresh", "--server", denied.srv.URL)
	if code != 1 || !strings.Contains(errOut, "denied") {
		t.Fatalf("denied: %d %q", code, errOut)
	}
	if after, _ := os.ReadFile(d.contextsPath); !bytes.Equal(before, after) {
		t.Fatal("a denied sign-in changed the file")
	}
}

// ---- logout -------------------------------------------------------------------

// account is one signed-in user with their per-user files under a temp dir.
type account struct {
	d     tuiDeps
	store *memStore
	base  string
	user  string
}

func newAccount(t *testing.T) *account {
	t.Helper()
	d := ctxDeps(t)
	base := "https://pb.example.com"
	a := &account{d: d, base: base, user: "u1", store: newMemStore(base, fakeJWT("u1"))}
	a.d.store = a.store
	// the account's local copy: cache, seen stamp, queue
	if err := cache.New(d.cachePath).Save(cache.Snapshot{Me: "m1", Household: domain.Household{ID: "h1"}}); err != nil {
		t.Fatal(err)
	}
	if err := seenstore.New(d.seenPath, base, "u1").SetLastSeen(111); err != nil {
		t.Fatal(err)
	}
	if err := seenstore.New(d.seenPath, base, "u2").SetLastSeen(222); err != nil { // someone else's
		t.Fatal(err)
	}
	return a
}

func (a *account) queue(t *testing.T, n int) {
	t.Helper()
	q, err := writequeue.Open(a.d.queuePath)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if _, err := q.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "x"}); err != nil {
			t.Fatal(err)
		}
	}
}

func (a *account) exists(path string) bool { _, err := os.Stat(path); return err == nil }

func runLogout(d tuiDeps, args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = d.logoutCmd(args, &o, &e)
	return code, o.String(), e.String()
}

func TestLogoutRemovesTheAccountsLocalCopy(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	a := newAccount(t)
	writeContexts(t, a.d, `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"`+a.base+`"},
	  "kids":{"kind":"server","server":"`+a.base+`"},
	  "work":{"kind":"server","server":"https://work.example.com"}}}`)
	a.queue(t, 0) // an empty queue file exists
	code, out, errOut := runLogout(a.d)
	if code != 0 || errOut != "" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	for _, want := range []string{"Signed out of home (" + a.base + ") on this machine.", "kids"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "work") || strings.Contains(out, "revoked") || strings.Contains(out, testToken) || strings.Contains(out, "eyJ") {
		t.Errorf("output:\n%s", out)
	}
	if _, err := a.store.Load(a.base); err == nil {
		t.Error("token still there")
	}
	if a.exists(a.d.cachePath) {
		t.Error("cache file still there")
	}
	if a.exists(a.d.queuePath) || a.exists(a.d.queuePath+".lock") {
		t.Error("queue file still there")
	}
	// the seen stamp is kept: removing it flagged every task by someone else
	// as new after signing back in
	if ms, _ := seenstore.New(a.d.seenPath, a.base, "u1").LastSeen(); ms == 0 {
		t.Error("seen stamp was removed")
	}
	if ms, _ := seenstore.New(a.d.seenPath, a.base, "u2").LastSeen(); ms != 222 {
		t.Error("another user's seen stamp was removed")
	}
	// the contexts file is untouched: logout does not remove contexts
	if f, _ := a.d.contextStore().Load(); len(f.Contexts) != 3 {
		t.Errorf("contexts: %+v", f)
	}
	// and again: nothing to do, still success
	if code, out, _ := runLogout(a.d); code != 0 || !strings.Contains(out, "Not signed in") {
		t.Fatalf("second logout: %d %q", code, out)
	}
}

func TestLogoutRefusesWithQueuedChangesUnlessForced(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	a := newAccount(t)
	a.queue(t, 2)
	args := []string{"--server", a.base}
	code, out, errOut := runLogout(a.d, args...)
	if code != 1 || out != "" || !strings.Contains(errOut, "2 changes are still waiting to be sent") || !strings.Contains(errOut, "--force") || !strings.Contains(errOut, "online") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if _, err := a.store.Load(a.base); err != nil {
		t.Error("the token was deleted although logout refused")
	}
	if !a.exists(a.d.cachePath) || writequeue.Peek(a.d.queuePath) != 2 {
		t.Error("something was deleted although logout refused")
	}
	if ms, _ := seenstore.New(a.d.seenPath, a.base, "u1").LastSeen(); ms != 111 {
		t.Error("seen stamp deleted although logout refused")
	}
	// one change reads in the singular
	a2 := newAccount(t)
	a2.queue(t, 1)
	if _, _, errOut := runLogout(a2.d, "--server", a2.base); !strings.Contains(errOut, "1 change is still waiting to be sent") {
		t.Fatalf("singular: %q", errOut)
	}

	code, out, errOut = runLogout(a.d, append(args, "--force")...)
	if code != 0 || errOut != "" || !strings.Contains(out, "Deleted 2 unsent changes.") {
		t.Fatalf("force: %d %q %q", code, out, errOut)
	}
	if _, err := a.store.Load(a.base); err == nil {
		t.Error("token still there after --force")
	}
	if a.exists(a.d.queuePath) || a.exists(a.d.cachePath) {
		t.Error("files still there after --force")
	}
}

func TestLogoutResolutionAndErrors(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	a := newAccount(t)
	writeContexts(t, a.d, `{"version":1,"current":"work","contexts":{
	  "home":{"kind":"server","server":"`+a.base+`"},
	  "work":{"kind":"server","server":"https://work.example.com"},
	  "solo":{"kind":"local"}}}`)
	// current is `work`, which is not signed in: nothing happens to home's token
	if code, out, _ := runLogout(a.d); code != 0 || !strings.Contains(out, "Not signed in to https://work.example.com") {
		t.Fatalf("%d %q", code, out)
	}
	if _, err := a.store.Load(a.base); err != nil {
		t.Fatal("logout of the current context signed out another server")
	}
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--context", "nope"}, 1, "known contexts: home, solo, work"},
		{[]string{"--context", "solo"}, 1, `logout: context "solo" is local: there is nothing to sign out of`},
		{[]string{"--context", "home", "--server", a.base}, 2, "cannot be combined"},
		{[]string{"--server", "http://example.com"}, 2, "must use https"},
		{[]string{"stray"}, 2, "unexpected argument"},
		{[]string{"--nope"}, 2, "flag provided but not defined"},
	} {
		if code, out, errOut := runLogout(a.d, c.args...); code != c.code || !strings.Contains(errOut, c.want) || out != "" {
			t.Errorf("%v: %d %q %q", c.args, code, out, errOut)
		}
	}
	if _, err := a.store.Load(a.base); err != nil {
		t.Fatal("an error path deleted the token")
	}
	// --context names the context
	if code, out, _ := runLogout(a.d, "--context", "home"); code != 0 || !strings.Contains(out, "Signed out of home") {
		t.Fatalf("--context home: %d %q", code, out)
	}
	// no context, no server, no state: a usage error
	d := ctxDeps(t)
	if code, _, errOut := runLogout(d); code != 2 || !strings.Contains(errOut, "no context or server") {
		t.Fatalf("nothing: %d %q", code, errOut)
	}
	// the dispatcher knows the command (a bad flag is enough: nothing real is touched)
	var o, e bytes.Buffer
	if code := run([]string{"logout", "--nope"}, &o, &e); code != 2 {
		t.Errorf("run logout: %d", code)
	}
}

func TestLogoutOfATokenWithoutAUserIDStillSignsOut(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	a := newAccount(t)
	a.store.creds[a.base] = authstore.Creds{Server: a.base, Token: "not-a-jwt"}
	code, out, errOut := runLogout(a.d, "--server", a.base)
	if code != 0 || errOut != "" || !strings.Contains(out, "did not say which account") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if _, err := a.store.Load(a.base); err == nil {
		t.Error("token still there")
	}
	if strings.Contains(out, "not-a-jwt") {
		t.Error("token printed")
	}
}

// The Account screen's sign-out is logout --force, and a refresh still in
// flight when the session stops cannot save the token again.
func TestSignOutLocalSharesLogoutsBehaviour(t *testing.T) {
	a := newAccount(t)
	a.queue(t, 3)
	res, err := a.d.signOutLocal(a.base, false)
	var qe *queuedError
	if !errorsAs(err, &qe) || qe.n != 3 || res.SignedOut {
		t.Fatalf("%+v %v", res, err)
	}
	res, err = a.d.signOutLocal(a.base, true)
	if err != nil || !res.SignedOut || res.Queued != 3 {
		t.Fatalf("%+v %v", res, err)
	}
	if a.exists(a.d.queuePath) || a.exists(a.d.cachePath) {
		t.Error("local copy left")
	}
}

func TestStoppedRefresherDoesNotSaveTheToken(t *testing.T) {
	srv := refreshAPI(t, 200, linkedMembers)
	store := newMemStore(srv.URL, fakeJWT("u1"))
	client := pbapi.New(srv.URL)
	client.SetToken(fakeJWT("u1"))
	d := tuiDeps{store: store, newClient: pbapi.New}
	lv := d.live(context.Background(), srv.URL, client, "")
	_ = store.Delete(srv.URL) // the sign-out
	lv.stop()
	if err := lv.renew(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(srv.URL); err == nil {
		t.Fatal("a refresh after the session stopped saved the token again")
	}
}

// ---- the switch loop in runTUIWith ---------------------------------------------

// jwtAPI is refreshAPI with a refreshed token that names its user, as a real
// one does (so sign-out can find the account's files).
func jwtAPI(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/collections/users/auth-refresh", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"token": fakeJWT("u1"),
			"record": map[string]any{"id": "u1", "email": "alex@example.com", "household": "h1"}})
	})
	mux.HandleFunc("/api/collections/vandag_members/records", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": json.RawMessage(linkedMembers)})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func nopCloser() io.ReadCloser { return io.NopCloser(strings.NewReader("")) }

func errorsAs(err error, target any) bool { return errors.As(err, target) }

func TestSwitchLoopRunsStartUpAgainOnTheChosenContext(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	home, work := jwtAPI(t), jwtAPI(t)
	d := ctxDeps(t)
	writeContexts(t, d, `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"`+home+`"},"work":{"kind":"server","server":"`+work+`"},"solo":{"kind":"local"}}}`)
	store := newMemStore(home, fakeJWT("u1"))
	store.creds[work] = authstore.Creds{Server: work, Token: fakeJWT("u1")}
	d.store = store

	var seen []ui.Config
	d.start = func(cfg ui.Config) error {
		seen = append(seen, cfg)
		if len(seen) == 1 { // the person picks `work` on the Account screen
			if err := cfg.Contexts.Use("work"); err != nil {
				t.Errorf("Use: %v", err)
			}
			cfg.Contexts.Switch("work")
		}
		return nil
	}
	var errOut bytes.Buffer
	// the first run is on an explicit --server; the switch must not keep it
	if code := runTUIWith([]string{"--server", home}, &errOut, d); code != 0 {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	if len(seen) != 2 {
		t.Fatalf("start ran %d times, want 2", len(seen))
	}
	if seen[0].Contexts.Name != "" || seen[1].Contexts.Name != "work" || seen[1].Account.Server != work || seen[1].ConnectFirst {
		t.Fatalf("second run: name %q account %+v", seen[1].Contexts.Name, seen[1].Account)
	}
	if got := seen[1].Contexts.All; len(got) != 3 || got[0].Name != "home" {
		t.Fatalf("rows: %+v", got)
	}
	if f, _ := d.contextStore().Load(); f.Current != "work" {
		t.Fatalf("current = %q", f.Current)
	}
	if seen[1].Email != "alex@example.com" {
		t.Fatalf("email %q", seen[1].Email)
	}
}

func TestSwitchLoopEndsWhenNothingAsksForIt(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	srv := jwtAPI(t)
	d := ctxDeps(t)
	writeContexts(t, d, `{"version":1,"current":"home","contexts":{"home":{"kind":"server","server":"`+srv+`"}}}`)
	d.store = newMemStore(srv, fakeJWT("u1"))
	runs := 0
	d.start = func(ui.Config) error { runs++; return nil }
	if code := runTUIWith(nil, &bytes.Buffer{}, d); code != 0 || runs != 1 {
		t.Fatalf("code %d runs %d", code, runs)
	}
}

func TestSignOutFromTheAccountScreenLandsOnConnectForTheSameContext(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	srv := jwtAPI(t)
	d := ctxDeps(t)
	writeContexts(t, d, `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"`+srv+`"},"kids":{"kind":"server","server":"`+srv+`"}}}`)
	store := newMemStore(srv, fakeJWT("u1"))
	d.store = store
	var seen []ui.Config
	var shared []string
	d.start = func(cfg ui.Config) error {
		seen = append(seen, cfg)
		if len(seen) == 1 {
			shared = cfg.Contexts.Shared(cfg.Account.Server)
			if err := cfg.Contexts.SignOut(cfg.Account.Server); err != nil {
				t.Errorf("SignOut: %v", err)
			}
			cfg.Contexts.Switch("")
		}
		return nil
	}
	var errOut bytes.Buffer
	if code := runTUIWith(nil, &errOut, d); code != 0 {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	if len(shared) != 1 || shared[0] != "kids" {
		t.Fatalf("shared = %v", shared)
	}
	if len(seen) != 2 || !seen[1].ConnectFirst || seen[1].Connect.Server != srv || seen[1].Contexts.Name != "home" {
		t.Fatalf("after sign-out: %+v", seen)
	}
	if _, err := store.Load(srv); err == nil {
		t.Fatal("token still stored")
	}
}

func TestAdHocSessionCanSignOutAndComesBackToTheSameServer(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	srv := jwtAPI(t)
	d := ctxDeps(t)
	store := newMemStore(srv, fakeJWT("u1"))
	d.store = store
	var seen []ui.Config
	d.start = func(cfg ui.Config) error {
		seen = append(seen, cfg)
		if len(seen) == 1 {
			_ = cfg.Contexts.SignOut(cfg.Account.Server)
			cfg.Contexts.Switch("")
		}
		return nil
	}
	if code := runTUIWith([]string{"--server", srv}, &bytes.Buffer{}, d); code != 0 {
		t.Fatal(code)
	}
	if len(seen) != 2 || !seen[1].ConnectFirst || seen[1].Connect.Server != srv || seen[1].Contexts.Name != "" {
		t.Fatalf("%+v", seen)
	}
}

func TestSignOutThatCannotDeleteTheTokenReportsAnError(t *testing.T) {
	a := newAccount(t)
	d := a.d
	d.store = failingDelete{a.store}
	cc := d.contextConfig(target{Name: "home"}, &switchRequest{}, nil)
	if err := cc.SignOut(a.base); err == nil || !strings.Contains(err.Error(), "could not remove the saved sign-in") {
		t.Fatalf("err = %v", err)
	}
	if !a.exists(a.d.cachePath) {
		t.Error("data deleted although the token was not")
	}
}

type failingDelete struct{ *memStore }

func (failingDelete) Delete(string) error { return os.ErrPermission }

// ---- review fixes ---------------------------------------------------------------

// A queue file that cannot be read is not an empty queue: plain logout keeps
// it (and everything else) and says so; --force deletes it.
func TestLogoutRefusesAnUnreadableQueueUnlessForced(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	for name, body := range map[string]string{
		"corrupt":       "{nope",
		"newer version": `{"version":99,"entries":[{"action":"delete","record_id":"x"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			a := newAccount(t)
			if err := os.WriteFile(a.d.queuePath, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			code, out, errOut := runLogout(a.d, "--server", a.base)
			if code != 1 || out != "" || !strings.Contains(errOut, "cannot be read") || !strings.Contains(errOut, "--force") {
				t.Fatalf("%d %q %q", code, out, errOut)
			}
			if got, _ := os.ReadFile(a.d.queuePath); string(got) != body {
				t.Fatal("the unreadable queue was deleted or changed")
			}
			if _, err := a.store.Load(a.base); err != nil || !a.exists(a.d.cachePath) {
				t.Fatal("something else was deleted although logout refused")
			}
			if code, _, errOut := runLogout(a.d, "--server", a.base, "--force"); code != 0 || errOut != "" {
				t.Fatalf("force: %d %q", code, errOut)
			}
			if a.exists(a.d.queuePath) {
				t.Fatal("--force kept the queue")
			}
		})
	}
}

// slowSave is a store whose Save stops half-way until released, to hold a
// token refresh between "may I save?" and "saved".
type slowSave struct {
	*memStore
	saving  chan struct{}
	release chan struct{}
}

func (s slowSave) Save(c authstore.Creds) error {
	close(s.saving)
	<-s.release
	return s.memStore.Save(c)
}

// halt waits for a refresh that is saving its token, so the sign-out that
// follows deletes the token the refresh saved rather than being undone by it.
func TestHaltWaitsForARefreshThatIsSavingItsToken(t *testing.T) {
	srv := refreshAPI(t, 200, linkedMembers)
	store := slowSave{memStore: newMemStore(srv.URL, fakeJWT("u1")), saving: make(chan struct{}), release: make(chan struct{})}
	client := pbapi.New(srv.URL)
	client.SetToken(fakeJWT("u1"))
	d := tuiDeps{store: store, newClient: pbapi.New}
	lv := d.live(context.Background(), srv.URL, client, "")

	renewed := make(chan error, 1)
	go func() { renewed <- lv.renew(context.Background()) }()
	<-store.saving // the refresh is inside Save

	halted := make(chan struct{})
	go func() { lv.stop(); close(halted) }()
	select {
	case <-halted:
		t.Fatal("stop returned while a refresh was saving the token: a sign-out would then be undone by it")
	case <-time.After(150 * time.Millisecond):
	}
	close(store.release)
	<-halted
	if err := <-renewed; err != nil {
		t.Fatal(err)
	}
	_ = store.Delete(srv.URL)                              // the sign-out, after stop returned
	if err := lv.renew(context.Background()); err != nil { // and a refresh after stop saves nothing
		t.Fatal(err)
	}
	if _, err := store.Load(srv.URL); err == nil {
		t.Fatal("the token came back after sign-out")
	}
}

func TestSigningInToAnotherServerMovesTheNamedContext(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	newBase := jwtAPI(t)
	res := func() *pbapi.AuthResult {
		return &pbapi.AuthResult{Token: fakeJWT("u1"), Record: []byte(`{"id":"u1","email":"alex@example.com"}`)}
	}
	fresh := func(name, file string) (*connector, tuiDeps) {
		d := ctxDeps(t)
		d.store = newMemStore("", "")
		if file != "" {
			writeContexts(t, d, file)
		}
		return &connector{d: d, ctx: context.Background(), clients: map[string]*pbapi.Client{}, ctxName: name}, d
	}
	two := `{"version":1,"current":"home","contexts":{"home":{"kind":"server","server":"https://old.example.com","household":"hh0000000000001","note":"x"},"work":{"kind":"server","server":"https://work.example.com"}}}`

	cn, d := fresh("home", two)
	if _, err := cn.finish(context.Background(), newBase, res(), ui.Identity{}); err != nil {
		t.Fatal(err)
	}
	f, _ := d.contextStore().Load()
	if f.Contexts["home"].Server != newBase || f.Contexts["work"].Server != "https://work.example.com" || f.Current != "home" {
		t.Fatalf("%+v", f)
	}
	if raw, _ := os.ReadFile(d.contextsPath); !strings.Contains(string(raw), `"note": "x"`) || strings.Contains(string(raw), "hh0000000000001") {
		t.Fatalf("other fields must stay and the old server's space must go:\n%s", raw)
	}
	// the same server again: the file is not rewritten
	before, _ := os.ReadFile(d.contextsPath)
	if _, err := cn.finish(context.Background(), newBase, res(), ui.Identity{}); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(d.contextsPath); !bytes.Equal(before, after) {
		t.Fatal("rewritten for nothing")
	}
	// an ad-hoc session never writes the file
	cn, d = fresh("", two)
	before, _ = os.ReadFile(d.contextsPath)
	if _, err := cn.finish(context.Background(), newBase, res(), ui.Identity{}); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(d.contextsPath); !bytes.Equal(before, after) {
		t.Fatal("an ad-hoc sign-in changed the contexts file")
	}
	// with no file (a derived default) none is created
	cn, d = fresh("default", "")
	if _, err := cn.finish(context.Background(), newBase, res(), ui.Identity{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.contextsPath); !os.IsNotExist(err) {
		t.Fatal("a derived default created the file")
	}
	// the picker reads the file as it is now
	cc := d.contextConfig(target{Name: "home"}, &switchRequest{}, nil)
	if cc.Rows == nil {
		t.Fatal("no Rows")
	}
}

// What a sign-out could not clean up is shown on the Connect screen that
// follows, not printed to a stderr the alt screen hides.
func TestPartialSignOutFailureBecomesAConnectNotice(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	srv := jwtAPI(t)
	d := ctxDeps(t)
	writeContexts(t, d, `{"version":1,"current":"home","contexts":{"home":{"kind":"server","server":"`+srv+`"}}}`)
	d.store = newMemStore(srv, fakeJWT("u1"))
	// a cache "file" that is a non-empty directory cannot be removed
	if err := os.MkdirAll(filepath.Join(d.cachePath, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	var seen []ui.Config
	d.start = func(cfg ui.Config) error {
		seen = append(seen, cfg)
		if len(seen) == 1 {
			if err := cfg.Contexts.SignOut(cfg.Account.Server); err != nil {
				t.Errorf("a partial failure must not fail the sign-out: %v", err)
			}
			cfg.Contexts.Switch("")
		}
		return nil
	}
	var errOut bytes.Buffer
	if code := runTUIWith(nil, &errOut, d); code != 0 {
		t.Fatalf("code %d", code)
	}
	if errOut.Len() != 0 {
		t.Fatalf("stderr: %q", errOut.String())
	}
	if len(seen) != 2 || !seen[1].ConnectFirst || !strings.Contains(seen[1].Connect.Notice, "could not remove everything") {
		t.Fatalf("%+v", seen[len(seen)-1].Connect)
	}
}
