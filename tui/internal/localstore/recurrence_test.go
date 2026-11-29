package localstore

// The cases of pb_hooks/test/recurrence_test.go, ported to run against the
// local store, plus the ones the hook's own tests do not spell out.

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vandag/tui/internal/domain"
)

const (
	m0 = "mmmmmmmmmmmmmm0"
	m1 = "mmmmmmmmmmmmmm1"
)

type recFixture struct {
	t *testing.T
	s *Store
}

// newRecFixture is a household of two members, like the hook tests'.
func newRecFixture(t *testing.T) *recFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "work.json")
	body := fmt.Sprintf(`{"version":1,"household":{"id":"hhhhhhhhhhhhhhh","name":"work"},"members":[`+
		`{"id":%q,"household":"hhhhhhhhhhhhhhh","name":"A","sort":1},{"id":%q,"household":"hhhhhhhhhhhhhhh","name":"B","sort":2}],"tasks":[]}`, m0, m1)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(Options{Path: path, Context: "work", Timezone: "UTC", NewID: idSeq(), Now: func() time.Time { return fixedNow }})
	if err != nil {
		t.Fatal(err)
	}
	return &recFixture{t: t, s: s}
}

var baseDue = time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)

func (f *recFixture) task(title, series, rrule string) domain.Task {
	f.t.Helper()
	return mustCreate(f.t, f.s, map[string]any{
		"title": title, "assignee": []string{m0}, "due": baseDue.Format("2006-01-02T15:04:05.000Z"),
		"type": "chore", "status": "open", "recurrence": rrule, "series_id": series,
		"rotation": []string{m0, m1}, "source": "manual", "notes": "some notes", "all_day": true,
	})
}

func (f *recFixture) setStatus(id, status string) {
	f.t.Helper()
	if _, err := f.s.UpdateTask(bg, id, map[string]any{"status": status}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *recFixture) all() []domain.Task {
	ts, err := f.s.ListTasks(bg)
	if err != nil {
		f.t.Fatal(err)
	}
	return ts
}

func (f *recFixture) count(series string) int {
	n := 0
	for _, t := range f.all() {
		if t.SeriesID == series {
			n++
		}
	}
	return n
}

func (f *recFixture) openOf(series string) domain.Task {
	f.t.Helper()
	for _, t := range f.all() {
		if t.SeriesID == series && t.Status == domain.StatusOpen {
			return t
		}
	}
	f.t.Fatalf("no open task in %s", series)
	return domain.Task{}
}

func dueOf(t *testing.T, task domain.Task) time.Time {
	t.Helper()
	at, ok := domain.ParsePBTime(task.Due)
	if !ok {
		t.Fatalf("due %q", task.Due)
	}
	return at
}

func TestRecurrenceDoneSpawnsOne(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.ID, "done")
	if n := f.count("s1"); n != 2 {
		t.Fatalf("want 2 tasks, got %d", n)
	}
	next := f.openOf("s1")
	if got := dueOf(t, next); !got.Equal(baseDue.Add(24 * time.Hour)) {
		t.Fatalf("next due = %v", got)
	}
	if len(next.Assignee) != 1 || next.Assignee[0] != m1 {
		t.Fatalf("assignee not rotated: %v", next.Assignee)
	}
}

func TestRecurrenceCopiesAndStamps(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	// completed_by and done_at are not carried over
	if _, err := f.s.UpdateTask(bg, a.ID, map[string]any{"status": "done", "done_at": "2026-11-25T11:00:00.000Z",
		"completed_by": []domain.Completion{{Member: m0, DoneAt: "2026-11-25T11:00:00.000Z"}}}); err != nil {
		t.Fatal(err)
	}
	n := f.openOf("s1")
	if n.ID == a.ID || len(n.ID) != 15 || n.Household != a.Household || n.Title != "Bins" || n.Notes != "some notes" ||
		n.CreatedBy != a.CreatedBy || !n.AllDay || n.Type != domain.TypeChore || n.Recurrence != "FREQ=DAILY" ||
		n.Source != domain.SourceManual || len(n.Rotation) != 2 || n.Status != domain.StatusOpen {
		t.Fatalf("copy: %+v", n)
	}
	if n.DoneAt != "" || len(n.CompletedBy) != 0 {
		t.Fatalf("done state carried over: %+v", n)
	}
	if n.Created == "" || n.Updated != n.Created || n.Due != "2026-11-26 10:00:00.000Z" {
		t.Fatalf("stamps: %+v", n)
	}
}

// assignee is a list on the record; the rotation must still advance from its
// first element: m0 -> m1 -> m0 across three completions.
func TestRecurrenceRotationAdvances(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "rot", "FREQ=DAILY")
	cur := a.ID
	for i, w := range []string{m1, m0, m1} {
		f.setStatus(cur, "done")
		n := f.openOf("rot")
		if len(n.Assignee) != 1 || n.Assignee[0] != w {
			t.Fatalf("step %d: assignee = %v, want [%s]", i, n.Assignee, w)
		}
		cur = n.ID
	}
}

