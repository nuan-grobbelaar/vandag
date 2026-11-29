package main

// Tests of the `mcp` and `skills` subcommands' wiring: the real runMCPWith on
// pipes with a real MCP client, against an httptest PocketBase; and the stdio
// server in a subprocess, whose stdout must carry protocol and nothing else.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"vandag/tui/internal/authstore"
	"vandag/tui/internal/cache"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/serverstate"
	"vandag/tui/internal/skills"
)

const (
	mcpUser = "user0000000001"
	mcpHH   = "hh0000000000001"
)

// TestMain doubles as the subprocess of TestMCPStdoutIsProtocolOnly: with
// VANDAG_TEST_MCP_CHILD set the test binary runs the mcp subcommand.
func TestMain(m *testing.M) {
	if os.Getenv("VANDAG_TEST_MCP_CHILD") == "1" {
		dir := os.Getenv("VANDAG_TEST_DIR")
		d := tuiDeps{
			store: authstore.NewFileStore(filepath.Join(dir, "auth.json")),
			newClient: func(base string) *pbapi.Client {
				// Code that prints to stdout once the server is up (this runs in
				// the server's connect goroutine, started after it took stdout
				// for the protocol): the line must end up on stderr.
				if os.Getenv("VANDAG_TEST_STRAY") == "1" {
					fmt.Println("STRAY OUTPUT THAT IS NOT JSON-RPC")
				}
				return pbapi.New(base)
			},
			queuePath: filepath.Join(dir, "queue.json"), cachePath: filepath.Join(dir, "cache.json"),
			seenPath: filepath.Join(dir, "seen.json"), statePath: filepath.Join(dir, "state.json"),
			contextsPath: filepath.Join(dir, "contexts.json"),
		}
		os.Exit(runMCPWith(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, d))
	}
	// Nothing in these tests may read or write the real user config: whatever
	// a test does not point at its own temp dir (os.UserConfigDir, the
	// contexts file) lands in a throwaway home.
	home, err := os.MkdirTemp("", "vandag-tui-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("HOME", home)
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	os.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	os.Setenv("VANDAG_CONTEXT", "")
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

// mcpAPI is a tiny PocketBase: refresh, members, space, tasks.
type mcpAPI struct {
	srv       *httptest.Server
	mu        sync.Mutex
	refreshes int
	auths     []string
}

func newMCPAPI(t *testing.T) *mcpAPI {
	t.Helper()
	a := &mcpAPI{}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/api/collections/users/auth-refresh", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.refreshes++
		a.auths = append(a.auths, r.Header.Get("Authorization"))
		a.mu.Unlock()
		reply(w, map[string]any{"token": "NEW-TOKEN-" + strings.Repeat("x", 8), "record": map[string]any{"id": mcpUser, "email": "alex@example.com", "household": mcpHH}})
	})
	mux.HandleFunc("/api/collections/vandag_members/records", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"page": 1, "totalPages": 1, "items": []domain.Member{
			{ID: "mem000000000001", Household: mcpHH, Name: "Alex", User: mcpUser},
			{ID: "mem000000000002", Household: mcpHH, Name: "Kim"}}})
	})
	mux.HandleFunc("/api/collections/vandag_households/", func(w http.ResponseWriter, r *http.Request) {
		reply(w, domain.Household{ID: mcpHH, Name: "Home", Timezone: "Europe/Amsterdam"})
	})
	mux.HandleFunc("/api/collections/vandag_tasks/records", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"page": 1, "totalPages": 1, "items": []domain.Task{
			{ID: "task00000000001", Household: mcpHH, Title: "Dentist", Assignee: []string{"mem000000000001"}, Status: domain.StatusOpen, Due: "2026-11-26 10:00:00.000Z"}}})
	})
	a.srv = httptest.NewServer(mux)
	t.Cleanup(a.srv.Close)
	return a
}

