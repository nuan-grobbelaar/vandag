package ui

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/style"
)

// The TODAY list (docs/tui-design.md 5.2): timed tasks in time order, the
// now line, a divider, then the untimed tasks. The tests use Wed 26 Nov 2025
// in Europe/Amsterdam (UTC+1), where `noon` is 11:00.

// local is a due/done instant at HH:MM Amsterdam time on 26 Nov.
func local(hhmm string) string {
	t, err := time.ParseInLocation("2006-01-02 15:04", "2025-11-26 "+hhmm, time.FixedZone("CET", 3600))
	if err != nil {
		panic(err)
	}
	return t.UTC().Format("2006-01-02 15:04:05.000Z")
}

func timedTask(id, hhmm string, who ...string) domain.Task {
	return domain.Task{ID: id, Title: "Task " + id, Assignee: who, CreatedBy: "m1", Due: local(hhmm), Status: domain.StatusOpen}
}

func doneTask(id, hhmm, doneAt string, who ...string) domain.Task {
	t := timedTask(id, hhmm, who...)
	t.Status, t.DoneAt = domain.StatusDone, local(doneAt)
	return t
}

func untimedTask(id string, who ...string) domain.Task {
	return domain.Task{ID: id, Title: "Task " + id, Assignee: who, CreatedBy: "m1", Due: "2025-11-26 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen}
}

// dayModel is a loaded Today at w x h and local clock now with exactly tasks.
func dayModel(t *testing.T, now string, w, h int, tasks ...domain.Task) Model {
	t.Helper()
	clock, err := time.Parse("2006-01-02 15:04:05.000Z", local(now))
	if err != nil {
		t.Fatal(err)
	}
	d := fixture()
	d.Tasks = tasks
	m := New(Config{Me: "m1", Now: func() time.Time { return clock }, Theme: style.Dark(), Load: func(context.Context) (Data, error) { return d, nil }})
	var cur tea.Model = m
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: w, Height: h})
	cur, _ = cur.Update(tasksLoadedMsg(d))
	return cur.(Model)
}

var (
	nowLineRE = regexp.MustCompile(`^── \d\d:\d\d ─+$`)
	dividerRE = regexp.MustCompile(`^─+$`)
)

// listKinds reads the TODAY box top to bottom: each task's id, "now" for the
// now line and "div" for the divider.
func listKinds(m Model) []string {
	var out []string
	in := false
	for _, l := range strings.Split(view(m), "\n") {
		if strings.HasPrefix(l, "┌─ TODAY ") {
			in = true
			continue
		}
		if !in {
			continue
		}
		if strings.HasPrefix(l, "└") {
			break
		}
		body := strings.TrimSpace(strings.Trim(strings.TrimSpace(l), "│"))
		body = strings.TrimLeft(body, "┃▌ ")
		switch {
		case body == "":
		case nowLineRE.MatchString(body):
			out = append(out, "now")
		case dividerRE.MatchString(body):
			out = append(out, "div")
		default:
			found := "?"
			for _, r := range m.today.Rows() {
				if strings.Contains(body, r.Title+" ") || strings.HasSuffix(body, r.Title) {
					found = string(r.ID)
				}
			}
			out = append(out, found)
		}
	}
	return out
}

func same(t *testing.T, name string, got, want []string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s: list = %v, want %v", name, got, want)
	}
}