func TestRecurrenceRotationEdgeCases(t *testing.T) {
	f := newRecFixture(t)
	// array assignee: the first element is the current one
	a := mustCreate(t, f.s, map[string]any{"title": "x", "assignee": []string{m1, m0}, "due": "2026-11-25T10:00:00.000Z",
		"recurrence": "FREQ=DAILY", "series_id": "arr", "rotation": []string{m0, m1}})
	f.setStatus(a.ID, "done")
	if got := f.openOf("arr").Assignee; len(got) != 1 || got[0] != m0 {
		t.Fatalf("array assignee: %v", got)
	}
	// not in the rotation, or nobody: the first of the rotation
	b := mustCreate(t, f.s, map[string]any{"title": "x", "assignee": []string{}, "due": "2026-11-25T10:00:00.000Z",
		"recurrence": "FREQ=DAILY", "series_id": "nobody", "rotation": []string{m1, m0}})
	f.setStatus(b.ID, "done")
	if got := f.openOf("nobody").Assignee; len(got) != 1 || got[0] != m1 {
		t.Fatalf("nobody: %v", got)
	}
	// no rotation: the assignees are copied whole
	c := mustCreate(t, f.s, map[string]any{"title": "x", "assignee": []string{m0, m1}, "due": "2026-11-25T10:00:00.000Z",
		"recurrence": "FREQ=DAILY", "series_id": "plain"})
	f.setStatus(c.ID, "done")
	if got := f.openOf("plain").Assignee; len(got) != 2 || got[0] != m0 || got[1] != m1 {
		t.Fatalf("no rotation: %v", got)
	}
}

func TestRecurrenceDoneUndoDoneStaysOne(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.ID, "done")
	f.setStatus(a.ID, "open")
	f.setStatus(a.ID, "done")
	if n := f.count("s1"); n != 2 {
		t.Fatalf("want 2 tasks, got %d", n)
	}
}

func TestRecurrenceDoneUndoTwiceStaysOne(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	for i := 0; i < 2; i++ {
		f.setStatus(a.ID, "done")
		f.setStatus(a.ID, "open")
	}
	f.setStatus(a.ID, "done")
	if n := f.count("s1"); n != 2 {
		t.Fatalf("want 2 tasks, got %d", n)
	}
}

func TestRecurrenceCompletedNextStillBlocksRespawn(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.ID, "done")
	f.setStatus(f.openOf("s1").ID, "done") // spawns the third; the second is now done
	f.setStatus(a.ID, "open")
	f.setStatus(a.ID, "done") // would re-spawn the (done) second occurrence
	if n := f.count("s1"); n != 3 {
		t.Fatalf("want 3 tasks, got %d", n)
	}
}

func TestRecurrenceSeriesDoNotBlockEachOther(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	b := f.task("Dishes", "s2", "FREQ=DAILY")
	f.setStatus(a.ID, "done")
	f.setStatus(b.ID, "done")
	if f.count("s1") != 2 || f.count("s2") != 2 {
		t.Fatalf("want 2 each, got %d and %d", f.count("s1"), f.count("s2"))
	}
}

func TestRecurrenceNonRecurringNeverSpawns(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("One-off", "s3", "")
	f.setStatus(a.ID, "done")
	f.setStatus(a.ID, "open")
	f.setStatus(a.ID, "done")
	if n := f.count("s3"); n != 1 {
		t.Fatalf("want 1, got %d", n)
	}
}

func TestRecurrenceMovedNextDoesNotDuplicate(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.ID, "done")
	b := f.openOf("s1")
	if _, err := f.s.UpdateTask(bg, b.ID, map[string]any{"due": baseDue.Add(72 * time.Hour).Format("2006-01-02T15:04:05.000Z")}); err != nil {
		t.Fatal(err)
	}
	f.setStatus(a.ID, "open")
	f.setStatus(a.ID, "done")
	if n := f.count("s1"); n != 2 {
		t.Fatalf("want 2 tasks, got %d", n)
	}
}

func TestRecurrenceDeletedNextRespawnsOnce(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.ID, "done")
	if err := f.s.DeleteTask(bg, f.openOf("s1").ID); err != nil {
		t.Fatal(err)
	}
	if n := f.count("s1"); n != 1 {
		t.Fatalf("want 1 after delete, got %d", n)
	}
	f.setStatus(a.ID, "open")
	f.setStatus(a.ID, "done")
	f.setStatus(a.ID, "open")
	f.setStatus(a.ID, "done")
	if n := f.count("s1"); n != 2 {
		t.Fatalf("want 2 (original + one respawn), got %d", n)
	}
}

func TestRecurrenceNormalChainStillSpawns(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.ID, "done")
	f.setStatus(f.openOf("s1").ID, "done")
	f.setStatus(f.openOf("s1").ID, "done")
	if n := f.count("s1"); n != 4 {
		t.Fatalf("want 4 in chain, got %d", n)
	}
	open := 0
	for _, task := range f.all() {
		if task.Status == domain.StatusOpen {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("want 1 open, got %d", open)
	}
}

