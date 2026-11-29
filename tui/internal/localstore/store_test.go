package localstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
)

var bg = context.Background()

// idSeq makes deterministic, valid 15-character task ids.
func idSeq() func() string {
	var n atomic.Int64
	return func() string { return fmt.Sprintf("t%014d", n.Add(1)) }
}

var fixedNow = time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)

func newStore(t *testing.T, mut ...func(*Options)) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vandag", "local", "work.json")
	o := Options{Path: path, Context: "work", Timezone: "Europe/London", Now: func() time.Time { return fixedNow }, NewID: idSeq()}
	for _, m := range mut {
		m(&o)
	}
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	return s, path
}

func mustCreate(t *testing.T, s *Store, payload map[string]any) domain.Task {
	t.Helper()
	task, err := s.CreateTask(bg, payload)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func apiStatus(err error) int {
	var ae *pbapi.APIError
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

func fieldCode(err error, field string) string {
	var ae *pbapi.APIError
	if errors.As(err, &ae) {
		return ae.Fields[field].Code
	}
	return ""
}

func TestOpenAndReadsNeverCreateAnything(t *testing.T) {
	s, path := newStore(t)
	if _, err := s.ListMembers(bg); err != nil {
		t.Fatal(err)
	}
	if ts, err := s.ListTasks(bg); err != nil || len(ts) != 0 {
		t.Fatalf("tasks: %v %v", ts, err)
	}
	h, err := s.GetHousehold(bg, s.HouseholdID())
	if err != nil || h.Name != "work" || h.Timezone != "Europe/London" {
		t.Fatalf("household: %+v %v", h, err)
	}
	if _, err := s.GetTask(bg, "nosuchtask00001"); apiStatus(err) != 404 {
		t.Fatalf("GetTask: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a read created the directory: %v", err)
	}
}

func TestVirtualMemberAndIDs(t *testing.T) {
	s, _ := newStore(t, func(o *Options) { o.Member = "Sam" })
	ms, _ := s.ListMembers(bg)
	if len(ms) != 1 || ms[0].Name != "Sam" || ms[0].Initial != "S" || ms[0].Role != domain.RoleAdult {
		t.Fatalf("members: %+v", ms)
	}
	idRE := regexp.MustCompile(`^[a-z0-9]{15}$`)
	if !idRE.MatchString(ms[0].ID) || !idRE.MatchString(s.HouseholdID()) || ms[0].ID == s.HouseholdID() {
		t.Fatalf("ids: %q %q", ms[0].ID, s.HouseholdID())
	}
	if s.Me().ID != ms[0].ID || ms[0].Household != s.HouseholdID() {
		t.Fatalf("Me: %+v", s.Me())
	}
	// stable: the same context always gets the same ids, another context others
	s2, _ := newStore(t)
	if s2.Me().ID != ms[0].ID {
		t.Fatal("ids differ between opens of one context")
	}
	s3, _ := newStore(t, func(o *Options) { o.Context = "other" })
	if s3.Me().ID == ms[0].ID {
		t.Fatal("two contexts share an id")
	}
	if d, _ := newStore(t); d.Me().Name != DefaultMember {
		t.Fatalf("default name: %q", d.Me().Name)
	}
}

func TestFirstWriteCreatesFileWithModesAndShape(t *testing.T) {
	s, path := newStore(t)
	task := mustCreate(t, s, map[string]any{"title": "Buy milk"})
	for p, want := range map[string]os.FileMode{path: 0o600, path + ".lock": 0o600, filepath.Dir(path): 0o700} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s mode %v, want %v", p, fi.Mode().Perm(), want)
		}
	}
	var doc struct {
		Version   int
		Household map[string]any
		Members   []map[string]any
		Tasks     []map[string]any
	}
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Version != 1 || doc.Household["name"] != "work" || doc.Household["timezone"] != "Europe/London" ||
		len(doc.Members) != 1 || doc.Members[0]["id"] != s.Me().ID || doc.Members[0]["name"] != "Me" ||
		len(doc.Tasks) != 1 || doc.Tasks[0]["id"] != task.ID || doc.Household["id"] != s.HouseholdID() {
		t.Fatalf("file: %s", data)
	}
	// no stray temp files
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("left %s behind", e.Name())
		}
	}
	// a second process reading the file sees the same ids
	s2, err := Open(Options{Path: path, Context: "work", Timezone: "Europe/London"})
	if err != nil || s2.Me().ID != s.Me().ID || s2.HouseholdID() != s.HouseholdID() {
		t.Fatalf("reopen: %v", err)
	}
}

