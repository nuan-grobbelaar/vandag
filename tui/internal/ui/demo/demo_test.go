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
