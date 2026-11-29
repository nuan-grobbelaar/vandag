package pbhookstest

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/pocketbase/pocketbase/core"
)

// Tests of the several-spaces work (docs/tui-design.md §11.9): stamp.pb.js,
// the update guards and spaces.pb.js, over HTTP against the real hooks and
// the imported schema.

const pw = "correct-horse-battery"

// hhEnv is an env plus helpers to build users, spaces and members.
type hhEnv struct {
	*env
	n int
}

func newHH(t *testing.T) *hhEnv { return &hhEnv{env: newEnv(t)} }

func (h *hhEnv) user(email string) (id, token string) {
	h.t.Helper()
	c, _ := h.app.FindCollectionByNameOrId("users")
	u := core.NewRecord(c)
	u.SetEmail(email)
	u.SetPassword(pw)
	u.SetVerified(true)
	if err := h.app.Save(u); err != nil {
		h.t.Fatal(err)
	}
	r := h.do("POST", "/api/collections/users/auth-with-password", "", map[string]any{"identity": email, "password": pw})
	if r.Status != 200 {
		h.t.Fatalf("login %s: %d %s", email, r.Status, r.Raw)
	}
	return u.Id, r.Body["token"].(string)
}

func (h *hhEnv) space(name string) string {
	h.t.Helper()
	c, _ := h.app.FindCollectionByNameOrId("vandag_households")
	r := core.NewRecord(c)
	r.Set("name", name)
	r.Set("timezone", "UTC")
	if err := h.app.Save(r); err != nil {
		h.t.Fatal(err)
	}
	return r.Id
}

func (h *hhEnv) member(hh, user, name string) string {
	h.t.Helper()
	c, _ := h.app.FindCollectionByNameOrId("vandag_members")
	r := core.NewRecord(c)
	r.Set("household", hh)
	if user != "" {
		r.Set("user", user)
	}
	r.Set("name", name)
	if err := h.app.Save(r); err != nil {
		h.t.Fatal(err)
	}
	return r.Id
}

func (h *hhEnv) createTask(token string, body map[string]any) resp {
	h.t.Helper()
	if _, ok := body["title"]; !ok {
		body["title"] = "A task"
	}
	return h.do("POST", "/api/collections/vandag_tasks/records", token, body)
}

func (h *hhEnv) ids(token, collection string) map[string]bool {
	h.t.Helper()
	r := h.do("GET", "/api/collections/"+collection+"/records?perPage=200", token, nil)
	if r.Status != 200 {
		h.t.Fatalf("list %s: %d %s", collection, r.Status, r.Raw)
	}
	out := map[string]bool{}
	for _, it := range r.Body["items"].([]any) {
		out[it.(map[string]any)["id"].(string)] = true
	}
	return out
}

// world: alex is in home (with sam) and work; sam is only in home; lee only in
// other. Returned ids are what the tests need.
type world struct {
	alexID, alexTok, samID, samTok, leeTok string
	home, work, other                      string
	alexHome, alexWork, samHome, leeOther  string
}

func (h *hhEnv) world() world {
	var w world
	w.alexID, w.alexTok = h.user("alex@example.test")
	w.samID, w.samTok = h.user("sam@example.test")
	leeID, leeTok := h.user("lee@example.test")
	w.leeTok = leeTok
	w.home, w.work, w.other = h.space("Home"), h.space("Work"), h.space("Other")
	w.alexHome = h.member(w.home, w.alexID, "Alex")
	w.samHome = h.member(w.home, w.samID, "Sam")
	w.alexWork = h.member(w.work, w.alexID, "Alex (work)")
	w.leeOther = h.member(w.other, leeID, "Lee")
	return w
}

func TestStampExplicitSpace(t *testing.T) {
	h := newHH(t)
	w := h.world()
	for _, c := range []struct{ hh, member string }{{w.home, w.alexHome}, {w.work, w.alexWork}} {
		r := h.createTask(w.alexTok, map[string]any{"household": c.hh, "created_by": w.samHome})
		if r.Status != 200 || r.Body["household"] != c.hh || r.Body["created_by"] != c.member {
			t.Fatalf("space %s: %d %s", c.hh, r.Status, r.Raw)
		}
	}
}