func TestListGroupsTimedThenDividerThenUntimed(t *testing.T) {
	a := doneTask("A", "08:45", "08:50", "m1")
	b := timedTask("B", "10:30", "m1")
	c := timedTask("C", "16:00", "m1")
	d := timedTask("D", "19:30", "m1")
	e, f := untimedTask("E", "m1"), untimedTask("F", "m1")
	// input order is scrambled on purpose: the list sorts timed tasks by time
	m := dayModel(t, "11:00", 80, 40, f, d, e, c, b, a)
	same(t, "middle", listKinds(m), []string{"A", "B", "now", "C", "D", "div", "F", "E"})
	if v := view(m); !strings.Contains(v, "┌─ TODAY ") || strings.Contains(v, "ANYTIME") {
		t.Fatalf("the box is titled TODAY:\n%s", v)
	}
	if !strings.Contains(view(m), "── 11:00 ─") {
		t.Fatalf("the now line shows the clock:\n%s", view(m))
	}

	// before the first timed task: the first line of the list
	same(t, "before first", listKinds(dayModel(t, "07:00", 80, 40, a, b, c, d, e, f)), []string{"now", "A", "B", "C", "D", "div", "E", "F"})
	// after the last timed task: just above the divider
	same(t, "after last", listKinds(dayModel(t, "22:00", 80, 40, a, b, c, d, e, f)), []string{"A", "B", "C", "D", "now", "div", "E", "F"})
	// no timed tasks: no now line and nothing to divide
	same(t, "none timed", listKinds(dayModel(t, "11:00", 80, 40, e, f)), []string{"E", "F"})
	// no untimed tasks: no divider; the line is the last one when the day is over
	same(t, "none untimed", listKinds(dayModel(t, "11:00", 80, 40, a, b, c, d)), []string{"A", "B", "now", "C", "D"})
	same(t, "none untimed, over", listKinds(dayModel(t, "22:00", 80, 40, a, b, c, d)), []string{"A", "B", "C", "D", "now"})
	// an empty day keeps the empty message and draws no rule
	empty := dayModel(t, "11:00", 80, 40)
	if v := view(empty); !strings.Contains(v, "Nothing planned for today.") || len(listKinds(empty)) != 1 {
		t.Fatalf("empty day:\n%s", v)
	}
	// a task exactly at now is at/after the line
	same(t, "at now", listKinds(dayModel(t, "10:30", 80, 40, b, c)), []string{"now", "B", "C"})
}

func TestLateAndDoneTasksSitAboveTheNowLine(t *testing.T) {
	late := timedTask("L", "20:00", "m1")
	late.Due = "2025-11-25 19:00:00.000Z" // yesterday, still undone
	done := doneTask("A", "09:00", "09:10", "m1")
	m := dayModel(t, "11:00", 80, 40, done, late, timedTask("C", "12:00", "m1"))
	same(t, "late first", listKinds(m), []string{"L", "A", "now", "C"})
	if l := line(m, "Task L"); !strings.Contains(l, "25 Nov  Task L") || strings.Contains(l, "1d") || !strings.Contains(l, "[ ]") {
		t.Fatalf("late row: %q", l)
	}
	if l := line(m, "Task A"); !strings.Contains(l, "[x]") {
		t.Fatalf("done row: %q", l)
	}
	if nu := m.today.NextUp(); nu == nil || nu.ID != "C" {
		t.Fatalf("next up = %+v, want C: late and done tasks above the line are never next", nu)
	}
}

func TestNextUpIsTheFirstUndoneTaskBelowTheLine(t *testing.T) {
	// X is done and due after now: it is below the line, yet next up skips it
	x := doneTask("X", "11:30", "14:00", "m1")
	c := timedTask("C", "12:00", "m1")
	m := dayModel(t, "11:00", 80, 40, x, c, untimedTask("E", "m1"))
	same(t, "order", listKinds(m), []string{"now", "X", "C", "div", "E"}) // ordered by scheduled time, not completion time
	if nu := m.today.NextUp(); nu == nil || nu.ID != "C" {
		t.Fatalf("next up = %+v, want C", nu)
	}
	if m.today.Rows()[m.today.Cursor()].ID != "C" {
		t.Fatal("the cursor opens on the next-up task")
	}
	// when only done tasks are below the line there is no next up and the cursor opens on the first task
	only := dayModel(t, "11:00", 80, 40, x, untimedTask("E", "m1"))
	if only.today.NextUp() != nil || only.today.Cursor() != 0 {
		t.Fatalf("next up %+v cursor %d", only.today.NextUp(), only.today.Cursor())
	}
	// the highlight is on the row, as the accent bar
	c2 := press(m, "j")
	if l := line(c2, "Task C"); !strings.Contains(l, "▌") {
		t.Fatalf("next-up row has no accent bar: %q", l)
	}
	if !strings.Contains(c2.View(), "243;220;127") {
		t.Fatal("no accent colour")
	}
	if got := strings.Count(view(m), "▌"); got != 0 {
		t.Fatalf("with the cursor on the next-up row only the cursor edge shows, got %d bars", got)
	}
}

