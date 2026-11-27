package pbhookstest

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"
	_ "github.com/pocketbase/pocketbase/migrations"
	"github.com/pocketbase/pocketbase/plugins/jsvm"
)

// newRecurrenceApp boots PocketBase with the real pb_hooks/ and the imported
// schema (imported whole, rules included). No HTTP server is needed: records are saved via the
// app directly, which fires the same record hooks.
func newRecurrenceApp(t *testing.T) core.App {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir(), EncryptionEnv: "pb_test_env"})
	hooksDir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	jsvm.MustRegister(app, jsvm.Config{HooksDir: hooksDir})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ResetBootstrapState() })
	if err := app.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}
	schema, err := os.ReadFile("../../vandag-pb-schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.ImportCollectionsByMarshaledJSON(schema, false); err != nil {
		t.Fatalf("import schema: %v", err)
	}
	return app
}

type recFixture struct {
	t         *testing.T
	app       core.App
	household string
	members   []string
}

func newRecFixture(t *testing.T) *recFixture {
	app := newRecurrenceApp(t)
	hc, _ := app.FindCollectionByNameOrId("vandag_households")
	h := core.NewRecord(hc)
	h.Set("name", "Test house")
	if err := app.Save(h); err != nil {
		t.Fatal(err)
	}
	f := &recFixture{t: t, app: app, household: h.Id}
	mc, _ := app.FindCollectionByNameOrId("vandag_members")
	for _, n := range []string{"A", "B"} {
		m := core.NewRecord(mc)
		m.Set("household", h.Id)
		m.Set("name", n)
		if err := app.Save(m); err != nil {
			t.Fatal(err)
		}
		f.members = append(f.members, m.Id)
	}
	return f
}

var baseDue = time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)

func (f *recFixture) task(title, series, rrule string) *core.Record {
	f.t.Helper()
	c, _ := f.app.FindCollectionByNameOrId("vandag_tasks")
	r := core.NewRecord(c)
	r.Set("household", f.household)
	r.Set("title", title)
	r.Set("assignee", f.members[0])
	r.Set("created_by", f.members[0])
	r.Set("due", baseDue.Format("2006-01-02 15:04:05.000Z"))
	r.Set("type", "chore")
	r.Set("status", "open")
	r.Set("recurrence", rrule)
	r.Set("series_id", series)
	r.Set("rotation", []string{f.members[0], f.members[1]})
	r.Set("source", "manual")
	if err := f.app.Save(r); err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *recFixture) setStatus(id, status string) {
	f.t.Helper()
	r, err := f.app.FindRecordById("vandag_tasks", id)
	if err != nil {
		f.t.Fatal(err)
	}
	r.Set("status", status)
	if err := f.app.Save(r); err != nil {
		f.t.Fatal(err)
	}
}

func (f *recFixture) count(series string) int {
	f.t.Helper()
	rs, err := f.app.FindRecordsByFilter("vandag_tasks", "series_id = {:s}", "", 0, 0, map[string]any{"s": series})
	if err != nil {
		f.t.Fatal(err)
	}
	return len(rs)
}

func TestRecurrenceDoneSpawnsOne(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.Id, "done")
	if n := f.count("s1"); n != 2 {
		t.Fatalf("want 2 tasks, got %d", n)
	}
	rs, _ := f.app.FindRecordsByFilter("vandag_tasks", "series_id = 's1' && status = 'open'", "", 0, 0)
	if len(rs) != 1 {
		t.Fatalf("want 1 open, got %d", len(rs))
	}
	if got := rs[0].GetDateTime("due").Time(); !got.Equal(baseDue.Add(24 * time.Hour)) {
		t.Fatalf("next due = %v", got)
	}
	if got := rs[0].GetStringSlice("assignee"); len(got) != 1 || got[0] != f.members[1] {
		t.Fatalf("assignee not rotated: %v", got)
	}
}

// assignee is a multi relation (maxSelect 20 in the live schema), so the
// hook gets an array back from record.get("assignee"). The rotation must
// still advance: m0 -> m1 -> m0 across three completions.
func TestRecurrenceRotationAdvancesWithMultiRelationAssignee(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "rot", "FREQ=DAILY")
	want := []string{f.members[1], f.members[0], f.members[1]}
	cur := a.Id
	for i, w := range want {
		f.setStatus(cur, "done")
		rs, err := f.app.FindRecordsByFilter("vandag_tasks", "series_id = 'rot' && status = 'open'", "", 0, 0)
		if err != nil || len(rs) != 1 {
			t.Fatalf("step %d: want 1 open, got %d (%v)", i, len(rs), err)
		}
		if got := rs[0].GetStringSlice("assignee"); len(got) != 1 || got[0] != w {
			t.Fatalf("step %d: assignee = %v, want [%s]", i, got, w)
		}
		cur = rs[0].Id
	}
}

func TestRecurrenceDoneUndoDoneStaysOne(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.Id, "done")
	f.setStatus(a.Id, "open")
	f.setStatus(a.Id, "done")
	if n := f.count("s1"); n != 2 {
		t.Fatalf("want 2 tasks (original + one next), got %d", n)
	}
}