func TestStampNotMemberForbidden(t *testing.T) {
	h := newHH(t)
	w := h.world()
	r := h.createTask(w.samTok, map[string]any{"household": w.work})
	if r.Status != 403 || !strings.Contains(r.Raw, "not a member of that space") {
		t.Fatalf("want 403, got %d %s", r.Status, r.Raw)
	}
	if n := len(h.ids(w.alexTok, "vandag_tasks")); n != 0 {
		t.Fatalf("a task was created: %d", n)
	}
}

func TestStampSeveralWithoutSpaceRejected(t *testing.T) {
	h := newHH(t)
	w := h.world()
	r := h.createTask(w.alexTok, map[string]any{})
	if r.Status != 400 || !strings.Contains(r.Raw, "several spaces") {
		t.Fatalf("want 400 several spaces, got %d %s", r.Status, r.Raw)
	}
}

func TestStampOneWithoutSpace(t *testing.T) {
	h := newHH(t)
	w := h.world()
	r := h.createTask(w.samTok, map[string]any{"created_by": w.alexHome})
	if r.Status != 200 || r.Body["household"] != w.home || r.Body["created_by"] != w.samHome {
		t.Fatalf("one membership: %d %s", r.Status, r.Raw)
	}
}

func TestStampNoMember(t *testing.T) {
	h := newHH(t)
	_, tok := h.user("nobody@example.test")
	r := h.createTask(tok, map[string]any{})
	if r.Status != 400 || !strings.Contains(r.Raw, "No member profile") {
		t.Fatalf("want 400, got %d %s", r.Status, r.Raw)
	}
}

func TestStampSuperuserUntouched(t *testing.T) {
	h := newHH(t)
	w := h.world()
	su, _ := h.app.FindCollectionByNameOrId("_superusers")
	s := core.NewRecord(su)
	s.SetEmail("root@example.test")
	s.SetPassword(pw)
	if err := h.app.Save(s); err != nil {
		t.Fatal(err)
	}
	a := h.do("POST", "/api/collections/_superusers/auth-with-password", "", map[string]any{"identity": "root@example.test", "password": pw})
	if a.Status != 200 {
		t.Fatalf("superuser login: %d %s", a.Status, a.Raw)
	}
	tok := a.Body["token"].(string)
	// The owner sets both by hand: a created_by of a member of another
	// household and an assignee of one are not touched.
	r := h.createTask(tok, map[string]any{"household": w.work, "created_by": w.samHome, "assignee": []string{w.leeOther}})
	if r.Status != 200 || r.Body["household"] != w.work || r.Body["created_by"] != w.samHome {
		t.Fatalf("superuser create: %d %s", r.Status, r.Raw)
	}
}

func TestPatchSpaceRefused(t *testing.T) {
	h := newHH(t)
	w := h.world()
	c := h.createTask(w.alexTok, map[string]any{"household": w.home})
	id := c.Body["id"].(string)
	for _, target := range []string{w.work, w.other} {
		r := h.do("PATCH", "/api/collections/vandag_tasks/records/"+id, w.alexTok, map[string]any{"household": target})
		if r.Status != 400 || !strings.Contains(r.Raw, "cannot be moved") {
			t.Fatalf("move to %s: %d %s", target, r.Status, r.Raw)
		}
	}
	rec, _ := h.app.FindRecordById("vandag_tasks", id)
	if rec.GetString("household") != w.home {
		t.Fatal("space changed")
	}
	// A patch that repeats the same household is fine, and so is any other field.
	r := h.do("PATCH", "/api/collections/vandag_tasks/records/"+id, w.alexTok, map[string]any{"household": w.home, "title": "x"})
	if r.Status != 200 {
		t.Fatalf("same space: %d %s", r.Status, r.Raw)
	}
}

