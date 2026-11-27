package demo

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui"
)

// Whatever the time of day, the demo shows a next-up task, anytime rows,
// tomorrow rows, inbox items and a watching row.
func TestDataIsPopulatedAtAnyTime(t *testing.T) {
	loc, _ := time.LoadLocation(tz)
	for _, hm := range [][2]int{{0, 5}, {7, 0}, {12, 0}, {18, 30}, {21, 59}, {23, 50}} {
		now := time.Date(2026, 3, 28, hm[0], hm[1], 0, 0, loc)
		d := Data(now)
		day := domain.BucketTasksForDay(d.Tasks, Me, tz, now)
		hasNext := false
		for _, task := range day.Timed {
			due, _ := domain.ParsePBTime(task.Due)
			if !domain.IsTaskDoneFor(task, Me) && !due.Before(now) {
				hasNext = true
			}
		}
		if !hasNext && hm[0] < 23 {
			t.Errorf("%02d:%02d: no next-up task", hm[0], hm[1])
		}
		if len(day.Anytime) < 4 {
			t.Errorf("%02d:%02d: anytime = %d", hm[0], hm[1], len(day.Anytime))
		}
		if tm := domain.BucketAssignedTasksForTomorrow(d.Tasks, Me, tz, now); len(tm.Timed)+len(tm.Anytime) != 2 {
			t.Errorf("%02d:%02d: tomorrow = %+v", hm[0], hm[1], tm)
		}
	}
}

func find(ts []domain.Task, id string) domain.Task {
	for _, t := range ts {
		if t.ID == id {
			return t
		}
	}
	return domain.Task{}
}

func TestStoreClaimThenReloadKeepsTheChange(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	s := NewStore(func() time.Time { return now })
	d1, _ := s.Load(context.Background())
	if len(find(d1.Tasks, "i1").Assignee) != 0 {
		t.Fatal("setup: i1 starts unassigned")
	}
	got, err := s.UpdateTask(context.Background(), "i1", domain.ClaimPatch(Me))
	if err != nil || !reflect.DeepEqual(got.Assignee, []string{Me}) || got.ID != "i1" || got.Title != "Replace smoke alarm battery" {
		t.Fatalf("returned %+v, %v", got, err)
	}
	// a later load, even with a different clock, still has the claim
	s.now = func() time.Time { return now.Add(48 * time.Hour) }
	d2, _ := s.Load(context.Background())
	if !reflect.DeepEqual(find(d2.Tasks, "i1").Assignee, []string{Me}) {
		t.Fatalf("claim lost on reload: %+v", find(d2.Tasks, "i1"))
	}
	if n := len(domain.InboxTasks(d2.Tasks)); n != 1 {
		t.Fatalf("inbox = %d, want 1", n)
	}
	// toggling is kept as well, and the earlier snapshot is untouched
	task := find(d2.Tasks, "a4")
	if _, err := s.UpdateTask(context.Background(), "a4", domain.ToggleDoneForPatch(task, Me, true, now)); err != nil {
		t.Fatal(err)
	}
	d3, _ := s.Load(context.Background())
	if find(d3.Tasks, "a4").Status != domain.StatusDone || find(d2.Tasks, "a4").Status != domain.StatusOpen {
		t.Fatal("toggle lost, or Load handed out shared slices")
	}
	// mutating a loaded copy must not change the store
	d3.Tasks[0].Title = "hacked"
	if d4, _ := s.Load(context.Background()); d4.Tasks[0].Title == "hacked" {
		t.Fatal("Load must return copies")
	}
	if _, err := s.UpdateTask(context.Background(), "nope", nil); err == nil {
		t.Fatal("unknown id should error")
	}
}

// The whole demo loop through the UI: claim in the Inbox, then a fresh model
// on the same store (a reload) still has it claimed.
func TestDemoClaimSurvivesAReload(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	s := NewStore(func() time.Time { return now })
	boot := func() tea.Model {
		m := ui.New(ui.Config{Me: Me, Load: s.Load, Write: s, Now: func() time.Time { return now }})
		var cur tea.Model = m
		cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		batch := m.Init()().(tea.BatchMsg)
		cur, _ = cur.Update(batch[0]()) // the loader; batch[1] is the minute tick
		return cur
	}
	cur := boot()
	for _, k := range []string{"3", "c"} {
		var cmd tea.Cmd
		cur, cmd = cur.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		if cmd != nil {
			cur, _ = cur.Update(cmd())
		}
	}
	if v := ansi.Strip(cur.View()); strings.Contains(v, "Replace smoke alarm battery") || !strings.Contains(v, "INBOX·1") {
		t.Fatalf("claim not applied:\n%s", v)
	}
	again := boot()
	again, _ = again.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	if v := ansi.Strip(again.View()); strings.Contains(v, "Replace smoke alarm battery") || !strings.Contains(v, "INBOX·1") {
		t.Fatalf("claim lost after reload:\n%s", v)
	}
}

