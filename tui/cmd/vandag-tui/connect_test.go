package main

// Step 10 at the program level: how the program starts (§5.1) and the whole
// device sign-in through the real connector, against an httptest server and
// an injected opener and clock. No real network, browser or terminal.

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/authstore"
	"vandag/tui/internal/browser"
	"vandag/tui/internal/cache"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/serverstate"
	"vandag/tui/internal/ui"
)

// startOnly runs runTUIWith and returns the config it would have started with.
func startOnly(t *testing.T, args []string, d tuiDeps) (cfg ui.Config, code int, stderr string) {
	t.Helper()
	var errOut bytes.Buffer
	started := false
	d.start = func(c ui.Config) error { cfg, started = c, true; return nil }
	if d.newClient == nil {
		d.newClient = pbapi.New
	}
	code = runTUIWith(args, &errOut, d)
	if code == 0 && !started {
		t.Fatal("the program did not start")
	}
	return cfg, code, errOut.String()
}

func TestServerPrefillOrder(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	deps := func() tuiDeps {
		return tuiDeps{store: newMemStore("", ""), statePath: state, seenPath: filepath.Join(dir, "seen.json"),
			queuePath: filepath.Join(dir, "q.json"), cachePath: filepath.Join(dir, "c.json")}
	}
	// nothing at all: an empty field
	t.Setenv("VANDAG_SERVER", "")
	cfg, code, _ := startOnly(t, nil, deps())
	if code != 0 || !cfg.ConnectFirst || cfg.Connect.Server != "" {
		t.Fatalf("empty: %d %+v", code, cfg.Connect)
	}
	// the last server used
	if err := (serverstate.Store{Path: state}).Save("https://last.example.com"); err != nil {
		t.Fatal(err)
	}
	cfg, _, _ = startOnly(t, nil, deps())
	if cfg.Connect.Server != "https://last.example.com" {
		t.Fatalf("state: %q", cfg.Connect.Server)
	}
	// $VANDAG_SERVER beats it
	t.Setenv("VANDAG_SERVER", "https://env.example.com/")
	cfg, _, _ = startOnly(t, nil, deps())
	if cfg.Connect.Server != "https://env.example.com" {
		t.Fatalf("env: %q", cfg.Connect.Server)
	}
	// --server beats both
	cfg, _, _ = startOnly(t, []string{"--server", "https://flag.example.com"}, deps())
	if cfg.Connect.Server != "https://flag.example.com" {
		t.Fatalf("flag: %q", cfg.Connect.Server)
	}
	// an explicit server that is not usable is still an error...
	if _, code, stderr := startOnly(t, []string{"--server", "http://example.com"}, deps()); code != 2 || !strings.Contains(stderr, "must use https") {
		t.Fatalf("bad flag: %d %q", code, stderr)
	}
	// ...a remembered one that is not just fills the field for the person to fix
	t.Setenv("VANDAG_SERVER", "")
	if err := (serverstate.Store{Path: state}).Save("http://insecure.example.com"); err != nil {
		t.Fatal(err)
	}
	cfg, code, _ = startOnly(t, nil, deps())
	if code != 0 || !cfg.ConnectFirst || cfg.Connect.Server != "http://insecure.example.com" {
		t.Fatalf("bad state: %d %+v", code, cfg.Connect)
	}
}

// With a remembered server and a stored token the program goes straight to
// Today without --server.
func TestLastServerWithAStoredTokenSkipsConnect(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	srv := refreshAPI(t, 200, linkedMembers)
	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	if err := (serverstate.Store{Path: state}).Save(srv.URL); err != nil {
		t.Fatal(err)
	}
	cfg, code, stderr := startOnly(t, nil, tuiDeps{store: newMemStore(srv.URL, "OLD"), statePath: state,
		queuePath: filepath.Join(dir, "q.json"), cachePath: filepath.Join(dir, "c.json"), seenPath: filepath.Join(dir, "s.json")})
	if code != 0 || cfg.ConnectFirst || cfg.Me != "m1" {
		t.Fatalf("%d %q %+v", code, stderr, cfg)
	}
}