func TestAssigneeMustBeInTaskSpace(t *testing.T) {
	h := newHH(t)
	w := h.world()
	// create
	r := h.createTask(w.alexTok, map[string]any{"household": w.home, "assignee": []string{w.alexWork}})
	if r.Status != 400 || !strings.Contains(r.Raw, "Assignee") {
		t.Fatalf("cross-space assignee on create: %d %s", r.Status, r.Raw)
	}
	r = h.createTask(w.alexTok, map[string]any{"household": w.home, "assignee": []string{w.samHome, w.alexHome}})
	if r.Status != 200 {
		t.Fatalf("own-space assignees: %d %s", r.Status, r.Raw)
	}
	id := r.Body["id"].(string)
	// update
	for name, body := range map[string]map[string]any{
		"assignee":   {"assignee": []string{w.leeOther}},
		"created_by": {"created_by": w.alexWork},
		"rotation":   {"rotation": []string{w.samHome, w.alexWork}},
	} {
		r := h.do("PATCH", "/api/collections/vandag_tasks/records/"+id, w.alexTok, body)
		if r.Status != 400 {
			t.Fatalf("%s: want 400, got %d %s", name, r.Status, r.Raw)
		}
	}
	rec, _ := h.app.FindRecordById("vandag_tasks", id)
	if got := rec.GetStringSlice("assignee"); len(got) != 2 {
		t.Fatalf("assignee changed: %v", got)
	}
	// Valid changes still work.
	r = h.do("PATCH", "/api/collections/vandag_tasks/records/"+id, w.alexTok,
		map[string]any{"assignee": []string{w.samHome}, "rotation": []string{w.samHome, w.alexHome}, "created_by": w.samHome})
	if r.Status != 200 {
		t.Fatalf("valid patch: %d %s", r.Status, r.Raw)
	}
	// rotation on create
	r = h.createTask(w.alexTok, map[string]any{"household": w.work, "rotation": []string{w.alexWork, w.samHome}})
	if r.Status != 400 || !strings.Contains(r.Raw, "Rotation") {
		t.Fatalf("rotation on create: %d %s", r.Status, r.Raw)
	}
}

func TestMemberCannotBeRepointed(t *testing.T) {
	h := newHH(t)
	w := h.world()
	for name, body := range map[string]map[string]any{
		"household": {"household": w.work},
		"user":      {"user": w.alexID},
	} {
		r := h.do("PATCH", "/api/collections/vandag_members/records/"+w.samHome, w.samTok, body)
		if r.Status != 400 {
			t.Fatalf("%s: want 400, got %d %s", name, r.Status, r.Raw)
		}
	}
	r := h.do("PATCH", "/api/collections/vandag_members/records/"+w.samHome, w.samTok, map[string]any{"name": "Samuel"})
	if r.Status != 200 {
		t.Fatalf("rename: %d %s", r.Status, r.Raw)
	}
}

func TestListRulesDoNotLeakSpaces(t *testing.T) {
	h := newHH(t)
	w := h.world()
	tHome := h.createTask(w.alexTok, map[string]any{"household": w.home}).Body["id"].(string)
	tWork := h.createTask(w.alexTok, map[string]any{"household": w.work}).Body["id"].(string)
	tOther := h.createTask(w.leeTok, map[string]any{}).Body["id"].(string)

	check := func(who, tok string, coll string, want ...string) {
		t.Helper()
		got := h.ids(tok, coll)
		if len(got) != len(want) {
			t.Fatalf("%s %s: got %v, want %v", who, coll, got, want)
		}
		for _, id := range want {
			if !got[id] {
				t.Fatalf("%s %s: missing %s in %v", who, coll, id, got)
			}
		}
	}
	check("alex", w.alexTok, "vandag_tasks", tHome, tWork)
	check("sam", w.samTok, "vandag_tasks", tHome)
	check("lee", w.leeTok, "vandag_tasks", tOther)
	check("alex", w.alexTok, "vandag_households", w.home, w.work)
	check("sam", w.samTok, "vandag_households", w.home)
	check("lee", w.leeTok, "vandag_households", w.other)
	check("alex", w.alexTok, "vandag_members", w.alexHome, w.samHome, w.alexWork)
	check("sam", w.samTok, "vandag_members", w.alexHome, w.samHome)
	check("lee", w.leeTok, "vandag_members", w.leeOther)

	// Direct reads and writes of another space's records are refused.
	if r := h.do("GET", "/api/collections/vandag_tasks/records/"+tWork, w.samTok, nil); r.Status != 404 {
		t.Fatalf("sam view work task: %d", r.Status)
	}
	if r := h.do("PATCH", "/api/collections/vandag_tasks/records/"+tWork, w.samTok, map[string]any{"title": "x"}); r.Status != 404 {
		t.Fatalf("sam patch work task: %d", r.Status)
	}
	if r := h.do("DELETE", "/api/collections/vandag_tasks/records/"+tWork, w.samTok, nil); r.Status != 404 {
		t.Fatalf("sam delete work task: %d", r.Status)
	}
}

