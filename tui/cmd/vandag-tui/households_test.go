package main

// Several households per account (docs/tui-design.md §11.9): resolving "me" per
// household, scoping lists, writes and the stream, the files that belong to one
// household, the picker's saved choice, MCP and the CLI. A fake server only.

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

	"vandag/tui/internal/cache"
	"vandag/tui/internal/contexts"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/seenstore"
	"vandag/tui/internal/ui"
	"vandag/tui/internal/writequeue"
)

const (
	hhA = "hha000000000001" // "Home"
	hhB = "hhb000000000002" // "Work"
	hhC = "hhc000000000003" // someone else's
)

// hhAPI is a PocketBase whose user u1 is in households A ("Home", with Kim) and
// B ("Work"); household C belongs to another user. A list honours `filter`
// unless ignoreFilter is set.
type hhAPI struct {
	srv          *httptest.Server
	mu           sync.Mutex
	ignoreFilter bool
	members      []domain.Member
	households   []domain.Household
	tasks        []domain.Task
	created      []map[string]any
	newHousehold []map[string]any
	createStatus int
	filters      []string
}

func newHHAPI(t *testing.T) *hhAPI {
	t.Helper()
	a := &hhAPI{
		members: []domain.Member{
			{ID: "mem0000000000a1", Household: hhA, Name: "Alex", User: "u1"},
			{ID: "mem0000000000a2", Household: hhA, Name: "Kim"},
			{ID: "mem0000000000b1", Household: hhB, Name: "Alex at work", User: "u1"},
			{ID: "mem0000000000c1", Household: hhC, Name: "Stranger", User: "u9"},
		},
		households: []domain.Household{{ID: hhA, Name: "Home", Timezone: "Europe/London"}, {ID: hhB, Name: "Work", Timezone: "UTC"}},
		tasks: []domain.Task{
			{ID: "task00000000a01", Household: hhA, Title: "Dentist", Status: domain.StatusOpen},
			{ID: "task00000000b01", Household: hhB, Title: "Report", Status: domain.StatusOpen},
			{ID: "task00000000c01", Household: hhC, Title: "Secret", Status: domain.StatusOpen},
		},
	}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	want := func(r *http.Request) string {
		f := r.URL.Query().Get("filter")
		a.mu.Lock()
		defer a.mu.Unlock()
		a.filters = append(a.filters, f)
		if a.ignoreFilter || f == "" {
			return ""
		}
		return strings.Trim(strings.TrimPrefix(f, "household = "), `"`)
	}
	mux.HandleFunc("POST /api/collections/users/auth-refresh", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]any{"token": fakeJWT("u1"), "record": map[string]any{"id": "u1", "email": "alex@example.com"}})
	})
	mux.HandleFunc("GET /api/collections/vandag_members/records", func(w http.ResponseWriter, r *http.Request) {
		hh := want(r)
		items := []domain.Member{}
		for _, m := range a.members {
			if m.Household == hhC && hh != hhC {
				continue // the account never sees household C
			}
			if hh == "" || m.Household == hh {
				items = append(items, m)
			}
		}
		reply(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": items})
	})
	mux.HandleFunc("GET /api/collections/vandag_households/records", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": a.households})
	})
	mux.HandleFunc("GET /api/collections/vandag_households/records/{id}", func(w http.ResponseWriter, r *http.Request) {
		for _, h := range a.households {
			if h.ID == r.PathValue("id") {
				reply(w, 200, h)
				return
			}
		}
		reply(w, 404, map[string]any{"status": 404})
	})
	mux.HandleFunc("GET /api/collections/vandag_tasks/records", func(w http.ResponseWriter, r *http.Request) {
		hh := want(r)
		items := []domain.Task{}
		for _, tk := range a.tasks {
			if hh == "" || tk.Household == hh {
				items = append(items, tk)
			}
		}
		reply(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": items})
	})
	mux.HandleFunc("POST /api/collections/vandag_tasks/records", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		a.mu.Lock()
		a.created = append(a.created, b)
		a.mu.Unlock()
		hh, _ := b["household"].(string)
		id, _ := b["id"].(string)
		reply(w, 200, domain.Task{ID: id, Household: hh, Title: "x"})
	})
	mux.HandleFunc("POST /api/vandag/households", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		a.mu.Lock()
		a.newHousehold = append(a.newHousehold, b)
		status := a.createStatus
		a.mu.Unlock()
		if status != 0 {
			reply(w, status, map[string]any{"error": "invalid_name", "message": "name must be 1 to 64 characters"})
			return
		}
		reply(w, 200, map[string]any{
			"household": domain.Household{ID: hhC[:3] + "n00000000009", Name: b["name"].(string), Timezone: b["timezone"].(string)},
			"member":    domain.Member{ID: "mem0000000000n1", Household: hhC[:3] + "n00000000009", Name: b["member_name"].(string), User: "u1"}})
	})
	a.srv = httptest.NewServer(mux)
	t.Cleanup(a.srv.Close)
	return a
}

