package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vandag/tui/internal/authstore"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/seenstore"
	"vandag/tui/internal/ui"
	"vandag/tui/internal/ui/demo"
)

const (
	testToken      = "SECRET-TOKEN-DO-NOT-PRINT-9f8e7d"
	testDeviceCode = "DEVICE-CODE-SECRET-123"
	testUserCode   = "WDJB-MJHT"
)

// fakeAPI implements the §9.2 start and token routes. tokenReplies are served in
// order; the last one repeats. An entry with code "" is a success.
type fakeAPI struct {
	mu           sync.Mutex
	tokenReplies []tokenReply
	calls        int
	srv          *httptest.Server
}

type tokenReply struct {
	status int
	code   string
}

func newFakeAPI(t *testing.T, replies ...tokenReply) *fakeAPI {
	t.Helper()
	f := &fakeAPI{tokenReplies: replies}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/vandag/device/start", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"device_code":               testDeviceCode,
			"user_code":                 testUserCode,
			"verification_uri":          "https://vandag.test/link",
			"verification_uri_complete": "https://vandag.test/link?code=" + testUserCode,
			"expires_in":                600,
			"interval":                  5,
		})
	})
	mux.HandleFunc("POST /api/vandag/device/token", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		i := f.calls
		f.calls++
		if i >= len(f.tokenReplies) {
			i = len(f.tokenReplies) - 1
		}
		rep := f.tokenReplies[i]
		f.mu.Unlock()
		if rep.code != "" {
			writeJSON(w, rep.status, map[string]string{"error": rep.code})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"token":  testToken,
			"record": map[string]any{"id": "u1", "email": "pat@example.com"},
		})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// recordingOpener is a browser.Open stand-in that remembers the URLs it got.
type recordingOpener struct {
	urls   []string
	opened bool
	err    error
}

func (r *recordingOpener) open(u string) (bool, error) {
	r.urls = append(r.urls, u)
	return r.opened, r.err
}

func TestLoginSuccessNeverPrintsToken(t *testing.T) {
	// The first poll succeeds: the real poll interval is 5 s and the pending
	// path is covered by the pbapi tests with an injected clock.
	api := newFakeAPI(t, tokenReply{})
	store := authstore.NewFileStore(filepath.Join(t.TempDir(), "auth.json"))
	opener := &recordingOpener{opened: true}
	var out bytes.Buffer

	err := login(context.Background(), api.srv.URL, &out, loginDeps{store: store, open: opener.open})
	if err != nil {
		t.Fatalf("login: %v", err)
	}

	if strings.Contains(out.String(), testToken) {
		t.Fatalf("token leaked to stdout:\n%s", out.String())
	}
	if strings.Contains(out.String(), testDeviceCode) {
		t.Fatalf("device code leaked to stdout:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Signed in as pat@example.com") {
		t.Fatalf("missing sign-in line:\n%s", out.String())
	}
	if !strings.Contains(out.String(), testUserCode) {
		t.Fatalf("user code not shown:\n%s", out.String())
	}

	got, err := store.Load(api.srv.URL)
	if err != nil || got.Token != testToken {
		t.Fatalf("saved creds = (%+v, %v), want token", got, err)
	}
}

func TestLoginURLsCarryOnlyUserCode(t *testing.T) {
	api := newFakeAPI(t, tokenReply{})
	store := authstore.NewFileStore(filepath.Join(t.TempDir(), "auth.json"))
	opener := &recordingOpener{opened: false}
	var out bytes.Buffer

	if err := login(context.Background(), api.srv.URL, &out, loginDeps{store: store, open: opener.open}); err != nil {
		t.Fatalf("login: %v", err)
	}
	if len(opener.urls) != 1 {
		t.Fatalf("browser opened %d times, want 1", len(opener.urls))
	}
	if strings.Contains(opener.urls[0], testDeviceCode) {
		t.Fatalf("device code in browser URL: %s", opener.urls[0])
	}
	if !strings.Contains(opener.urls[0], testUserCode) {
		t.Fatalf("browser URL lacks user code: %s", opener.urls[0])
	}
	if strings.Contains(out.String(), testDeviceCode) {
		t.Fatalf("device code printed:\n%s", out.String())
	}
}

func TestLoginBrowserResultMessages(t *testing.T) {
	tests := []struct {
		name     string
		opened   bool
		err      error
		wantText string
	}{
		{"browser opened", true, nil, "Opened the approval page in your browser."},
		{"browser not opened", false, nil, "Open this link on any device"},
		{"browser error", false, errors.New("boom"), "Open this link on any device"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newFakeAPI(t, tokenReply{})
			store := authstore.NewFileStore(filepath.Join(t.TempDir(), "auth.json"))
			opener := &recordingOpener{opened: tt.opened, err: tt.err}
			var out bytes.Buffer
			if err := login(context.Background(), api.srv.URL, &out, loginDeps{store: store, open: opener.open}); err != nil {
				t.Fatalf("login: %v", err)
			}
			if !strings.Contains(out.String(), tt.wantText) {
				t.Fatalf("output missing %q:\n%s", tt.wantText, out.String())
			}
		})
	}
}