func TestRecurrenceSpawnsIntoTheRightSpace(t *testing.T) {
	h := newHH(t)
	w := h.world()
	body := func(hh string) map[string]any {
		return map[string]any{"household": hh, "title": "Bins", "due": "2026-11-25 10:00:00.000Z", "type": "chore",
			"status": "open", "recurrence": "FREQ=DAILY", "series_id": "shared-series"}
	}
	// Same series_id in both spaces: neither may block the other's spawn.
	home := h.createTask(w.alexTok, body(w.home)).Body["id"].(string)
	work := h.createTask(w.alexTok, body(w.work)).Body["id"].(string)
	for _, id := range []string{home, work} {
		if r := h.do("PATCH", "/api/collections/vandag_tasks/records/"+id, w.alexTok, map[string]any{"status": "done"}); r.Status != 200 {
			t.Fatalf("complete: %d %s", r.Status, r.Raw)
		}
	}
	for hh, member := range map[string]string{w.home: w.alexHome, w.work: w.alexWork} {
		open, err := h.app.FindRecordsByFilter("vandag_tasks", "household = {:h} && status = 'open'", "", 0, 0, map[string]any{"h": hh})
		if err != nil || len(open) != 1 {
			t.Fatalf("space %s: want 1 open spawn, got %d (%v)", hh, len(open), err)
		}
		if open[0].GetString("created_by") != member {
			t.Fatalf("space %s: created_by %s, want %s", hh, open[0].GetString("created_by"), member)
		}
	}
}

// ---- POST /api/vandag/spaces --------------------------------------------

func (h *hhEnv) create(tok string, body map[string]any) resp {
	return h.do("POST", "/api/vandag/spaces", tok, body)
}

func goodBody() map[string]any {
	return map[string]any{"name": "Work", "timezone": "Europe/London", "member_name": "Alex"}
}

func TestSpacesRouteCreatesBoth(t *testing.T) {
	h := newHH(t)
	id, tok := h.user("alex@example.test")
	b := goodBody()
	b["color"] = "#1a2b3c"
	b["member_name"] = " éva "
	r := h.create(tok, b)
	if r.Status != 200 {
		t.Fatalf("create: %d %s", r.Status, r.Raw)
	}
	hh := r.Body["space"].(map[string]any)
	m := r.Body["member"].(map[string]any)
	if _, old := r.Body["household"]; old {
		t.Fatalf("response still has a household key: %s", r.Raw)
	}
	if old := h.do("POST", "/api/vandag/households", tok, goodBody()); old.Status != 404 {
		t.Fatalf("the old route should not exist: %d %s", old.Status, old.Raw)
	}
	if hh["name"] != "Work" || hh["timezone"] != "Europe/London" || len(hh["id"].(string)) != 15 {
		t.Fatalf("space: %v", hh)
	}
	if m["household"] != hh["id"] || m["user"] != id || m["name"] != "éva" || m["initial"] != "É" ||
		m["role"] != "adult" || m["color"] != "#1a2b3c" {
		t.Fatalf("member: %v", m)
	}
	// The caller can use it straight away: it is the only membership.
	tr := h.createTask(tok, map[string]any{})
	if tr.Status != 200 || tr.Body["household"] != hh["id"] || tr.Body["created_by"] != m["id"] {
		t.Fatalf("task in new space: %d %s", tr.Status, tr.Raw)
	}
	if got := h.ids(tok, "vandag_households"); !got[hh["id"].(string)] || len(got) != 1 {
		t.Fatalf("spaces visible: %v", got)
	}
}