// hhDeps is a tuiDeps with the account signed in. Its queue, cache and seen
// files are NOT overridden: they live under the test's throwaway HOME.
func hhDeps(t *testing.T, a *hhAPI) tuiDeps {
	t.Helper()
	dir := t.TempDir()
	return tuiDeps{store: newMemStore(a.srv.URL, fakeJWT("u1")), newClient: pbapi.New,
		contextsPath: filepath.Join(dir, "contexts.json"), statePath: filepath.Join(dir, "state.json"),
		seenPath: filepath.Join(dir, "seen.json"), localDir: filepath.Join(dir, "local")}
}

func (d tuiDeps) writeCtx(t *testing.T, body string) { t.Helper(); writeContexts(t, d, body) }

func ctxFile(server, household string) string {
	h := ""
	if household != "" {
		h = `,"household":"` + household + `"`
	}
	return `{"version":1,"current":"home","contexts":{"home":{"kind":"server","server":"` + server + `"` + h + `}}}`
}

// ---- resolving me ---------------------------------------------------------

func TestResolveMePerHousehold(t *testing.T) {
	members := []domain.Member{
		{ID: "m1", Household: hhA, User: "u1"}, {ID: "m2", Household: hhB, User: "u1"},
		{ID: "m3", Household: hhA}, {ID: "m4", Household: hhC, User: "u9"},
	}
	if m, ok := resolveMe(members, "u1", hhB); !ok || m.ID != "m2" {
		t.Fatalf("B: %+v %v", m, ok)
	}
	if m, ok := resolveMe(members, "u1", hhA); !ok || m.ID != "m1" {
		t.Fatalf("A: %+v %v", m, ok)
	}
	if _, ok := resolveMe(members, "u1", ""); ok {
		t.Fatal("two memberships and no household must not resolve")
	}
	if m, ok := resolveMe(members, "u9", ""); !ok || m.ID != "m4" {
		t.Fatalf("one membership, no household: %+v %v", m, ok)
	}
	if _, ok := resolveMe(members, "u1", hhC); ok {
		t.Fatal("a household the user is not in")
	}
}

func TestConnectResolvesMemberHouseholdAndChoice(t *testing.T) {
	a := newHHAPI(t)
	d := hhDeps(t, a)
	ctx := context.Background()
	try := func(hh string) (domain.Member, error) {
		m, _, err := connect(ctx, a.srv.URL, d.store, d.newClient(a.srv.URL), hh)
		return m, err
	}
	if m, err := try(hhB); err != nil || m.ID != "mem0000000000b1" || m.Household != hhB {
		t.Fatalf("B: %+v %v", m, err)
	}
	if m, err := try(hhA); err != nil || m.ID != "mem0000000000a1" {
		t.Fatalf("A: %+v %v", m, err)
	}
	// several, none chosen: a choice with names, sorted
	_, err := try("")
	var ce *ui.ChoiceError
	if !errorsAs(err, &ce) || len(ce.Options) != 2 || ce.Options[0].Name != "Home" || ce.Options[1].Name != "Work" ||
		ce.Options[1].Member.ID != "mem0000000000b1" || ce.Email != "alex@example.com" {
		t.Fatalf("choice: %v %+v", err, ce)
	}
	// a household the account is not in names the ones it is in
	_, err = try(hhC)
	var ue *ui.UserError
	if !errorsAs(err, &ue) || !strings.Contains(err.Error(), "not a member of household "+hhC) || !strings.Contains(err.Error(), "Home ("+hhA+")") {
		t.Fatalf("not a member: %v", err)
	}
	// one membership: nothing to choose
	a.members = []domain.Member{a.members[0]}
	if m, err := try(""); err != nil || m.ID != "mem0000000000a1" {
		t.Fatalf("one membership: %+v %v", m, err)
	}
	// none at all
	a.members = []domain.Member{a.members[0]}
	a.members[0].User = "u7"
	var nm *ui.NoMemberError
	if _, err := try(""); !errorsAs(err, &nm) {
		t.Fatalf("no membership: %v", err)
	}
}

// ---- scoping --------------------------------------------------------------