// mcpDeps is a tuiDeps whose every file is under dir.
func mcpDeps(dir string, store authstore.Store) tuiDeps {
	return tuiDeps{store: store, newClient: pbapi.New,
		queuePath: filepath.Join(dir, "queue.json"), cachePath: filepath.Join(dir, "cache.json"),
		seenPath: filepath.Join(dir, "seen.json"), statePath: filepath.Join(dir, "state.json"),
		contextsPath: filepath.Join(dir, "contexts.json"), localDir: filepath.Join(dir, "local")}
}

// startMCP runs runMCPWith on pipes and returns a connected client.
func startMCP(t *testing.T, args []string, d tuiDeps) (cs *mcp.ClientSession, stderr *bytes.Buffer, done <-chan int) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	stderr = &bytes.Buffer{}
	code := make(chan int, 1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { code <- runMCPWith(ctx, args, inR, outW, &lockedWriter{w: stderr}, d); _ = outW.Close() }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		cancel()
		t.Fatalf("connect: %v (stderr %s)", err, stderr)
	}
	t.Cleanup(func() { _ = cs.Close(); cancel() })
	return cs, stderr, code
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func toolText(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String(), res.IsError
}

func toolCount(t *testing.T, cs *mcp.ClientSession) int {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return len(res.Tools)
}

func TestMCPNotSignedInStillStarts(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	api := newMCPAPI(t)
	dir := t.TempDir()
	cs, _, _ := startMCP(t, []string{"--server", api.srv.URL}, mcpDeps(dir, newMemStore(api.srv.URL, "")))
	if n := toolCount(t, cs); n != 11 {
		t.Fatalf("%d tools", n)
	}
	for _, tool := range []string{"whoami", "today", "list_members"} {
		msg, isErr := toolText(t, cs, tool, nil)
		if !isErr || !strings.HasPrefix(msg, "not signed in — run `vandag-tui login --server "+api.srv.URL+"`") || !strings.Contains(msg, "(or open vandag-tui)") {
			t.Errorf("%s: %v %q", tool, isErr, msg)
		}
	}
	if msg, isErr := toolText(t, cs, "add_task", map[string]any{"title": "x"}); !isErr || !strings.Contains(msg, "not signed in") {
		t.Errorf("add_task: %q", msg)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.refreshes != 0 {
		t.Error("it talked to the server without a sign-in")
	}
}

func TestMCPNeverStartsADeviceFlow(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	var mu sync.Mutex
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(404)
	}))
	defer srv.Close()
	cs, _, _ := startMCP(t, []string{"--server", srv.URL}, mcpDeps(t.TempDir(), newMemStore(srv.URL, "")))
	toolText(t, cs, "whoami", nil)
	mu.Lock()
	defer mu.Unlock()
	if len(hits) != 0 {
		t.Errorf("requests with no sign-in: %v", hits)
	}
}

func TestMCPReadOnlyFlag(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	api := newMCPAPI(t)
	cs, _, _ := startMCP(t, []string{"--server", api.srv.URL, "--read-only"}, mcpDeps(t.TempDir(), newMemStore(api.srv.URL, "")))
	if n := toolCount(t, cs); n != 6 {
		t.Fatalf("read-only: %d tools", n)
	}
}