func TestTheNowLineMovesOnTick(t *testing.T) {
	a, b, c := timedTask("A", "12:00", "m1"), timedTask("B", "14:00", "m1"), timedTask("C", "18:00", "m1")
	m := dayModel(t, "11:00", 80, 40, a, b, c)
	same(t, "11:00", listKinds(m), []string{"now", "A", "B", "C"})
	clock, _ := time.Parse("2006-01-02 15:04:05.000Z", local("14:00"))
	m.cfg.Now = func() time.Time { return clock }
	next, _ := m.Update(tickMsg(clock))
	m = next.(Model)
	same(t, "14:00", listKinds(m), []string{"A", "now", "B", "C"}) // B is at now: after the line
	if nu := m.today.NextUp(); nu == nil || nu.ID != "B" || !strings.Contains(view(m), "── 14:00 ─") {
		t.Fatalf("next up %+v\n%s", nu, view(m))
	}
	clock, _ = time.Parse("2006-01-02 15:04:05.000Z", local("14:01"))
	next, _ = m.Update(tickMsg(clock))
	m = next.(Model)
	same(t, "14:01", listKinds(m), []string{"A", "B", "now", "C"})
	if m.today.CursorID() != "A" {
		t.Fatalf("the cursor stays on its task, on %q", m.today.CursorID())
	}
}

func TestCursorStepsOverTheLinesOnly(t *testing.T) {
	m := dayModel(t, "11:00", 80, 40,
		timedTask("A", "08:00", "m1"), timedTask("B", "10:30", "m1"), timedTask("C", "16:00", "m1"), timedTask("D", "19:00", "m1"),
		untimedTask("E", "m1"), untimedTask("F", "m1"))
	at := func(m Model) string { return m.today.CursorID() }
	if at(m) != "C" {
		t.Fatalf("opens on %q", at(m))
	}
	m = press(m, "k")
	if at(m) != "B" {
		t.Fatalf("k over the now line: %q", at(m))
	}
	m = press(m, "k", "k", "k")
	if at(m) != "A" {
		t.Fatalf("k clamps at the first task: %q", at(m))
	}
	m = press(m, "G")
	if at(m) != "F" {
		t.Fatalf("G: %q", at(m))
	}
	m = press(m, "g")
	if at(m) != "A" {
		t.Fatalf("g: %q", at(m))
	}
	m = press(m, "j", "j", "j") // A B C D
	if at(m) != "D" {
		t.Fatalf("j: %q", at(m))
	}
	m = press(m, "j") // over the divider
	if at(m) != "E" {
		t.Fatalf("j over the divider: %q", at(m))
	}
	m = press(m, "k")
	if at(m) != "D" {
		t.Fatalf("k over the divider: %q", at(m))
	}
	if strings.Count(view(m), "┃") != 1 {
		t.Fatalf("exactly one cursor mark:\n%s", view(m))
	}
	// the now line right above the divider is stepped over too
	late := dayModel(t, "22:00", 80, 40, timedTask("A", "08:00", "m1"), untimedTask("E", "m1"))
	late = press(late, "g", "j")
	if at(late) != "E" {
		t.Fatalf("A to E across now line and divider: %q", at(late))
	}
}