// The five ways to start (§5.1).
func TestStartupFlow(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	paths := func(dir string) tuiDeps {
		return tuiDeps{statePath: filepath.Join(dir, "state.json"), queuePath: filepath.Join(dir, "q.json"),
			cachePath: filepath.Join(dir, "c.json"), seenPath: filepath.Join(dir, "s.json")}
	}
	t.Run("no stored token starts on Connect", func(t *testing.T) {
		srv := refreshAPI(t, 200, linkedMembers)
		d := paths(t.TempDir())
		d.store = newMemStore(srv.URL, "")
		cfg, _, _ := startOnly(t, []string{"--server", srv.URL}, d)
		if !cfg.ConnectFirst || cfg.Connect == nil || cfg.Connect.Server != srv.URL || cfg.Connect.Notice != "" || cfg.Load != nil {
			t.Fatalf("%+v", cfg)
		}
	})
	t.Run("refresh succeeds: straight to Today", func(t *testing.T) {
		srv := refreshAPI(t, 200, linkedMembers)
		d := paths(t.TempDir())
		d.store = newMemStore(srv.URL, "OLD")
		cfg, _, _ := startOnly(t, []string{"--server", srv.URL}, d)
		if cfg.ConnectFirst || cfg.Me != "m1" || cfg.Connect == nil || cfg.Account != (ui.Identity{Server: srv.URL, User: "u1"}) ||
			cfg.Realtime == nil || cfg.Refresh == nil || cfg.Stop == nil {
			t.Fatalf("%+v", cfg)
		}
	})
	t.Run("refresh 401: token deleted, Connect prefilled", func(t *testing.T) {
		srv := refreshAPI(t, 401, linkedMembers)
		d := paths(t.TempDir())
		store := newMemStore(srv.URL, "OLD")
		d.store = store
		cfg, _, _ := startOnly(t, []string{"--server", srv.URL}, d)
		if !cfg.ConnectFirst || cfg.Connect.Server != srv.URL || !strings.Contains(cfg.Connect.Notice, "signed out") {
			t.Fatalf("%+v", cfg.Connect)
		}
		if _, err := store.Load(srv.URL); !errors.Is(err, authstore.ErrNotFound) || len(store.deleted) != 1 {
			t.Fatal("the dead token must be deleted")
		}
	})
	t.Run("network failure with a cache: offline Today", func(t *testing.T) {
		srv := refreshAPI(t, 200, linkedMembers)
		base := srv.URL
		srv.Close()
		d := paths(t.TempDir())
		d.store = newMemStore(base, fakeJWT("u1"))
		if err := cache.New(d.cachePath).Save(cache.Snapshot{Me: "m1", Household: domain.Household{ID: "h1"},
			Members: []domain.Member{{ID: "m1", Name: "Alex"}}}); err != nil {
			t.Fatal(err)
		}
		cfg, _, _ := startOnly(t, []string{"--server", base}, d)
		if cfg.ConnectFirst || cfg.Me != "m1" || cfg.Connect == nil || cfg.Account.User != "u1" {
			t.Fatalf("%+v", cfg)
		}
		if c, _ := d.store.Load(base); c.Token != fakeJWT("u1") {
			t.Fatal("token must be kept")
		}
	})
	t.Run("network failure without a cache: Connect with an offline notice", func(t *testing.T) {
		srv := refreshAPI(t, 200, linkedMembers)
		base := srv.URL
		srv.Close()
		d := paths(t.TempDir())
		store := newMemStore(base, fakeJWT("u1"))
		d.store = store
		cfg, _, _ := startOnly(t, []string{"--server", base}, d)
		if !cfg.ConnectFirst || !strings.Contains(cfg.Connect.Notice, "offline") || cfg.Connect.Server != base {
			t.Fatalf("%+v", cfg.Connect)
		}
		if len(store.deleted) != 0 {
			t.Fatal("token deleted on a network failure")
		}
	})
	t.Run("demo never shows Connect", func(t *testing.T) {
		cfg, _, _ := startOnly(t, []string{"--demo"}, tuiDeps{})
		if cfg.ConnectFirst || cfg.Connect != nil || cfg.Load == nil {
			t.Fatalf("%+v", cfg)
		}
	})
	t.Run("demo ignores a server and a last server too", func(t *testing.T) {
		d := paths(t.TempDir())
		_ = serverstate.Store{Path: d.statePath}.Save("https://x.example.com")
		cfg, _, _ := startOnly(t, []string{"--demo", "--server", "https://x.example.com"}, d)
		if cfg.ConnectFirst || cfg.Connect != nil {
			t.Fatalf("%+v", cfg)
		}
	})
}