func TestMCPUsesAndRefreshesTheStoredSignIn(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	api := newMCPAPI(t)
	store := newMemStore(api.srv.URL, fakeJWT(mcpUser))
	d := mcpDeps(t.TempDir(), store)
	d.now = func() time.Time { return time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC) }
	cs, errBuf, _ := startMCP(t, []string{"--server", api.srv.URL}, d)

	msg, isErr := toolText(t, cs, "whoami", nil)
	if isErr || !strings.Contains(msg, `"name":"Alex"`) || !strings.Contains(msg, `"timezone":"Europe/Amsterdam"`) || !strings.Contains(msg, `"today":"2026-11-26"`) {
		t.Fatalf("whoami: %v %s", isErr, msg)
	}
	// What a model reads names the space, not the household (the database's word).
	if !strings.Contains(msg, `"space":{`) || strings.Contains(msg, "household") {
		t.Errorf("whoami should carry a space key and no household: %s", msg)
	}
	today, isErr := toolText(t, cs, "today", nil)
	if isErr || !strings.Contains(today, "Dentist") {
		t.Fatalf("today: %v %s", isErr, today)
	}
	// connect refreshed the token and saved the new one, as the TUI does
	if got := store.creds[api.srv.URL].Token; got != "NEW-TOKEN-xxxxxxxx" {
		t.Errorf("stored token %q", got)
	}
	api.mu.Lock()
	if api.refreshes != 1 || api.auths[0] != fakeJWT(mcpUser) {
		t.Errorf("refreshes %d auths %v", api.refreshes, api.auths)
	}
	api.mu.Unlock()
	// the token is nowhere in what the client or stderr saw
	for _, s := range []string{msg, today, errBuf.String()} {
		if strings.Contains(s, "NEW-TOKEN") || strings.Contains(s, fakeJWT(mcpUser)) {
			t.Errorf("token leaked: %s", s)
		}
	}
}

func TestMCPServerFromEnvAndFromState(t *testing.T) {
	api := newMCPAPI(t)
	run := func(setup func(t *testing.T, d *tuiDeps), args ...string) string {
		dir := t.TempDir()
		d := mcpDeps(dir, newMemStore(api.srv.URL, fakeJWT(mcpUser)))
		setup(t, &d)
		cs, _, _ := startMCP(t, args, d)
		msg, isErr := toolText(t, cs, "whoami", nil)
		if isErr {
			t.Fatalf("%s", msg)
		}
		return msg
	}
	t.Setenv("VANDAG_SERVER", api.srv.URL)
	if msg := run(func(*testing.T, *tuiDeps) {}); !strings.Contains(msg, "Alex") {
		t.Errorf("env: %s", msg)
	}
	t.Setenv("VANDAG_SERVER", "")
	if msg := run(func(t *testing.T, d *tuiDeps) {
		if err := (serverstate.Store{Path: d.statePath}).Save(api.srv.URL); err != nil {
			t.Fatal(err)
		}
	}); !strings.Contains(msg, "Alex") {
		t.Errorf("state: %s", msg)
	}
	// nothing configured: it still starts and says how to sign in
	cs, errBuf, _ := startMCP(t, nil, mcpDeps(t.TempDir(), newMemStore("", "")))
	msg, isErr := toolText(t, cs, "whoami", nil)
	if !isErr || !strings.Contains(msg, "login --server URL") || !strings.Contains(errBuf.String(), "no server configured") {
		t.Errorf("none: %v %q / %q", isErr, msg, errBuf.String())
	}
}

func TestMCPBadArguments(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--server", "ftp://x"}, "--server"},
		{[]string{"--server", "http://example.com"}, "https://"},
		{[]string{"extra"}, "unexpected argument"},
		{[]string{"--nope"}, "flag provided but not defined"},
	} {
		var out, errOut bytes.Buffer
		code := runMCPWith(context.Background(), c.args, io.NopCloser(strings.NewReader("")), &out, &errOut, mcpDeps(t.TempDir(), newMemStore("", "")))
		if code != 2 || !strings.Contains(errOut.String(), c.want) || out.Len() != 0 {
			t.Errorf("%v: code %d stdout %q stderr %q", c.args, code, out.String(), errOut.String())
		}
	}
	// and the dispatcher knows the subcommands
	var out, errOut bytes.Buffer
	if code := run([]string{"mcp", "--server", "ftp://x"}, &out, &errOut); code != 2 {
		t.Errorf("run mcp: %d", code)
	}
	if code := run([]string{"skills", "bogus"}, &out, &errOut); code != 2 {
		t.Errorf("run skills: %d", code)
	}
}