func TestKeysActOnTheCursorTask(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 40, fw, func(d *Data) {
		d.Tasks = []domain.Task{timedTask("A", "08:00", "m1"), timedTask("C", "16:00", "m1"), untimedTask("E", "m1")}
	})
	m = cursorTo(t, m, "C")
	m, cmd := tap(m, "space")
	if cmd == nil || taskByID(m, "C").Status != domain.StatusDone || taskByID(m, "A").Status != domain.StatusOpen {
		t.Fatal("space toggles the cursor task only")
	}
	m = settle(m, cmd)
	m = cursorTo(t, m, "E")
	m, _ = do(m, "enter")
	if m.screen != ScreenTask || m.taskID != "E" {
		t.Fatalf("enter opens the cursor task: %v %q", m.screen, m.taskID)
	}
	m, _ = do(m, "esc")
	m, _ = do(m, "e")
	if m.screen != ScreenEdit || m.taskID != "E" {
		t.Fatalf("e edits the cursor task: %v %q", m.screen, m.taskID)
	}
}

// longDay: n timed tasks well before now, three after it, twelve untimed.
func longDay(n int, who string) []domain.Task {
	var ts []domain.Task
	for i := 0; i < n; i++ {
		ts = append(ts, timedTask(fmt.Sprintf("p%02d", i), fmt.Sprintf("%02d:%02d", i/6, 10*(i%6)), who)) // 00:00 .. well before 11:00
	}
	for i, h := range []string{"13:00", "15:00", "17:00"} {
		ts = append(ts, timedTask(fmt.Sprintf("n%d", i), h, who))
	}
	for i := 0; i < 12; i++ {
		ts = append(ts, untimedTask(fmt.Sprintf("u%d", i), who))
	}
	return ts
}

func TestAListTallerThanTheBoxOpensAtTheNowLine(t *testing.T) {
	m := dayModel(t, "11:00", 80, 24, longDay(15, "m1")...)
	ks := listKinds(m)
	if len(ks) < 3 || ks[0] != "p14" || ks[1] != "now" || ks[2] != "n0" {
		t.Fatalf("the now line sits one task below the top: %v\n%s", ks, view(m))
	}
	if m.today.CursorID() != "n0" || !strings.Contains(view(m), "↑ 14 more") || !strings.Contains(view(m), "↓ ") {
		t.Fatalf("cursor %q\n%s", m.today.CursorID(), view(m))
	}
	// afterwards the window follows the cursor, as before
	m = press(m, "G")
	if !strings.Contains(view(m), "Task u11") || strings.Contains(view(m), "── 11:00") {
		t.Fatalf("G scrolls to the last task:\n%s", view(m))
	}
	m = press(m, "g")
	if ks := listKinds(m); ks[0] != "p00" {
		t.Fatalf("g scrolls to the top: %v", ks)
	}
	// a short list is not scrolled at all
	if ks := listKinds(dayModel(t, "11:00", 80, 40, longDay(2, "m1")...)); ks[0] != "p00" {
		t.Fatalf("fits the box: %v", ks)
	}
	// a one-line window may omit the line, never the cursor task
	tiny := dayModel(t, "11:00", 40, 12, longDay(15, "m1")...)
	if !strings.Contains(view(tiny), "Task n0") {
		t.Fatalf("tiny:\n%s", view(tiny))
	}
	// the scroll is settled by the time the data first shows, and is not repeated on a tick
	m = dayModel(t, "11:00", 80, 24, longDay(15, "m1")...)
	m = press(m, "j", "j", "j")
	before := m.today.Offset()
	clock, _ := time.Parse("2006-01-02 15:04:05.000Z", local("11:05"))
	m.cfg.Now = func() time.Time { return clock }
	next, _ := m.Update(tickMsg(clock))
	if got := next.(Model).today.Offset(); got != before {
		t.Fatalf("a tick moved the scroll %d -> %d", before, got)
	}
}