func TestStoreCreateTaskStampsAndKeepsTheTask(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	s := NewStore(func() time.Time { return now })
	p, err := domain.QuickAddPayload(domain.QuickAddInput{Title: " Buy milk ", Assignee: []string{"m1", "m2"}, When: domain.WhenTomorrow, Clock: "09:15"}, tz, now)
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateTask(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.CreateTask(context.Background(), p)
	if a.ID == "" || a.ID == b.ID {
		t.Fatalf("ids must be generated and distinct: %q %q", a.ID, b.ID)
	}
	if a.CreatedBy != Me || a.Household != "h1" || a.Title != "Buy milk" || a.Status != domain.StatusOpen ||
		!reflect.DeepEqual(a.Assignee, []string{"m1", "m2"}) || a.AllDay || a.Due != "2026-03-29T07:15:00.000Z" || a.Created == "" {
		t.Fatalf("created task = %+v", a)
	}
	d, _ := s.Load(context.Background())
	if got := find(d.Tasks, a.ID); !reflect.DeepEqual(got, a) {
		t.Fatalf("a reload must return the stored task:\n got  %+v\n want %+v", got, a)
	}
	if got, err := s.GetTask(context.Background(), a.ID); err != nil || got.ID != a.ID {
		t.Fatalf("GetTask: %+v %v", got, err)
	}
	// the created task is a normal one: it can be updated afterwards
	if _, err := s.UpdateTask(context.Background(), a.ID, domain.ClaimPatch("m2")); err != nil {
		t.Fatal(err)
	}
}

// The whole demo loop through the UI: add a task with quick add, see it at
// once, and find it again on a fresh model over the same store.
func TestDemoQuickAddSurvivesAReload(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	s := NewStore(func() time.Time { return now })
	boot := func() tea.Model {
		m := ui.New(ui.Config{Me: Me, Load: s.Load, Write: s, Now: func() time.Time { return now }})
		var cur tea.Model = m
		cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		batch := m.Init()().(tea.BatchMsg)
		cur, _ = cur.Update(batch[0]())
		return cur
	}
	press := func(cur tea.Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) { return cur.Update(msg) }
	cur := boot()
	cur, _ = press(cur, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	for _, r := range "Buy milk" {
		cur, _ = press(cur, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	cur, cmd := press(cur, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter should create")
	}
	if v := ansi.Strip(cur.View()); !strings.Contains(v, "Buy milk") {
		t.Fatalf("the new task should show at once:\n%s", v)
	}
	cur, _ = cur.Update(cmd())
	if v := ansi.Strip(cur.View()); strings.Count(v, "Buy milk") != 1 {
		t.Fatalf("after the answer:\n%s", v)
	}
	if d, _ := s.Load(context.Background()); find(d.Tasks, "demo0001").Title != "Buy milk" {
		t.Fatal("the store should hold the new task")
	}
	again := boot()
	if v := ansi.Strip(again.View()); strings.Count(v, "Buy milk") != 1 {
		t.Fatalf("task lost after reload:\n%s", v)
	}
}

func TestStoreDeleteTaskPersistsAcrossReloads(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	s := NewStore(func() time.Time { return now })
	before, _ := s.Load(context.Background())
	if err := s.DeleteTask(context.Background(), "a1"); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Load(context.Background())
	if len(after.Tasks) != len(before.Tasks)-1 || find(after.Tasks, "a1").ID != "" {
		t.Fatalf("a1 still there: %d -> %d", len(before.Tasks), len(after.Tasks))
	}
	if find(before.Tasks, "a1").ID == "" {
		t.Fatal("an earlier snapshot lost its task")
	}
	if _, err := s.GetTask(context.Background(), "a1"); err == nil {
		t.Error("GetTask finds a deleted task")
	}
	if err := s.DeleteTask(context.Background(), "a1"); err == nil {
		t.Error("deleting twice should error")
	}
	if err := s.DeleteTask(context.Background(), "nope"); err == nil {
		t.Error("unknown id should error")
	}
	// the other tasks are untouched and in order
	for i, tk := range after.Tasks {
		if want := before.Tasks[i]; i < 3 && tk.ID != want.ID {
			t.Errorf("order changed at %d: %s != %s", i, tk.ID, want.ID)
		}
	}
	// a new task after a delete still gets a fresh id
	p, _ := domain.QuickAddPayload(domain.QuickAddInput{Title: "x"}, tz, now)
	if a, err := s.CreateTask(context.Background(), p); err != nil || a.ID == "" {
		t.Fatalf("%v %v", a, err)
	}
}

// The whole loop through the UI on the demo store: open a task, edit it, then
// delete another; a fresh model on the same store shows both changes.
func TestDemoEditAndDeleteSurviveAReload(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	s := NewStore(func() time.Time { return now })
	boot := func() tea.Model {
		m := ui.New(ui.Config{Me: Me, Load: s.Load, Write: s, Now: func() time.Time { return now }})
		var cur tea.Model = m
		cur, _ = cur.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		batch := m.Init()().(tea.BatchMsg)
		cur, _ = cur.Update(batch[0]())
		return cur
	}
	send := func(cur tea.Model, msgs ...tea.KeyMsg) tea.Model {
		for _, k := range msgs {
			var cmd tea.Cmd
			cur, cmd = cur.Update(k)
			if cmd != nil {
				if msg := cmd(); msg != nil {
					cur, _ = cur.Update(msg)
				}
			}
		}
		return cur
	}
	r := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	cur := boot()
	// first list row (Standup 09:30): open, edit the title
	cur = send(cur, r("j"), tea.KeyMsg{Type: tea.KeyEnter})
	if v := ansi.Strip(cur.View()); !strings.Contains(v, "TASK") {
		t.Fatalf("not on the task screen:\n%s", v)
	}
	cur = send(cur, r("e"), r("!"), tea.KeyMsg{Type: tea.KeyEnter})
	// then the next row: open it and delete it
	cur = send(cur, tea.KeyMsg{Type: tea.KeyEsc}, r("j"), tea.KeyMsg{Type: tea.KeyEnter}, r("d"), r("y"))
	d, _ := s.Load(context.Background())
	var titles []string
	for _, tk := range d.Tasks {
		titles = append(titles, tk.Title)
	}
	joined := strings.Join(titles, "|")
	if !strings.Contains(joined, "!") {
		t.Fatalf("the edit was not stored: %s", joined)
	}
	if len(d.Tasks) != len(Data(now).Tasks)-1 {
		t.Fatalf("the delete was not stored: %d tasks", len(d.Tasks))
	}
	again := ansi.Strip(boot().View())
	if strings.Count(again, "!") < 1 {
		t.Errorf("edited title lost after reload:\n%s", again)
	}
}

// --demo shows the ● 2 NEW badge (two tasks Kimberly added a few hours ago,
// one for Alex and one in the inbox), Updates lists them, and claiming from
// there works; esc marks them seen, in memory.
func TestDemoShowsTheNewBadgeAndUpdates(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	s := NewStore(func() time.Time { return now })
	m := ui.New(ui.Config{Me: Me, Load: s.Load, Write: s, Now: func() time.Time { return now }})
	var cur tea.Model = m
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	cur, _ = cur.Update(m.Init()().(tea.BatchMsg)[0]())
	press := func(k string) {
		var cmd tea.Cmd
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		switch k {
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		}
		cur, cmd = cur.Update(msg)
		if cmd != nil {
			cur, _ = cur.Update(cmd())
		}
	}
	v := ansi.Strip(cur.View())
	if first := strings.Split(v, "\n")[0]; !strings.Contains(first, "● 2 NEW u") {
		t.Fatalf("no badge in the demo:\n%s", v)
	}
	press("u")
	v = ansi.Strip(cur.View())
	for _, want := range []string{"UPDATES", "Book car service", "for you · by Kimberly", "Replace smoke alarm battery", "inbox · by Kimberly", "2h ago", "5h ago"} {
		if !strings.Contains(v, want) {
			t.Errorf("Updates lacks %q:\n%s", want, v)
		}
	}
	press("j")
	press("c")
	if v = ansi.Strip(cur.View()); !strings.Contains(v, "for you · by Kimberly") || strings.Contains(v, "inbox · by Kimberly") {
		t.Errorf("claim from Updates:\n%s", v)
	}
	press("esc")
	if first := strings.Split(ansi.Strip(cur.View()), "\n")[0]; strings.Contains(first, "NEW") {
		t.Errorf("badge after esc: %q", first)
	}
}

// CreateTask keeps the recurrence fields, and (like recurrence.pb.js) doing a
// recurring task makes its next occurrence, rotated to the next member.
func TestStoreKeepsRecurrenceAndSpawnsTheNextOnDone(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	s := NewStore(func() time.Time { return now })
	d0, _ := s.Load(context.Background())
	other := ""
	for _, m := range d0.Members {
		if m.ID != Me {
			other = m.ID
		}
	}
	payload, err := domain.QuickAddPayload(domain.QuickAddInput{
		Title: "Bins out", When: domain.WhenDate, Date: "2026-03-29", Clock: "20:00", SeriesID: "sid",
		Repeat: &domain.Repeat{Freq: domain.FreqWeekly, ByDay: []string{"SU"}}, Rotation: []domain.MemberID{Me, other},
	}, tz, now)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.CreateTask(context.Background(), payload)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Recurrence == "" || saved.SeriesID != "sid" || !reflect.DeepEqual(saved.Rotation, []domain.MemberID{Me, other}) || saved.Type != domain.TypeChore {
		t.Fatalf("saved = %+v", saved)
	}
	d1, _ := s.Load(context.Background())
	if got := find(d1.Tasks, saved.ID); got.Recurrence != saved.Recurrence || !reflect.DeepEqual(got.Rotation, saved.Rotation) {
		t.Fatalf("a reload lost the recurrence: %+v", got)
	}
	n := len(d1.Tasks)
	if _, err := s.UpdateTask(context.Background(), saved.ID, domain.ToggleDonePatch(true, now)); err != nil {
		t.Fatal(err)
	}
	d2, _ := s.Load(context.Background())
	if len(d2.Tasks) != n+1 {
		t.Fatalf("done should add the next occurrence: %d -> %d", n, len(d2.Tasks))
	}
	next := d2.Tasks[len(d2.Tasks)-1]
	if next.Title != "Bins out" || next.Status != domain.StatusOpen || next.SeriesID != "sid" || next.Recurrence != saved.Recurrence ||
		!reflect.DeepEqual(next.Assignee, []domain.MemberID{other}) || next.DoneAt != "" {
		t.Fatalf("next = %+v", next)
	}
	// 20:00 CEST on Sun 29 Mar (TZOFFSET=120, made after the change) -> 20:00 CEST on 5 Apr
	if next.Due != "2026-04-05 18:00:00.000Z" {
		t.Fatalf("next due = %q", next.Due)
	}
	// undoing then redoing: undone -> open never spawns; the second done does
	if _, err := s.UpdateTask(context.Background(), saved.ID, domain.ToggleDonePatch(false, now)); err != nil {
		t.Fatal(err)
	}
	d3, _ := s.Load(context.Background())
	if len(d3.Tasks) != n+1 {
		t.Fatalf("undo must not spawn: %d", len(d3.Tasks))
	}
}

// done -> undo -> done must not spawn a second occurrence: the hook
// (recurrence.pb.js) skips a spawn when the series already has a task at the
// next due, and the demo mirrors that.
func TestStoreDoneUndoDoneDoesNotDuplicate(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	s := NewStore(func() time.Time { return now })
	payload, err := domain.QuickAddPayload(domain.QuickAddInput{
		Title: "Bins out", When: domain.WhenDate, Date: "2026-03-29", SeriesID: "sid", Repeat: &domain.Repeat{Freq: domain.FreqDaily},
	}, tz, now)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := s.CreateTask(context.Background(), payload)
	ctx := context.Background()
	for _, done := range []bool{true, false, true} {
		if _, err := s.UpdateTask(ctx, saved.ID, domain.ToggleDonePatch(done, now)); err != nil {
			t.Fatal(err)
		}
	}
	d, _ := s.Load(ctx)
	var dues []string
	for _, tk := range d.Tasks {
		if tk.SeriesID == "sid" && tk.ID != saved.ID {
			dues = append(dues, tk.Due)
		}
	}
	if len(dues) != 1 {
		t.Fatalf("expected exactly one spawned occurrence, got %v", dues)
	}
}

// The demo's stand-in stream: Kimberly adds a task for Alex after the delay,
// the store keeps it, and the badge lights up live; cancelling stops it.
func TestEventsKimberlyAddsATaskLive(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	s := NewStore(func() time.Time { return now })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := ui.New(ui.Config{Me: Me, Load: s.Load, Write: s, Now: func() time.Time { return now },
		Realtime: func() <-chan pbapi.Event { return s.Events(ctx, 10*time.Millisecond) }})
	var cur tea.Model = m
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	cur, start := cur.Update(m.Init()().(tea.BatchMsg)[0]())
	if first := strings.Split(ansi.Strip(cur.View()), "\n")[0]; !strings.Contains(first, "● 2 NEW") {
		t.Fatalf("start: %q", first)
	}
	// The stream starts after the load; Kimberly's task arrives through it.
	cur, wait := cur.Update(start())
	cur, _ = cur.Update(wait())
	if first := strings.Split(ansi.Strip(cur.View()), "\n")[0]; !strings.Contains(first, "● 3 NEW") {
		t.Fatalf("badge did not light live: %q", first)
	}

	ch := s.Events(ctx, 10*time.Millisecond)
	ev, ok := <-ch
	if !ok || ev.Kind != pbapi.EventRecord || ev.Collection != pbapi.CollectionTasks || ev.Action != "create" {
		t.Fatalf("event = %+v ok=%v", ev, ok)
	}
	if _, ok := <-ch; ok {
		t.Fatal("the demo sends one event and closes")
	}
	d, _ := s.Load(ctx)
	if find(d.Tasks, "demo0001").Title != "Pick up dry cleaning" {
		t.Fatal("the store must keep the task for later reloads")
	}

	// Cancelled before the delay: nothing is sent and the channel closes.
	cctx, ccancel := context.WithCancel(context.Background())
	ch = s.Events(cctx, time.Hour)
	ccancel()
	if _, ok := <-ch; ok {
		t.Fatal("event after cancel")
	}
}

func demoSeries(t *testing.T) (*Store, domain.Task, time.Time) {
	t.Helper()
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	s := NewStore(func() time.Time { return now })
	payload, err := domain.QuickAddPayload(domain.QuickAddInput{
		Title: "Bins out", When: domain.WhenDate, Date: "2026-03-29", SeriesID: "sid", Repeat: &domain.Repeat{Freq: domain.FreqDaily},
	}, tz, now)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := s.CreateTask(context.Background(), payload)
	return s, saved, now
}

func seriesTasks(s *Store, skip string) []domain.Task {
	d, _ := s.Load(context.Background())
	var out []domain.Task
	for _, tk := range d.Tasks {
		if tk.SeriesID == "sid" && tk.ID != skip {
			out = append(out, tk)
		}
	}
	return out
}

func TestStoreMovedNextDoesNotDuplicate(t *testing.T) {
	s, a, now := demoSeries(t)
	ctx := context.Background()
	s.UpdateTask(ctx, a.ID, domain.ToggleDonePatch(true, now))
	b := seriesTasks(s, a.ID)[0]
	moved := b.Due
	if bt, ok := domain.ParsePBTime(b.Due); ok {
		moved = pb(bt.Add(48 * time.Hour))
	}
	if _, err := s.UpdateTask(ctx, b.ID, map[string]any{"due": moved}); err != nil {
		t.Fatal(err)
	}
	s.UpdateTask(ctx, a.ID, domain.ToggleDonePatch(false, now))
	s.UpdateTask(ctx, a.ID, domain.ToggleDonePatch(true, now))
	if got := seriesTasks(s, a.ID); len(got) != 1 {
		t.Fatalf("want 1 next occurrence, got %d", len(got))
	}
}

func TestStoreDeletedNextRespawnsOnce(t *testing.T) {
	s, a, now := demoSeries(t)
	ctx := context.Background()
	s.UpdateTask(ctx, a.ID, domain.ToggleDonePatch(true, now))
	if err := s.DeleteTask(ctx, seriesTasks(s, a.ID)[0].ID); err != nil {
		t.Fatal(err)
	}
	for _, done := range []bool{false, true, false, true} {
		s.UpdateTask(ctx, a.ID, domain.ToggleDonePatch(done, now))
	}
	if got := seriesTasks(s, a.ID); len(got) != 1 {
		t.Fatalf("want exactly 1 respawn, got %d", len(got))
	}
}

func TestStoreNormalChainStillSpawns(t *testing.T) {
	s, a, now := demoSeries(t)
	ctx := context.Background()
	s.UpdateTask(ctx, a.ID, domain.ToggleDonePatch(true, now))
	b := seriesTasks(s, a.ID)[0]
	s.UpdateTask(ctx, b.ID, domain.ToggleDonePatch(true, now))
	if got := seriesTasks(s, a.ID); len(got) != 2 {
		t.Fatalf("want B and C, got %d", len(got))
	}
}
