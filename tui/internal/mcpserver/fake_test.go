package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"vandag/tui/internal/cache"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/seenstore"
)

// A fake PocketBase for the household "Home": members, tasks, auth-refresh.

const (
	hhID  = "hh0000000000001"
	idAlx = "mem000000000001"
	idKim = "mem000000000002"
	idSam = "mem000000000003"
	idP1  = "mem000000000004"
	idP2  = "mem000000000005"
)

func tid(n int) string { return fmt.Sprintf("task%011d", n) }

var fixedNow = time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC) // 10:00 in Amsterdam

type reqRec struct {
	Method, Path string
	Body         map[string]any
}

type fakePB struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	members   []domain.Member
	tasks     map[string]map[string]any
	order     []string
	household domain.Household
	log       []reqRec
	// status, when set, answers a request with that status instead (non-zero).
	status func(method, path string) int
	nextID int
}

func newFakePB(t *testing.T) *fakePB {
	f := &fakePB{t: t, tasks: map[string]map[string]any{}}
	f.household = domain.Household{ID: hhID, Name: "Home", Timezone: "Europe/Amsterdam"}
	f.members = []domain.Member{
		{ID: idAlx, Household: hhID, Name: "Alex", Role: domain.RoleAdult, User: "user0000000001", Sort: 1},
		{ID: idKim, Household: hhID, Name: "Kim", Role: domain.RoleAdult, User: "user0000000002", Sort: 2},
		{ID: idSam, Household: hhID, Name: "Sam", Role: domain.RoleChild, Sort: 3},
		{ID: idP1, Household: hhID, Name: "Pat", Sort: 4},
		{ID: idP2, Household: hhID, Name: "pat", Sort: 5},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakePB) put(t domain.Task) {
	b, _ := json.Marshal(t)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.tasks[t.ID]; !ok {
		f.order = append(f.order, t.ID)
	}
	f.tasks[t.ID] = m
}

func (f *fakePB) get(id string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tasks[id]
}

func (f *fakePB) requests() []reqRec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]reqRec(nil), f.log...)
}