func TestRecurrenceDoneUndoTwiceStaysOne(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	for i := 0; i < 2; i++ {
		f.setStatus(a.Id, "done")
		f.setStatus(a.Id, "open")
	}
	f.setStatus(a.Id, "done")
	if n := f.count("s1"); n != 2 {
		t.Fatalf("want 2 tasks, got %d", n)
	}
}

func TestRecurrenceCompletedNextStillBlocksRespawn(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.Id, "done")
	next, err := f.app.FindFirstRecordByFilter("vandag_tasks", "series_id = 's1' && status = 'open'")
	if err != nil {
		t.Fatal(err)
	}
	f.setStatus(next.Id, "done") // spawns the third; the second is now done
	f.setStatus(a.Id, "open")
	f.setStatus(a.Id, "done") // would re-spawn the (done) second occurrence
	if n := f.count("s1"); n != 3 {
		t.Fatalf("want 3 tasks, got %d", n)
	}
}

func TestRecurrenceSeriesDoNotBlockEachOther(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	b := f.task("Dishes", "s2", "FREQ=DAILY") // same due, different series
	f.setStatus(a.Id, "done")
	f.setStatus(b.Id, "done")
	if f.count("s1") != 2 || f.count("s2") != 2 {
		t.Fatalf("want 2 each, got %d and %d", f.count("s1"), f.count("s2"))
	}
}

func TestRecurrenceNonRecurringNeverSpawns(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("One-off", "s3", "")
	f.setStatus(a.Id, "done")
	f.setStatus(a.Id, "open")
	f.setStatus(a.Id, "done")
	if n := f.count("s3"); n != 1 {
		t.Fatalf("want 1, got %d", n)
	}
}

func (f *recFixture) openOf(series string) *core.Record {
	f.t.Helper()
	r, err := f.app.FindFirstRecordByFilter("vandag_tasks", "series_id = {:s} && status = 'open' && id != {:x}", map[string]any{"s": series, "x": ""})
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func TestRecurrenceMovedNextDoesNotDuplicate(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.Id, "done")
	b := f.openOf("s1")
	b.Set("due", baseDue.Add(72*time.Hour).Format("2006-01-02 15:04:05.000Z"))
	if err := f.app.Save(b); err != nil {
		t.Fatal(err)
	}
	f.setStatus(a.Id, "open")
	f.setStatus(a.Id, "done")
	if n := f.count("s1"); n != 2 {
		t.Fatalf("want 2 tasks, got %d", n)
	}
}

func TestRecurrenceDeletedNextRespawnsOnce(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.Id, "done")
	if err := f.app.Delete(f.openOf("s1")); err != nil {
		t.Fatal(err)
	}
	if n := f.count("s1"); n != 1 {
		t.Fatalf("want 1 after delete, got %d", n)
	}
	f.setStatus(a.Id, "open")
	f.setStatus(a.Id, "done")
	f.setStatus(a.Id, "open")
	f.setStatus(a.Id, "done")
	if n := f.count("s1"); n != 2 {
		t.Fatalf("want 2 (original + one respawn), got %d", n)
	}
}

func TestRecurrenceNormalChainStillSpawns(t *testing.T) {
	f := newRecFixture(t)
	a := f.task("Bins", "s1", "FREQ=DAILY")
	f.setStatus(a.Id, "done")
	f.setStatus(f.openOf("s1").Id, "done")
	f.setStatus(f.openOf("s1").Id, "done")
	if n := f.count("s1"); n != 4 {
		t.Fatalf("want 4 in chain, got %d", n)
	}
	open, _ := f.app.FindRecordsByFilter("vandag_tasks", "series_id = 's1' && status = 'open'", "", 0, 0)
	if len(open) != 1 {
		t.Fatalf("want 1 open, got %d", len(open))
	}
}

// weeklyByday completes a Wednesday task and returns the next due.
func weeklyByday(t *testing.T, interval int, byday string) time.Time {
	t.Helper()
	f := newRecFixture(t)
	rule := fmt.Sprintf("FREQ=WEEKLY;INTERVAL=%d;BYDAY=%s;TZOFFSET=60", interval, byday)
	a := f.task("Bins", "s1", rule)
	f.setStatus(a.Id, "done")
	return f.openOf("s1").GetDateTime("due").Time()
}

func TestRecurrenceWeeklyBigIntervalByday(t *testing.T) {
	// baseDue is Wed 2026-11-25; the reported case (19:00Z) is in the hook test below.
	for _, n := range []int{2, 57, 58, 60, 100} {
		got := weeklyByday(t, n, "MO")
		if got.Weekday() != time.Monday {
			t.Errorf("INTERVAL=%d BYDAY=MO: %v is a %v", n, got, got.Weekday())
		}
		if !got.After(baseDue) {
			t.Errorf("INTERVAL=%d: %v not after due", n, got)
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
	a.Set("due", "2026-11-25 19:00:00.000Z")
	if err := f.app.Save(a); err != nil {
		t.Fatal(err)
	}
	f.setStatus(a.Id, "done")
	got := f.openOf("s1").GetDateTime("due").Time()
	if got.Weekday() != time.Monday || !got.After(time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("got %v (%v)", got, got.Weekday())
	}
}
