package pbapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"vandag/tui/internal/domain"
)

const (
	hhHome = "hh0000000000001"
	hhWork = "hh0000000000002"
)

// multiServer is a PocketBase for an account in two households. A list honours
// `filter` unless ignoreFilter is set (a server that did not, or a bug), and
// always leaks one task of the other household when leak is set.
type multiServer struct {
	mu           sync.Mutex
	ignoreFilter bool
	leak         bool
	filters      []string
	bodies       []map[string]any
	paths        []string
	tasks        map[string]domain.Task
	srv          *httptest.Server
}

func newMultiServer(t *testing.T) *multiServer {
	s := &multiServer{tasks: map[string]domain.Task{
		"task00000000001": {ID: "task00000000001", Household: hhHome, Title: "home task"},
		"task00000000002": {ID: "task00000000002", Household: hhWork, Title: "work task"},
	}}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	filterHH := func(r *http.Request) string {
		f := r.URL.Query().Get("filter")
		s.mu.Lock()
		s.filters = append(s.filters, f)
		ignore := s.ignoreFilter
		s.mu.Unlock()
		if ignore || f == "" {
			return ""
		}
		return strings.Trim(strings.TrimPrefix(f, "household = "), `"`)
	}
	mux.HandleFunc("GET /api/collections/vandag_members/records", func(w http.ResponseWriter, r *http.Request) {
		hh := filterHH(r)
		var items []domain.Member
		for _, m := range []domain.Member{
			{ID: "mem000000000001", Household: hhHome, Name: "Alex", User: "u1"},
			{ID: "mem000000000002", Household: hhHome, Name: "Kim"},
			{ID: "mem000000000003", Household: hhWork, Name: "Alex (work)", User: "u1"},
		} {
			if hh == "" || m.Household == hh {
				items = append(items, m)
			}
		}
		reply(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": items})
	})
	mux.HandleFunc("GET /api/collections/vandag_tasks/records", func(w http.ResponseWriter, r *http.Request) {
		hh := filterHH(r)
		items := []domain.Task{}
		s.mu.Lock()
		for _, tk := range s.tasks {
			if hh == "" || tk.Household == hh {
				items = append(items, tk)
			}
		}
		if s.leak {
			items = append(items, s.tasks["task00000000002"]) // the work household's
		}
		s.mu.Unlock()
		reply(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": items})
	})
	mux.HandleFunc("POST /api/collections/vandag_tasks/records", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		s.mu.Lock()
		s.bodies = append(s.bodies, b)
		s.mu.Unlock()
		hh, _ := b["household"].(string)
		reply(w, 200, domain.Task{ID: "task00000000009", Household: hh, Title: "x"})
	})
	mux.HandleFunc("/api/collections/vandag_tasks/records/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.Method+" "+r.PathValue("id"))
		tk, ok := s.tasks[r.PathValue("id")]
		s.mu.Unlock()
		if !ok {
			reply(w, 404, map[string]any{"status": 404, "message": "not found"})
			return
		}
		if r.Method == http.MethodPatch {
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			s.mu.Lock()
			s.bodies = append(s.bodies, b)
			s.mu.Unlock()
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(204)
			return
		}
		reply(w, 200, tk)
	})
	mux.HandleFunc("GET /api/collections/vandag_households/records", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]any{"page": 1, "totalPages": 1, "items": []domain.Household{
			{ID: hhHome, Name: "Home"}, {ID: hhWork, Name: "Work"}}})
	})
	mux.HandleFunc("GET /api/collections/vandag_households/records/{id}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, domain.Household{ID: r.PathValue("id"), Name: "H"})
	})
	mux.HandleFunc("POST /api/vandag/households", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		s.mu.Lock()
		s.bodies = append(s.bodies, b)
		s.mu.Unlock()
		if b["name"] == "bad" {
			reply(w, 400, map[string]any{"error": "invalid_name", "message": "name must be 1 to 64 characters"})
			return
		}
		reply(w, 200, map[string]any{
			"household": domain.Household{ID: "hh0000000000003", Name: b["name"].(string), Timezone: b["timezone"].(string)},
			"member":    domain.Member{ID: "mem000000000004", Household: "hh0000000000003", Name: b["member_name"].(string), User: "u1"}})
	})
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)
	return s
}

func TestScopedListsFilterByHouseholdAndCheckTheAnswer(t *testing.T) {
	s := newMultiServer(t)
	sc := NewScoped(New(s.srv.URL), hhHome)
	ctx := context.Background()

	ms, err := sc.ListMembers(ctx)
	if err != nil || len(ms) != 2 || ms[0].Household != hhHome {
		t.Fatalf("members: %+v %v", ms, err)
	}
	ts, err := sc.ListTasks(ctx)
	if err != nil || len(ts) != 1 || ts[0].Title != "home task" {
		t.Fatalf("tasks: %+v %v", ts, err)
	}
	for _, f := range s.filters {
		if f != `household = "`+hhHome+`"` {
			t.Errorf("filter %q", f)
		}
	}

	// A server that ignores the filter, and one that leaks a record: the client
	// check drops what is not this household's.
	s.mu.Lock()
	s.ignoreFilter, s.leak = true, true
	s.mu.Unlock()
	ms, _ = sc.ListMembers(ctx)
	ts, _ = sc.ListTasks(ctx)
	if len(ms) != 2 || len(ts) != 1 || ts[0].Household != hhHome {
		t.Fatalf("not filtered client-side: %+v %+v", ms, ts)
	}
}

func TestScopedFilterQuotesTheId(t *testing.T) {
	sc := &Scoped{Household: `a" || household != "`}
	if got := sc.filter(); got != `household = "a\" || household != \""` {
		t.Fatalf("filter %q", got)
	}
}