func TestSpacesRouteValidation(t *testing.T) {
	h := newHH(t)
	_, tok := h.user("alex@example.test")
	set := func(k string, v any) map[string]any { b := goodBody(); b[k] = v; return b }
	del := func(k string) map[string]any { b := goodBody(); delete(b, k); return b }
	cases := []struct {
		name string
		body map[string]any
		code string
	}{
		{"no name", del("name"), "invalid_name"},
		{"blank name", set("name", "   "), "invalid_name"},
		{"long name", set("name", strings.Repeat("x", 65)), "invalid_name"},
		{"control name", set("name", "a\u001bb"), "invalid_name"},
		{"number name", set("name", 5), "invalid_name"},
		{"no timezone", del("timezone"), "invalid_timezone"},
		{"Local", set("timezone", "Local"), "invalid_timezone"},
		{"dots", set("timezone", "Europe/../etc"), "invalid_timezone"},
		{"lowercase", set("timezone", "europe/london"), "invalid_timezone"},
		{"spaces", set("timezone", "Europe/Lon don"), "invalid_timezone"},
		{"deep", set("timezone", "A/B/C/D"), "invalid_timezone"},
		{"no member", del("member_name"), "invalid_member_name"},
		{"long member", set("member_name", strings.Repeat("x", 65)), "invalid_member_name"},
		{"bad color", set("color", "red"), "invalid_color"},
	}
	for _, c := range cases {
		r := h.create(tok, c.body)
		if r.Status != 400 || r.Body["error"] != c.code || r.Body["message"] == "" {
			t.Errorf("%s: want 400 %s, got %d %s", c.name, c.code, r.Status, r.Raw)
		}
	}
	for _, tz := range []string{"UTC", "Etc/GMT+5", "America/Argentina/Buenos_Aires", "Europe/London"} {
		if r := h.create(tok, set("timezone", tz)); r.Status != 200 {
			t.Errorf("timezone %s: %d %s", tz, r.Status, r.Raw)
		}
	}
	// Only the four good ones were created.
	if n := len(h.ids(tok, "vandag_households")); n != 4 {
		t.Fatalf("spaces after validation errors: %d", n)
	}
}

func TestSpacesRouteCap(t *testing.T) {
	h := newHH(t)
	_, tok := h.user("alex@example.test")
	_, other := h.user("sam@example.test")
	for i := 0; i < 10; i++ {
		b := goodBody()
		b["name"] = fmt.Sprintf("H%d", i)
		if r := h.create(tok, b); r.Status != 200 {
			t.Fatalf("create %d: %d %s", i, r.Status, r.Raw)
		}
	}
	r := h.create(tok, goodBody())
	if r.Status != 400 || r.Body["error"] != "too_many_spaces" {
		t.Fatalf("11th: %d %s", r.Status, r.Raw)
	}
	if n, _ := h.app.CountRecords("vandag_households"); n != 10 {
		t.Fatalf("spaces: %d", n)
	}
	// The cap is per user.
	if r := h.create(other, goodBody()); r.Status != 200 {
		t.Fatalf("other user: %d %s", r.Status, r.Raw)
	}
}

func TestSpacesRouteNeedsAuth(t *testing.T) {
	h := newHH(t)
	if r := h.create("", goodBody()); r.Status != 401 {
		t.Fatalf("anonymous: %d %s", r.Status, r.Raw)
	}
	if n, _ := h.app.CountRecords("vandag_households"); n != 0 {
		t.Fatalf("spaces: %d", n)
	}
}