func TestLoginFailures(t *testing.T) {
	tests := []struct {
		name    string
		replies []tokenReply
		wantMsg string
	}{
		{"denied", []tokenReply{{status: 400, code: "access_denied"}}, "sign-in was denied"},
		{"expired", []tokenReply{{status: 400, code: "expired_token"}}, "the code expired"},
		{"invalid grant", []tokenReply{{status: 400, code: "invalid_grant"}}, "not recognised"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newFakeAPI(t, tt.replies...)
			path := filepath.Join(t.TempDir(), "auth.json")
			store := authstore.NewFileStore(path)
			var out bytes.Buffer

			err := login(context.Background(), api.srv.URL, &out, loginDeps{store: store, open: (&recordingOpener{}).open})
			if err == nil || !strings.Contains(err.Error(), tt.wantMsg) {
				t.Fatalf("err = %v, want containing %q", err, tt.wantMsg)
			}
			if _, err := store.Load(api.srv.URL); !errors.Is(err, authstore.ErrNotFound) {
				t.Fatalf("token saved despite failure: %v", err)
			}
			if strings.Contains(out.String(), testToken) {
				t.Fatal("token printed on failure")
			}
		})
	}
}

func TestLoginWithoutEmailSaysSignedIn(t *testing.T) {
	// A record without an email still signs in and prints a plain message.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/vandag/device/start" {
			writeJSON(w, http.StatusOK, map[string]any{
				"device_code": testDeviceCode, "user_code": testUserCode,
				"verification_uri": "https://vandag.test/link", "verification_uri_complete": "https://vandag.test/link?code=x",
				"expires_in": 600, "interval": 5,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"token": testToken, "record": map[string]any{"id": "u1"}})
	}))
	defer srv.Close()
	store := authstore.NewFileStore(filepath.Join(t.TempDir(), "auth.json"))
	var out bytes.Buffer
	if err := login(context.Background(), srv.URL, &out, loginDeps{store: store, open: (&recordingOpener{}).open}); err != nil {
		t.Fatalf("login: %v", err)
	}
	if !strings.Contains(out.String(), "Signed in.") || strings.Contains(out.String(), testToken) {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
}