// weeklyByday completes a Wednesday task and returns the next due.
func weeklyByday(t *testing.T, interval int, byday string) time.Time {
	t.Helper()
	f := newRecFixture(t)
	a := f.task("Bins", "s1", fmt.Sprintf("FREQ=WEEKLY;INTERVAL=%d;BYDAY=%s;TZOFFSET=60", interval, byday))
	f.setStatus(a.ID, "done")
	return dueOf(t, f.openOf("s1"))
}

func TestRecurrenceWeeklyBigIntervalByday(t *testing.T) {
	for _, n := range []int{2, 57, 58, 60, 100} {
		got := weeklyByday(t, n, "MO")
		if got.Weekday() != time.Monday || !got.After(baseDue) {
			t.Errorf("INTERVAL=%d BYDAY=MO: %v is a %v", n, got, got.Weekday())
		}
	}
	for _, n := range []int{58, 100} {
		if got := weeklyByday(t, n, "FR"); got.Weekday() != time.Friday {
			t.Errorf("INTERVAL=%d BYDAY=FR: %v", n, got)
		}
	}
}

func TestRecurrenceWeeklyInterval60Reported(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=WEEKLY;INTERVAL=60;BYDAY=MO;TZOFFSET=60")
	if _, err := f.s.UpdateTask(bg, a.ID, map[string]any{"due": "2026-11-25T19:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	f.setStatus(a.ID, "done")
	got := dueOf(t, f.openOf("s1"))
	if got.Weekday() != time.Monday || !got.After(time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("got %v (%v)", got, got.Weekday())
	}
}

func TestRecurrenceRules(t *testing.T) {
	tests := []struct {
		name, rule, due, want string
	}{
		{"weekly keeps the weekday", "FREQ=WEEKLY", "2026-11-25T10:00:00.000Z", "2026-12-02 10:00:00.000Z"},
		{"weekly interval", "FREQ=WEEKLY;INTERVAL=2", "2026-11-25T10:00:00.000Z", "2026-12-09 10:00:00.000Z"},
		{"byday monday from a wednesday", "FREQ=WEEKLY;BYDAY=MO;TZOFFSET=60", "2026-11-25T10:00:00.000Z", "2026-11-30 10:00:00.000Z"},
		{"byday in the household's calendar day", "FREQ=WEEKLY;BYDAY=TH;TZOFFSET=120", "2026-11-25T22:30:00.000Z", "2026-12-02 22:30:00.000Z"},
		{"monthly", "FREQ=MONTHLY;BYMONTHDAY=25", "2026-11-25T10:00:00.000Z", "2026-12-25 10:00:00.000Z"},
		{"monthly skips short months", "FREQ=MONTHLY;BYMONTHDAY=31", "2026-01-31T10:00:00.000Z", "2026-03-31 10:00:00.000Z"},
		{"daily interval", "FREQ=DAILY;INTERVAL=3", "2026-11-25T10:00:00.000Z", "2026-11-28 10:00:00.000Z"},
		{"date only due", "FREQ=DAILY", "2026-11-25", "2026-11-26 00:00:00.000Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRecFixture(t)
			a := mustCreate(t, f.s, map[string]any{"title": "x", "due": tt.due, "recurrence": tt.rule, "series_id": "s"})
			f.setStatus(a.ID, "done")
			if got := f.openOf("s").Due; got != tt.want {
				t.Fatalf("due %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRecurrenceNeverFiresWithoutItsConditions(t *testing.T) {
	f := newRecFixture(t)
	for name, payload := range map[string]map[string]any{
		"unsupported FREQ": {"recurrence": "FREQ=YEARLY", "due": "2026-11-25T10:00:00.000Z"},
		"no due":           {"recurrence": "FREQ=DAILY"},
		"created done":     {"recurrence": "FREQ=DAILY", "due": "2026-11-25T10:00:00.000Z", "status": "done"},
	} {
		payload["title"], payload["series_id"] = name, name
		a := mustCreate(t, f.s, payload)
		if a.Status == domain.StatusOpen {
			f.setStatus(a.ID, "done") // an unsupported FREQ must not fail the update either
		}
		f.setStatus(a.ID, "done")
		if n := f.count(name); n != 1 {
			t.Errorf("%s: %d tasks, want 1", name, n)
		}
	}
}

// No series id means no duplicate guard, as in the hook: a second completion
// makes a second next occurrence.
func TestRecurrenceWithoutSeriesIDIsUnguarded(t *testing.T) {
	f := newRecFixture(t)
	a := mustCreate(t, f.s, map[string]any{"title": "loose", "due": "2026-11-25T10:00:00.000Z", "recurrence": "FREQ=DAILY"})
	f.setStatus(a.ID, "done")
	f.setStatus(a.ID, "open")
	f.setStatus(a.ID, "done")
	n := 0
	for _, task := range f.all() {
		if task.Title == "loose" {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("want 3 tasks, got %d", n)
	}
}