func TestStartConfigScopesLoadsAndWritesToTheContextsHousehold(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	a := newHHAPI(t)
	d := hhDeps(t, a)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, ignore := range []bool{false, true} { // true: the server sends everything; the client still scopes
		a.mu.Lock()
		a.ignoreFilter = ignore
		a.mu.Unlock()
		cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}, household: hhB, server: a.srv.URL}
		cfg, ok := d.startConfig(ctx, cn, a.srv.URL, a.srv.URL)
		if !ok || cfg.ConnectFirst || cfg.Me != "mem0000000000b1" {
			t.Fatalf("ignore=%v: ok %v cfg %+v", ignore, ok, cfg)
		}
		data, err := cfg.Load(ctx)
		if err != nil || len(data.Tasks) != 1 || data.Tasks[0].Title != "Report" || len(data.Members) != 1 || data.Household.ID != hhB {
			t.Fatalf("ignore=%v: load %+v %v", ignore, data, err)
		}
		if cfg.Account.Household != hhB {
			t.Fatalf("account %+v", cfg.Account)
		}
		if _, err := cfg.Write.CreateTask(ctx, map[string]any{"title": "new", "id": "task00000000n01"}); err != nil {
			t.Fatal(err)
		}
		a.mu.Lock()
		last := a.created[len(a.created)-1]
		a.mu.Unlock()
		if last["household"] != hhB {
			t.Fatalf("create body %v", last)
		}
		if cfg.Stop != nil {
			cfg.Stop()
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, f := range a.filters {
		if f != "" && f != `household = "`+hhB+`"` {
			t.Errorf("filter %q", f)
		}
	}
}

func TestOneMembershipWithoutAHouseholdNeedsNoChoiceAndWritesNothing(t *testing.T) {
	a := newHHAPI(t)
	a.members = a.members[:2] // only household A, as before this step
	d := hhDeps(t, a)
	d.writeCtx(t, ctxFile(a.srv.URL, ""))
	before, _ := os.ReadFile(d.contextsPath)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}, ctxName: "home", server: a.srv.URL}
	cfg, ok := d.startConfig(ctx, cn, a.srv.URL, a.srv.URL)
	if !ok || cfg.ConnectFirst || cfg.Me != "mem0000000000a1" || cfg.Account.Household != "" {
		t.Fatalf("%+v", cfg)
	}
	cfg.Stop()
	if after, _ := os.ReadFile(d.contextsPath); !bytes.Equal(before, after) {
		t.Fatalf("the contexts file was written:\n%s", after)
	}
}

// ---- the picker's saved choice -------------------------------------------