// writes are the non-GET requests, oldest first.
func (f *fakePB) writes() []reqRec {
	var out []reqRec
	for _, r := range f.requests() {
		if r.Method != "GET" && !strings.Contains(r.Path, "auth-refresh") {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakePB) json(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakePB) handle(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
	}
	f.mu.Lock()
	f.log = append(f.log, reqRec{r.Method, r.URL.Path, body})
	st := f.status
	f.mu.Unlock()
	if st != nil {
		if code := st(r.Method, r.URL.Path); code != 0 {
			f.json(w, code, map[string]any{"status": code, "message": "injected"})
			return
		}
	}
	p := strings.TrimPrefix(r.URL.Path, "/api/collections/")
	parts := strings.Split(p, "/")
	switch {
	case p == "users/auth-refresh":
		f.json(w, 200, map[string]any{"token": "NEW-TOKEN", "record": map[string]any{"id": "user0000000001"}})
	case len(parts) == 2 && parts[0] == "vandag_members":
		f.json(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": f.members})
	case len(parts) == 3 && parts[0] == "vandag_households":
		f.json(w, 200, f.household)
	case len(parts) == 2 && parts[0] == "vandag_tasks" && r.Method == "GET":
		f.mu.Lock()
		items := []map[string]any{}
		for _, id := range f.order {
			if t, ok := f.tasks[id]; ok {
				items = append(items, t)
			}
		}
		f.mu.Unlock()
		f.json(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": items})
	case len(parts) == 2 && parts[0] == "vandag_tasks" && r.Method == "POST":
		f.mu.Lock()
		id, _ := body["id"].(string)
		if id == "" {
			f.nextID++
			id = tid(900 + f.nextID)
		}
		rec := map[string]any{"id": id, "household": hhID, "created_by": idAlx, "assignee": []any{}, "status": "open",
			"created": "2026-11-26 09:00:00.000Z", "updated": "2026-11-26 09:00:00.000Z"}
		for k, v := range body {
			rec[k] = v
		}
		if _, ok := f.tasks[id]; !ok {
			f.order = append(f.order, id)
		}
		f.tasks[id] = rec
		f.mu.Unlock()
		f.json(w, 200, rec)
	case len(parts) == 3 && parts[0] == "vandag_tasks":
		id := parts[2]
		f.mu.Lock()
		rec, ok := f.tasks[id]
		if !ok {
			f.mu.Unlock()
			f.json(w, 404, map[string]any{"status": 404, "message": "not found"})
			return
		}
		switch r.Method {
		case "GET":
		case "PATCH":
			for k, v := range body {
				rec[k] = v
			}
		case "DELETE":
			delete(f.tasks, id)
			f.mu.Unlock()
			w.WriteHeader(204)
			return
		}
		f.mu.Unlock()
		f.json(w, 200, rec)
	default:
		f.json(w, 404, map[string]any{"status": 404})
	}
}

// fixture adds the day's tasks.
func (f *fakePB) fixture() {
	d := func(s string) string { return s } // PocketBase format below
	mk := func(n int, title string, assignee []string, by string, due string, allDay bool) domain.Task {
		return domain.Task{ID: tid(n), Household: hhID, Title: title, Assignee: assignee, CreatedBy: by, Due: d(due), AllDay: allDay,
			Type: domain.TypeTask, Status: domain.StatusOpen, Created: "2026-11-20 08:00:00.000Z", Updated: "2026-11-20 08:00:00.000Z"}
	}
	f.put(mk(1, "Dentist", []string{idAlx}, idKim, "2026-11-26 10:00:00.000Z", false))     // 11:00 local
	f.put(mk(2, "Water plants", []string{idAlx}, idAlx, "2026-11-25 23:00:00.000Z", true)) // anytime, 26th
	f.put(mk(3, "Pay invoice", []string{idAlx}, idAlx, "2026-11-24 12:00:00.000Z", false)) // 2 days late
	f.put(mk(4, "Kim: tax forms", []string{idKim}, idAlx, "2026-11-26 14:00:00.000Z", false))
	f.put(mk(5, "Buy a cake", []string{idAlx}, idKim, "2026-11-26 23:00:00.000Z", true)) // tomorrow anytime
	inbox := mk(6, "Fix the bike", nil, idKim, "", false)
	inbox.Created = "2026-11-26 08:00:00.000Z"
	f.put(inbox)
	shared := mk(7, "Clean the car", []string{idAlx, idKim}, idAlx, "2026-11-26 12:00:00.000Z", false)
	shared.CompletedBy = []domain.Completion{{Member: idKim, DoneAt: "2026-11-26T08:30:00.000Z"}}
	f.put(shared)
	done := mk(8, "Post letter", []string{idAlx}, idAlx, "2026-11-25 12:00:00.000Z", false)
	done.Status, done.DoneAt = domain.StatusDone, "2026-11-26 07:00:00.000Z"
	f.put(done)
	f.put(mk(9, "Kim only", []string{idKim}, idKim, "2026-11-26 12:00:00.000Z", false))
	f.put(mk(10, "Sam's homework", []string{idSam}, idKim, "2026-11-27 12:00:00.000Z", false))
}

func (f *fakePB) tasksList() []domain.Task {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.Task
	for _, id := range f.order {
		if m, ok := f.tasks[id]; ok {
			b, _ := json.Marshal(m)
			var t domain.Task
			_ = json.Unmarshal(b, &t)
			out = append(out, t)
		}
	}
	return out
}

// ---- harness ----------------------------------------------------------------

type env struct {
	t        *testing.T
	pb       *fakePB
	svc      *Service
	cs       *mcp.ClientSession
	dir      string
	queue    string
	cachePth string
	seenPth  string
	renewErr error
	// valid, if set, is the session's token validity check.
	valid func() bool
}

func (e *env) alex() domain.Member { return e.pb.members[0] }

type opt func(*Config, *env)

func newEnv(t *testing.T, opts ...opt) *env {
	t.Helper()
	e := &env{t: t, pb: newFakePB(t), dir: t.TempDir()}
	e.queue = filepath.Join(e.dir, "queue.json")
	e.cachePth = filepath.Join(e.dir, "cache.json")
	e.seenPth = filepath.Join(e.dir, "seen.json")
	cfg := Config{
		Server: e.pb.srv.URL, QueuePath: e.queue, CachePath: e.cachePth, SeenPath: e.seenPth,
		Now: func() time.Time { return fixedNow }, Version: "test", DrainEvery: time.Hour,
		NewID: func() string { return "newtask0000001" },
	}
	cfg.Connect = func(ctx context.Context) (Session, error) {
		c := pbapi.New(e.pb.srv.URL)
		c.SetToken("tok")
		return Session{Client: c, Me: e.alex(), Household: hhID,
			Renew: func(ctx context.Context) error { return e.renewErr },
			Valid: func() bool { return e.valid == nil || e.valid() }}, nil
	}
	for _, o := range opts {
		o(&cfg, e)
	}
	e.svc = New(cfg)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := e.svc.MCP().Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.cs = cs
	t.Cleanup(func() { _ = cs.Close(); _ = ss.Close() })
	return e
}

// call invokes a tool and decodes its structured result into out (when out
// is non-nil and the call succeeded). The raw result is returned.
func (e *env) call(name string, args map[string]any, out any) *mcp.CallToolResult {
	e.t.Helper()
	res, err := e.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		e.t.Fatalf("%s: protocol error: %v", name, err)
	}
	if out != nil && !res.IsError {
		reflect.ValueOf(out).Elem().SetZero() // no stale fields from an earlier call
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, out); err != nil {
			e.t.Fatalf("%s: decode: %v (%s)", name, err, b)
		}
	}
	return res
}

func (e *env) ok(name string, args map[string]any, out any) {
	e.t.Helper()
	if res := e.call(name, args, out); res.IsError {
		e.t.Fatalf("%s failed: %s", name, text(res))
	}
}

func (e *env) fail(name string, args map[string]any) string {
	e.t.Helper()
	res := e.call(name, args, nil)
	if !res.IsError {
		e.t.Fatalf("%s should have failed, got %s", name, text(res))
	}
	return text(res)
}

func text(res *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

// saveCache writes the TUI's read cache from the fake's current data.
func (e *env) saveCache() {
	e.t.Helper()
	snap := cache.Snapshot{Members: e.pb.members, Tasks: e.pb.tasksList(), Household: e.pb.household, Me: idAlx}
	if err := cache.New(e.cachePth).Save(snap); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) setLastSeen(ms int64) {
	if err := seenstore.New(e.seenPth, e.svc.cfg.Server, e.alex().User).SetLastSeen(ms); err != nil {
		e.t.Fatal(err)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