func TestAnotherMembersDay(t *testing.T) {
	tasks := append(longDay(15, "m1"), timedTask("k1", "09:00", "m2"), timedTask("k2", "15:00", "m2"),
		timedTask("k3", "16:00", "m1", "m2"), untimedTask("k4", "m2"))
	m := dayModel(t, "11:00", 80, 24, tasks...)
	m = press(m, "j", "j")
	m = press(m, "2")
	if v := view(m); !strings.Contains(v, "KIMBERLY'S DAY") {
		t.Fatalf("not Kimberly's day:\n%s", v)
	}
	same(t, "kimberly", listKinds(m), []string{"k1", "now", "k2", "k3", "div", "k4"})
	if !strings.Contains(view(m), "── 11:00 ─") || m.today.NextUp() == nil || m.today.NextUp().ID != "k2" || m.today.CursorID() != "k2" {
		t.Fatalf("same clock, own next-up, cursor on it:\n%s", view(m))
	}
	// back to Alex: opened afresh at the now line (a long list), cursor on next up
	m = press(m, "1")
	ks := listKinds(m)
	if m.today.CursorID() != "n0" || ks[0] != "p14" || ks[1] != "now" {
		t.Fatalf("Alex again: cursor %q, list %v", m.today.CursorID(), ks)
	}
	// the shared task is done for Kimberly only when she did her part: her list marks it
	k3 := timedTask("k3", "16:00", "m1", "m2")
	k3.CompletedBy = []domain.Completion{{Member: "m2", DoneAt: local("10:00")}}
	m = press(dayModel(t, "11:00", 80, 40, k3, timedTask("k2", "15:00", "m2")), "2")
	same(t, "shared done for Kimberly", listKinds(m), []string{"now", "k2", "k3"}) // ordered by its scheduled 16:00, not her 10:00 completion
	if l := line(m, "Task k3"); !strings.Contains(l, "[x]") && !strings.Contains(l, "1/2") {
		t.Fatalf("shared row: %q", l)
	}
	if nu := m.today.NextUp(); nu == nil || nu.ID != "k2" {
		t.Fatalf("next up %+v", nu)
	}
}

// The layout sweep: nothing is ever wider or taller than the terminal, however
// the day is shaped, and an open list always shows its cursor.
func TestTodayListLayoutSweep(t *testing.T) {
	ws := []int{20, 21, 24, 33, 40, 60, 70, 80, 120, 160}
	var hs []int
	for h := 6; h <= 50; h++ {
		if !testing.Short() || h%4 == 0 || h < 12 {
			hs = append(hs, h)
		}
	}
	days := map[string][]domain.Task{
		"long":   longDay(15, "m1"),
		"short":  {timedTask("A", "08:00", "m1"), timedTask("B", "12:00", "m1"), untimedTask("E", "m1")},
		"timed":  {timedTask("A", "08:00", "m1"), timedTask("B", "12:00", "m1")},
		"loose":  {untimedTask("E", "m1"), untimedTask("F", "m1")},
		"over":   {timedTask("A", "08:00", "m1"), untimedTask("E", "m1")},
		"empty":  nil,
		"titles": {timedTask("A", "08:00", "m1"), {ID: "z", Title: strings.Repeat("a very long title ", 10), Assignee: []string{"m1"}, Due: local("13:00"), Status: domain.StatusOpen}},
	}
	for name, tasks := range days {
		now := "11:00"
		if name == "over" {
			now = "22:00"
		}
		for _, w := range ws {
			for _, h := range hs {
				m := dayModel(t, now, w, h, tasks...)
				for step, keys := range [][]string{nil, {"G"}, {"g", "j", "j"}, {"a"}} {
					m2 := press(m, keys...)
					v := view(m2)
					ls := strings.Split(v, "\n")
					if len(ls) != h {
						t.Fatalf("%s %dx%d %v: %d lines:\n%s", name, w, h, keys, len(ls), v)
					}
					for _, l := range ls {
						if lipgloss.Width(l) > w {
							t.Fatalf("%s %dx%d %v: %q is wider", name, w, h, keys, l)
						}
					}
					if step != 3 && name != "empty" && strings.Contains(v, "┌─ TODAY ") && !strings.Contains(v, "┃") {
						t.Fatalf("%s %dx%d %v: the cursor is off screen:\n%s", name, w, h, keys, v)
					}
				}
			}
		}
	}
}