// ---- the whole sign-in through the real connector --------------------------------

// e2eAPI is a server with the device routes, the sign-in's token, and what
// loading Today needs.
type e2eAPI struct {
	mu          sync.Mutex
	tokenCalls  int
	pending     int    // answers "authorization_pending" this many times first
	finalCode   string // then this error instead of a token ("" = success)
	user        string
	startCalls  int
	authHeaders []string // Authorization of every device call
	members     string
	srv         *httptest.Server
}

func newE2E(t *testing.T) *e2eAPI {
	t.Helper()
	a := &e2eAPI{pending: 2, user: "u1", members: linkedMembers}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/vandag/device/start", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.startCalls++
		a.authHeaders = append(a.authHeaders, r.Header.Get("Authorization"))
		a.mu.Unlock()
		writeJSON(w, 200, map[string]any{"device_code": testDeviceCode, "user_code": testUserCode,
			"verification_uri": "https://vandag.test/link", "verification_uri_complete": "https://vandag.test/link?code=" + testUserCode,
			"expires_in": 600, "interval": 5})
	})
	mux.HandleFunc("POST /api/vandag/device/token", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.tokenCalls++
		n, pend, final, user := a.tokenCalls, a.pending, a.finalCode, a.user
		a.authHeaders = append(a.authHeaders, r.Header.Get("Authorization"))
		a.mu.Unlock()
		switch {
		case n <= pend:
			writeJSON(w, 400, map[string]string{"error": "authorization_pending"})
		case final != "":
			writeJSON(w, 400, map[string]string{"error": final})
		default:
			writeJSON(w, 200, map[string]any{"token": testToken, "record": map[string]any{"id": user, "email": user + "@example.com"}})
		}
	})
	mux.HandleFunc("/api/collections/vandag_members/records", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		m := a.members
		a.mu.Unlock()
		writeJSON(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": jsonRaw(m)})
	})
	mux.HandleFunc("/api/collections/vandag_tasks/records", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": []any{}})
	})
	mux.HandleFunc("/api/collections/vandag_households/records/h1", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"id": "h1", "name": "Home", "timezone": "Europe/Amsterdam"})
	})
	a.srv = httptest.NewServer(mux)
	t.Cleanup(a.srv.Close)
	return a
}

// realOpen is the real opener: with SSH_CONNECTION set it returns before it
// would run anything.
var realOpen = browser.Open

type jsonRaw string

func (j jsonRaw) MarshalJSON() ([]byte, error) { return []byte(j), nil }

// instantClient is pbapi.New with a poll that never waits.
func instantClient(base string) *pbapi.Client {
	c := pbapi.New(base)
	c.SetClock(time.Now, func(ctx context.Context, d time.Duration) error { return ctx.Err() })
	return c
}

// drive is a tiny runtime for one tea.Model: commands run in goroutines and
// their answers are fed back until things go quiet.
type drive struct {
	m   tea.Model
	out chan tea.Msg
}

func newDrive(m tea.Model) *drive { return &drive{m: m, out: make(chan tea.Msg, 256)} }

func (d *drive) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				d.run(c)
			}
			return
		}
		if msg != nil {
			d.out <- msg
		}
	}()
}

