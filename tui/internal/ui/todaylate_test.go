package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/domain"
)

// How late tasks look (docs/tui-design.md 5.2): an open late task leads the
// list with its due date in coral in the time column; a task ticked late today
// sits in the timed section at its completion time with "was <due>" after its
// struck title. Wed 26 Nov 2025 11:00 Amsterdam; `local` gives times on the 26th.

const coral = "224;120;89" // #e0785a, the late colour

// onDay is HH:MM Amsterdam on an earlier day of 2025 (yyyy-mm-dd).
func onDay(day, hhmm string) string {
	t, err := time.ParseInLocation("2006-01-02 15:04", day+" "+hhmm, time.FixedZone("CET", 3600))
	if err != nil {
		panic(err)
	}
	return t.UTC().Format("2006-01-02 15:04:05.000Z")
}

func lateTimed(id, day, hhmm string) domain.Task {
	t := timedTask(id, "12:00", "m1")
	t.Due = onDay(day, hhmm)
	return t
}

func lateAllDay(id, day string) domain.Task {
	t := untimedTask(id, "m1")
	t.Due = day + " 00:00:00.000Z"
	return t
}

// coloredLine is the first line of the coloured view containing sub.
func coloredLine(m Model, sub string) string {
	for _, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(plain(l), sub) {
			return l
		}
	}
	return ""
}

func TestOpenLateRowsLeadTheListWithACoralDate(t *testing.T) {
	m := dayModel(t, "11:00", 80, 40,
		timedTask("C", "12:00", "m1"), untimedTask("E", "m1"),
		lateTimed("T2", "2025-11-20", "09:45"), lateAllDay("A", "2025-09-25"), lateTimed("T1", "2025-11-20", "08:00"),
		lateAllDay("A2", "2025-11-20"))
	// oldest due first (all-day leads its day, then by time), above the now line
	same(t, "order", listKinds(m), []string{"A", "A2", "T1", "T2", "now", "C", "div", "E"})
	for id, want := range map[string]string{"A": "25 Sep  Task A", "T1": "20 Nov  Task T1", "A2": "20 Nov  Task A2", "T2": "20 Nov  Task T2"} {
		l := line(m, "Task "+id)
		if !strings.Contains(l, want) || !strings.HasSuffix(strings.TrimRight(l, " │"), "[ ]") || strings.Contains(l, "d  [") {
			t.Errorf("%s: %q", id, l)
		}
		if !strings.Contains(coloredLine(m, "Task "+id), coral) {
			t.Errorf("%s: date not coral", id)
		}
	}
	// today's own rows are unchanged: plain time, not coral
	if l := coloredLine(m, "Task C"); strings.Contains(l, coral) || !strings.Contains(plain(l), "12:00   Task C") {
		t.Errorf("today's row: %q", plain(l))
	}
	// late rows are not timed-today rows: next up is C, and the date column
	// is not a time column
	if nu := m.today.NextUp(); nu == nil || nu.ID != "C" || m.today.NowIndex() != 4 {
		t.Fatalf("next up %+v now index %d", nu, m.today.NowIndex())
	}
	if col := timeColumn(m); strings.Join(col, ",") != "12:00" {
		t.Fatalf("time column %v", col)
	}
}

func TestLateAndUntimedOnlyHasNoNowLine(t *testing.T) {
	m := dayModel(t, "11:00", 80, 40, untimedTask("E", "m1"), lateAllDay("A", "2025-09-25"), lateTimed("T", "2025-11-20", "09:45"))
	same(t, "order", listKinds(m), []string{"A", "T", "div", "E"})
	if m.today.NowIndex() != -1 || m.today.NextUp() != nil {
		t.Fatalf("now index %d next up %+v", m.today.NowIndex(), m.today.NextUp())
	}
	// only late tasks: no divider either
	same(t, "late only", listKinds(dayModel(t, "11:00", 80, 40, lateAllDay("A", "2025-09-25"))), []string{"A"})
}