func TestTaskDueExactlyNowIsNextUpBelowTheLine(t *testing.T) {
	m := dayModel(t, "10:30", 80, 40, timedTask("B", "10:30", "m1"), timedTask("C", "12:00", "m1"))
	same(t, "at now", listKinds(m), []string{"now", "B", "C"})
	if nu := m.today.NextUp(); nu == nil || nu.ID != "B" || m.today.CursorID() != "B" {
		t.Fatalf("next up %+v cursor %q", nu, m.today.CursorID())
	}
}

func timeColumn(m Model) []string {
	re := regexp.MustCompile(`^\s*[│]?[┃▌ ]\s?(\d\d:\d\d)  `)
	var out []string
	in := false
	for _, l := range strings.Split(view(m), "\n") {
		if strings.HasPrefix(l, "┌─ TODAY ") {
			in = true
		} else if strings.HasPrefix(l, "└") {
			in = false
		} else if in {
			if g := re.FindStringSubmatch(l); g != nil {
				out = append(out, g[1])
			}
		}
	}
	return out
}

func TestTickingATimedTaskLeavesItInPlace(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 40, fw, func(d *Data) {
		d.Tasks = []domain.Task{timedTask("A", "08:00", "m1"), timedTask("C", "16:00", "m1"), timedTask("D", "19:30", "m1"), untimedTask("E", "m1")}
	})
	before := listKinds(m)
	m = cursorTo(t, m, "D")
	m, cmd := tap(m, "space") // done at 11:00, scheduled 19:30
	m = settle(m, cmd)
	if taskByID(m, "D").Status != domain.StatusDone {
		t.Fatal("not done")
	}
	same(t, "after ticking", listKinds(m), before)
	if m.today.CursorID() != "D" {
		t.Fatalf("cursor left the ticked task: %q", m.today.CursorID())
	}
	col := timeColumn(m)
	if strings.Join(col, ",") != "08:00,16:00,19:30" {
		t.Fatalf("time column %v", col)
	}
	// ticking a late task (due yesterday) moves it into today's timed section
	// at its completion time (10:00), with its due after the title
	late := timedTask("L", "20:00", "m1")
	late.Due = "2025-11-25 19:00:00.000Z"
	m2 := dayModel(t, "11:00", 80, 40, timedTask("A", "08:00", "m1"), late)
	same(t, "late first", listKinds(m2), []string{"L", "A", "now"})
	late.Status, late.DoneAt = domain.StatusDone, local("10:00")
	next, _ := m2.Update(tasksLoadedMsg(Data{Household: fixture().Household, Members: fixture().Members, Tasks: []domain.Task{timedTask("A", "08:00", "m1"), late}}))
	same(t, "late done", listKinds(next.(Model)), []string{"A", "L", "now"})
	if c := timeColumn(next.(Model)); strings.Join(c, ",") != "08:00,10:00" {
		t.Fatalf("done-late row shows its completion time: %v", c)
	}
	if l := line(next.(Model), "Task L"); !strings.Contains(l, "Task L was 25 Nov 20:00") {
		t.Fatalf("done-late row: %q", l)
	}
}