func (d *drive) send(msg tea.Msg) {
	next, cmd := d.m.Update(msg)
	d.m = next
	d.run(cmd)
}

func (d *drive) settle() {
	for {
		select {
		case msg := <-d.out:
			d.send(msg)
		case <-time.After(60 * time.Millisecond):
			return
		}
	}
}

func (d *drive) text() string { return ansi.Strip(d.m.View()) }

func TestSignInThroughTheRealConnector(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	api := newE2E(t)
	base := api.srv.URL
	dir := t.TempDir()
	store := newMemStore(base, "")
	opener := &recordingOpener{opened: true}
	statePath := filepath.Join(dir, "state.json")
	cfg, code, stderr := startOnly(t, []string{"--server", base}, tuiDeps{
		store: store, newClient: instantClient, open: opener.open, statePath: statePath,
		queuePath: filepath.Join(dir, "q.json"), cachePath: filepath.Join(dir, "c.json"), seenPath: filepath.Join(dir, "s.json"),
	})
	if code != 0 || !cfg.ConnectFirst {
		t.Fatalf("%d %q", code, stderr)
	}
	var views []string
	d := newDrive(ui.New(cfg))
	d.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	views = append(views, d.text())
	if v := d.text(); !strings.Contains(v, base) || !strings.Contains(v, "SERVER") {
		t.Fatalf("the field is not prefilled:\n%s", v)
	}
	d.send(tea.KeyMsg{Type: tea.KeyEnter})
	d.settle()
	// pending twice, then approved: the stored token, the member and Today
	v := d.text()
	views = append(views, v)
	if !strings.Contains(v, "ALEX'S DAY") {
		t.Fatalf("not on Today:\n%s", v)
	}
	if got, err := store.Load(base); err != nil || got.Token != testToken {
		t.Fatalf("token not saved: %v", err)
	}
	if len(opener.urls) != 1 || opener.urls[0] != "https://vandag.test/link?code="+testUserCode {
		t.Fatalf("browser opened with %v", opener.urls)
	}
	if api.tokenCalls != 3 {
		t.Fatalf("polled %d times, want 2 pending + 1", api.tokenCalls)
	}
	for _, h := range api.authHeaders {
		if h != "" {
			t.Fatal("the device calls must not carry an Authorization header")
		}
	}
	if got := (serverstate.Store{Path: statePath}).Load(); got != base {
		t.Fatalf("last server = %q", got)
	}
	for i, view := range views {
		if strings.Contains(view, testToken) || strings.Contains(view, testDeviceCode) {
			t.Fatalf("view %d holds a secret", i)
		}
	}
}

// Over SSH the real opener opens nothing, and the screen still shows the link.
func TestSSHSessionOpensNoBrowserButShowsTheLink(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("SSH_CONNECTION", "1.2.3.4 5 6.7.8.9 22") // browser.Open skips before it would run anything
	api := newE2E(t)
	api.pending = 1000 // never approved in this test
	dir := t.TempDir()
	var opened []string
	cfg, _, _ := startOnly(t, []string{"--server", api.srv.URL}, tuiDeps{
		store: newMemStore("", ""), newClient: instantClient, statePath: filepath.Join(dir, "st.json"),
		open: func(u string) (bool, error) { opened = append(opened, u); return realOpen(u) },
	})
	d := newDrive(ui.New(cfg))
	d.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	d.send(tea.KeyMsg{Type: tea.KeyEnter})
	// the poll runs against the pending server forever: give the screen a moment, then read it
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(d.text(), testUserCode) && time.Now().Before(deadline) {
		select {
		case msg := <-d.out:
			d.send(msg)
		case <-time.After(20 * time.Millisecond):
		}
	}
	v := d.text()
	if !strings.Contains(v, testUserCode) || !strings.Contains(v, "https://vandag.test/link?code="+testUserCode) || strings.Contains(v, "Opened in your browser") {
		t.Fatalf("no link on screen:\n%s", v)
	}
	if len(opened) != 1 {
		t.Fatalf("opener asked %d times", len(opened))
	}
	d.send(tea.KeyMsg{Type: tea.KeyEsc}) // ends the poll
	if strings.Contains(d.text(), testUserCode) {
		t.Fatal("esc should leave the code box")
	}
}