func TestDoneLateRowsSortByCompletionTimeAroundTheNowLine(t *testing.T) {
	dl := doneTask("D", "12:00", "10:30", "m1") // placeholder, due moved below
	dl.Due = onDay("2025-11-25", "09:45")
	dal := lateAllDay("F", "2025-11-20") // all-day, ticked today
	dal.Status, dal.DoneAt = domain.StatusDone, local("10:45")
	after := lateTimed("G", "2025-11-24", "09:00") // ticked after "now" (clock skew): below the line
	after.Status, after.DoneAt = domain.StatusDone, local("11:20")
	onTime := doneTask("B", "09:00", "09:10", "m1")
	m := dayModel(t, "11:00", 80, 40, timedTask("C", "12:00", "m1"), after, dal, dl, onTime, untimedTask("E", "m1"))
	same(t, "order", listKinds(m), []string{"B", "D", "F", "now", "G", "C", "div", "E"})
	if col := timeColumn(m); strings.Join(col, ",") != "09:00,10:30,10:45,11:20,12:00" {
		t.Fatalf("time column reads out of order: %v", col)
	}
	for id, want := range map[string]string{
		"D": "10:30   Task D was 25 Nov 09:45",
		"F": "10:45   Task F was 20 Nov",
		"G": "11:20   Task G was 24 Nov 09:00",
	} {
		l := line(m, "Task "+id)
		if !strings.Contains(l, want) || !strings.Contains(l, "[x]") || strings.Contains(l, "d  [") {
			t.Errorf("%s: %q", id, l)
		}
	}
	// the suffix is coral
	if raw := coloredLine(m, "Task D"); !strings.Contains(raw, coral) {
		t.Errorf("was suffix not coral: %q", raw)
	}
	// done on time: its scheduled time, no suffix
	if l := line(m, "Task B"); !strings.Contains(l, "09:00   Task B") || strings.Contains(l, "was") {
		t.Errorf("on-time done row changed: %q", l)
	}
	// next up skips the done rows below the line
	if nu := m.today.NextUp(); nu == nil || nu.ID != "C" {
		t.Fatalf("next up %+v", nu)
	}
}

func TestSharedTaskDoneLateUsesMyOwnCompletion(t *testing.T) {
	k := timedTask("K", "12:00", "m1", "m2")
	k.Due = onDay("2025-11-24", "09:00")
	k.CompletedBy = []domain.Completion{{Member: "m2", DoneAt: onDay("2025-11-25", "21:00")}, {Member: "m1", DoneAt: local("07:30")}}
	m := dayModel(t, "11:00", 80, 40, k)
	if l := line(m, "Task K"); !strings.Contains(l, "07:30   Task K was 24 Nov 09:00") || !strings.Contains(l, "[x]") {
		t.Errorf("m1 (done today): %q", l)
	}
	// Kimberly finished yesterday: for her the task is not on today's list as done;
	// it is still open for Alex only if he has not finished, so nothing late shows here.
	m2 := press(m, "2")
	if l := line(m2, "Task K"); l != "" {
		t.Errorf("m2 finished yesterday, the row must not be on today's list: %q", l)
	}
}

func TestAllTasksShowsLateDatesAndDoneLateLikeToday(t *testing.T) {
	dl := doneTask("D", "12:00", "10:30", "m1")
	dl.Due = onDay("2025-11-25", "09:45")
	dal := lateAllDay("F", "2025-11-20")
	dal.Status, dal.DoneAt = domain.StatusDone, local("10:45")
	m := press(dayModel(t, "11:00", 80, 40, lateAllDay("A", "2025-09-25"), lateTimed("T", "2025-11-20", "09:45"), dl, dal, timedTask("C", "12:00", "m1")), "A")
	for _, want := range []string{"25 Sep  Task A", "20 Nov  Task T", "10:30   Task D was 25 Nov 09:45", "10:45   Task F was 20 Nov", "12:00   Task C"} {
		if !strings.Contains(view(m), want) {
			t.Errorf("All tasks lacks %q:\n%s", want, view(m))
		}
	}
	if strings.Contains(view(m), "d  [") {
		t.Errorf("an Nd badge is left:\n%s", view(m))
	}
	if !strings.Contains(coloredLine(m, "Task A"), coral) {
		t.Error("late date not coral on All tasks")
	}
	// titles line up across all rows
	col := -1
	for _, l := range strings.Split(view(m), "\n") {
		if i := strings.Index(l, "Task "); i >= 0 {
			if col >= 0 && lipgloss.Width(l[:i]) != col {
				t.Errorf("titles not aligned: %q", l)
			}
			col = lipgloss.Width(l[:i])
		}
	}
}

