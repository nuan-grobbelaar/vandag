package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vandag/tui/internal/cache"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui"
	"vandag/tui/internal/writequeue"
)

func fakeJWT(userID string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"HS256"}`)) + "." + enc([]byte(`{"id":"`+userID+`","exp":4102444800}`)) + ".sig"
}

func TestQueueAndCacheWiring(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	srv := refreshAPI(t, 200, linkedMembers)
	dir := t.TempDir()
	qp, cp := filepath.Join(dir, "q.json"), filepath.Join(dir, "c.json")
	var started *ui.Config
	var errOut bytes.Buffer
	code := runTUIWith([]string{"--server", srv.URL}, &errOut, tuiDeps{
		store: newMemStore(srv.URL, "OLD"), newClient: pbapi.New, queuePath: qp, cachePath: cp,
		seenPath: filepath.Join(dir, "seen.json"),
		start:    func(cfg ui.Config) error { started = &cfg; return nil },
	})
	if code != 0 || started == nil || started.Queue == nil || started.Cache == nil {
		t.Fatalf("code=%d stderr=%q cfg=%+v", code, errOut.String(), started)
	}
	if started.Notice != "" {
		t.Fatalf("notice %q", started.Notice)
	}
	if _, err := started.Queue.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "x"}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(qp); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("queue file: %v %v", st, err)
	}

	// a corrupt queue file does not stop the start; it is set aside and said so
	if err := os.WriteFile(qp, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	started = nil
	code = runTUIWith([]string{"--server", srv.URL}, &errOut, tuiDeps{
		store: newMemStore(srv.URL, "OLD"), newClient: pbapi.New, queuePath: qp, cachePath: cp,
		seenPath: filepath.Join(dir, "seen.json"),
		start:    func(cfg ui.Config) error { started = &cfg; return nil },
	})
	if code != 0 || started == nil || !strings.Contains(started.Notice, "corrupt") || started.Queue.Len() != 0 {
		t.Fatalf("code=%d cfg=%+v", code, started)
	}
	if m, _ := filepath.Glob(qp + ".corrupt-*"); len(m) != 1 {
		t.Fatalf("bad queue file not kept aside: %v", m)
	}

	// --demo: in memory (no queue file, no cache)
	var demoCfg ui.Config
	if code := runTUIWith([]string{"--demo"}, &errOut, tuiDeps{queuePath: filepath.Join(dir, "demo-q.json"), cachePath: filepath.Join(dir, "demo-c.json"),
		start: func(cfg ui.Config) error { demoCfg = cfg; return nil }}); code != 0 {
		t.Fatal(code)
	}
	if demoCfg.Queue != nil || demoCfg.Cache != nil {
		t.Fatal("--demo must keep the queue in memory and have no cache")
	}
}

func TestOfflineStartUsesTheCache(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	srv := refreshAPI(t, 200, linkedMembers)
	base := srv.URL
	dir := t.TempDir()
	cp := filepath.Join(dir, "c.json")
	store := newMemStore(base, fakeJWT("u1"))
	srv.Close() // no server

	run := func() (int, string, *ui.Config) {
		var started *ui.Config
		var errOut bytes.Buffer
		code := runTUIWith([]string{"--server", base}, &errOut, tuiDeps{
			store: store, newClient: pbapi.New, queuePath: filepath.Join(dir, "q.json"), cachePath: cp,
			seenPath: filepath.Join(dir, "seen.json"),
			start:    func(cfg ui.Config) error { started = &cfg; return nil },
		})
		return code, errOut.String(), started
	}
	// nothing cached yet: the Connect screen, with an offline notice
	if code, stderr, started := run(); code != 0 || started == nil || !started.ConnectFirst || !strings.Contains(started.Connect.Notice, "offline") {
		t.Fatalf("code=%d stderr=%q started=%+v", code, stderr, started)
	}
	// a previous run cached data
	c := cache.New(cp)
	if err := c.Save(cache.Snapshot{Me: "m1", Household: domain.Household{ID: "h1"}, Members: []domain.Member{{ID: "m1", Name: "Alex"}}}); err != nil {
		t.Fatal(err)
	}
	code, stderr, started := run()
	if code != 0 || started == nil || started.Me != "m1" || started.Load == nil || started.Write == nil || started.Cache == nil {
		t.Fatalf("code=%d stderr=%q cfg=%+v", code, stderr, started)
	}
	if c, _ := store.Load(base); c.Token != fakeJWT("u1") {
		t.Fatal("the stored token must not change (the server was not asked)")
	}
	// a token that is not a JWT cannot name a cache: no offline start
	store2 := newMemStore(base, "OLD")
	var errOut bytes.Buffer
	var started2 *ui.Config
	if code := runTUIWith([]string{"--server", base}, &errOut, tuiDeps{store: store2, newClient: pbapi.New, queuePath: filepath.Join(dir, "q.json"), cachePath: cp,
		start: func(c ui.Config) error { started2 = &c; return nil }}); code != 0 || started2 == nil || !started2.ConnectFirst {
		t.Fatalf("code %d cfg %+v", code, started2)
	}
}

func TestJWTUserID(t *testing.T) {
	if got := jwtUserID(fakeJWT("abc123")); got != "abc123" {
		t.Fatal(got)
	}
	for _, bad := range []string{"", "x", "a.b", "a.!!!.c", "a." + base64.RawURLEncoding.EncodeToString([]byte("nope")) + ".c"} {
		if jwtUserID(bad) != "" {
			t.Errorf("%q", bad)
		}
	}
}