func TestSignInDeniedAndNoLinkedMemberAreMessages(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	run := func(t *testing.T, tweak func(*e2eAPI)) (*drive, *memStore, string) {
		t.Helper()
		api := newE2E(t)
		tweak(api)
		dir := t.TempDir()
		store := newMemStore("", "")
		cfg, _, _ := startOnly(t, []string{"--server", api.srv.URL}, tuiDeps{store: store, newClient: instantClient,
			statePath: filepath.Join(dir, "st.json"), queuePath: filepath.Join(dir, "q.json"),
			cachePath: filepath.Join(dir, "c.json"), seenPath: filepath.Join(dir, "s.json")})
		d := newDrive(ui.New(cfg))
		d.send(tea.WindowSizeMsg{Width: 80, Height: 24})
		d.send(tea.KeyMsg{Type: tea.KeyEnter})
		d.settle()
		return d, store, api.srv.URL
	}
	t.Run("denied", func(t *testing.T) {
		d, store, base := run(t, func(a *e2eAPI) { a.finalCode = "access_denied" })
		if v := d.text(); !strings.Contains(v, "Sign-in was denied in the browser.") || !strings.Contains(v, "enter new code") {
			t.Fatalf("\n%s", v)
		}
		if _, err := store.Load(base); err == nil {
			t.Fatal("nothing may be saved")
		}
	})
	t.Run("expired", func(t *testing.T) {
		d, _, _ := run(t, func(a *e2eAPI) { a.finalCode = "expired_token" })
		if v := d.text(); !strings.Contains(v, "The code expired") {
			t.Fatalf("\n%s", v)
		}
	})
	t.Run("invalid_grant", func(t *testing.T) {
		d, _, _ := run(t, func(a *e2eAPI) { a.finalCode = "invalid_grant" })
		if v := d.text(); !strings.Contains(v, "did not recognise the code") {
			t.Fatalf("\n%s", v)
		}
	})
	t.Run("no linked member", func(t *testing.T) {
		d, _, _ := run(t, func(a *e2eAPI) { a.user = "u9"; a.pending = 0 })
		v := d.text()
		if !strings.Contains(v, "u9@example.com") || !strings.Contains(v, "not linked to a household member") || strings.Contains(v, "ALEX'S DAY") {
			t.Fatalf("\n%s", v)
		}
		if strings.Contains(v, testToken) {
			t.Fatal("token on screen")
		}
	})
}