func TestContextSettingsShowAtOnceAndAreStored(t *testing.T) {
	s, path := newStore(t)
	mustCreate(t, s, map[string]any{"title": "x"})
	s2, err := Open(Options{Path: path, Context: "work", Member: "Sam", Timezone: "Asia/Tokyo"})
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := s2.ListMembers(bg)
	h, _ := s2.GetHousehold(bg, s2.HouseholdID())
	if ms[0].Name != "Sam" || h.Timezone != "Asia/Tokyo" || ms[0].ID != s.Me().ID {
		t.Fatalf("overlay: %+v %+v", ms, h)
	}
	mustCreate(t, s2, map[string]any{"title": "y"})
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"Sam"`) || !strings.Contains(string(data), "Asia/Tokyo") {
		t.Fatalf("not stored: %s", data)
	}
}

func TestZoneName(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "localtime")
	if err := os.Symlink("/usr/share/zoneinfo/Europe/Paris", link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("/usr/share/zoneinfo/Europe/Paris"); err != nil {
		link = filepath.Join(dir, "none") // no system zoneinfo to point into on this machine
	}
	cases := []struct{ tz, localtime, want string }{
		{"Asia/Tokyo", link, "Asia/Tokyo"},
		{":Asia/Tokyo", link, "Asia/Tokyo"},
		{"Not/AZone", filepath.Join(dir, "none"), "UTC"},
		{"Local", filepath.Join(dir, "none"), "UTC"},
		{"", filepath.Join(dir, "none"), "UTC"},
	}
	if link == filepath.Join(dir, "localtime") {
		cases = append(cases, struct{ tz, localtime, want string }{"", link, "Europe/Paris"})
	}
	for _, c := range cases {
		if got := zoneName(c.tz, c.localtime); got != c.want {
			t.Errorf("zoneName(%q, ...) = %q, want %q", c.tz, got, c.want)
		}
	}
	t.Setenv("TZ", "America/New_York")
	if got := LocalZone(); got != "America/New_York" {
		t.Errorf("LocalZone with TZ: %q", got)
	}
	s, err := Open(Options{Path: filepath.Join(dir, "x.json"), Context: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := s.GetHousehold(bg, s.HouseholdID()); h.Timezone != "America/New_York" {
		t.Fatalf("default zone: %q", h.Timezone)
	}
}

func TestCreateStampsAndHonoursClientID(t *testing.T) {
	s, _ := newStore(t)
	me := s.Me().ID
	payload := domain.NewTaskPayload(domain.NewTaskInput{Title: "Water plants", Assignee: []string{me}})
	payload["id"] = "abcde12345fghij"
	payload["household"] = "hijackedhh00001"
	payload["created_by"] = "hijackedmm00001"
	payload["due"] = "2026-11-26T09:15:04.123Z"
	payload["created"] = "2000-01-01 00:00:00.000Z"
	got := mustCreate(t, s, payload)
	if got.ID != "abcde12345fghij" || got.Household != s.HouseholdID() || got.CreatedBy != me {
		t.Fatalf("stamps: %+v", got)
	}
	if got.Created != "2026-11-25 09:00:00.000Z" || got.Updated != got.Created {
		t.Fatalf("created/updated: %q %q", got.Created, got.Updated)
	}
	if got.Due != "2026-11-26 09:15:04.123Z" || got.Status != domain.StatusOpen || len(got.Assignee) != 1 {
		t.Fatalf("fields: %+v", got)
	}
	again, err := s.GetTask(bg, got.ID)
	if err != nil || fmt.Sprint(again) != fmt.Sprint(got) {
		t.Fatalf("GetTask: %+v %v", again, err)
	}
	// no id sent: a fresh valid one; the inbox (assignee []) is allowed
	free := mustCreate(t, s, map[string]any{"title": "x", "assignee": []string{}})
	if !regexp.MustCompile(`^[a-z0-9]{15}$`).MatchString(free.ID) || free.Assignee == nil || len(free.Assignee) != 0 {
		t.Fatalf("free: %+v", free)
	}
}

func TestCreateRefusalsAreServerStyle(t *testing.T) {
	s, _ := newStore(t)
	mustCreate(t, s, map[string]any{"title": "first", "id": "taken0000000001"})
	many := make([]string, 21)
	for i := range many {
		many[i] = s.Me().ID
	}
	tests := []struct {
		name    string
		payload map[string]any
		field   string
		code    string
	}{
		{"no title", map[string]any{"status": "open"}, "title", "validation_required"},
		{"empty title", map[string]any{"title": ""}, "title", "validation_required"},
		{"bad status", map[string]any{"title": "x", "status": "weird"}, "status", "validation_invalid_option"},
		{"bad type", map[string]any{"title": "x", "type": "epic"}, "type", "validation_invalid_option"},
		{"bad source", map[string]any{"title": "x", "source": "email"}, "source", "validation_invalid_option"},
		{"unknown assignee", map[string]any{"title": "x", "assignee": []string{"nobody000000001"}}, "assignee", "validation_missing_rel_records"},
		{"too many assignees", map[string]any{"title": "x", "assignee": many}, "assignee", "validation_missing_rel_records"},
		{"bad date", map[string]any{"title": "x", "due": "next tuesday"}, "due", "validation_invalid_date"},
		{"bad done_at", map[string]any{"title": "x", "done_at": "soon"}, "done_at", "validation_invalid_date"},
		{"wrong type", map[string]any{"title": 5}, "title", "validation_invalid_value"},
		{"short id", map[string]any{"title": "x", "id": "short"}, "id", "validation_match_invalid"},
		{"upper id", map[string]any{"title": "x", "id": "ABCDE12345FGHIJ"}, "id", "validation_match_invalid"},
		{"taken id", map[string]any{"title": "x", "id": "taken0000000001"}, "id", "validation_not_unique"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.CreateTask(bg, tt.payload)
			if apiStatus(err) != 400 || fieldCode(err, tt.field) != tt.code {
				t.Fatalf("err = %v (status %d, %s: %q)", err, apiStatus(err), tt.field, fieldCode(err, tt.field))
			}
		})
	}
	var ae *pbapi.APIError
	_, err := s.CreateTask(bg, map[string]any{"title": "x", "id": "taken0000000001"})
	if !errors.As(err, &ae) || !ae.IDExists() {
		t.Fatalf("a taken id must read as IDExists: %v", err)
	}
	if ts, _ := s.ListTasks(bg); len(ts) != 1 {
		t.Fatalf("refused creates changed the file: %d tasks", len(ts))
	}
}

func TestUpdateAppliesPatchesLikeTheServer(t *testing.T) {
	s, _ := newStore(t)
	me := s.Me().ID
	a := mustCreate(t, s, map[string]any{"title": "Bins", "due": "2026-11-26T09:00:00.000Z", "notes": "n"})

	done, err := s.UpdateTask(bg, a.ID, domain.ToggleDonePatch(true, fixedNow))
	if err != nil || done.Status != domain.StatusDone || done.DoneAt != "2026-11-25 09:00:00.000Z" {
		t.Fatalf("done: %+v %v", done, err)
	}
	if done.Updated == a.Updated || done.Created != a.Created {
		t.Fatalf("stamps: %q %q", done.Updated, done.Created)
	}
	undone, _ := s.UpdateTask(bg, a.ID, domain.ToggleDonePatch(false, fixedNow))
	if undone.Status != domain.StatusOpen || undone.DoneAt != "" {
		t.Fatalf("undone: %+v", undone)
	}
	var none *string
	edited, err := s.UpdateTask(bg, a.ID, domain.TaskEditPatch(domain.TaskEditInput{Title: ptr("Bins out"), Due: &none, Assignee: &[]string{me}}))
	if err != nil || edited.Title != "Bins out" || edited.Due != "" || edited.Notes != "n" || len(edited.Assignee) != 1 {
		t.Fatalf("edit: %+v %v", edited, err)
	}
	claimed, err := s.UpdateTask(bg, a.ID, domain.ClaimPatch(me))
	if err != nil || len(claimed.Assignee) != 1 {
		t.Fatalf("claim: %+v %v", claimed, err)
	}
	cleared, _ := s.UpdateTask(bg, a.ID, map[string]any{"assignee": []string{}})
	if cleared.Assignee == nil || len(cleared.Assignee) != 0 {
		t.Fatalf("assignee: %#v", cleared.Assignee)
	}
	// stamped keys and unknown keys are ignored
	same, err := s.UpdateTask(bg, a.ID, map[string]any{"household": "hijackedhh00001", "created_by": "x", "id": "otherid00000001", "bogus": 1})
	if err != nil || same.Household != s.HouseholdID() || same.ID != a.ID || same.CreatedBy != me {
		t.Fatalf("stamped keys: %+v %v", same, err)
	}
	// multi-assign completion goes through completed_by
	multi := mustCreate(t, s, map[string]any{"title": "Shared", "assignee": []string{me}})
	got, err := s.UpdateTask(bg, multi.ID, domain.ToggleDoneForPatch(multi, me, true, fixedNow))
	if err != nil || got.Status != domain.StatusDone {
		t.Fatalf("toggle for: %+v %v", got, err)
	}
	cb, _ := s.UpdateTask(bg, multi.ID, map[string]any{"completed_by": []domain.Completion{{Member: me, DoneAt: "2026-11-25T09:00:00.000Z"}}})
	if len(cb.CompletedBy) != 1 || cb.CompletedBy[0].Member != me {
		t.Fatalf("completed_by: %+v", cb)
	}
}

func ptr[T any](v T) *T { return &v }

func TestUpdatedIsStrictlyIncreasingEvenOnAFrozenClock(t *testing.T) {
	s, _ := newStore(t)
	a := mustCreate(t, s, map[string]any{"title": "x"})
	prev, _ := domain.ParsePBTime(a.Updated)
	for i := 0; i < 5; i++ {
		u, err := s.UpdateTask(bg, a.ID, map[string]any{"notes": fmt.Sprint(i)})
		if err != nil {
			t.Fatal(err)
		}
		at, ok := domain.ParsePBTime(u.Updated)
		if !ok || !at.After(prev) {
			t.Fatalf("updated %q not after %v", u.Updated, prev)
		}
		prev = at
	}
}

func TestUpdateAndDeleteErrors(t *testing.T) {
	s, path := newStore(t)
	a := mustCreate(t, s, map[string]any{"title": "x"})
	if _, err := s.UpdateTask(bg, "nosuchtask00001", map[string]any{"title": "y"}); apiStatus(err) != 404 {
		t.Fatalf("update missing: %v", err)
	}
	if err := s.DeleteTask(bg, "nosuchtask00001"); apiStatus(err) != 404 {
		t.Fatalf("delete missing: %v", err)
	}
	before, _ := os.ReadFile(path)
	if _, err := s.UpdateTask(bg, a.ID, map[string]any{"title": ""}); apiStatus(err) != 400 || fieldCode(err, "title") != "validation_required" {
		t.Fatalf("empty title: %v", err)
	}
	if _, err := s.UpdateTask(bg, a.ID, map[string]any{"status": "weird"}); apiStatus(err) != 400 {
		t.Fatalf("bad status: %v", err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("a refused update changed the file")
	}
	if err := s.DeleteTask(bg, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetTask(bg, a.ID); apiStatus(err) != 404 {
		t.Fatalf("after delete: %v", err)
	}
	if _, err := s.GetHousehold(bg, "other0000000001"); apiStatus(err) != 404 {
		t.Fatalf("other household: %v", err)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := s.ListTasks(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read: %v", err)
	}
	if _, err := s.CreateTask(ctx, map[string]any{"title": "x"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled write: %v", err)
	}
	if pbapi.IsNetworkFailure(notFound("task")) {
		t.Fatal("a local refusal is not a network failure")
	}
}

func TestBadFilesAreErrorsAndNeverTouched(t *testing.T) {
	good := `{"version":1,"household":{"id":"hhhhhhhhhhhhhhh","name":"work"},"members":[{"id":"mmmmmmmmmmmmmmm","household":"hhhhhhhhhhhhhhh","name":"Me"}],"tasks":[]}`
	bad := map[string]string{
		"corrupt":      `{"version":1, oops`,
		"empty":        ``,
		"newer":        strings.Replace(good, `"version":1`, `"version":2`, 1),
		"no version":   strings.Replace(good, `"version":1,`, ``, 1),
		"no member":    `{"version":1,"household":{"id":"hhhhhhhhhhhhhhh"},"members":[],"tasks":[]}`,
		"wrong shape":  `{"version":1,"household":{"id":"hhhhhhhhhhhhhhh"},"members":[{"id":"m"}],"tasks":{"a":1}}`,
		"not an array": `[]`,
	}
	for name, body := range bad {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "work.json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Open(Options{Path: path, Context: "work"})
			if err == nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("Open: %v", err)
			}
			// a store opened while the file was fine, then the file goes bad
			s, _ := Open(Options{Path: filepath.Join(dir, "other.json"), Context: "work"})
			s.o.Path = path
			if _, err := s.ListTasks(bg); err == nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("read: %v", err)
			}
			if _, err := s.CreateTask(bg, map[string]any{"title": "x"}); err == nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("write: %v", err)
			}
			if err := s.DeleteTask(bg, "nosuchtask00001"); err == nil || apiStatus(err) == 404 {
				t.Fatalf("delete: %v", err)
			}
			if got, _ := os.ReadFile(path); string(got) != body {
				t.Fatalf("the file was changed: %q", got)
			}
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if strings.HasSuffix(e.Name(), ".tmp") || strings.Contains(e.Name(), "bak") {
					t.Errorf("stray file %s", e.Name())
				}
			}
		})
	}
	t.Run("newer version message", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "work.json")
		_ = os.WriteFile(path, []byte(strings.Replace(good, `"version":1`, `"version":7`, 1)), 0o600)
		if _, err := Open(Options{Path: path, Context: "work"}); err == nil || !strings.Contains(err.Error(), "unsupported version") {
			t.Fatalf("%v", err)
		}
	})
}

func TestOpenRejectsBadOptions(t *testing.T) {
	if _, err := Open(Options{Context: "work"}); err == nil {
		t.Fatal("no path")
	}
	if _, err := Open(Options{Path: filepath.Join(t.TempDir(), "x.json"), Context: "../x"}); err == nil {
		t.Fatal("bad context name")
	}
	if _, err := DefaultPath("../x"); err == nil {
		t.Fatal("DefaultPath of a bad name")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p, err := DefaultPath("work")
	if err != nil || filepath.Base(p) != "work.json" || filepath.Base(filepath.Dir(p)) != "local" || filepath.Base(filepath.Dir(filepath.Dir(p))) != "vandag" {
		t.Fatalf("DefaultPath: %q %v", p, err)
	}
}

func TestConcurrentWritersLoseNothing(t *testing.T) {
	_, path := newStore(t)
	const writers, each = 4, 15
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		w := w
		s, err := Open(Options{Path: path, Context: "work", Timezone: "UTC", NewID: func() string { return "" }})
		if err != nil {
			t.Fatal(err)
		}
		s.o.NewID = idSeqWith(fmt.Sprintf("w%d", w))
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				if _, err := s.CreateTask(bg, map[string]any{"title": fmt.Sprintf("w%d-%d", w, i)}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	s, _ := Open(Options{Path: path, Context: "work"})
	ts, err := s.ListTasks(bg)
	if err != nil || len(ts) != writers*each {
		t.Fatalf("%d tasks (want %d), err %v", len(ts), writers*each, err)
	}
}

// idSeqWith makes ids that differ between writers: prefix + counter, 15 chars.
func idSeqWith(prefix string) func() string {
	var n atomic.Int64
	return func() string { return fmt.Sprintf("%s%0*d", prefix, 15-len(prefix), n.Add(1)) }
}

func TestChangedSeesWritesFromAnotherStore(t *testing.T) {
	a, path := newStore(t)
	a.MarkSeen()
	if a.Changed() {
		t.Fatal("changed with nothing written")
	}
	b, err := Open(Options{Path: path, Context: "work", Timezone: "Europe/London"})
	if err != nil {
		t.Fatal(err)
	}
	mustCreate(t, b, map[string]any{"title": "from elsewhere"})
	if !a.Changed() {
		t.Fatal("a created file was not noticed")
	}
	a.MarkSeen()
	if a.Changed() {
		t.Fatal("still changed after MarkSeen")
	}
	mustCreate(t, b, map[string]any{"title": "again"})
	if !a.Changed() {
		t.Fatal("an update was not noticed")
	}
	a.MarkSeen()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if !a.Changed() {
		t.Fatal("a removed file was not noticed")
	}
}

// PocketBase (v0.40.6, core/field_text.go and ozzo's IsEmpty) treats a required
// text field as "non-empty", not "non-blank": "   " is a valid title. The local
// store matches; its limit is the server's default of 5000 characters.
func TestTextFieldsMatchPocketBase(t *testing.T) {
	s, _ := newStore(t)
	if got, err := s.CreateTask(bg, map[string]any{"title": "   "}); err != nil || got.Title != "   " {
		t.Fatalf("a blank title: %+v %v", got, err)
	}
	ok := strings.Repeat("é", 5000)
	if _, err := s.CreateTask(bg, map[string]any{"title": ok, "notes": ok}); err != nil {
		t.Fatalf("5000 characters: %v", err)
	}
	long := strings.Repeat("é", 5001)
	for _, field := range []string{"title", "notes", "recurrence", "series_id"} {
		payload := map[string]any{"title": "x", field: long}
		if _, err := s.CreateTask(bg, payload); apiStatus(err) != 400 || fieldCode(err, field) != "validation_max_text_constraint" {
			t.Errorf("%s: %v", field, err)
		}
	}
}

func TestValidZoneRefusesLocalAndEmpty(t *testing.T) {
	for name, want := range map[string]bool{"Europe/London": true, "UTC": true, "Local": false, "": false, "Mars/Base": false, "/etc/localtime": false} {
		if got := ValidZone(name); got != want {
			t.Errorf("ValidZone(%q) = %v", name, got)
		}
	}
	if got := zoneName("Local", filepath.Join(t.TempDir(), "none")); got != "UTC" {
		t.Errorf("TZ=Local: %q", got)
	}
}

func TestUnknownTopLevelKeysSurviveAWrite(t *testing.T) {
	s, path := newStore(t)
	mustCreate(t, s, map[string]any{"title": "first"})
	data, _ := os.ReadFile(path)
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	doc["future_feature"] = json.RawMessage(`{"a":[1,2,3],"b":"x"}`)
	doc["note"] = json.RawMessage(`"hand written"`)
	edited, _ := json.Marshal(doc)
	if err := os.WriteFile(path, edited, 0o600); err != nil {
		t.Fatal(err)
	}
	other, err := Open(Options{Path: path, Context: "work", Timezone: "Europe/London", NewID: idSeqWith("zz")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.CreateTask(bg, map[string]any{"title": "second"}); err != nil {
		t.Fatal(err)
	}
	if err := other.DeleteTask(bg, mustCreate(t, other, map[string]any{"title": "third"}).ID); err != nil {
		t.Fatal(err)
	}
	var after map[string]json.RawMessage
	data, _ = os.ReadFile(path)
	if err := json.Unmarshal(data, &after); err != nil {
		t.Fatal(err)
	}
	if string(after["note"]) != `"hand written"` || !strings.Contains(string(after["future_feature"]), `"b": "x"`) && !strings.Contains(string(after["future_feature"]), `"b":"x"`) {
		t.Fatalf("unknown keys lost: %s", data)
	}
	if string(after["version"]) != "1" {
		t.Fatalf("version: %s", after["version"])
	}
	if ts, _ := other.ListTasks(bg); len(ts) != 2 {
		t.Fatalf("%d tasks", len(ts))
	}
}

// A hand-edited rule the app never writes must neither hang the write (the
// BYDAY scan is ~7*interval iterations, under the file lock) nor overflow into
// a bogus date: completing succeeds and spawns nothing.
func TestRecurrenceRefusesRulesOutsideTheAppsLimits(t *testing.T) {
	tests := []struct {
		rule  string
		spawn bool
	}{
		{"FREQ=WEEKLY;INTERVAL=1000000000000;BYDAY=MO", false},
		{"FREQ=DAILY;INTERVAL=1000000000000", false},
		{"FREQ=DAILY;INTERVAL=1000000000000000000000000000000", false},
		{"FREQ=WEEKLY;INTERVAL=-1;BYDAY=MO", false},
		{"FREQ=DAILY;INTERVAL=-3", false},
		{"FREQ=DAILY;INTERVAL=367", false},
		{"FREQ=DAILY;INTERVAL=366", true},
		{"FREQ=WEEKLY;INTERVAL=366;BYDAY=MO", true},
		{"FREQ=DAILY;INTERVAL=0", true}, // the hook reads 0 as 1
		{"FREQ=DAILY;INTERVAL=abc", true},
		{"FREQ=MONTHLY;BYMONTHDAY=32", false},
		{"FREQ=MONTHLY;BYMONTHDAY=-1", false},
		{"FREQ=MONTHLY;BYMONTHDAY=31", true},
		{"FREQ=MONTHLY;BYMONTHDAY=0", true}, // the hook uses the due's own day
		{"FREQ=DAILY;BYMONTHDAY=99", true},  // ignored by the hook for DAILY
	}
	for _, tt := range tests {
		f := newRecFixture(t)
		a := mustCreate(t, f.s, map[string]any{"title": "x", "due": "2026-01-31T10:00:00.000Z", "recurrence": tt.rule, "series_id": "s"})
		start := time.Now()
		f.setStatus(a.ID, "done") // must succeed, and quickly
		if time.Since(start) > 5*time.Second {
			t.Errorf("%s: took %v", tt.rule, time.Since(start))
		}
		got := f.count("s") == 2
		if got != tt.spawn {
			t.Errorf("%s: spawned=%v, want %v", tt.rule, got, tt.spawn)
		}
	}
}