func TestMCPOfflineStartQueuesFromTheCache(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	api := newMCPAPI(t)
	base := api.srv.URL
	api.srv.Close() // the server is down when the MCP server starts
	dir := t.TempDir()
	d := mcpDeps(dir, newMemStore(base, fakeJWT(mcpUser)))
	snap := cache.Snapshot{Me: "mem000000000001", Household: domain.Household{ID: mcpHH, Name: "Home", Timezone: "Europe/Amsterdam"},
		Members: []domain.Member{{ID: "mem000000000001", Household: mcpHH, Name: "Alex", User: mcpUser}, {ID: "mem000000000002", Household: mcpHH, Name: "Kim"}}}
	if err := cache.New(d.cachePath).Save(snap); err != nil {
		t.Fatal(err)
	}
	cs, _, _ := startMCP(t, []string{"--server", base}, d)
	msg, isErr := toolText(t, cs, "add_task", map[string]any{"title": "From the train", "for": []string{"kim"}})
	if isErr || !strings.Contains(msg, "queued offline, will sync") {
		t.Fatalf("add_task: %v %s", isErr, msg)
	}
	data, err := os.ReadFile(d.queuePath)
	if err != nil || !strings.Contains(string(data), "From the train") {
		t.Fatalf("queue file: %v %s", err, data)
	}
	if st, _ := os.Stat(d.queuePath); st.Mode().Perm() != 0o600 {
		t.Errorf("queue mode %v", st.Mode())
	}
	if msg, isErr := toolText(t, cs, "today", nil); !isErr || !strings.Contains(msg, "cannot reach") {
		t.Errorf("today offline: %v %q", isErr, msg)
	}
}

func TestMCPNoCacheOfflineIsAnError(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	api := newMCPAPI(t)
	base := api.srv.URL
	api.srv.Close()
	cs, _, _ := startMCP(t, []string{"--server", base}, mcpDeps(t.TempDir(), newMemStore(base, fakeJWT(mcpUser))))
	msg, isErr := toolText(t, cs, "whoami", nil)
	if !isErr || !strings.Contains(msg, "cannot reach") {
		t.Errorf("%v %q", isErr, msg)
	}
}

// ---- stdout is protocol only ---------------------------------------------------

