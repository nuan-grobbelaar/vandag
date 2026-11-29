package main

// `vandag-tui import` (docs/tui-design.md §11.10.5): copying a local context
// into a household on a fake server.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/localstore"
	"vandag/tui/internal/pbapi"
)

// impAPI is a server with user u1 in households A (with Kim) and B. Creating a
// task whose id exists answers PocketBase's validation_not_unique; titles in
// refuse are answered 400, titles in boom 500.
type impAPI struct {
	srv          *httptest.Server
	mu           sync.Mutex
	tasks        []domain.Task
	bodies       []map[string]any
	refuse       map[string]bool
	boom         map[string]bool
	posts        int
	getStatus    int // when set, GET of one task answers this
	createStatus int // when set, every create answers this
}

func newImpAPI(t *testing.T) *impAPI {
	t.Helper()
	a := &impAPI{refuse: map[string]bool{}, boom: map[string]bool{}}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	members := []domain.Member{
		{ID: "mem0000000000a1", Household: hhA, Name: "Alex", User: "u1"},
		{ID: "mem0000000000a2", Household: hhA, Name: "Kim"},
		{ID: "mem0000000000b1", Household: hhB, Name: "Alex at work", User: "u1"},
	}
	mux.HandleFunc("POST /api/collections/users/auth-refresh", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]any{"token": fakeJWT("u1"), "record": map[string]any{"id": "u1", "email": "alex@example.com"}})
	})
	mux.HandleFunc("GET /api/collections/vandag_members/records", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": members})
	})
	mux.HandleFunc("GET /api/collections/vandag_households/records", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": []domain.Household{{ID: hhA, Name: "Home"}, {ID: hhB, Name: "Work"}}})
	})
	mux.HandleFunc("GET /api/collections/vandag_households/records/{id}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, domain.Household{ID: r.PathValue("id"), Name: "Home"})
	})
	mux.HandleFunc("GET /api/collections/vandag_tasks/records", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		items := []domain.Task{}
		hh := strings.Trim(strings.TrimPrefix(r.URL.Query().Get("filter"), "household = "), `"`)
		for _, tk := range a.tasks {
			if hh == "" || tk.Household == hh {
				items = append(items, tk)
			}
		}
		reply(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": items})
	})
	mux.HandleFunc("GET /api/collections/vandag_tasks/records/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.getStatus != 0 {
			reply(w, a.getStatus, map[string]any{"message": "nope"})
			return
		}
		for _, tk := range a.tasks {
			if tk.ID == r.PathValue("id") {
				reply(w, 200, tk)
				return
			}
		}
		reply(w, 404, map[string]any{"status": 404})
	})
	mux.HandleFunc("POST /api/collections/vandag_tasks/records", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.posts++
		a.bodies = append(a.bodies, b)
		if a.createStatus != 0 {
			reply(w, a.createStatus, map[string]any{"message": "auth"})
			return
		}
		id, _ := b["id"].(string)
		title, _ := b["title"].(string)
		switch {
		case a.boom[title]:
			reply(w, 500, map[string]any{"error": "boom"})
			return
		case a.refuse[title]:
			reply(w, 400, map[string]any{"message": "Failed to create record.", "data": map[string]any{"assignee": map[string]any{"code": "validation_invalid", "message": "bad"}}})
			return
		}
		for _, tk := range a.tasks {
			if tk.ID == id {
				reply(w, 400, map[string]any{"message": "Failed to create record.", "data": map[string]any{"id": map[string]any{"code": "validation_not_unique", "message": "taken"}}})
				return
			}
		}
		hh, _ := b["household"].(string)
		a.tasks = append(a.tasks, domain.Task{ID: id, Household: hh, Title: title})
		reply(w, 200, domain.Task{ID: id, Household: hh, Title: title})
	})
	a.srv = httptest.NewServer(mux)
	t.Cleanup(a.srv.Close)
	return a
}

func (a *impAPI) postCount() int { a.mu.Lock(); defer a.mu.Unlock(); return a.posts }