func TestScopedCreateCarriesTheHouseholdAndUpdateNeverDoes(t *testing.T) {
	s := newMultiServer(t)
	sc := NewScoped(New(s.srv.URL), hhWork)
	ctx := context.Background()
	payload := map[string]any{"title": "x"}
	tk, err := sc.CreateTask(ctx, payload)
	if err != nil || tk.Household != hhWork || s.bodies[0]["household"] != hhWork {
		t.Fatalf("create: %+v %v %v", tk, err, s.bodies)
	}
	if _, ok := payload["household"]; ok {
		t.Fatal("the caller's payload was changed")
	}
	if _, err := sc.UpdateTask(ctx, "task00000000002", map[string]any{"title": "y", "household": hhHome}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.bodies[1]["household"]; ok || s.bodies[1]["title"] != "y" {
		t.Fatalf("patch body %v", s.bodies[1])
	}
}

func TestScopedRefusesTasksOfAnotherHousehold(t *testing.T) {
	s := newMultiServer(t)
	sc := NewScoped(New(s.srv.URL), hhHome)
	ctx := context.Background()
	other := "task00000000002" // the work household's
	notFound := func(err error) {
		t.Helper()
		var ae *APIError
		if !errors.As(err, &ae) || ae.Status != 404 {
			t.Fatalf("want a 404, got %v", err)
		}
	}
	_, err := sc.GetTask(ctx, other)
	notFound(err)
	_, err = sc.UpdateTask(ctx, other, map[string]any{"title": "hijack"})
	notFound(err)
	notFound(sc.DeleteTask(ctx, other))
	for _, p := range s.paths {
		if strings.HasPrefix(p, "PATCH") || strings.HasPrefix(p, "DELETE") {
			t.Fatalf("a write reached the server: %v", s.paths)
		}
	}
	if _, err := sc.GetHousehold(ctx, hhWork); err == nil {
		t.Fatal("another household's record was readable")
	}
	if h, err := sc.GetHousehold(ctx, hhHome); err != nil || h.ID != hhHome {
		t.Fatalf("own household: %+v %v", h, err)
	}
	// own tasks work, including a delete
	if err := sc.DeleteTask(ctx, "task00000000001"); err != nil {
		t.Fatal(err)
	}
}

func TestListHouseholdsAndCreateHousehold(t *testing.T) {
	s := newMultiServer(t)
	c := New(s.srv.URL)
	hs, err := c.ListHouseholds(context.Background())
	if err != nil || len(hs) != 2 || hs[1].Name != "Work" {
		t.Fatalf("%+v %v", hs, err)
	}
	res, err := c.CreateHousehold(context.Background(), NewHousehold{Name: "Solo", Timezone: "UTC", MemberName: "Me"})
	if err != nil || res.Household.ID != "hh0000000000003" || res.Member.Household != res.Household.ID {
		t.Fatalf("%+v %v", res, err)
	}
	b := s.bodies[0]
	if b["name"] != "Solo" || b["timezone"] != "UTC" || b["member_name"] != "Me" {
		t.Fatalf("body %v", b)
	}
	if _, ok := b["color"]; ok {
		t.Fatal("an empty colour must not be sent")
	}
	_, err = c.CreateHousehold(context.Background(), NewHousehold{Name: "bad", Timezone: "UTC", MemberName: "Me"})
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 400 || ae.Code != "invalid_name" || !strings.Contains(ae.Message, "1 to 64") {
		t.Fatalf("%v %+v", err, ae)
	}
}

func TestOnlyHouseholdDropsOtherHouseholdsRecordEvents(t *testing.T) {
	in := make(chan Event, 10)
	rec := func(hh string) Event {
		return Event{Kind: EventRecord, Collection: CollectionTasks, Action: "update", Record: json.RawMessage(`{"id":"t1","household":"` + hh + `"}`)}
	}
	in <- rec(hhHome)
	in <- rec(hhWork)
	in <- Event{Kind: EventRecord, Collection: CollectionTasks, Action: "delete", Record: json.RawMessage(`{"id":"t1"}`)} // no household: passes
	in <- Event{Kind: EventConnected}
	in <- Event{Kind: EventRecord, Record: json.RawMessage(`not json`)}
	in <- rec(hhWork)
	in <- Event{Kind: EventDisconnected}
	close(in)
	var got []Event
	for ev := range OnlyHousehold(in, hhHome) {
		got = append(got, ev)
	}
	kinds := make([]EventKind, len(got))
	for i, e := range got {
		kinds[i] = e.Kind
	}
	want := []EventKind{EventRecord, EventRecord, EventConnected, EventRecord, EventDisconnected}
	if len(got) != len(want) {
		t.Fatalf("got %d events %v, want %d", len(got), kinds, len(want))
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("event %d: %v, want %v", i, kinds[i], want[i])
		}
	}
	if !strings.Contains(string(got[0].Record), hhHome) {
		t.Fatalf("first event %s", got[0].Record)
	}

	// With no household everything passes, and the channel closes with its input.
	in2 := make(chan Event, 2)
	in2 <- rec(hhWork)
	close(in2)
	n := 0
	for range OnlyHousehold(in2, "") {
		n++
	}
	if n != 1 {
		t.Fatalf("n = %d", n)
	}
}

func TestValidHouseholdID(t *testing.T) {
	for id, ok := range map[string]bool{hhHome: true, "abc123def456ghi": true, "short": false, "UPPERCASE000001": false, "has space 00001": false, "": false, hhHome + "x": false} {
		if ValidHouseholdID(id) != ok {
			t.Errorf("%q: want %v", id, ok)
		}
	}
}