func TestLateRowsKeepExactWidthAtEveryWidth(t *testing.T) {
	long := strings.Repeat("Take out the paper bin ", 4)
	a := lateAllDay("A", "2025-09-25")
	a.Title = long
	dl := doneTask("D", "12:00", "10:30", "m1")
	dl.Due, dl.Title = onDay("2025-11-25", "09:45"), long
	dal := lateAllDay("F", "2025-11-20")
	dal.Status, dal.DoneAt, dal.Title = domain.StatusDone, local("10:45"), long
	for w := 20; w <= 160; w++ {
		for _, keys := range [][]string{nil, {"g"}, {"G"}, {"g", "j"}, {"A"}, {"A", "g"}, {"A", "G"}} {
			m := press(dayModel(t, "11:00", w, 30, a, dl, dal, timedTask("C", "12:00", "m1")), keys...)
			rowW := -1
			for _, l := range strings.Split(view(m), "\n") {
				if lipgloss.Width(l) > w {
					t.Fatalf("w=%d %v: line is %d wide: %q", w, keys, lipgloss.Width(l), l)
				}
				if strings.HasPrefix(l, "│") {
					if rowW >= 0 && lipgloss.Width(l) != rowW {
						t.Fatalf("w=%d %v: box rows differ in width: %q", w, keys, l)
					}
					rowW = lipgloss.Width(l)
				}
			}
		}
	}
}

// A task someone else is doing is theirs: in my WATCHING drawer and on All
// tasks it gets no late date, no completion time from the day view and no was.
func TestObserverRowsGetNoLateTreatment(t *testing.T) {
	doneBy2 := timedTask("D", "12:00", "m2")
	doneBy2.Due, doneBy2.Status, doneBy2.DoneAt = onDay("2025-11-25", "09:45"), domain.StatusDone, local("10:30")
	openFor2 := lateTimed("O", "2025-11-20", "09:45")
	openFor2.Assignee = []string{"m2"}
	allDayFor2 := lateAllDay("F", "2025-11-20")
	allDayFor2.Assignee, allDayFor2.Status, allDayFor2.DoneAt = []string{"m2"}, domain.StatusDone, local("10:45")
	m := dayModel(t, "11:00", 80, 40, doneBy2, openFor2, allDayFor2, timedTask("C", "12:00", "m1"))
	if n := len(m.today.Watching()); n != 3 {
		t.Fatalf("watching = %d, want 3", n)
	}
	same(t, "own list has no observer rows", listKinds(m), []string{"now", "C"})
	for _, id := range []string{"D", "O", "F"} {
		if l := line(m, "Task "+id); strings.Contains(l, "was ") || strings.Contains(l, "Nov") {
			t.Errorf("watching drawer %s: %q", id, l)
		}
	}
	all := press(m, "A")
	for _, id := range []string{"D", "O", "F"} {
		l := line(all, "Task "+id)
		if l == "" || strings.Contains(l, "was ") || strings.Contains(l, " Nov  Task") {
			t.Errorf("All tasks %s: %q", id, l)
		}
		if strings.Contains(coloredLine(all, "Task "+id), coral) {
			t.Errorf("All tasks %s carries a late colour", id)
		}
	}
}

// Ticking a late open task by key moves it into today's timed section (at its
// completion time) and the cursor follows it.
func TestTickingALateTaskMovesItIntoTheTimedSection(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 40, fw, func(d *Data) {
		d.Tasks = []domain.Task{lateTimed("L", "2025-11-25", "20:00"), timedTask("A", "08:00", "m1"), timedTask("C", "16:00", "m1")}
	})
	same(t, "before", listKinds(m), []string{"L", "A", "now", "C"})
	m = cursorTo(t, m, "L")
	m, cmd := tap(m, "space")
	m = settle(m, cmd)
	if taskByID(m, "L").Status != domain.StatusDone {
		t.Fatal("not done")
	}
	// ticked this minute: above the now line, not after it
	same(t, "after", listKinds(m), []string{"A", "L", "now", "C"})
	if m.today.CursorID() != "L" {
		t.Fatalf("cursor left the ticked task: %q", m.today.CursorID())
	}
	if l := line(m, "Task L"); !strings.Contains(l, "11:00   Task L was 25 Nov 20:00") || !strings.Contains(l, "[x]") {
		t.Fatalf("row %q", l)
	}
}