func TestNormalizeServer(t *testing.T) {
	tests := []struct {
		in, want string
		wantErr  bool
	}{
		{in: "https://vandag.example.com", want: "https://vandag.example.com"},
		{in: "https://vandag.example.com/", want: "https://vandag.example.com"},
		{in: " http://localhost:8090 ", want: "http://localhost:8090"},
		{in: "http://127.0.0.1:8090", want: "http://127.0.0.1:8090"},
		{in: "http://[::1]:8090", want: "http://[::1]:8090"},
		{in: "http://pb.localhost", want: "http://pb.localhost"},
		{in: "http://pb.example.com", wantErr: true},
		{in: "http://192.168.1.10:8090", wantErr: true},
		{in: "http://localhost.evil.com", wantErr: true},
		{in: "vandag.example.com", wantErr: true},
		{in: "ftp://vandag.example.com", wantErr: true},
		{in: "https://", wantErr: true},
		{in: "javascript:alert(1)", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := normalizeServer(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRunArgs(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantOut  string
		wantErr  string
	}{
		{"flag only, http non-local server", []string{"--server", "http://example.com"}, 2, "", "must use https"},
		{"help", []string{"help"}, 0, "usage: vandag-tui", ""},
		{"version", []string{"version"}, 0, "vandag-tui ", ""},
		{"--version", []string{"--version"}, 0, "vandag-tui ", ""},
		{"unknown subcommand", []string{"nope"}, 2, "", "unknown command"},
		{"login without server or context", []string{"login"}, 2, "", "--server or --context is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(tt.args, &out, &errOut)
			if code != tt.wantCode {
				t.Fatalf("exit = %d, want %d (stderr %q)", code, tt.wantCode, errOut.String())
			}
			if tt.wantOut != "" && !strings.Contains(out.String(), tt.wantOut) {
				t.Fatalf("stdout = %q, want containing %q", out.String(), tt.wantOut)
			}
			if tt.wantErr != "" && !strings.Contains(errOut.String(), tt.wantErr) {
				t.Fatalf("stderr = %q, want containing %q", errOut.String(), tt.wantErr)
			}
		})
	}
}

func TestResolveMe(t *testing.T) {
	members := []domain.Member{
		{ID: "m1", Name: "Alex", User: "u1"},
		{ID: "m2", Name: "Kid"}, // profile with no own login
	}
	if m, ok := resolveMe(members, "u1", ""); !ok || m.ID != "m1" {
		t.Fatalf("resolveMe(u1) = %+v, %v", m, ok)
	}
	if _, ok := resolveMe(members, "u9", ""); ok {
		t.Fatal("unlinked user must not resolve")
	}
	if _, ok := resolveMe(members, "", ""); ok {
		t.Fatal("empty user id must not match a member without a login")
	}
}

// memStore is an in-memory authstore.Store that records deletes and saves.
type memStore struct {
	creds   map[string]authstore.Creds
	deleted []string
}

func newMemStore(server, token string) *memStore {
	s := &memStore{creds: map[string]authstore.Creds{}}
	if token != "" {
		s.creds[server] = authstore.Creds{Server: server, Token: token}
	}
	return s
}
func (s *memStore) Load(server string) (authstore.Creds, error) {
	c, ok := s.creds[server]
	if !ok {
		return authstore.Creds{}, authstore.ErrNotFound
	}
	return c, nil
}
func (s *memStore) Save(c authstore.Creds) error { s.creds[c.Server] = c; return nil }
func (s *memStore) Delete(server string) error {
	s.deleted = append(s.deleted, server)
	delete(s.creds, server)
	return nil
}

// refreshAPI fakes auth-refresh and the members list.
func refreshAPI(t *testing.T, refreshStatus int, members string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/collections/users/auth-refresh", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if refreshStatus != 200 {
			w.WriteHeader(refreshStatus)
			_, _ = w.Write([]byte(`{"status":401,"message":"nope"}`))
			return
		}
		_, _ = w.Write([]byte(`{"token":"NEW-TOKEN","record":{"id":"u1","email":"alex@example.com","household":"h1"}}`))
	})
	mux.HandleFunc("/api/collections/vandag_members/records", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"page":1,"totalPages":1,"items":` + members + `}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

const linkedMembers = `[{"id":"m1","household":"h1","name":"Alex","user":"u1"},{"id":"m2","household":"h1","name":"Kid"}]`

func TestRunTUIConnect(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	run := func(base string, store *memStore) (code int, stderr string, started *ui.Config) {
		var errOut bytes.Buffer
		code = runTUIWith([]string{"--server", base}, &errOut, tuiDeps{
			store:     store,
			newClient: pbapi.New,
			start:     func(cfg ui.Config) error { started = &cfg; return nil },
		})
		return code, errOut.String(), started
	}

	t.Run("no stored token", func(t *testing.T) {
		srv := refreshAPI(t, 200, linkedMembers)
		code, stderr, started := run(srv.URL, newMemStore(srv.URL, ""))
		if code != 0 || started == nil || !started.ConnectFirst || started.Connect == nil || started.Connect.Server != srv.URL || started.Connect.Notice != "" {
			t.Fatalf("code=%d started=%+v stderr=%q", code, started, stderr)
		}
	})

	t.Run("401 deletes the token", func(t *testing.T) {
		srv := refreshAPI(t, 401, linkedMembers)
		store := newMemStore(srv.URL, "OLD")
		code, stderr, started := run(srv.URL, store)
		if code != 0 || started == nil || !started.ConnectFirst || !strings.Contains(started.Connect.Notice, "signed out") || started.Connect.Server != srv.URL {
			t.Fatalf("code=%d stderr=%q started=%+v", code, stderr, started)
		}
		if len(store.deleted) != 1 || store.deleted[0] != srv.URL {
			t.Fatalf("deleted = %v", store.deleted)
		}
		if _, err := store.Load(srv.URL); !errors.Is(err, authstore.ErrNotFound) {
			t.Fatal("token should be gone")
		}
	})

	t.Run("network failure keeps the token", func(t *testing.T) {
		srv := refreshAPI(t, 200, linkedMembers)
		base := srv.URL
		store := newMemStore(base, "OLD")
		srv.Close() // connection refused
		code, stderr, started := run(base, store)
		if code != 0 || started == nil || !started.ConnectFirst || !strings.Contains(started.Connect.Notice, "offline") {
			t.Fatalf("code=%d stderr=%q started=%+v", code, stderr, started)
		}
		if len(store.deleted) != 0 {
			t.Fatalf("token deleted on a network error: %v", store.deleted)
		}
		if c, err := store.Load(base); err != nil || c.Token != "OLD" {
			t.Fatalf("token not kept: %+v %v", c, err)
		}
	})

	t.Run("no linked member", func(t *testing.T) {
		srv := refreshAPI(t, 200, `[{"id":"m2","household":"h1","name":"Kid"}]`)
		code, stderr, started := run(srv.URL, newMemStore(srv.URL, "OLD"))
		if code != 0 || started == nil || !started.ConnectFirst || !strings.Contains(started.Connect.Notice, "not linked to a household member") {
			t.Fatalf("code=%d stderr=%q started=%+v", code, stderr, started)
		}
	})

	t.Run("success saves the refreshed token", func(t *testing.T) {
		srv := refreshAPI(t, 200, linkedMembers)
		store := newMemStore(srv.URL, "OLD")
		code, stderr, started := run(srv.URL, store)
		if code != 0 || started == nil || started.ConnectFirst || started.Me != "m1" || started.Load == nil || started.Write == nil ||
			started.Account != (ui.Identity{Server: srv.URL, User: "u1"}) {
			t.Fatalf("code=%d stderr=%q started=%+v", code, stderr, started)
		}
		if c, _ := store.Load(srv.URL); c.Token != "NEW-TOKEN" {
			t.Fatalf("refreshed token not saved: %+v", c)
		}
		if strings.Contains(stderr, "NEW-TOKEN") {
			t.Fatal("token leaked to stderr")
		}
	})
}