// importSetup: contexts "home" (server, household A, current) and "work" (local),
// the local file holding the given tasks.
func importSetup(t *testing.T, a *impAPI, seed func(st *localstore.Store, me string)) tuiDeps {
	t.Helper()
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	dir := t.TempDir()
	d := tuiDeps{store: newMemStore(a.srv.URL, fakeJWT("u1")), newClient: pbapi.New,
		contextsPath: filepath.Join(dir, "contexts.json"), statePath: filepath.Join(dir, "state.json"),
		seenPath: filepath.Join(dir, "seen.json"), localDir: filepath.Join(dir, "local")}
	d.writeCtx(t, `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"`+a.srv.URL+`","household":"`+hhA+`"},
	  "other":{"kind":"server","server":"`+a.srv.URL+`","household":"`+hhB+`"},
	  "work":{"kind":"local","name":"Sam"}}}`)
	st, err := localstore.Open(localstore.Options{Path: localFile(d, "work"), Context: "work", Member: "Sam", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	seed(st, st.Me().ID)
	return d
}

func runImport(d tuiDeps, args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = d.importCmd(args, &o, &e)
	return code, o.String(), e.String()
}

func seedWork(t *testing.T) func(st *localstore.Store, me string) {
	return func(st *localstore.Store, me string) {
		ctx := context.Background()
		for _, p := range []map[string]any{
			{"id": "loc000000000001", "title": "Plain", "assignee": []string{me}},
			{"id": "loc000000000002", "title": "Inbox one", "notes": "n", "type": "chore"},
			{"id": "loc000000000003", "title": "Weekly bins", "assignee": []string{me}, "due": "2026-12-01T18:00:00.000Z", "all_day": false,
				"recurrence": "FREQ=WEEKLY;INTERVAL=1;BYDAY=TU;TZOFFSET=0", "series_id": "series-1", "rotation": []string{me}, "type": "chore"},
		} {
			if _, err := st.CreateTask(ctx, p); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.UpdateTask(ctx, "loc000000000001", map[string]any{"status": "done", "done_at": "2026-11-25T10:00:00.000Z"}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestImportCopiesTasksIntoTheCurrentHouseholdAndMapsTheMember(t *testing.T) {
	a := newImpAPI(t)
	d := importSetup(t, a, seedWork(t))
	before, _ := os.ReadFile(localFile(d, "work"))
	code, out, errOut := runImport(d, "--from", "work")
	if code != 0 || errOut != "" || !strings.Contains(out, "Imported 3, skipped 0 (already there), failed 0") {
		t.Fatalf("%d\n%s\n%s", code, out, errOut)
	}
	if len(a.bodies) != 3 {
		t.Fatalf("bodies %v", a.bodies)
	}
	byID := map[string]map[string]any{}
	for _, b := range a.bodies {
		byID[b["id"].(string)] = b
		if b["household"] != hhA {
			t.Errorf("household %v", b["household"])
		}
	}
	plain, bins, inbox := byID["loc000000000001"], byID["loc000000000003"], byID["loc000000000002"]
	if got := plain["assignee"].([]any); len(got) != 1 || got[0] != "mem0000000000a1" || plain["status"] != "done" || plain["done_at"] == nil {
		t.Errorf("plain %v", plain)
	}
	if got := inbox["assignee"].([]any); len(got) != 0 || inbox["notes"] != "n" || inbox["type"] != "chore" {
		t.Errorf("inbox %v", inbox)
	}
	if rot := bins["rotation"].([]any); len(rot) != 1 || rot[0] != "mem0000000000a1" ||
		bins["recurrence"] != "FREQ=WEEKLY;INTERVAL=1;BYDAY=TU;TZOFFSET=0" || bins["series_id"] != "series-1" || bins["due"] == nil || bins["status"] != "open" {
		t.Errorf("bins %v", bins)
	}
	if _, has := bins["created_by"]; has {
		t.Error("created_by is the server's to set")
	}
	if after, _ := os.ReadFile(localFile(d, "work")); !bytes.Equal(before, after) {
		t.Error("the local file changed")
	}
}

func TestImportIsIdempotent(t *testing.T) {
	a := newImpAPI(t)
	d := importSetup(t, a, seedWork(t))
	if code, _, _ := runImport(d, "--from", "work"); code != 0 {
		t.Fatal("first run")
	}
	code, out, errOut := runImport(d, "--from", "work")
	if code != 0 || errOut != "" || !strings.Contains(out, "Imported 0, skipped 3 (already there), failed 0") {
		t.Fatalf("rerun: %d\n%s\n%s", code, out, errOut)
	}
	if len(a.tasks) != 3 {
		t.Fatalf("duplicates: %d", len(a.tasks))
	}
}

func TestImportIntoANamedContextAndAnIdTakenElsewhere(t *testing.T) {
	a := newImpAPI(t)
	d := importSetup(t, a, seedWork(t))
	// one id is held by a record of household C: another household's, not "already imported"
	a.tasks = []domain.Task{{ID: "loc000000000002", Household: hhC, Title: "Not ours"}}
	code, out, errOut := runImport(d, "--from", "work", "--into", "other")
	if code != 1 || !strings.Contains(out, "Imported 2, skipped 0 (already there), failed 1") ||
		!strings.Contains(errOut, "Inbox one: its id is taken by a record outside this household") {
		t.Fatalf("%d\n%s\n%s", code, out, errOut)
	}
	for _, b := range a.bodies {
		if b["household"] != hhB || (b["assignee"] != nil && len(b["assignee"].([]any)) > 0 && b["assignee"].([]any)[0] != "mem0000000000b1") {
			t.Errorf("not household B / member b1: %v", b)
		}
	}
}

func TestImportDryRunSendsNothing(t *testing.T) {
	a := newImpAPI(t)
	d := importSetup(t, a, seedWork(t))
	a.tasks = []domain.Task{{ID: "loc000000000002", Household: hhA, Title: "Inbox one"}}
	code, out, errOut := runImport(d, "--from", "work", "--dry-run")
	if code != 0 || errOut != "" || a.postCount() != 0 {
		t.Fatalf("%d posts %d\n%s\n%s", code, a.postCount(), out, errOut)
	}
	for _, want := range []string{"Would copy 3 tasks", "import   Plain (loc000000000001)", "skip     Inbox one (loc000000000002)",
		"Dry run: would import 2, skip 1 (already there), fail 0. Nothing was sent."} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

func TestImportPartialFailureCountsAndExitCode(t *testing.T) {
	a := newImpAPI(t)
	d := importSetup(t, a, seedWork(t))
	a.refuse["Plain"] = true
	a.boom["Weekly bins"] = true
	code, out, errOut := runImport(d, "--from", "work")
	if code != 1 || !strings.Contains(out, "Imported 1, skipped 0 (already there), failed 2") {
		t.Fatalf("%d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(errOut, "failed   Plain: Failed to create record. (HTTP 400)") || !strings.Contains(errOut, "failed   Weekly bins:") {
		t.Fatalf("stderr:\n%s", errOut)
	}
	// the failures are retried by a rerun, the success is skipped
	a.refuse["Plain"], a.boom["Weekly bins"] = false, false
	code, out, _ = runImport(d, "--from", "work")
	if code != 0 || !strings.Contains(out, "Imported 2, skipped 1 (already there), failed 0") {
		t.Fatalf("rerun %d\n%s", code, out)
	}
}

func TestImportRefusals(t *testing.T) {
	a := newImpAPI(t)
	d := importSetup(t, a, seedWork(t))
	cases := []struct {
		args []string
		code int
		want string
	}{
		{nil, 2, "needs --from"},
		{[]string{"--from", "home"}, 2, `--from "home" is a server context`},
		{[]string{"--from", "nope"}, 1, "nope"},
		{[]string{"--from", "work", "--into", "work"}, 2, `--into "work" is a local context`},
		{[]string{"--from", "work", "--into", "nope"}, 1, "nope"},
		{[]string{"--from", "work", "extra"}, 2, "unexpected argument"},
	}
	for _, c := range cases {
		code, _, errOut := runImport(d, c.args...)
		if code != c.code || !strings.Contains(errOut, c.want) {
			t.Errorf("%v: %d %q", c.args, code, errOut)
		}
	}
	if a.postCount() != 0 {
		t.Fatal("a refused import sent something")
	}
	// the current context is local and --into is not given
	d.writeCtx(t, `{"version":1,"current":"work","contexts":{"work":{"kind":"local"}}}`)
	if code, _, errOut := runImport(d, "--from", "work"); code != 2 || !strings.Contains(errOut, "is a local context") {
		t.Fatalf("default into local: %d %q", code, errOut)
	}
}

func TestImportNeedsASignInAndAHouseholdChoice(t *testing.T) {
	a := newImpAPI(t)
	d := importSetup(t, a, seedWork(t))
	d.store = newMemStore("", "")
	if code, _, errOut := runImport(d, "--from", "work"); code != 1 || !strings.Contains(errOut, "not signed in") || !strings.Contains(errOut, "vandag-tui login --context home") {
		t.Fatalf("%d %q", code, errOut)
	}
	// several memberships and the context names none: one line saying how to choose
	d = importSetup(t, a, seedWork(t))
	d.writeCtx(t, `{"version":1,"current":"home","contexts":{"home":{"kind":"server","server":"`+a.srv.URL+`"},"work":{"kind":"local"}}}`)
	if code, _, errOut := runImport(d, "--from", "work"); code != 1 || !strings.Contains(errOut, "several households") {
		t.Fatalf("%d %q", code, errOut)
	}
	if a.postCount() != 0 {
		t.Fatal("sent without a household")
	}
}

func TestImportEmptyLocalContext(t *testing.T) {
	a := newImpAPI(t)
	d := importSetup(t, a, func(*localstore.Store, string) {})
	code, out, _ := runImport(d, "--from", "work")
	if code != 0 || !strings.Contains(out, "Imported 0, skipped 0 (already there), failed 0") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestImportRefusesATaskWithAnUnknownLocalMemberAndSendsNothingForIt(t *testing.T) {
	a := newImpAPI(t)
	d := importSetup(t, a, func(st *localstore.Store, me string) {
		ctx := context.Background()
		_, _ = st.CreateTask(ctx, map[string]any{"id": "loc000000000001", "title": "Fine", "assignee": []string{me}})
	})
	// a hand-edited file: a second task that names a member that is not the local one
	raw, _ := os.ReadFile(localFile(d, "work"))
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	tasks := doc["tasks"].([]any)
	bad := map[string]any{"id": "loc000000000009", "title": "Foreign", "status": "open", "assignee": []string{"mem0000000000zz"}, "created": "x", "updated": "x"}
	doc["tasks"] = append(tasks, bad)
	raw, _ = json.Marshal(doc)
	_ = os.WriteFile(localFile(d, "work"), raw, 0o600)

	code, out, errOut := runImport(d, "--from", "work")
	if code != 1 || !strings.Contains(out, "Imported 1, skipped 0 (already there), failed 1") ||
		!strings.Contains(errOut, "Foreign: assigned to an unknown local member mem0000000000zz; nothing sent") {
		t.Fatalf("%d\n%s\n%s", code, out, errOut)
	}
	for _, b := range a.bodies {
		if b["id"] == "loc000000000009" {
			t.Fatal("the foreign task was sent")
		}
	}
}

func TestImportIdTakenCheckOnlyBlamesAnotherHouseholdOnNotFound(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   string
	}{{404, "outside this household"}, {500, "checking whether it is ours failed"}} {
		a := newImpAPI(t)
		d := importSetup(t, a, seedWork(t))
		a.tasks = []domain.Task{{ID: "loc000000000002", Household: hhC, Title: "Not ours"}}
		a.getStatus = tc.status
		_, _, errOut := runImport(d, "--from", "work")
		if !strings.Contains(errOut, "Inbox one: ") || !strings.Contains(errOut, tc.want) {
			t.Errorf("GET %d: %q", tc.status, errOut)
		}
		if tc.status == 500 && (strings.Contains(errOut, "outside this household") || !strings.Contains(errOut, "HTTP 500")) {
			t.Errorf("a 500 was blamed on another household: %q", errOut)
		}
	}
}

func TestImportStopsWhenTheSignInStopsWorking(t *testing.T) {
	a := newImpAPI(t)
	d := importSetup(t, a, seedWork(t))
	a.createStatus = 401
	code, out, errOut := runImport(d, "--from", "work")
	if code != 1 || a.postCount() != 1 || !strings.Contains(errOut, "stopped: not signed in any more") ||
		!strings.Contains(out, "Imported 0, skipped 0 (already there), failed 0") {
		t.Fatalf("%d posts %d\n%s\n%s", code, a.postCount(), out, errOut)
	}
	// 401 while checking an id that is taken stops it too
	a = newImpAPI(t)
	d = importSetup(t, a, seedWork(t))
	a.tasks = []domain.Task{{ID: "loc000000000001", Household: hhA, Title: "x"}}
	a.getStatus = 401
	code, _, errOut = runImport(d, "--from", "work")
	if code != 1 || !strings.Contains(errOut, "stopped: not signed in any more") {
		t.Fatalf("%d %q", code, errOut)
	}
}