// The space zone decides what is late, and shows the date in that zone.
func TestLateClassificationUsesTheSpaceZone(t *testing.T) {
	zone := func(id, due string) domain.Task {
		tk := timedTask(id, "12:00", "m1")
		tk.Due = due
		return tk
	}
	// Amsterdam is UTC+1: 22:30Z on the 25th is 23:30 yesterday (late, though
	// ... the UTC date is yesterday too); 23:30Z on the 25th is 00:30 today
	// (not late although its UTC date is yesterday); 23:30Z on the 26th is
	// 00:30 tomorrow (not on the list).
	m := dayModel(t, "11:00", 80, 40,
		zone("Y", "2025-11-25 22:30:00.000Z"), zone("T", "2025-11-25 23:30:00.000Z"), zone("N", "2025-11-26 23:30:00.000Z"))
	same(t, "order", listKinds(m), []string{"Y", "T", "now"})
	if l := line(m, "Task Y"); !strings.Contains(l, "25 Nov  Task Y") {
		t.Errorf("late in the space zone: %q", l)
	}
	if l := line(m, "Task T"); !strings.Contains(l, "00:30   Task T") || strings.Contains(l, "Nov") {
		t.Errorf("today in the space zone: %q", l)
	}
	if !strings.Contains(coloredLine(m, "Task Y"), coral) || strings.Contains(coloredLine(m, "Task T"), coral) {
		t.Error("only Y is coral")
	}
}

// A shared task I finished yesterday that is still open for the others is not
// on today's list, and shows no was on All tasks (it sits under YESTERDAY).
func TestSharedTaskFinishedYesterdayHasNoWas(t *testing.T) {
	k := timedTask("K", "12:00", "m1", "m2")
	k.Due = onDay("2025-11-24", "09:00")
	k.CompletedBy = []domain.Completion{{Member: "m1", DoneAt: onDay("2025-11-25", "21:00")}}
	m := dayModel(t, "11:00", 80, 40, k)
	if n := len(m.today.Rows()); n != 0 {
		t.Fatalf("today has %d rows, want none: %v", n, listKinds(m))
	}
	all := press(m, "A")
	l := line(all, "Task K")
	if l == "" || strings.Contains(l, "was ") || !strings.Contains(l, "[x]") {
		t.Errorf("All tasks: %q", l)
	}
}

// The line shows minutes: a task done in the current minute sits above it,
// even when it was done a few seconds after the screen's clock last moved;
// an open task due this minute stays below as next up.
func TestDoneThisMinuteSitsAboveTheNowLine(t *testing.T) {
	doneAt := func(tk domain.Task, at string) domain.Task {
		tk.Status, tk.DoneAt = domain.StatusDone, at
		return tk
	}
	// now is 11:00:00 local (10:00Z); D was ticked at 11:00:40, late from the 25th
	m := dayModel(t, "11:00", 80, 40,
		doneAt(lateTimed("D", "2025-11-25", "09:45"), "2025-11-26 10:00:40.000Z"),
		timedTask("A", "08:00", "m1"), timedTask("C", "16:00", "m1"))
	same(t, "done this minute", listKinds(m), []string{"A", "D", "now", "C"})
	// an open task due exactly now is still next up, below the line
	m = dayModel(t, "11:00", 80, 40, timedTask("N", "11:00", "m1"), timedTask("A", "08:00", "m1"))
	same(t, "open at now", listKinds(m), []string{"A", "now", "N"})
	// a task done early but scheduled later keeps its later place
	m = dayModel(t, "11:00", 80, 40, doneAt(timedTask("E", "16:00", "m1"), "2025-11-26 09:00:00.000Z"), timedTask("A", "08:00", "m1"))
	same(t, "done early", listKinds(m), []string{"A", "now", "E"})
}