func TestSpacesRouteIsAtomic(t *testing.T) {
	h := newHH(t)
	_, tok := h.user("alex@example.test")
	h.app.OnRecordCreate("vandag_members").BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("name") == "Boom" {
			return fmt.Errorf("simulated failure")
		}
		return e.Next()
	})
	b := goodBody()
	b["member_name"] = "Boom"
	r := h.create(tok, b)
	if r.Status < 400 {
		t.Fatalf("want a failure, got %d %s", r.Status, r.Raw)
	}
	hs, _ := h.app.CountRecords("vandag_households")
	ms, _ := h.app.CountRecords("vandag_members")
	if hs != 0 || ms != 0 {
		t.Fatalf("left behind: %d spaces, %d members", hs, ms)
	}
}

func TestCompletedByAndRotationShapesAreChecked(t *testing.T) {
	h := newHH(t)
	w := h.world()
	done := func(m string) []map[string]any {
		return []map[string]any{{"member": m, "done_at": "2026-11-25 10:00:00.000Z"}}
	}
	bad := map[string]map[string]any{
		"completed_by other space":  {"completed_by": done(w.alexWork)},
		"completed_by not an array": {"completed_by": map[string]any{"member": w.samHome}},
		"completed_by string":       {"completed_by": "x"},
		"completed_by no member":    {"completed_by": []map[string]any{{"done_at": "x"}}},
		"completed_by ids":          {"completed_by": []string{w.samHome}},
		"rotation string":           {"rotation": w.alexWork},
		"rotation object":           {"rotation": map[string]any{"a": w.samHome}},
		"rotation numbers":          {"rotation": []int{1, 2}},
	}
	for name, extra := range bad {
		body := map[string]any{"household": w.home}
		for k, v := range extra {
			body[k] = v
		}
		if r := h.createTask(w.alexTok, body); r.Status != 400 {
			t.Errorf("create %s: want 400, got %d %s", name, r.Status, r.Raw)
		}
	}
	// valid shapes the web and the TUI write, including null and empty
	for name, extra := range map[string]map[string]any{
		"done":        {"completed_by": done(w.samHome)},
		"nulls":       {"completed_by": nil, "rotation": nil},
		"empty":       {"completed_by": []any{}, "rotation": []any{}},
		"rotation ok": {"rotation": []string{w.samHome, w.alexHome}},
	} {
		body := map[string]any{"household": w.home}
		for k, v := range extra {
			body[k] = v
		}
		if r := h.createTask(w.alexTok, body); r.Status != 200 {
			t.Errorf("create %s: want 200, got %d %s", name, r.Status, r.Raw)
		}
	}
	// update
	id := h.createTask(w.alexTok, map[string]any{"household": w.home}).Body["id"].(string)
	for name, extra := range bad {
		if r := h.do("PATCH", "/api/collections/vandag_tasks/records/"+id, w.alexTok, extra); r.Status != 400 {
			t.Errorf("update %s: want 400, got %d %s", name, r.Status, r.Raw)
		}
	}
	for name, extra := range map[string]map[string]any{
		"done":     {"completed_by": done(w.samHome)},
		"rotation": {"rotation": []string{w.samHome}},
		"clear":    {"completed_by": nil, "rotation": nil},
	} {
		if r := h.do("PATCH", "/api/collections/vandag_tasks/records/"+id, w.alexTok, extra); r.Status != 200 {
			t.Errorf("update %s: want 200, got %d %s", name, r.Status, r.Raw)
		}
	}
}

func TestSpacesRouteCapHoldsUnderConcurrency(t *testing.T) {
	h := newHH(t)
	_, tok := h.user("alex@example.test")
	var wg sync.WaitGroup
	var ok int32
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := h.create(tok, goodBody()); r.Status == 200 {
				atomic.AddInt32(&ok, 1)
			}
		}()
	}
	wg.Wait()
	n, _ := h.app.CountRecords("vandag_households")
	if ok != 10 || n != 10 {
		t.Fatalf("created %d (records %d), want exactly 10", ok, n)
	}
}