func TestSeveralHouseholdsOpenThePickerAndTheChoiceIsSaved(t *testing.T) {
	a := newHHAPI(t)
	d := hhDeps(t, a)
	d.writeCtx(t, `{"version":1,"current":"home","extra":1,"contexts":{
	  "home":{"kind":"server","server":"`+a.srv.URL+`","note":"keep"},
	  "work":{"kind":"local","name":"Me"}}}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}, ctxName: "home", server: a.srv.URL}
	cfg, ok := d.startConfig(ctx, cn, a.srv.URL, a.srv.URL)
	if !ok || !cfg.ConnectFirst || cfg.Connect == nil || cfg.Connect.Choice == nil || len(cfg.Connect.Choice.Options) != 2 {
		t.Fatalf("no picker: %+v", cfg)
	}
	ce := cfg.Connect.Choice
	s, err := ce.Pick(ctx, ce.Options[1], ui.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if s.Me != "mem0000000000b1" || s.Identity.Household != hhB || s.Email != "alex@example.com" {
		t.Fatalf("session %+v", s.Identity)
	}
	data, err := s.Load(ctx)
	if err != nil || len(data.Tasks) != 1 || data.Tasks[0].Title != "Report" {
		t.Fatalf("load %+v %v", data, err)
	}
	f, err := d.contextStore().Load()
	if err != nil || f.Contexts["home"].Household != hhB || f.Current != "home" || f.Contexts["work"].Name != "Me" {
		t.Fatalf("saved choice: %+v %v", f, err)
	}
	if raw, _ := os.ReadFile(d.contextsPath); !strings.Contains(string(raw), `"note": "keep"`) || !strings.Contains(string(raw), `"extra": 1`) {
		t.Fatalf("other fields lost:\n%s", raw)
	}
	// the next start needs no choice
	cn2 := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}, ctxName: "home", household: hhB, server: a.srv.URL}
	cfg2, _ := d.startConfig(ctx, cn2, a.srv.URL, a.srv.URL)
	if cfg2.ConnectFirst || cfg2.Me != "mem0000000000b1" {
		t.Fatalf("second start: %+v", cfg2)
	}
	cfg2.Stop()
}

func TestAnAdHocSessionsChoiceIsNotSaved(t *testing.T) {
	a := newHHAPI(t)
	d := hhDeps(t, a)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}}
	cfg, _ := d.startConfig(ctx, cn, a.srv.URL, a.srv.URL)
	ce := cfg.Connect.Choice
	s, err := ce.Pick(ctx, ce.Options[0], ui.Identity{})
	if err != nil || s.Identity.Household != hhA {
		t.Fatalf("%+v %v", s.Identity, err)
	}
	s.Stop()
	if _, err := os.Stat(d.contextsPath); err == nil {
		t.Fatal("an ad-hoc session wrote a contexts file")
	}
}

func TestAHouseholdBelongsToItsServer(t *testing.T) {
	cn := &connector{household: hhA, server: "https://one.example.com"}
	if cn.hhOn("https://one.example.com") != hhA || cn.hhOn("https://two.example.com") != "" {
		t.Fatal("hhOn")
	}
	cn.movedTo("https://two.example.com")
	if cn.hh() != "" || cn.server != "https://two.example.com" {
		t.Fatalf("%+v", cn)
	}
}

// ---- the files of a household --------------------------------------------

func TestFilesAreKeyedByHouseholdAndTheOldOnesStayWithNoHousehold(t *testing.T) {
	base, user := "https://keys.example.com", "u1"
	d := tuiDeps{}
	legacyQ, _ := writequeue.DefaultPath(base, user)
	legacyC, _ := cache.DefaultPath(base, user)
	if d.queueFile(scopeKey(base, ""), user) != legacyQ || d.cacheFile(scopeKey(base, ""), user) != legacyC {
		t.Fatal("a context with no household must keep reading the files of before")
	}
	seen := map[string]bool{}
	for _, hh := range []string{"", hhA, hhB} {
		for _, p := range []string{d.queueFile(scopeKey(base, hh), user), d.cacheFile(scopeKey(base, hh), user)} {
			if seen[p] {
				t.Fatalf("two scopes share %s", p)
			}
			seen[p] = true
		}
	}
	// and two households of one account never share a seen stamp
	path := filepath.Join(t.TempDir(), "seen.json")
	_ = seenstore.New(path, scopeKey(base, hhA), user).SetLastSeen(111)
	if ms, _ := seenstore.New(path, scopeKey(base, hhB), user).LastSeen(); ms != 0 {
		t.Fatalf("seen leaked across households: %d", ms)
	}
	if ms, _ := seenstore.New(path, scopeKey(base, ""), user).LastSeen(); ms != 0 {
		t.Fatalf("seen leaked into the unkeyed scope: %d", ms)
	}
}

func legacyFiles(t *testing.T, d tuiDeps, base, user, household string) {
	t.Helper()
	if err := cache.New(d.cacheFile(base, user)).Save(cache.Snapshot{Me: "mem0000000000a1", Household: domain.Household{ID: household}}); err != nil {
		t.Fatal(err)
	}
	q, err := writequeue.Open(d.queueFile(base, user))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "x"}); err != nil {
		t.Fatal(err)
	}
	q.Close()
	if err := seenstore.New(d.seenFile(), base, user).SetLastSeen(555); err != nil {
		t.Fatal(err)
	}
}

func TestTheOldFilesPassToTheHouseholdTheyWereKeptFor(t *testing.T) {
	base, user := "https://adopt.example.com", "u1"
	a := &hhAPI{}
	_ = a
	d := tuiDeps{seenPath: filepath.Join(t.TempDir(), "seen.json")}
	legacyFiles(t, d, base, user, hhA)
	scopeA := scopeKey(base, hhA)

	// B is picked first, but the old files are A's: they go to A's scope (never
	// to B's), and the person is told where the queued change went.
	notice := d.adoptLegacy(base, user, hhB)
	if exists(d.cacheFile(scopeKey(base, hhB), user)) || exists(d.queueFile(scopeKey(base, hhB), user)) {
		t.Fatal("household B took files that were kept for A")
	}
	if !strings.Contains(notice, "1 change queued from before are waiting for household") || !strings.Contains(notice, hhA) {
		t.Fatalf("notice %q", notice)
	}
	if exists(d.queueFile(base, user)) {
		t.Fatal("the queue was left stranded under the old key")
	}
	// A's own context then finds everything in place and has nothing to say
	if n := d.adoptLegacy(base, user, hhA); n != "" {
		t.Fatalf("notice for the owner: %q", n)
	}
	snap, err := cache.New(d.cacheFile(scopeA, user)).Load()
	if err != nil || snap.Household.ID != hhA {
		t.Fatalf("cache: %+v %v", snap, err)
	}
	if ms, _ := seenstore.New(d.seenFile(), scopeA, user).LastSeen(); ms != 555 {
		t.Fatalf("seen: %d", ms)
	}
	if ms, _ := seenstore.New(d.seenFile(), base, user).LastSeen(); ms != 555 {
		t.Fatal("the seen entry of the unkeyed scope must stay")
	}
	if exists(d.queueFile(base, user)) {
		t.Fatal("the queue was not moved")
	}
	q, err := writequeue.Open(d.queueFile(scopeA, user))
	if err != nil || q.Len() != 1 {
		t.Fatalf("moved queue: %v len %d", err, q.Len())
	}
	q.Close()
	// once is enough: a queue made later under the old key is not taken
	q2, _ := writequeue.Open(d.queueFile(base, user))
	_, _ = q2.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "y"})
	q2.Close()
	if n := d.adoptLegacy(base, user, hhA); !exists(d.queueFile(base, user)) || !strings.Contains(n, "kept under the old key") {
		t.Fatalf("a second adoption took the queue again, or said nothing: %q", n)
	}
}

func TestALegacyQueueThatCannotBeMatchedIsKeptAndSaid(t *testing.T) {
	base, user := "https://nomatch.example.com", "u1"
	d := tuiDeps{seenPath: filepath.Join(t.TempDir(), "seen.json")}
	q, err := writequeue.Open(d.queueFile(base, user))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"x", "y"} {
		_, _ = q.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: id})
	}
	q.Close()
	notice := d.adoptLegacy(base, user, hhA) // no old cache: nobody can say whose it is
	if !strings.Contains(notice, "2 changes queued from before could not be matched") || !strings.Contains(notice, "logout --force") {
		t.Fatalf("notice %q", notice)
	}
	if writequeue.Peek(d.queueFile(base, user)) != 2 || exists(d.queueFile(scopeKey(base, hhA), user)) {
		t.Fatal("the queue was moved or dropped")
	}
	// an empty old queue is nothing to say
	d2 := tuiDeps{seenPath: filepath.Join(t.TempDir(), "seen.json")}
	if n := d2.adoptLegacy("https://empty.example.com", user, hhA); n != "" {
		t.Fatalf("notice with nothing queued: %q", n)
	}
}

func TestBuildSessionShowsTheLegacyQueueNotice(t *testing.T) {
	base := "https://notice.example.com"
	d := tuiDeps{store: newMemStore("", ""), newClient: pbapi.New, seenPath: filepath.Join(t.TempDir(), "seen.json")}
	legacyFiles(t, d, base, "u1", hhA) // the old files are household A's
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := d.buildSession(ctx, base, hhB, pbapi.New(base), domain.Member{ID: "m2", Household: hhB, User: "u1"}, ui.Identity{})
	defer s.Stop()
	if !strings.Contains(s.Notice, "waiting for household") {
		t.Fatalf("notice %q", s.Notice)
	}
}

func TestBuildSessionKeysItsStoresByHousehold(t *testing.T) {
	base := "https://session.example.com"
	d := tuiDeps{store: newMemStore("", ""), newClient: pbapi.New, seenPath: filepath.Join(t.TempDir(), "seen.json")}
	cl := pbapi.New(base)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	me := domain.Member{ID: "m1", Household: hhA, User: "u1"}
	a1 := d.buildSession(ctx, base, hhA, cl, me, ui.Identity{})
	a2 := d.buildSession(ctx, base, hhB, cl, domain.Member{ID: "m2", Household: hhB, User: "u1"}, ui.Identity{})
	legacy := d.buildSession(ctx, base, "", cl, me, ui.Identity{})
	if a1.Identity.Household != hhA || a2.Identity.Household != hhB || legacy.Identity.Household != "" {
		t.Fatalf("identities %+v %+v %+v", a1.Identity, a2.Identity, legacy.Identity)
	}
	_ = a1.Seen.SetLastSeen(111)
	if ms, _ := a2.Seen.LastSeen(); ms != 0 {
		t.Fatal("seen stamp shared by two households")
	}
	if ms, _ := legacy.Seen.LastSeen(); ms != 0 {
		t.Fatal("seen stamp shared with the unkeyed scope")
	}
	// the running account of the same household keeps its stores; another household's does not
	same := d.buildSession(ctx, base, hhA, cl, me, a1.Identity)
	if same.Queue != nil || same.Cache != nil {
		t.Fatal("the running household keeps its own stores")
	}
	other := d.buildSession(ctx, base, hhB, cl, domain.Member{ID: "m2", Household: hhB, User: "u1"}, a1.Identity)
	if other.Queue == nil || other.Cache == nil {
		t.Fatal("another household gets its own stores")
	}
	for _, s := range []ui.Session{a1, a2, legacy, same, other} {
		s.Stop()
	}
}

func TestLogoutRemovesEveryHouseholdsFiles(t *testing.T) {
	a := newHHAPI(t)
	d := hhDeps(t, a)
	d.writeCtx(t, `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"`+a.srv.URL+`","household":"`+hhA+`"},
	  "work":{"kind":"server","server":"`+a.srv.URL+`","household":"`+hhB+`"}}}`)
	base := a.srv.URL
	files := []string{}
	for _, hh := range []string{"", hhA, hhB} {
		sc := scopeKey(base, hh)
		if err := cache.New(d.cacheFile(sc, "u1")).Save(cache.Snapshot{Me: "m"}); err != nil {
			t.Fatal(err)
		}
		_ = seenstore.New(d.seenFile(), sc, "u1").SetLastSeen(1)
		files = append(files, d.cacheFile(sc, "u1"))
	}
	// queued changes of any household stop a plain logout
	q, _ := writequeue.Open(d.queueFile(scopeKey(base, hhB), "u1"))
	_, _ = q.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "x"})
	q.Close()
	if _, err := d.signOutLocal(base, false); err == nil {
		t.Fatal("a household's queued change did not stop the sign-out")
	}
	if _, err := d.signOutLocal(base, true); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if exists(f) {
			t.Errorf("%s survived the sign-out", f)
		}
	}
	for _, hh := range []string{"", hhA, hhB} {
		if ms, _ := seenstore.New(d.seenFile(), scopeKey(base, hh), "u1").LastSeen(); ms != 0 {
			t.Errorf("seen of %q survived", hh)
		}
	}
	if exists(d.queueFile(scopeKey(base, hhB), "u1")) {
		t.Error("the queue survived a forced sign-out")
	}
}

// ---- MCP ------------------------------------------------------------------

func TestMCPWithSeveralHouseholdsAndNoneChosenSaysHowToChoose(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	a := newHHAPI(t)
	dir := t.TempDir()
	d := mcpDeps(dir, newMemStore(a.srv.URL, fakeJWT("u1")))
	cs, _, _ := startMCP(t, []string{"--server", a.srv.URL}, d)
	msg, isErr := toolText(t, cs, "whoami", nil)
	if !isErr || !strings.Contains(msg, "several households") || !strings.Contains(msg, "Home ("+hhA+")") ||
		!strings.Contains(msg, "Work ("+hhB+")") || !strings.Contains(msg, "context add NAME --server URL --household ID") {
		t.Fatalf("%v %q", isErr, msg)
	}
	if strings.Contains(msg, "\n") {
		t.Fatalf("not one line: %q", msg)
	}
	if _, isErr := toolText(t, cs, "add_task", map[string]any{"title": "x"}); !isErr {
		t.Fatal("a write went through with no household")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.created) != 0 {
		t.Fatal("a task was created")
	}
}

func TestMCPReadsAndWritesOnlyTheContextsHousehold(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	a := newHHAPI(t)
	a.ignoreFilter = true // and the server leaks everything
	dir := t.TempDir()
	d := mcpDeps(dir, newMemStore(a.srv.URL, fakeJWT("u1")))
	writeContexts(t, d, ctxFile(a.srv.URL, hhB))
	cs, _, _ := startMCP(t, []string{"--context", "home"}, d)
	msg, isErr := toolText(t, cs, "whoami", nil)
	if isErr || !strings.Contains(msg, `"name":"Alex at work"`) || !strings.Contains(msg, hhB) || !strings.Contains(msg, `"name":"Work"`) {
		t.Fatalf("whoami: %v %s", isErr, msg)
	}
	all, isErr := toolText(t, cs, "list_tasks", map[string]any{"inbox": true})
	if isErr || !strings.Contains(all, "Report") || strings.Contains(all, "Dentist") || strings.Contains(all, "Secret") {
		t.Fatalf("list_tasks: %v %s", isErr, all)
	}
	if out, isErr := toolText(t, cs, "add_task", map[string]any{"title": "Call"}); isErr {
		t.Fatalf("add_task: %s", out)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.created) != 1 || a.created[0]["household"] != hhB {
		t.Fatalf("created %v", a.created)
	}
}

func TestMCPOfflineUsesTheContextsHouseholdFilesOnly(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	a := newHHAPI(t)
	base := a.srv.URL
	a.srv.Close() // the server is down when the MCP server starts
	d := hhDeps(t, a)
	d.writeCtx(t, ctxFile(base, hhB))
	snap := func(hh, me string) cache.Snapshot {
		return cache.Snapshot{Me: me, Household: domain.Household{ID: hh, Name: "H", Timezone: "UTC"},
			Members: []domain.Member{{ID: me, Household: hh, Name: "Alex", User: "u1"}}}
	}
	// The unkeyed cache is household A's: a context on B must not use it.
	if err := cache.New(d.cacheFile(base, "u1")).Save(snap(hhA, "mem0000000000a1")); err != nil {
		t.Fatal(err)
	}
	cs, _, _ := startMCP(t, []string{"--context", "home"}, d)
	if msg, isErr := toolText(t, cs, "add_task", map[string]any{"title": "From the train"}); !isErr {
		t.Fatalf("household B ran on household A's cache: %s", msg)
	}
	// B's own cache: the task is queued in B's queue file, never the unkeyed one.
	if err := cache.New(d.cacheFile(scopeKey(base, hhB), "u1")).Save(snap(hhB, "mem0000000000b1")); err != nil {
		t.Fatal(err)
	}
	cs2, _, _ := startMCP(t, []string{"--context", "home"}, d)
	msg, isErr := toolText(t, cs2, "add_task", map[string]any{"title": "From the train"})
	if isErr || !strings.Contains(msg, "queued offline") {
		t.Fatalf("add_task: %v %s", isErr, msg)
	}
	data, err := os.ReadFile(d.queueFile(scopeKey(base, hhB), "u1"))
	if err != nil || !strings.Contains(string(data), "From the train") {
		t.Fatalf("keyed queue: %v %s", err, data)
	}
	if exists(d.queueFile(base, "u1")) {
		t.Fatal("the unkeyed queue was used for a household context")
	}
}

// ---- the CLI --------------------------------------------------------------

func runHousehold(d tuiDeps, args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = d.householdCmd(args, &o, &e)
	return code, o.String(), e.String()
}

func TestHouseholdList(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	a := newHHAPI(t)
	d := hhDeps(t, a)
	d.writeCtx(t, ctxFile(a.srv.URL, hhB))
	code, out, errOut := runHousehold(d, "list")
	if code != 0 || errOut != "" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "  "+hhA+"  Home  (you are Alex)") || !strings.HasPrefix(lines[1], "* "+hhB+"  Work  (you are Alex at work)") {
		t.Fatalf("list:\n%s", out)
	}
	if strings.Contains(out, hhC) || strings.Contains(out, "Stranger") {
		t.Fatal("another account's household is listed")
	}
	// no household in the context, several memberships: it says what to do
	d.writeCtx(t, ctxFile(a.srv.URL, ""))
	if _, out, _ := runHousehold(d, "list", "--context", "home"); !strings.Contains(out, "no household chosen") {
		t.Fatalf("hint missing:\n%s", out)
	}
	// ad-hoc server
	if code, out, _ := runHousehold(d, "list", "--server", a.srv.URL); code != 0 || !strings.Contains(out, "Home") {
		t.Fatalf("--server: %d %s", code, out)
	}
	// no memberships
	a.members = a.members[3:]
	if code, out, _ := runHousehold(d, "list"); code != 0 || !strings.Contains(out, "No households") {
		t.Fatalf("empty: %d %s", code, out)
	}
}

func TestHouseholdCommandErrors(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	a := newHHAPI(t)
	d := hhDeps(t, a)
	d.writeCtx(t, ctxFile(a.srv.URL, "")+"")
	local := `{"version":1,"current":"solo","contexts":{"solo":{"kind":"local"}}}`
	cases := []struct {
		name string
		args []string
		code int
		want string
		file string
	}{
		{"no command", nil, 2, "needs a command", ""},
		{"unknown", []string{"nope"}, 2, "unknown household command", ""},
		{"create without name", []string{"create", "--member-name", "Me"}, 2, "needs a household NAME", ""},
		{"create without member", []string{"create", "Solo"}, 2, "needs --member-name", ""},
		{"bad zone", []string{"create", "Solo", "--member-name", "Me", "--timezone", "Mars/Base"}, 2, "not a time zone", ""},
		{"Local zone", []string{"create", "Solo", "--member-name", "Me", "--timezone", "Local"}, 2, "not a time zone", ""},
		{"long name", []string{"create", strings.Repeat("x", 65), "--member-name", "Me"}, 2, "1 to 64", ""},
		{"bad ctx name", []string{"create", "Solo", "--member-name", "Me", "--add-context", "Bad Name"}, 2, "invalid context name", ""},
		{"extra arg", []string{"list", "extra"}, 2, "unexpected argument", ""},
		{"local context", []string{"list"}, 1, "is local", local},
		{"unknown context", []string{"list", "--context", "zzz"}, 1, "no context named", ""},
	}
	for _, c := range cases {
		if c.file != "" {
			d.writeCtx(t, c.file)
		}
		code, out, errOut := runHousehold(d, c.args...)
		if code != c.code || !strings.Contains(errOut, c.want) || strings.TrimSpace(out) != "" && c.code != 0 {
			t.Errorf("%s: %d %q %q", c.name, code, out, errOut)
		}
		if c.file != "" {
			d.writeCtx(t, ctxFile(a.srv.URL, ""))
		}
	}
	a.mu.Lock()
	if len(a.newHousehold) != 0 {
		t.Errorf("a refused command reached the server: %v", a.newHousehold)
	}
	a.mu.Unlock()
	// not signed in
	d.store = newMemStore("", "")
	code, _, errOut := runHousehold(d, "list")
	if code != 1 || !strings.Contains(errOut, "not signed in") || !strings.Contains(errOut, "login --context home") {
		t.Fatalf("%d %q", code, errOut)
	}
}

func TestHouseholdCreate(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	a := newHHAPI(t)
	d := hhDeps(t, a)
	d.writeCtx(t, ctxFile(a.srv.URL, hhA))
	code, out, errOut := runHousehold(d, "create", "Side Project!", "--member-name", " Me ", "--timezone", "Europe/London")
	if code != 0 || errOut != "" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	a.mu.Lock()
	body := a.newHousehold[0]
	a.mu.Unlock()
	if body["name"] != "Side Project!" || body["member_name"] != "Me" || body["timezone"] != "Europe/London" {
		t.Fatalf("body %v", body)
	}
	newID := hhC[:3] + "n00000000009"
	wantCmd := "vandag-tui context add side-project --server " + a.srv.URL + " --household " + newID
	if !strings.Contains(out, "Created household \"Side Project!\" ("+newID+")") || !strings.Contains(out, wantCmd) {
		t.Fatalf("output:\n%s\nwant the command %q", out, wantCmd)
	}
	// no context was added without --add-context
	if f, _ := d.contextStore().Load(); len(f.Contexts) != 1 {
		t.Fatalf("contexts %+v", f.Contexts)
	}
	// the default time zone is this machine's: one the server's check accepts
	t.Setenv("TZ", "Europe/Berlin")
	if code, _, e := runHousehold(d, "create", "Berlin", "--member-name", "Me"); code != 0 {
		t.Fatal(e)
	}
	a.mu.Lock()
	if a.newHousehold[1]["timezone"] != "Europe/Berlin" {
		t.Errorf("default zone %v", a.newHousehold[1]["timezone"])
	}
	a.mu.Unlock()

	// --add-context adds it, with the household, keeping the rest
	code, out, errOut = runHousehold(d, "create", "Third", "--member-name", "Me", "--add-context", "third")
	if code != 0 || !strings.Contains(out, "Added context third") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	f, _ := d.contextStore().Load()
	if c := f.Contexts["third"]; c.Server != a.srv.URL || c.Household != newID || f.Contexts["home"].Household != hhA || f.Current != "home" {
		t.Fatalf("contexts %+v", f)
	}
	// an existing context name: the household was made, the context was not, and it says so
	code, out, errOut = runHousehold(d, "create", "Fourth", "--member-name", "Me", "--add-context", "home")
	if code != 1 || !strings.Contains(out, "Created household") || !strings.Contains(errOut, "was not added") || !strings.Contains(errOut, "context add home --server") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	// the server's refusal is shown
	a.mu.Lock()
	a.createStatus = 400
	a.mu.Unlock()
	code, _, errOut = runHousehold(d, "create", "Fifth", "--member-name", "Me")
	if code != 1 || !strings.Contains(errOut, "name must be 1 to 64 characters") {
		t.Fatalf("%d %q", code, errOut)
	}
}

func TestContextAddWithHousehold(t *testing.T) {
	d := ctxDeps(t)
	if code, out, e := runCtx(d, "add", "home", "--server", "https://pb.example.com", "--household", hhA); code != 0 || !strings.Contains(out, "household "+hhA) {
		t.Fatalf("%d %q %q", code, out, e)
	}
	f, _ := d.contextStore().Load()
	if f.Contexts["home"].Household != hhA || f.Contexts["home"].Server != "https://pb.example.com" {
		t.Fatalf("%+v", f.Contexts["home"])
	}
	if _, out, _ := runCtx(d); !strings.Contains(out, "household "+hhA) {
		t.Fatalf("list lacks the household:\n%s", out)
	}
	for name, args := range map[string][]string{
		"bad id":     {"add", "x", "--server", "https://pb.example.com", "--household", "nope"},
		"with local": {"add", "y", "--local", "--household", hhA},
	} {
		if code, _, e := runCtx(d, args...); code != 2 || !strings.Contains(e, "household") {
			t.Errorf("%s: %d %q", name, code, e)
		}
	}
	// without the flag nothing changes for existing users
	if code, _, e := runCtx(d, "add", "plain", "--server", "https://p2.example.com"); code != 0 {
		t.Fatal(e)
	}
	if f, _ = d.contextStore().Load(); f.Contexts["plain"].Household != "" {
		t.Fatal("a household appeared from nowhere")
	}
	if _, err := os.ReadFile(d.contextsPath); err != nil {
		t.Fatal(err)
	}
	var _ = contexts.KindServer
}