func TestMCPStdoutIsProtocolOnly(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	api := newMCPAPI(t)
	dir := t.TempDir()
	store := authstore.NewFileStore(filepath.Join(dir, "auth.json"))
	if err := store.Save(authstore.Creds{Server: api.srv.URL, Token: fakeJWT(mcpUser)}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "--server", api.srv.URL)
	cmd.Env = append(os.Environ(), "VANDAG_TEST_MCP_CHILD=1", "VANDAG_TEST_STRAY=1", "VANDAG_TEST_DIR="+dir, "VANDAG_SERVER=")
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 100)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	var all []string
	read := func(wantID int) map[string]any {
		t.Helper()
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("child closed stdout early; got %q; stderr %s", all, stderr.String())
				}
				all = append(all, l)
				var m map[string]any
				if json.Unmarshal([]byte(l), &m) == nil {
					if id, ok := m["id"].(float64); ok && int(id) == wantID {
						return m
					}
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("timeout waiting for id %d; got %q; stderr %s", wantID, all, stderr.String())
			}
		}
	}
	send := func(s string) { _, _ = io.WriteString(stdin, s+"\n") }
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if init := read(1); init["result"] == nil {
		t.Fatalf("initialize: %v", init)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	tl := read(2)
	if tools := tl["result"].(map[string]any)["tools"].([]any); len(tools) != 11 {
		t.Errorf("%d tools", len(tools))
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`)
	if who := read(3); !strings.Contains(who["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string), "Alex") {
		t.Errorf("whoami: %v", who)
	}
	send(`{"jsonrpc":"2.0","id":4,"method":"prompts/list"}`)
	read(4)
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Fatalf("child exit %d: %s", ee.ExitCode(), stderr.String())
		}
	}
	for l := range lines {
		all = append(all, l)
	}
	if len(all) < 4 {
		t.Fatalf("only %d lines: %q", len(all), all)
	}
	for _, l := range all {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil || m["jsonrpc"] != "2.0" {
			t.Errorf("stdout line is not JSON-RPC: %q", l)
		}
	}
	if !strings.Contains(stderr.String(), "STRAY OUTPUT") {
		t.Errorf("the stray print should have gone to stderr, stderr = %q", stderr.String())
	}
	if strings.Contains(stderr.String(), fakeJWT(mcpUser)) || strings.Contains(stderr.String(), "NEW-TOKEN") {
		t.Error("token in stderr")
	}
}

// ---- skills subcommand -----------------------------------------------------------

func TestSkillsListAndPrint(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"skills", "list"}, &out, &errOut); code != 0 {
		t.Fatalf("list: %d %s", code, errOut.String())
	}
	for _, s := range skills.All() {
		if !strings.Contains(out.String(), s.Name) || !strings.Contains(out.String(), s.Description) {
			t.Errorf("list lacks %s: %q", s.Name, out.String())
		}
	}
	if n := strings.Count(strings.TrimSpace(out.String()), "\n") + 1; n != 4 {
		t.Errorf("%d lines", n)
	}
	out.Reset()
	if code := run([]string{"skills", "print", "vandag-today"}, &out, &errOut); code != 0 {
		t.Fatalf("print: %d", code)
	}
	want, _ := skills.Get("vandag-today")
	if !bytes.Equal(out.Bytes(), want.File) || !strings.HasPrefix(out.String(), "---\nname: vandag-today\n") {
		t.Errorf("print differs from SKILL.md:\n%s", out.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"skills", "print", "nope"}, &out, &errOut); code != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), "vandag-chores") {
		t.Errorf("print nope: %d %q %q", code, out.String(), errOut.String())
	}
	if code := run([]string{"skills", "print"}, &out, &errOut); code != 2 {
		t.Errorf("print without a name: %d", code)
	}
	if code := run([]string{"skills"}, &out, &errOut); code != 2 {
		t.Errorf("skills alone: %d", code)
	}
}

func TestSkillsInstallFlags(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	var out, errOut bytes.Buffer
	if code := run([]string{"skills", "install", "--dir", dir}, &out, &errOut); code != 0 {
		t.Fatalf("install: %d %s", code, errOut.String())
	}
	for _, s := range skills.All() {
		p := filepath.Join(dir, s.Name, "SKILL.md")
		if b, err := os.ReadFile(p); err != nil || !bytes.Equal(b, s.File) {
			t.Errorf("%s: %v", p, err)
		}
		if !strings.Contains(out.String(), "wrote "+p) {
			t.Errorf("output lacks %s: %q", p, out.String())
		}
	}
	// a changed file is refused, then forced
	p := filepath.Join(dir, "vandag-chores", "SKILL.md")
	if err := os.WriteFile(p, []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"skills", "install", "--dir", dir}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "--force") {
		t.Errorf("refusal: %d %q", code, errOut.String())
	}
	if b, _ := os.ReadFile(p); string(b) != "edited\n" {
		t.Error("overwritten without --force")
	}
	errOut.Reset()
	if code := run([]string{"skills", "install", "--dir", dir, "--force"}, &out, &errOut); code != 0 {
		t.Errorf("force: %d %q", code, errOut.String())
	}
	if b, _ := os.ReadFile(p); string(b) == "edited\n" {
		t.Error("--force did not overwrite")
	}
	if code := run([]string{"skills", "install", "stray"}, &out, &errOut); code != 2 {
		t.Errorf("stray arg: %d", code)
	}
}

func TestSkillsInstallDefaultsToHomeClaudeSkills(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home) // never the real ~/.claude/skills
	t.Setenv("USERPROFILE", home)
	var out, errOut bytes.Buffer
	if code := run([]string{"skills", "install"}, &out, &errOut); code != 0 {
		t.Fatalf("%d %s", code, errOut.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "vandag-today", "SKILL.md")); err != nil {
		t.Error(err)
	}
}