// A real file queue keyed per server and user: the login of another user on
// the same server opens that user's own files.
func TestBuildSessionOpensStoresOnlyForANewAccount(t *testing.T) {
	dir := t.TempDir()
	d := tuiDeps{store: newMemStore("", ""), newClient: pbapi.New, seenPath: filepath.Join(dir, "s.json"),
		queuePath: filepath.Join(dir, "q.json"), cachePath: filepath.Join(dir, "c.json")}
	me := domain.Member{ID: "m1", Household: "h1", User: "u1"}
	cl := pbapi.New("https://x.example.com")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fresh := d.buildSession(ctx, "https://x.example.com", "", cl, me, ui.Identity{})
	if fresh.Queue == nil || fresh.Cache == nil || fresh.Seen == nil {
		t.Fatalf("a new account gets its stores: %+v", fresh)
	}
	same := d.buildSession(ctx, "https://x.example.com", "", cl, me, ui.Identity{Server: "https://x.example.com", User: "u1"})
	if same.Queue != nil || same.Cache != nil || same.Seen != nil {
		t.Fatal("the running account keeps its own stores")
	}
	if fresh.Stop == nil || fresh.Realtime == nil || fresh.Refresh == nil {
		t.Fatal("session wiring missing")
	}
	fresh.Stop()
	select {
	case _, ok := <-fresh.Realtime():
		if ok {
			t.Fatal("event from a stopped session")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a stopped session's stream must end")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
}

// ---- review fixes ----------------------------------------------------------------

// A refresh that was out when another account signed in on the same client
// must change neither the client's token nor the stored one.
func TestStaleRefreshDoesNotRestoreTheOldAccount(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/api/collections/users/auth-refresh", func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"REFRESHED-ACCOUNT-1","record":{"id":"u1"}}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	store := newMemStore(srv.URL, "ACCOUNT-1")
	c := pbapi.New(srv.URL)
	c.SetToken("ACCOUNT-1")
	rf := &refresher{base: srv.URL, client: c, store: store, now: time.Now}
	done := make(chan error, 1)
	go func() { done <- rf.force(context.Background()) }()
	<-entered
	// account 2 signs in on this client while the refresh is out (as finish does)
	c.SetToken("ACCOUNT-2")
	_ = store.Save(authstore.Creds{Server: srv.URL, Token: "ACCOUNT-2"})
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, _ := store.Load(srv.URL); c.CurrentToken() != "ACCOUNT-2" || got.Token != "ACCOUNT-2" {
		t.Fatalf("client %q, store %q: the old account came back", c.CurrentToken(), got.Token)
	}
	// without an interleaving the refresh still works
	mux2 := http.NewServeMux()
	mux2.HandleFunc("/api/collections/users/auth-refresh", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"FRESH","record":{"id":"u2"}}`))
	})
	srv2 := httptest.NewServer(mux2)
	defer srv2.Close()
	c2 := pbapi.New(srv2.URL)
	c2.SetToken("T")
	st2 := newMemStore(srv2.URL, "T")
	if err := (&refresher{base: srv2.URL, client: c2, store: st2, now: time.Now}).force(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := st2.Load(srv2.URL); c2.CurrentToken() != "FRESH" || got.Token != "FRESH" {
		t.Fatal("an undisturbed refresh must apply")
	}
}

func TestLoginRefusesHostileDeviceStrings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"device_code": testDeviceCode, "user_code": "AB\x1b]52;c;x\x07CD",
			"verification_uri": "https://vandag.test/\x1b[2Jlink", "verification_uri_complete": "https://vandag.test/l",
			"expires_in": 60, "interval": 1})
	}))
	defer srv.Close()
	var out bytes.Buffer
	err := login(context.Background(), srv.URL, &out, loginDeps{store: authstore.NewFileStore(filepath.Join(t.TempDir(), "a.json")), open: (&recordingOpener{}).open})
	if err == nil {
		t.Fatal("a hostile start response was accepted")
	}
	if strings.Contains(out.String(), "\x1b") || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("escape in login output: %q / %v", out.String(), err)
	}
}

func TestServerErrorsNameTheirSourceAndRefuseCredentials(t *testing.T) {
	dir := t.TempDir()
	d := func() tuiDeps {
		return tuiDeps{store: newMemStore("", ""), statePath: filepath.Join(dir, "s.json")}
	}
	t.Setenv("VANDAG_SERVER", "http://example.com")
	if _, code, stderr := startOnly(t, nil, d()); code != 2 || !strings.Contains(stderr, "VANDAG_SERVER must use https") || strings.Contains(stderr, "--server") {
		t.Fatalf("env: %d %q", code, stderr)
	}
	if _, code, stderr := startOnly(t, []string{"--server", "http://example.com"}, d()); code != 2 || !strings.Contains(stderr, "--server must use https") {
		t.Fatalf("flag: %d %q", code, stderr)
	}
	for _, bad := range []string{"https://user:pass@vandag.example.com", "https://user@vandag.example.com", "http://u:p@localhost:8090"} {
		if got, err := parseServer(bad); err == nil || got != "" || strings.Contains(err.Error(), "pass@") || strings.Contains(err.Error(), "u:p") {
			t.Errorf("%q accepted: %q %v", bad, got, err)
		}
	}
	// a saved server with credentials is not used to start, and is not echoed
	t.Setenv("VANDAG_SERVER", "")
	_ = serverstate.Store{Path: filepath.Join(dir, "s.json")}.Save("https://u:secretpw@vandag.example.com")
	cfg, code, _ := startOnly(t, nil, d())
	if code != 0 || !cfg.ConnectFirst {
		t.Fatalf("%d %+v", code, cfg)
	}
}

func TestRestoreOfTheStoredSignIn(t *testing.T) {
	dir := t.TempDir()
	mk := func(d tuiDeps) *connector {
		d.queuePath, d.cachePath, d.seenPath = filepath.Join(dir, "q.json"), filepath.Join(dir, "c.json"), filepath.Join(dir, "s.json")
		d.newClient = pbapi.New
		return &connector{d: d, ctx: context.Background(), clients: map[string]*pbapi.Client{}}
	}
	t.Run("works", func(t *testing.T) {
		srv := refreshAPI(t, 200, linkedMembers)
		cn := mk(tuiDeps{store: newMemStore(srv.URL, "OLD")})
		s, err := cn.restore(context.Background(), srv.URL, ui.Identity{})
		if err != nil || s.Me != "m1" || s.Identity != (ui.Identity{Server: srv.URL, User: "u1"}) || s.Queue == nil {
			t.Fatalf("%v %+v", err, s)
		}
		s.Stop()
	})
	t.Run("rejected token: signed out, token deleted", func(t *testing.T) {
		srv := refreshAPI(t, 401, linkedMembers)
		store := newMemStore(srv.URL, "OLD")
		_, err := mk(tuiDeps{store: store}).restore(context.Background(), srv.URL, ui.Identity{})
		if !errors.Is(err, ui.ErrSignedOut) || len(store.deleted) != 1 {
			t.Fatalf("%v %v", err, store.deleted)
		}
	})
	t.Run("no token", func(t *testing.T) {
		srv := refreshAPI(t, 200, linkedMembers)
		if _, err := mk(tuiDeps{store: newMemStore(srv.URL, "")}).restore(context.Background(), srv.URL, ui.Identity{}); !errors.Is(err, ui.ErrSignedOut) {
			t.Fatal(err)
		}
	})
	t.Run("still offline: a network failure, not a sign-out", func(t *testing.T) {
		srv := refreshAPI(t, 200, linkedMembers)
		base := srv.URL
		srv.Close()
		store := newMemStore(base, "OLD")
		_, err := mk(tuiDeps{store: store}).restore(context.Background(), base, ui.Identity{})
		if err == nil || errors.Is(err, ui.ErrSignedOut) || !pbapi.IsNetworkFailure(err) || len(store.deleted) != 0 {
			t.Fatalf("%v", err)
		}
	})
	t.Run("only the offline start offers it", func(t *testing.T) {
		t.Setenv("VANDAG_SERVER", "")
		srv := refreshAPI(t, 200, linkedMembers)
		base := srv.URL
		srv.Close()
		d := tuiDeps{store: newMemStore(base, fakeJWT("u1")), statePath: filepath.Join(dir, "st.json"), queuePath: filepath.Join(dir, "q2.json"),
			cachePath: filepath.Join(dir, "c2.json"), seenPath: filepath.Join(dir, "s2.json")}
		cfg, _, _ := startOnly(t, []string{"--server", base}, d)
		if !cfg.ConnectFirst || cfg.Connect.Restore == nil || cfg.Connect.RestoreBase != base {
			t.Fatalf("%+v", cfg.Connect)
		}
		cfg2, _, _ := startOnly(t, []string{"--server", base}, tuiDeps{store: newMemStore(base, ""), statePath: filepath.Join(dir, "st.json")})
		if cfg2.Connect.Restore != nil {
			t.Fatal("no token: a code, not a restore")
		}
	})
}