func TestDemoModeNeedsNoServerOrStore(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	var got ui.Config
	started := false
	var stderr bytes.Buffer
	code := runTUIWith([]string{"--demo"}, &stderr, tuiDeps{
		start: func(cfg ui.Config) error { got, started = cfg, true; return nil },
	})
	if code != 0 || !started {
		t.Fatalf("code=%d started=%v stderr=%q", code, started, stderr.String())
	}
	if got.Me != demo.Me || got.Load == nil || got.Write == nil {
		t.Fatalf("cfg = %+v", got)
	}
	d, err := got.Load(context.Background())
	if err != nil || len(d.Tasks) == 0 || len(d.Members) == 0 {
		t.Fatalf("demo load: %v, %d tasks", err, len(d.Tasks))
	}
	// the demo writes to its own memory and the next load sees it
	if _, err := got.Write.UpdateTask(context.Background(), "i1", domain.ClaimPatch(demo.Me)); err != nil {
		t.Fatal(err)
	}
	if d2, _ := got.Load(context.Background()); len(domain.InboxTasks(d2.Tasks)) != len(domain.InboxTasks(d.Tasks))-1 {
		t.Fatal("demo claim did not survive a reload")
	}
}

// The last-seen stamp is kept per server and user in its own file, apart
// from auth.json, and --demo keeps it in memory only.
func TestSeenStoreWiring(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	srv := refreshAPI(t, 200, linkedMembers)
	path := filepath.Join(t.TempDir(), "vandag", "seen.json")
	var started *ui.Config
	var errOut bytes.Buffer
	code := runTUIWith([]string{"--server", srv.URL}, &errOut, tuiDeps{
		store: newMemStore(srv.URL, "OLD"), newClient: pbapi.New, seenPath: path,
		start: func(cfg ui.Config) error { started = &cfg; return nil },
	})
	if code != 0 || started == nil || started.Seen == nil {
		t.Fatalf("code=%d stderr=%q seen=%v", code, errOut.String(), started != nil && started.Seen != nil)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the state file must not be created before anything is seen")
	}
	if err := started.Seen.SetLastSeen(1234); err != nil {
		t.Fatal(err)
	}
	// it is the (server, user u1) scope of that very file
	if ms, _ := seenstore.New(path, srv.URL, "u1").LastSeen(); ms != 1234 {
		t.Errorf("stored under the wrong scope: %d", ms)
	}
	if ms, _ := seenstore.New(path, srv.URL, "u2").LastSeen(); ms != 0 {
		t.Errorf("another user shares it: %d", ms)
	}
	if filepath.Base(path) == "auth.json" {
		t.Fatal("must not be the auth file")
	}
	if p, err := seenstore.DefaultPath(); err != nil || filepath.Base(p) != "seen.json" {
		t.Errorf("default path %q %v", p, err)
	}

	var demoCfg ui.Config
	if code := runTUIWith([]string{"--demo"}, &errOut, tuiDeps{start: func(cfg ui.Config) error { demoCfg = cfg; return nil }, seenPath: path}); code != 0 {
		t.Fatal(code)
	}
	if demoCfg.Seen != nil {
		t.Error("--demo must keep last-seen in memory only")
	}
}