func TestTimeColumnReadsInOrder(t *testing.T) {
	a := doneTask("A", "15:00", "09:00", "m1") // done early
	b := doneTask("B", "08:00", "13:00", "m1") // done late
	k := timedTask("K", "12:00", "m1", "m2")
	k.CompletedBy = []domain.Completion{{Member: "m1", DoneAt: local("07:00")}}
	m := dayModel(t, "11:00", 80, 40, a, b, k, timedTask("C", "10:00", "m1"))
	col := timeColumn(m)
	if strings.Join(col, ",") != "08:00,10:00,12:00,15:00" {
		t.Fatalf("time column %v", col)
	}
	same(t, "line by scheduled time", listKinds(m), []string{"B", "C", "now", "K", "A"})
}

func TestCursorFollowsItsTaskAcrossReloadsAndToggles(t *testing.T) {
	m := dayModel(t, "11:00", 80, 40, timedTask("B", "10:00", "m1"), timedTask("C", "16:00", "m1"), untimedTask("E", "m1"))
	m = press(m, "j", "j") // E
	if m.today.CursorID() != "E" {
		t.Fatalf("setup: %q", m.today.CursorID())
	}
	d := fixture()
	d.Tasks = []domain.Task{timedTask("A", "07:00", "m1"), timedTask("B", "10:00", "m1"), timedTask("C", "16:00", "m1"), untimedTask("E", "m1"), untimedTask("D", "m1")}
	next, _ := m.Update(tasksLoadedMsg(d)) // inserts above the cursor
	m = next.(Model)
	if m.today.CursorID() != "E" {
		t.Fatalf("the cursor must stay on E across a reload, on %q", m.today.CursorID())
	}
	// toggling a task above the cursor's does not move the cursor either
	d.Tasks[1].Status, d.Tasks[1].DoneAt = domain.StatusDone, local("11:00")
	next, _ = m.Update(tasksLoadedMsg(d))
	if next.(Model).today.CursorID() != "E" {
		t.Fatal("cursor moved across a toggle")
	}
}

func TestReloadKeepsDrawerFocus(t *testing.T) {
	watched := domain.Task{ID: "w1", Title: "Task w1", Assignee: []string{"m2"}, CreatedBy: "m1", Due: "2025-11-26 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen}
	m := dayModel(t, "11:00", 80, 40, watched) // nothing of Alex's own: the list is empty
	m = press(m, "w")
	if m.today.Focus() != 1 { // screens.FocusWatching
		t.Fatalf("setup: focus %v", m.today.Focus())
	}
	d := fixture()
	d.Tasks = []domain.Task{watched, timedTask("A", "16:00", "m1")}
	next, _ := m.Update(tasksLoadedMsg(d))
	m = next.(Model)
	if m.today.Focus() != 1 || len(m.today.Rows()) != 1 || m.today.CursorID() != "w1" {
		t.Fatalf("focus %v rows %d cursor %q: the reload must leave the drawer alone", m.today.Focus(), len(m.today.Rows()), m.today.CursorID())
	}
}

// Whenever the screen has room for header, tabs, the three-line box, quick add
// and footer, the TODAY box is drawn with its cursor row; below that the list
// is dropped (header and tabs stay), exactly as before the redesign.
func TestListBoxSurvivesShortTerminals(t *testing.T) {
	for _, w := range []int{20, 40, 80, 120} {
		for h := 6; h <= 14; h++ {
			v := view(dayModel(t, "11:00", w, h, longDay(15, "m1")...))
			fits := h >= 9
			boxes := 0 // the list box and the quick-add bar (the label is cut at 20 columns)
			for _, l := range strings.Split(v, "\n") {
				if strings.HasPrefix(l, "┌") {
					boxes++
				}
			}
			if fits != (boxes == 2) {
				t.Fatalf("%dx%d: %d boxes, list drawn=%v:\n%s", w, h, boxes, fits, v)
			}
			if fits && !strings.Contains(v, "┃") {
				t.Fatalf("%dx%d: cursor row missing:\n%s", w, h, v)
			}
			if h < 15 && strings.Contains(v, "WATCHING") {
				t.Fatalf("%dx%d: drawers must go before the list", w, h)
			}
		}
	}
}