// Live updates: both modes hand the UI a stream source, and it ends with the
// program (run's context is cancelled when it returns, so a stream opened
// afterwards is closed at once, with no network touched).
func TestRealtimeSourceIsWiredAndTiedToTheProgram(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	closed := func(t *testing.T, name string, cfg ui.Config) {
		t.Helper()
		if cfg.Realtime == nil {
			t.Fatalf("%s: no realtime source", name)
		}
		select {
		case _, ok := <-cfg.Realtime():
			if ok {
				t.Fatalf("%s: event from a stopped program", name)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: the stream outlived the program", name)
		}
	}
	var demoCfg ui.Config
	if code := runTUIWith([]string{"--demo"}, io.Discard, tuiDeps{start: func(cfg ui.Config) error { demoCfg = cfg; return nil }}); code != 0 {
		t.Fatal(code)
	}
	closed(t, "demo", demoCfg)

	srv := refreshAPI(t, 200, linkedMembers)
	var cfg ui.Config
	code := runTUIWith([]string{"--server", srv.URL}, io.Discard, tuiDeps{
		store: newMemStore(srv.URL, "TOK"), newClient: pbapi.New,
		start: func(c ui.Config) error { cfg = c; return nil },
	})
	if code != 0 {
		t.Fatal(code)
	}
	closed(t, "server", cfg)
	if cfg.Refresh == nil {
		t.Fatal("no token refresh wired")
	}
}

func tokenExpiring(in time.Duration, now time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	claims := fmt.Sprintf(`{"id":"u1","exp":%d}`, now.Add(in).Unix())
	return enc([]byte(`{"alg":"HS256"}`)) + "." + enc([]byte(claims)) + ".sig"
}

func TestTokenIsRefreshedNearExpiryAndSaved(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		in   time.Duration
		want bool
	}{"30 min left": {30 * time.Minute, true}, "expired": {-time.Minute, true}, "5 h left": {5 * time.Hour, false}} {
		var calls int
		mux := http.NewServeMux()
		mux.HandleFunc("/api/collections/users/auth-refresh", func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"NEW-TOKEN","record":{"id":"u1"}}`))
		})
		srv := httptest.NewServer(mux)
		old := tokenExpiring(tc.in, now)
		store := newMemStore(srv.URL, old)
		c := pbapi.New(srv.URL)
		c.Token = old
		rf := &refresher{base: srv.URL, client: c, store: store, now: func() time.Time { return now }}
		if err := rf.maybe(context.Background()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		srv.Close()
		if (calls == 1) != tc.want || (calls > 1) {
			t.Fatalf("%s: %d refresh calls, want refresh=%v", name, calls, tc.want)
		}
		got, _ := store.Load(srv.URL)
		if tc.want && (c.CurrentToken() != "NEW-TOKEN" || got.Token != "NEW-TOKEN") {
			t.Fatalf("%s: client %q store %q", name, c.CurrentToken(), got.Token)
		}
		if !tc.want && (c.CurrentToken() != old || got.Token != old) {
			t.Fatalf("%s: token changed", name)
		}
	}
}

func TestTokenRefreshRejectedIsUnauthorized(t *testing.T) {
	srv := refreshAPI(t, 401, linkedMembers)
	now := time.Now()
	tok := tokenExpiring(time.Minute, now)
	c := pbapi.New(srv.URL)
	c.Token = tok
	store := newMemStore(srv.URL, tok)
	rf := &refresher{base: srv.URL, client: c, store: store, now: func() time.Time { return now }}
	if err := rf.maybe(context.Background()); !errors.Is(err, pbapi.ErrUnauthorized) {
		t.Fatalf("err = %v", err)
	}
	if got, _ := store.Load(srv.URL); got.Token != tok || c.CurrentToken() != tok {
		t.Fatal("a rejected refresh must leave the token alone")
	}
	if _, ok := jwtExp("not.a.jwt"); ok {
		t.Fatal("garbage has no exp")
	}
}

func TestVersionComesFromLdflags(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })
	version = "v9.9.9"
	var out, errOut bytes.Buffer
	if code := run([]string{"--version"}, &out, &errOut); code != 0 || out.String() != "vandag-tui v9.9.9\n" {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
}
