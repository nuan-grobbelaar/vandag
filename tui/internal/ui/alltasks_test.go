package ui

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/ui/style"
)

// ---- helpers (shared with the Updates and Help tests) -----------------------

// memSeen is a SeenStore in memory that records what was stamped.
type memSeen struct {
	ms    int64
	saved []int64
	err   error
}

func (s *memSeen) LastSeen() (int64, error) { return s.ms, nil }
func (s *memSeen) SetLastSeen(ms int64) error {
	if s.err != nil {
		return s.err
	}
	s.ms = ms
	s.saved = append(s.saved, ms)
	return nil
}

// newS6 is newWModel with a SeenStore (nil = in memory) and a clock.
func newS6(t *testing.T, now time.Time, w, h int, fw *fakeWriter, seen SeenStore, edit func(*Data)) Model {
	t.Helper()
	d := fixture()
	if edit != nil {
		edit(&d)
	}
	if fw != nil {
		fw.tasks = append([]domain.Task(nil), d.Tasks...)
	}
	cfg := Config{Me: "m1", Now: func() time.Time { return now }, Theme: style.Dark(), Seen: seen,
		Load: func(context.Context) (Data, error) { return d, nil }}
	if fw != nil {
		cfg.Write = fw
	}
	var cur tea.Model = New(cfg)
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: w, Height: h})
	cur, _ = cur.Update(tasksLoadedMsg(d))
	return cur.(Model)
}

// allModel is the fixture on Alex's All tasks.
func allModel(t *testing.T, w, h int, fw *fakeWriter) Model {
	t.Helper()
	return go5(newS6(t, noon, w, h, fw, nil, nil), "A")
}

// titles are the task titles on screen, top to bottom, with headings as
// "# LABEL".
func shownRows(m Model) []string {
	var out []string
	inBox := false
	for _, l := range strings.Split(view(m), "\n") {
		switch {
		case strings.HasPrefix(l, "┌─ ALL"):
			inBox = true
		case strings.HasPrefix(l, "└"):
			inBox = false
		case inBox:
			s := strings.Trim(strings.TrimSuffix(strings.TrimPrefix(l, "│"), "│"), " ┃")
			if s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func cursorTitle(m Model) string {
	tk, _ := m.today.AllTasks().Tasks(), 0
	i := m.today.AllTasks().Cursor()
	if i < 0 || i >= len(tk) {
		return ""
	}
	return tk[i].Title
}

// labels and ids of the model's groups.
func groupsOf(m Model) (labels []string, ids [][]string) {
	for _, g := range m.today.AllTasks().Groups() {
		labels = append(labels, g.Label)
		var in []string
		for _, tk := range g.Tasks {
			in = append(in, tk.ID)
		}
		ids = append(ids, in)
	}
	return
}

// ---- a literal port of AllTasksView.tsx's grouping, to compare against -------

type webGroup struct {
	key, label string
	ids        []string
}

// webGroups follows AllTasksView.tsx line by line (formatInTimeZone becomes
// time.In(loc).Format, the sort is JS's stable sort on getTime()).
func webGroups(tasks []domain.Task, memberID, tz string, now time.Time) []webGroup {
	loc, _ := time.LoadLocation(tz)
	var mine, noDate, dated []domain.Task
	for _, t := range tasks {
		if domain.IsRelevantToMember(t, memberID) {
			mine = append(mine, t)
		}
	}
	for _, t := range mine {
		if t.Due == "" {
			noDate = append(noDate, t)
		} else {
			dated = append(dated, t)
		}
	}
	when := func(t domain.Task) time.Time {
		v, _ := domain.ParsePBTime(domain.EffectiveDueFor(t, memberID))
		return v
	}
	sort.SliceStable(dated, func(i, j int) bool { return when(dated[i]).Before(when(dated[j])) })
	todayKey := now.In(loc).Format("2006-01-02")
	yesterdayKey := domain.AddDaysToKey(todayKey, -1)
	tomorrowKey := domain.AddDaysToKey(todayKey, 1)
	var groups []webGroup
	for _, task := range dated {
		due := when(task)
		key := due.In(loc).Format("2006-01-02")
		if len(groups) == 0 || groups[len(groups)-1].key != key {
			label := due.In(loc).Format("Mon 2 Jan")
			switch key {
			case todayKey:
				label = "Today"
			case yesterdayKey:
				label = "Yesterday"
			case tomorrowKey:
				label = "Tomorrow"
			}
			groups = append(groups, webGroup{key: key, label: strings.ToUpper(label)})
		}
		g := &groups[len(groups)-1]
		g.ids = append(g.ids, task.ID)
	}
	if len(noDate) > 0 {
		var ids []string
		for _, t := range noDate {
			ids = append(ids, t.ID)
		}
		groups = append([]webGroup{{key: "no-date", label: "NO DATE", ids: ids}}, groups...)
	}
	return groups
}

func asWeb(gs []screens.Group) []webGroup {
	var out []webGroup
	for _, g := range gs {
		w := webGroup{key: g.Key, label: g.Label}
		for _, t := range g.Tasks {
			w.ids = append(w.ids, t.ID)
		}
		out = append(out, w)
	}
	return out
}

// ---- grouping and labels -----------------------------------------------------

func TestAllTasksGroupsAndLabelsLikeTheWeb(t *testing.T) {
	m := allModel(t, 80, 24, nil)
	labels, ids := groupsOf(m)
	wantLabels := []string{"NO DATE", "THU 25 SEP", "THU 9 OCT", "SUN 12 OCT", "TODAY", "TOMORROW"}
	if !reflect.DeepEqual(labels, wantLabels) {
		t.Fatalf("labels %q\nwant   %q", labels, wantLabels)
	}
	wantIDs := [][]string{{"i2", "i3"}, {"a1"}, {"a2"}, {"a3"}, {"s1", "w1", "t0", "t1"}, {"tm1"}}
	if !reflect.DeepEqual(ids, wantIDs) {
		t.Fatalf("ids %v\nwant %v", ids, wantIDs)
	}
	// i1 is Kimberly's creation, unassigned: not Alex's at all
	for _, g := range ids {
		for _, id := range g {
			if id == "i1" {
				t.Error("a task nobody relates to Alex is listed")
			}
		}
	}
	v := view(m)
	for _, want := range []string{"MY TASKS", "[A] ← TODAY", "ALL · 10", "NO DATE", "THU 25 SEP", "TODAY", "TOMORROW"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	// rows reuse the task row: time, late date (no Nd badge), title, progress, observer label
	for _, want := range []string{"09:30   Standup", "25 Sep  Fix light switch", "1/2  [ ]", "KIMBERLY", "INBOX"} {
		if !strings.Contains(v, want) {
			t.Errorf("rows lack %q:\n%s", want, v)
		}
	}
	// the group order on screen
	order := -1
	for _, h := range wantLabels {
		i := strings.Index(v, "  "+h)
		if i < 0 || i < order {
			t.Fatalf("heading %q out of order in:\n%s", h, v)
		}
		order = i
	}
	// the accent heading is TODAY's alone
	raw := m.View()
	if !strings.Contains(raw, style.Dark().Accented.Render("TODAY")) {
		t.Error("TODAY heading is not in accent")
	}
	if strings.Contains(raw, style.Dark().Accented.Render("TOMORROW")) {
		t.Error("only TODAY is accent")
	}
}

func TestAllTasksYesterdayAndTomorrowAcrossDSTNights(t *testing.T) {
	// Fall back, Sun 26 Oct 2025 (a 25-hour day in Amsterdam). Now is 00:30
	// local, so naive "now + 24h" lands on 23:30 of the SAME day.
	fall := time.Date(2025, 10, 25, 22, 30, 0, 0, time.UTC)
	// Spring forward, Sun 29 Mar 2026 (23 hours). Now is 00:30 on the 30th, so
	// naive "now - 24h" lands on 23:30 of the 28th.
	spring := time.Date(2026, 3, 29, 22, 30, 0, 0, time.UTC)
	mk := func(id, due string) domain.Task {
		return domain.Task{ID: id, Title: id, Assignee: []string{"m1"}, CreatedBy: "m1", Due: due, Status: domain.StatusOpen}
	}
	for name, tc := range map[string]struct {
		now    time.Time
		tasks  []domain.Task
		labels []string
	}{
		"fall back": {fall, []domain.Task{
			mk("late-today", "2025-10-26 22:30:00.000Z"), // Oct 26 23:30 local: TODAY (naive +24h would say tomorrow)
			mk("tmrw", "2025-10-26 23:30:00.000Z"),       // Oct 27 00:30 local
			mk("yday", "2025-10-25 21:00:00.000Z"),       // Oct 25 23:00 local
			mk("later", "2025-10-28 12:00:00.000Z"),
		}, []string{"YESTERDAY", "TODAY", "TOMORROW", "TUE 28 OCT"}},
		"spring forward": {spring, []domain.Task{
			mk("yday", "2026-03-29 10:00:00.000Z"),  // Mar 29 12:00 local: YESTERDAY (naive -24h says the 28th)
			mk("older", "2026-03-28 22:30:00.000Z"), // Mar 28 23:30 local
			mk("today", "2026-03-29 22:30:00.000Z"),
			mk("tmrw", "2026-03-30 22:30:00.000Z"), // Mar 31 00:30 local
		}, []string{"SAT 28 MAR", "YESTERDAY", "TODAY", "TOMORROW"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newS6(t, tc.now, 80, 24, nil, nil, func(d *Data) { d.Tasks = tc.tasks })
			m = go5(m, "A")
			labels, _ := groupsOf(m)
			if !reflect.DeepEqual(labels, tc.labels) {
				t.Errorf("labels %q\nwant   %q", labels, tc.labels)
			}
			if !reflect.DeepEqual(asWeb(m.today.AllTasks().Groups()), webGroups(tc.tasks, "m1", "Europe/Amsterdam", tc.now)) {
				t.Error("differs from the web grouping")
			}
		})
	}
}

func TestAllTasksDoneTaskGroupedByCompletionDay(t *testing.T) {
	// Due 3 days ago, finished today: it sits under TODAY, at the time it was
	// finished (AllTasksView.tsx shows the effective time).
	done := domain.Task{ID: "late", Title: "Finished late", Assignee: []string{"m1"}, CreatedBy: "m1", Status: domain.StatusDone,
		Due: "2025-11-23 08:00:00.000Z", DoneAt: "2025-11-26 07:15:00.000Z"}
	m := go5(newS6(t, noon, 80, 24, nil, nil, setTask(done)), "A")
	labels, ids := groupsOf(m)
	var in []string
	for i, l := range labels {
		if l == "TODAY" {
			in = ids[i]
		}
		if l == "MON 24 NOV" || l == "SUN 23 NOV" {
			t.Errorf("a heading for the due day %q", l)
		}
	}
	if !contains(in, "late") {
		t.Fatalf("not under TODAY: %v", ids)
	}
	row := line(m, "Finished late")
	if !strings.Contains(row, "08:15   Finished late was 23 Nov 09:00") || !strings.Contains(row, "[x]") || strings.Contains(row, "d  [") {
		t.Errorf("done row (completion time 08:15, [x], was 23 Nov 09:00): %q", row)
	}
	if !reflect.DeepEqual(asWeb(m.today.AllTasks().Groups()), webGroups(m.tasks, "m1", "Europe/Amsterdam", noon)) {
		t.Error("differs from the web grouping")
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func TestAllTasksSharedTaskDoneForMeUsesMyCompletionTime(t *testing.T) {
	// Shared by Alex and Kimberly, due two days ago. Alex finished his part
	// today, Kimberly finished hers yesterday; the task is still open.
	shared := domain.Task{ID: "sh", Title: "Shared chore", Assignee: []string{"m1", "m2"}, CreatedBy: "m2", Status: domain.StatusOpen,
		Due: "2025-11-24 08:00:00.000Z", AllDay: false,
		CompletedBy: []domain.Completion{{Member: "m2", DoneAt: "2025-11-25 09:00:00.000Z"}, {Member: "m1", DoneAt: "2025-11-26 06:00:00.000Z"}}}
	m := go5(newS6(t, noon, 80, 24, nil, nil, setTask(shared)), "A")
	labels, ids := groupsOf(m)
	for i, l := range labels {
		if contains(ids[i], "sh") && l != "TODAY" {
			t.Errorf("grouped under %q, want TODAY (Alex's own completion)", l)
		}
	}
	if row := line(m, "Shared chore"); !strings.Contains(row, "07:00   Shared chore was 24 Nov 09:00") || !strings.Contains(row, "[x]") {
		t.Errorf("row %q", row)
	}
	// and from Kimberly's side it is under yesterday, her completion
	m2 := go5(m, "2", "A")
	l2, i2 := groupsOf(m2)
	for i, l := range l2 {
		if contains(i2[i], "sh") && l != "YESTERDAY" {
			t.Errorf("Kimberly's view: grouped under %q, want YESTERDAY", l)
		}
	}
	if !reflect.DeepEqual(asWeb(m2.today.AllTasks().Groups()), webGroups(m2.tasks, "m2", "Europe/Amsterdam", noon)) {
		t.Error("Kimberly's grouping differs from the web")
	}
}

func TestAllTasksNoDateGroupFirstAndTasksOnlyThere(t *testing.T) {
	only := func(d *Data) {
		d.Tasks = []domain.Task{
			{ID: "n1", Title: "Someday", Assignee: []string{"m1"}, CreatedBy: "m1", Status: domain.StatusOpen},
			{ID: "n2", Title: "Maybe", Assignee: []string{"m1"}, CreatedBy: "m2", Status: domain.StatusDone},
		}
	}
	m := go5(newS6(t, noon, 80, 24, nil, nil, only), "A")
	labels, ids := groupsOf(m)
	if !reflect.DeepEqual(labels, []string{"NO DATE"}) || !reflect.DeepEqual(ids, [][]string{{"n1", "n2"}}) {
		t.Fatalf("%q %v", labels, ids)
	}
	if cursorTitle(m) != "Someday" {
		t.Errorf("cursor on %q: with only a NO DATE group it starts on the first row", cursorTitle(m))
	}
	// nothing at all
	empty := go5(newS6(t, noon, 80, 24, nil, nil, func(d *Data) { d.Tasks = nil }), "A")
	if v := view(empty); !strings.Contains(v, "No tasks yet.") || !strings.Contains(v, "ALL · 0") {
		t.Errorf("empty:\n%s", v)
	}
	if go5(empty, "j", "k", "G", "g", "enter", "e", "space").screen != ScreenAllTasks {
		t.Error("keys on an empty list must do nothing")
	}
}

// A seeded random space around both DST changes: the TUI's grouping and
// the literal port of the web view agree on every group, label and order.
func TestAllTasksGroupingMatchesTheWebOnRandomData(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	nows := []time.Time{
		time.Date(2025, 10, 25, 22, 30, 0, 0, time.UTC), time.Date(2025, 10, 26, 23, 30, 0, 0, time.UTC),
		time.Date(2026, 3, 28, 23, 30, 0, 0, time.UTC), time.Date(2026, 3, 29, 22, 30, 0, 0, time.UTC),
		noon, time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC),
	}
	for _, now := range nows {
		for round := 0; round < 40; round++ {
			var tasks []domain.Task
			for i := 0; i < 25; i++ {
				at := func() string {
					d := now.Add(time.Duration(rng.Intn(24*60*10)-24*60*5) * time.Minute)
					return d.UTC().Format("2006-01-02 15:04:05.000Z")
				}
				tk := domain.Task{ID: fmt.Sprintf("r%d", i), Title: fmt.Sprintf("Task %d", i), Status: domain.StatusOpen,
					CreatedBy: []string{"m1", "m2"}[rng.Intn(2)]}
				switch rng.Intn(4) {
				case 0: // nobody
				case 1:
					tk.Assignee = []string{"m1"}
				case 2:
					tk.Assignee = []string{"m2"}
				default:
					tk.Assignee = []string{"m1", "m2"}
				}
				if rng.Intn(6) > 0 {
					tk.Due = at()
					tk.AllDay = rng.Intn(3) == 0
				}
				if rng.Intn(3) == 0 {
					tk.Status = domain.StatusDone
					tk.DoneAt = at()
				}
				if len(tk.Assignee) > 1 && rng.Intn(2) == 0 {
					tk.CompletedBy = []domain.Completion{{Member: "m1", DoneAt: at()}}
				}
				tasks = append(tasks, tk)
			}
			for _, who := range []string{"m1", "m2"} {
				got := asWeb(screens.GroupTasksFor(tasks, who, "Europe/Amsterdam", now))
				want := webGroups(tasks, who, "Europe/Amsterdam", now)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("now %v member %s:\n got %v\nwant %v", now, who, got, want)
				}
			}
		}
	}
}

// ---- cursor ----------------------------------------------------------------------

func TestAllTasksCursorStartsOnTheTodayGroup(t *testing.T) {
	m := allModel(t, 80, 24, nil)
	if got := cursorTitle(m); got != "Pack bags" {
		t.Errorf("cursor on %q, want the first task of TODAY", got)
	}
	if m.today.CursorID() != "s1" {
		t.Errorf("CursorID %q", m.today.CursorID())
	}
	if l := rowOnAll(m, "Pack bags"); !strings.Contains(l, "┃") {
		t.Errorf("cursor bar not on Pack bags: %q", l)
	}
}

func rowOnAll(m Model, sub string) string { return line(m, sub) }

func TestAllTasksCursorStartsAfterTodayWhenTodayIsEmpty(t *testing.T) {
	edit := func(d *Data) { // drop every task due today
		var keep []domain.Task
		for _, tk := range d.Tasks {
			if !strings.HasPrefix(tk.Due, "2025-11-26") {
				keep = append(keep, tk)
			}
		}
		d.Tasks = keep
	}
	m := go5(newS6(t, noon, 80, 24, nil, nil, edit), "A")
	if got := cursorTitle(m); got != "Book car service" {
		t.Errorf("cursor on %q, want the first task after today", got)
	}
	// with nothing upcoming either: the latest past day (like the web's last group)
	past := func(d *Data) {
		edit(d)
		var keep []domain.Task
		for _, tk := range d.Tasks {
			if !strings.HasPrefix(tk.Due, "2025-11-27") {
				keep = append(keep, tk)
			}
		}
		d.Tasks = keep
	}
	m = go5(newS6(t, noon, 80, 24, nil, nil, past), "A")
	if got := cursorTitle(m); got != "Take Out Trash" {
		t.Errorf("cursor on %q, want the latest past group (SUN 12 OCT)", got)
	}
}

func TestAllTasksCursorRestartsOnEachOpen(t *testing.T) {
	m := allModel(t, 80, 24, nil)
	m = go5(m, "G")
	if cursorTitle(m) != "Book car service" {
		t.Fatalf("G -> %q", cursorTitle(m))
	}
	m = go5(m, "A", "A") // out and in again
	if got := cursorTitle(m); got != "Pack bags" {
		t.Errorf("reopened on %q, want the start position", got)
	}
}

// ---- movement, headings, scrolling ----------------------------------------------

func TestAllTasksHeadingsAreNotCursorStops(t *testing.T) {
	m := allModel(t, 80, 24, nil)
	m = go5(m, "g")
	var seen []string
	for i := 0; i < 12; i++ {
		seen = append(seen, cursorTitle(m))
		m = go5(m, "j")
	}
	want := []string{"Call plumber", "Old inbox thing", "Fix light switch", "Take Out Paper Bin", "Take Out Trash",
		"Pack bags", "Fix bike tyre", "Standup", "Test", "Book car service", "Book car service", "Book car service"}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("j visited %q\nwant       %q", seen, want)
	}
	// and back up, clamped at the first task (not on a heading)
	for i := 0; i < 15; i++ {
		m = go5(m, "k")
	}
	if cursorTitle(m) != "Call plumber" {
		t.Errorf("k clamps on %q", cursorTitle(m))
	}
	if cursorTitle(go5(m, "G")) != "Book car service" {
		t.Error("G")
	}
	// the arrow keys work like j/k
	m = go5(m, "down", "down")
	if cursorTitle(m) != "Fix light switch" {
		t.Errorf("down down -> %q", cursorTitle(m))
	}
	m = go5(m, "up")
	if cursorTitle(m) != "Old inbox thing" {
		t.Errorf("up -> %q", cursorTitle(m))
	}
}

// manyTasks gives Alex 40 dated tasks, one a day, from 20 days ago on.
func manyTasks(d *Data) {
	d.Tasks = nil
	day := time.Date(2025, 11, 26, 0, 0, 0, 0, time.UTC)
	for i := -20; i < 20; i++ {
		d.Tasks = append(d.Tasks, domain.Task{ID: fmt.Sprintf("d%02d", i+20), Title: fmt.Sprintf("Day %+d", i), Assignee: []string{"m1"}, CreatedBy: "m1",
			Due: day.AddDate(0, 0, i).Format("2006-01-02 15:04:05.000Z"), AllDay: true, Status: domain.StatusOpen})
	}
}

func TestAllTasksScrollsToKeepTheCursorVisibleWithMoreHints(t *testing.T) {
	m := go5(newS6(t, noon, 60, 14, nil, nil, manyTasks), "A")
	v := view(m)
	if cursorTitle(m) != "Day +0" {
		t.Fatalf("starts on %q", cursorTitle(m))
	}
	if !moreAbove(v) || !moreBelow(v) {
		t.Errorf("both hints expected mid-list:\n%s", v)
	}
	hints := func(m Model) (up, down int) {
		for _, l := range strings.Split(view(m), "\n") {
			if i := strings.Index(l, "↑ "); i >= 0 {
				fmt.Sscanf(l[i:], "↑ %d more", &up)
			}
			if i := strings.Index(l, "↓ "); i >= 0 {
				fmt.Sscanf(l[i:], "↓ %d more", &down)
			}
		}
		return
	}
	up, down := hints(m)
	rows := shownRows(m)
	var tasksShown int
	for _, r := range rows {
		if strings.Contains(r, "Day ") {
			tasksShown++
		}
	}
	if up+tasksShown+down != 40 {
		t.Errorf("hints %d + shown %d + %d != 40 tasks:\n%s", up, tasksShown, down, v)
	}
	// G: the last task is visible and the bottom hint is gone
	m = go5(m, "G")
	if v := view(m); !strings.Contains(v, "Day +19") || moreBelow(v) || !moreAbove(v) {
		t.Errorf("after G:\n%s", v)
	}
	// g: back to the top, no top hint
	m = go5(m, "g")
	if v := view(m); !strings.Contains(v, "Day -20") || moreAbove(v) || !moreBelow(v) {
		t.Errorf("after g:\n%s", v)
	}
	// walking down never loses the cursor
	for i := 0; i < 45; i++ {
		m = go5(m, "j")
		if !strings.Contains(view(m), "┃") {
			t.Fatalf("cursor off screen after %d steps:\n%s", i+1, view(m))
		}
	}
	// a window never starts on a task whose heading is cut off above it
	for i := 0; i < 45; i++ {
		m = go5(m, "k")
		rows := shownRows(m)
		if len(rows) > 0 && strings.HasPrefix(rows[0], "Day") {
			t.Fatalf("first visible line is a task without its heading:\n%s", view(m))
		}
	}
}

// ---- A toggles ------------------------------------------------------------------

func TestATogglesBetweenTodayAndAllTasks(t *testing.T) {
	m := newS6(t, noon, 80, 24, nil, nil, nil)
	today := view(m)
	m = go5(m, "A")
	if m.screen != ScreenAllTasks || !strings.Contains(view(m), "MY TASKS") {
		t.Fatalf("A did not open All tasks (screen %v)", m.screen)
	}
	if len(m.history) != 0 {
		t.Errorf("All tasks is a mode, not a pushed screen: history %v", m.history)
	}
	m = go5(m, "A")
	if m.screen != ScreenToday || view(m) != today {
		t.Errorf("A again did not give Today back:\n%s", view(m))
	}
	// from a drawer too
	m = go5(newS6(t, evening, 80, 24, nil, nil, nil), "w", "A")
	if m.screen != ScreenAllTasks {
		t.Error("A inside a drawer")
	}
	m = go5(m, "A")
	if m.screen != ScreenToday || m.today.Focus() != screens.FocusList {
		t.Errorf("back on Today: focus %v", m.today.Focus())
	}
}

func TestAOnTheInboxTabDoesNothing(t *testing.T) {
	m := go5(newS6(t, noon, 80, 24, nil, nil, nil), "3")
	before := view(m)
	m = go5(m, "A")
	if m.screen != ScreenToday || view(m) != before {
		t.Errorf("A on the inbox tab changed something:\n%s", view(m))
	}
	if strings.Contains(strings.Split(before, "\n")[0], "ALL TASKS") || strings.Contains(lastLine(m), "A all") {
		t.Errorf("the inbox advertises All tasks: %q / %q", strings.Split(before, "\n")[0], lastLine(m))
	}
}

func TestPersonKeysFromAllTasksGoToThatPersonsDay(t *testing.T) {
	// The web's tabs link to /day/:id, so switching person leaves All tasks.
	m := allModel(t, 80, 24, nil)
	m = go5(m, "2")
	if m.screen != ScreenToday || m.viewing != "m2" || !strings.Contains(view(m), "KIMBERLY'S DAY") {
		t.Fatalf("2 from All tasks: screen %v viewing %q\n%s", m.screen, m.viewing, view(m))
	}
	m = go5(m, "A")
	if v := view(m); !strings.Contains(v, "KIMBERLY'S TASKS") || !strings.Contains(v, "Fix bike tyre") {
		t.Errorf("Kimberly's All tasks:\n%s", v)
	}
	if got := cursorTitle(m); got != "Fix bike tyre" {
		t.Errorf("cursor %q", got)
	}
	m = go5(m, "1") // own tab again: still the day
	if m.screen != ScreenToday || m.viewing != "m1" {
		t.Errorf("1 from All tasks (own tab): %v %q", m.screen, m.viewing)
	}
	m = go5(allModel(t, 80, 24, nil), "3") // the inbox
	if m.screen != ScreenToday || m.viewing != "" || !strings.Contains(view(m), "UNCLAIMED") {
		t.Errorf("3 from All tasks:\n%s", view(m))
	}
}

// ---- enter, e, space, c -------------------------------------------------------------

func TestAllTasksEnterOpensTheTaskAndEscComesBack(t *testing.T) {
	m := allModel(t, 80, 24, nil)
	m = go5(m, "g", "j", "j") // Fix light switch
	if cursorTitle(m) != "Fix light switch" {
		t.Fatal(cursorTitle(m))
	}
	m = go5(m, "enter")
	if m.screen != ScreenTask || m.taskID != "a1" || !strings.Contains(view(m), "MY DAY / TASK") {
		t.Fatalf("enter: screen %v task %q\n%s", m.screen, m.taskID, view(m))
	}
	m = go5(m, "esc")
	if m.screen != ScreenAllTasks || cursorTitle(m) != "Fix light switch" || !strings.Contains(view(m), "MY TASKS") {
		t.Errorf("esc: screen %v cursor %q", m.screen, cursorTitle(m))
	}
	// e: edit, esc cancels back to All tasks
	m = go5(m, "e")
	if m.screen != ScreenEdit || m.taskID != "a1" {
		t.Fatalf("e: screen %v", m.screen)
	}
	m = go5(m, "esc")
	if m.screen != ScreenAllTasks || cursorTitle(m) != "Fix light switch" {
		t.Errorf("after edit: screen %v cursor %q", m.screen, cursorTitle(m))
	}
}

func TestAllTasksSpaceTogglesLikeToday(t *testing.T) {
	fw := &fakeWriter{}
	m := allModel(t, 80, 24, fw)
	m = go5(m, "g", "j", "j") // Fix light switch (62d late)
	m, cmd := tap(m, "space")
	if got := taskByID(m, "a1"); got.Status != domain.StatusDone {
		t.Fatalf("not optimistic: %+v", got)
	}
	m = settle(m, cmd)
	if c := lastCall(t, fw); c.id != "a1" || c.patch["status"] != "done" {
		t.Errorf("call %+v", c)
	}
	// a done task is grouped by the day it was finished: it moved to TODAY,
	// and the cursor followed it
	labels, ids := groupsOf(m)
	for i, l := range labels {
		if contains(ids[i], "a1") && l != "TODAY" {
			t.Errorf("done task under %q", l)
		}
	}
	if m.today.CursorID() != "a1" {
		t.Errorf("cursor left the toggled task: %q", m.today.CursorID())
	}
	// ticked today, due 25 Sep (all-day): the column shows when it was ticked,
	// the struck title carries when it was due
	if row := line(m, "Fix light switch"); !strings.Contains(row, "[x]") || !strings.Contains(row, "Fix light switch was 25 Sep") || strings.Contains(row, "62d") {
		t.Errorf("row %q", row)
	}
	// and again to undo
	m = go5(m, "space")
	if taskByID(m, "a1").Status != domain.StatusOpen {
		t.Error("second space did not undo")
	}
}

func TestAllTasksSpaceOnSharedTaskTogglesOnlyMyPart(t *testing.T) {
	fw := &fakeWriter{}
	m := allModel(t, 80, 24, fw)
	m = cursorToAll(t, m, "Pack bags")
	m = go5(m, "space")
	tk := taskByID(m, "s1")
	got := completionMembers(tk.CompletedBy)
	sort.Strings(got)
	if !reflect.DeepEqual(got, []string{"m1", "m2"}) {
		t.Errorf("completed_by %v: Alex's part added, Kimberly's kept", got)
	}
	if line(m, "Pack bags") == "" || !strings.Contains(line(m, "Pack bags"), "[x]") {
		t.Errorf("row %q", line(m, "Pack bags"))
	}
}

func cursorToAll(t *testing.T, m Model, title string) Model {
	t.Helper()
	m = go5(m, "g")
	for i := 0; i < 40 && cursorTitle(m) != title; i++ {
		m = go5(m, "j")
	}
	if cursorTitle(m) != title {
		t.Fatalf("cursor never reached %q", title)
	}
	return m
}

func TestAllTasksSpaceOnObserverRowDoesNothing(t *testing.T) {
	fw := &fakeWriter{}
	m := allModel(t, 80, 24, fw)
	for _, title := range []string{"Fix bike tyre", "Call plumber"} { // Kimberly's, and an unclaimed one Alex made
		m = cursorToAll(t, m, title)
		m = go5(m, "space")
		if fw.n() != 0 {
			t.Fatalf("space on %q wrote %v", title, fw.calls)
		}
	}
	// but enter and e still work on them
	m = go5(m, "enter")
	if m.screen != ScreenTask || m.taskID != "i2" {
		t.Errorf("enter on an observer row: %v %q", m.screen, m.taskID)
	}
}

func TestAllTasksCDoesNothing(t *testing.T) {
	fw := &fakeWriter{}
	m := allModel(t, 80, 24, fw)
	m = cursorToAll(t, m, "Call plumber") // an unclaimed task: claimable on the inbox tab
	before := view(m)
	m = go5(m, "c")
	if fw.n() != 0 || view(m) != before {
		t.Errorf("c wrote or changed the view: %v", fw.calls)
	}
	if strings.Contains(lastLine(m), "claim") {
		t.Errorf("footer advertises claim: %q", lastLine(m))
	}
}

func TestAllTasksQuickAddOpensOverTheListAndEscKeepsTheMode(t *testing.T) {
	m := allModel(t, 80, 24, &fakeWriter{})
	m = go5(m, "a")
	if !m.quickAddOpen || !strings.Contains(view(m), "QUICK ADD") {
		t.Fatal("a did not open the panel over All tasks")
	}
	for _, l := range strings.Split(view(m), "\n") {
		if len([]rune(l)) > 80 {
			t.Fatalf("overflow: %q", l)
		}
	}
	m = go5(m, "esc")
	if m.quickAddOpen || m.screen != ScreenAllTasks {
		t.Errorf("esc: open=%v screen=%v", m.quickAddOpen, m.screen)
	}
}

// ---- the / filter ------------------------------------------------------------------------

func TestAllTasksFilterTypingIsLiveAndCaseInsensitive(t *testing.T) {
	m := allModel(t, 80, 24, nil)
	m = go5(m, "/")
	if !m.today.Typing() {
		t.Fatal("/ did not start typing")
	}
	if !strings.Contains(lastLine(m), "enter keep") || !strings.Contains(lastLine(m), "esc clear") {
		t.Errorf("filter footer %q", lastLine(m))
	}
	m = typ(m, "TAKE")
	rows := shownRows(m)
	got := strings.Join(rows, "|")
	for _, want := range []string{"THU 9 OCT", "Take Out Paper Bin", "SUN 12 OCT", "Take Out Trash"} {
		if !strings.Contains(got, want) {
			t.Errorf("rows %q lack %q", got, want)
		}
	}
	for _, bad := range []string{"Standup", "TODAY", "NO DATE", "Fix light"} {
		if strings.Contains(got, bad) {
			t.Errorf("rows %q still show %q", got, bad)
		}
	}
	if v := view(m); !strings.Contains(v, "ALL · 2/10") || !strings.Contains(v, "/ TAKE") {
		t.Errorf("label / filter line:\n%s", v)
	}
	if cursorTitle(m) != "Take Out Paper Bin" {
		t.Errorf("cursor %q: the first match", cursorTitle(m))
	}
}

func TestAllTasksFilterBackspaceAndSubstring(t *testing.T) {
	m := go5(allModel(t, 80, 24, nil), "/")
	m = typ(m, "ke") // the middle of Take Out Paper Bin, Take Out Trash and Fix bike tyre
	var got []string
	for _, tk := range m.today.AllTasks().Tasks() {
		got = append(got, tk.Title)
	}
	if want := []string{"Take Out Paper Bin", "Take Out Trash", "Fix bike tyre"}; !reflect.DeepEqual(got, want) {
		t.Errorf("'ke' matches %q, want %q", got, want)
	}
	m = go5(m, "backspace", "backspace")
	if q := m.today.AllTasks().Query(); q != "" {
		t.Errorf("query %q after two backspaces", q)
	}
	if n := len(m.today.AllTasks().Tasks()); n != 10 {
		t.Errorf("an empty query shows %d tasks, want all 10", n)
	}
	m = typ(m, "ack") // Pack bags
	if got := m.today.AllTasks().Tasks(); len(got) != 1 || got[0].ID != "s1" {
		t.Errorf("'ack' matches %v", got)
	}
}

func TestAllTasksFilterOwnsEveryKeyWhileTyping(t *testing.T) {
	fw := &fakeWriter{}
	m := go5(allModel(t, 80, 24, fw), "/")
	// none of these may act as a command while typing
	for _, k := range []string{"q", "A", "u", "?", "1", "2", "3", "a", "c", "e", "j", "k", "g", "G", "w", "t", "d", "y", "n", " "} {
		before := m
		next, cmd := m.Update(keyMsg(strings.ReplaceAll(k, " ", "space")))
		if cmd != nil {
			if msg := cmd(); msg != nil {
				if _, quit := msg.(tea.QuitMsg); quit {
					t.Fatalf("%q quit the program while typing", k)
				}
			}
		}
		m = next.(Model)
		if m.screen != ScreenAllTasks || m.quickAddOpen || m.viewing != "m1" || fw.n() != 0 || !m.today.Typing() {
			t.Fatalf("%q leaked: screen %v qa=%v viewing %q typing=%v", k, m.screen, m.quickAddOpen, m.viewing, m.today.Typing())
		}
		_ = before
	}
	if got := m.today.AllTasks().Query(); got != "qAu?123acejkgGwtdyn " {
		t.Errorf("typed text %q: every key must have been text", got)
	}
	if n := len(m.today.AllTasks().Tasks()); n != 0 {
		t.Errorf("that text matches %d tasks", n)
	}
	// ctrl+c still quits
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd == nil {
		t.Error("ctrl+c must quit while typing")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("ctrl+c did not quit")
	}
}

func TestAllTasksFilterEmptyResult(t *testing.T) {
	m := go5(allModel(t, 80, 24, nil), "/")
	m = typ(m, "zzzz")
	v := view(m)
	if !strings.Contains(v, "No tasks match.") || !strings.Contains(v, "ALL · 0/10") || !strings.Contains(v, "/ zzzz") {
		t.Errorf("empty result:\n%s", v)
	}
	if len(strings.Split(v, "\n")) != 24 {
		t.Error("height")
	}
	if go5(m, "enter", "space", "e", "j", "G").screen != ScreenAllTasks {
		t.Error("keys with nothing to act on")
	}
	// enter keeps it (not typing), esc clears
	m = go5(m, "enter")
	if m.today.Typing() || m.today.AllTasks().Query() != "zzzz" || !strings.Contains(lastLine(m), "esc clear filter") {
		t.Errorf("enter: typing=%v query=%q footer %q", m.today.Typing(), m.today.AllTasks().Query(), lastLine(m))
	}
	m = go5(m, "esc")
	if m.today.AllTasks().Query() != "" || len(m.today.AllTasks().Tasks()) != 10 || strings.Contains(view(m), "/ zzzz") {
		t.Error("esc did not clear the applied filter")
	}
	if m.screen != ScreenAllTasks {
		t.Error("esc left All tasks")
	}
}

func TestAllTasksFilterEscClearsWhileTypingAndKeepsPosition(t *testing.T) {
	m := cursorToAll(t, allModel(t, 80, 24, nil), "Standup")
	m = go5(m, "/")
	m = typ(m, "t")
	m = go5(m, "esc")
	if m.today.Typing() || m.today.AllTasks().Query() != "" || len(m.today.AllTasks().Tasks()) != 10 {
		t.Fatalf("esc while typing: typing=%v query=%q", m.today.Typing(), m.today.AllTasks().Query())
	}
	if cursorTitle(m) != "Standup" {
		t.Errorf("cursor %q, want it kept on Standup", cursorTitle(m))
	}
	// esc with nothing to clear does nothing at all
	before := view(m)
	if m = go5(m, "esc"); view(m) != before || m.screen != ScreenAllTasks {
		t.Error("esc with no filter changed the screen")
	}
}

func TestAllTasksFilterAppliedThenNormalKeysWork(t *testing.T) {
	fw := &fakeWriter{}
	m := go5(allModel(t, 80, 24, fw), "/")
	m = typ(m, "o") // Fix bike tyre? no: titles containing "o": plenty
	m = go5(m, "enter")
	if m.today.Typing() {
		t.Fatal("enter should stop typing")
	}
	n := len(m.today.AllTasks().Tasks())
	if n == 0 || n == 10 {
		t.Fatalf("%d matches", n)
	}
	// j/k, enter, e, space act on the filtered list
	m = go5(m, "g")
	first := cursorTitle(m)
	m = go5(m, "j")
	if cursorTitle(m) == first {
		t.Error("j did not move")
	}
	m = go5(m, "enter")
	if m.screen != ScreenTask {
		t.Fatalf("enter: %v", m.screen)
	}
	m = go5(m, "esc")
	if m.screen != ScreenAllTasks || m.today.AllTasks().Query() != "o" {
		t.Errorf("back from the task: %v, filter %q (it must survive)", m.screen, m.today.AllTasks().Query())
	}
	// / again edits the existing text
	m = go5(m, "/")
	m = typ(m, "x")
	if m.today.AllTasks().Query() != "ox" {
		t.Errorf("/ again: %q", m.today.AllTasks().Query())
	}
	// q after enter quits (not typing any more)
	m = go5(m, "enter")
	if _, cmd := m.Update(keyMsg("q")); cmd == nil {
		t.Error("q should quit from an applied filter")
	}
	// A leaves; coming back finds no filter and the start position
	m = go5(m, "A", "A")
	if m.today.AllTasks().Query() != "" || cursorTitle(m) != "Pack bags" {
		t.Errorf("reopened with query %q, cursor %q", m.today.AllTasks().Query(), cursorTitle(m))
	}
}

func TestAllTasksFilterArrowsMoveWhileTyping(t *testing.T) {
	m := go5(allModel(t, 80, 24, nil), "/")
	m = typ(m, "a") // many matches
	first := cursorTitle(m)
	m = go5(m, "down")
	if !m.today.Typing() || cursorTitle(m) == first {
		t.Errorf("down while typing: typing=%v cursor %q (was %q)", m.today.Typing(), cursorTitle(m), first)
	}
	if got := m.today.AllTasks().Query(); got != "a" {
		t.Errorf("an arrow key changed the text: %q", got)
	}
}

func TestAllTasksFilterKeepsCursorOnItsTaskWhenStillMatching(t *testing.T) {
	m := cursorToAll(t, allModel(t, 80, 24, nil), "Test")
	m = go5(m, "/")
	m = typ(m, "te") // matches Test, Standup? no. Test (and others with "te")
	if cursorTitle(m) != "Test" {
		t.Errorf("cursor %q, want it to stay on Test", cursorTitle(m))
	}
}

// ---- the chrome around it ----------------------------------------------------------------

func TestAllTasksFooterMatchesTheWireframe(t *testing.T) {
	m := allModel(t, 120, 24, nil)
	foot := lastLine(m)
	for _, want := range []string{"j/k move", "space done", "enter open", "e edit", "g/G top/bottom", "/ filter", "A today", "q quit"} {
		if !strings.Contains(foot, want) {
			t.Errorf("footer %q lacks %q", foot, want)
		}
	}
	if strings.Contains(foot, "claim") || strings.Contains(foot, "drawers") {
		t.Errorf("footer shows keys that do not apply: %q", foot)
	}
	// narrow: q and j/k survive
	for _, w := range []int{20, 30, 40, 60} {
		l := lastLine(allModel(t, w, 24, nil))
		if !strings.Contains(l, "q quit") || !strings.Contains(l, "j/k") || lipgloss.Width(l) > w {
			t.Errorf("%d cols footer %q", w, l)
		}
	}
}

func TestHeaderHintsAndBadgeDropOrder(t *testing.T) {
	newer := func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "tm1" || d.Tasks[i].ID == "i1" {
				d.Tasks[i].CreatedBy = "m2"
				d.Tasks[i].Created = "2025-11-26 08:00:00.000Z"
			}
		}
	}
	head := func(w int) string {
		return strings.Split(view(newS6(t, noon, w, 24, nil, nil, newer)), "\n")[0]
	}
	if h := head(80); !strings.Contains(h, "● 2 NEW u") || !strings.Contains(h, "[A] ALL TASKS →") || !strings.Contains(h, "WED 26 NOV") {
		t.Errorf("80: %q", h)
	}
	// narrowing: the badge goes first, then the A hint, then the title is cut
	h := head(46)
	if strings.Contains(h, "NEW") || !strings.Contains(h, "[A] ALL TASKS →") || !strings.Contains(h, "WED 26 NOV") {
		t.Errorf("46: %q", h)
	}
	h = head(32)
	if strings.Contains(h, "NEW") || strings.Contains(h, "[A]") || !strings.Contains(h, "MY DAY") || !strings.Contains(h, "WED 26 NOV") {
		t.Errorf("32: %q", h)
	}
	for _, w := range []int{20, 24, 28, 40, 55, 70} {
		if n := lipgloss.Width(head(w)); n > w {
			t.Errorf("%d: header %d wide", w, n)
		}
	}
	// the badge shows on All tasks and the inbox too, and not when there is nothing new
	m := go5(newS6(t, noon, 80, 24, nil, nil, newer), "A")
	if h := strings.Split(view(m), "\n")[0]; !strings.Contains(h, "● 2 NEW u") || !strings.Contains(h, "MY TASKS") || !strings.Contains(h, "← TODAY") {
		t.Errorf("all tasks header %q", h)
	}
	m = go5(newS6(t, noon, 80, 24, nil, nil, newer), "3")
	if h := strings.Split(view(m), "\n")[0]; !strings.Contains(h, "● 2 NEW u") || strings.Contains(h, "ALL TASKS") {
		t.Errorf("inbox header %q", h)
	}
	if h := strings.Split(view(newS6(t, noon, 80, 24, nil, nil, nil)), "\n")[0]; strings.Contains(h, "NEW") {
		t.Errorf("badge with nothing new: %q", h)
	}
}

// The ANSI of the badge is accent + bold.
func TestNewBadgeIsAccent(t *testing.T) {
	newer := func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "i1" {
				d.Tasks[i].Created = "2025-11-26 08:00:00.000Z"
			}
		}
	}
	m := newS6(t, noon, 80, 24, nil, nil, newer)
	if !strings.Contains(m.View(), style.Dark().Accented.Render("● 1 NEW")) {
		t.Error("badge is not accent")
	}
}

func TestAllTasksCursorSurvivesReloadsAndDeletes(t *testing.T) {
	m := cursorToAll(t, allModel(t, 80, 24, nil), "Standup")
	d := fixture()
	next, _ := m.Update(tasksLoadedMsg(d))
	m = next.(Model)
	if cursorTitle(m) != "Standup" {
		t.Errorf("a reload moved the cursor to %q", cursorTitle(m))
	}
	// the task under the cursor disappears: the cursor stays in range
	d.Tasks = withoutTask(d.Tasks, "t0")
	next, _ = m.Update(tasksLoadedMsg(d))
	m = next.(Model)
	if got := cursorTitle(m); got == "" {
		t.Errorf("no cursor after the task went: %d rows", len(m.today.AllTasks().Tasks()))
	}
	if !strings.Contains(view(m), "┃") || len(strings.Split(view(m), "\n")) != 24 {
		t.Errorf("view after the delete:\n%s", view(m))
	}
	// everything gone
	d.Tasks = nil
	next, _ = m.Update(tasksLoadedMsg(d))
	m = next.(Model)
	if !strings.Contains(view(m), "No tasks yet.") {
		t.Errorf("empty:\n%s", view(m))
	}
}

func TestAllTasksQuickAddedTaskGetsTheCursor(t *testing.T) {
	fw := &fakeWriter{}
	m := allModel(t, 80, 24, fw)
	m = go5(m, "a")
	m = typ(m, "Zebra care")
	m = go5(m, "enter")
	if m.quickAddOpen || m.screen != ScreenAllTasks {
		t.Fatalf("after enter: open=%v screen=%v", m.quickAddOpen, m.screen)
	}
	if got := cursorTitle(m); got != "Zebra care" {
		t.Errorf("cursor on %q, want the task just added (it has no date, so it is in NO DATE)", got)
	}
	if !strings.Contains(view(m), "Zebra care") {
		t.Errorf("not drawn:\n%s", view(m))
	}
}

// boxLines returns the lines of the ALL box: the top border, the body, and
// the bottom border.
func boxLines(m Model) (top string, body []string) {
	in := false
	for _, l := range strings.Split(view(m), "\n") {
		switch {
		case strings.HasPrefix(l, "┌─ ") && !in && top == "":
			in, top = true, l
		case strings.HasPrefix(l, "└") && in:
			return top, body
		case in:
			body = append(body, strings.Trim(strings.TrimSuffix(strings.TrimPrefix(l, "│"), "│"), " "))
		}
	}
	return top, body
}

// With a filter active (typing or applied), at every height: whenever a task
// matches, the cursor row is drawn, and every task drawn has its group named
// either by a heading line above it in the box or, in a one-line list, in the
// box title.
func TestAllTasksFilterAlwaysShowsCursorAndGroup(t *testing.T) {
	headings := map[string]bool{"NO DATE": true, "TODAY": true, "TOMORROW": true, "YESTERDAY": true}
	step := 1
	if testing.Short() {
		step = 3 // 6, 9, 12, ... and 30 below
	}
	for _, w := range []int{20, 40, 80} {
		for h := 6; h <= 30; h += step {
			if testing.Short() && h+step > 30 {
				h = 30
			}
			for _, q := range []string{"e", "a", "t", "o", "ay"} {
				for _, apply := range []bool{false, true} {
					for _, many := range []bool{false, true} {
						edit := func(d *Data) {}
						if many {
							edit = manyTasks
						}
						m := newS6(t, noon, w, h, &fakeWriter{}, nil, edit)
						m = typeSeq(go5(m, "A"), []string{"/", "~" + q})
						if apply {
							m = go5(m, "enter")
						}
						name := fmt.Sprintf("%dx%d q=%q applied=%v many=%v", w, h, q, apply, many)
						rows := m.today.AllTasks().Tasks()
						if len(rows) == 0 {
							continue
						}
						top, body := boxLines(m)
						if top == "" {
							continue // too short for any list at all (Today's layout drops it first)
						}
						cursor := rows[m.today.AllTasks().Cursor()]
						hasCursor := false
						var lastHeading string
						for _, l := range strings.Split(view(m), "\n") {
							if strings.Contains(l, "┃") && strings.Contains(l, cursor.Title[:min(len(cursor.Title), 8)]) {
								hasCursor = true
							}
						}
						// the cursor row must be drawn with its title (cut to the width at 20)
						if !hasCursor {
							// at width 20 a long title is cut: look for the bar alone
							hasCursor = strings.Contains(strings.Join(body, "\n"), "┃")
							for _, l := range strings.Split(view(m), "\n") {
								if strings.Contains(l, "│┃") {
									hasCursor = true
								}
							}
						}
						if !hasCursor {
							t.Fatalf("%s: no cursor row drawn:\n%s", name, view(m))
						}
						groupLabels := map[string]bool{}
						for _, g := range m.today.AllTasks().Groups() {
							groupLabels[g.Label] = true
						}
						sawTask := false
						for _, l := range body {
							if groupLabels[l] || headings[l] {
								lastHeading = l
								continue
							}
							if l == "" || strings.HasPrefix(l, "/ ") || strings.Contains(l, "No tasks") {
								continue
							}
							sawTask = true
							if lastHeading == "" {
								// no heading above it in the box: the title must name the group
								named := false
								for lb := range groupLabels {
									if strings.Contains(top, lb) {
										named = true
									}
								}
								if !named {
									t.Fatalf("%s: task %q drawn with no group visible:\n%s", name, l, view(m))
								}
							}
						}
						if !sawTask {
							t.Fatalf("%s: tasks match but none is drawn:\n%s", name, view(m))
						}
					}
				}
			}
		}
	}
}

// The repro of the review: 80x10 and 80x11, A, /, e, Enter.
func TestAllTasksFilterOnShortTerminalsKeepsTheCursorTask(t *testing.T) {
	for _, h := range []int{9, 10, 11} {
		m := typeSeq(newS6(t, noon, 80, h, &fakeWriter{}, nil, nil), []string{"A", "/", "~e", "enter"})
		cur := m.today.AllTasks().Tasks()[m.today.AllTasks().Cursor()].Title
		if !strings.Contains(view(m), cur) {
			t.Errorf("80x%d: the cursor task %q is not drawn:\n%s", h, cur, view(m))
		}
		m = go5(m, "enter")
		if m.screen != ScreenTask || !strings.Contains(view(m), cur) && m.taskID == "" {
			t.Errorf("80x%d: enter opened %v %q", h, m.screen, m.taskID)
		}
	}
}

func TestAllFooterFollowsTheWireframeAtItsWidth(t *testing.T) {
	const want = "j/k move  space done  enter open  e edit  g/G top/bottom  / filter  A today  q quit"
	if got := strings.TrimRight(lastLine(allModel(t, 83, 24, nil)), " "); got != want {
		t.Errorf("at 83 columns (the wireframe line is 83 cells wide):\n got %q\nwant %q", got, want)
	}
	// at 80 it cannot fit; person, help and add go first, then g/G, then e
	got := strings.TrimRight(lastLine(allModel(t, 80, 24, nil)), " ")
	if got != "j/k move  space done  enter open  e edit  / filter  A today  q quit" {
		t.Errorf("at 80 columns: %q", got)
	}
	for _, s := range []string{"1-3", "? help"} {
		if strings.Contains(got, s) {
			t.Errorf("%q kept at 80 columns", s)
		}
	}
}

func TestAllTasksFilterIsClearedByLeavingWithA(t *testing.T) {
	m := typeSeq(allModel(t, 80, 24, nil), []string{"/", "~take", "enter"})
	if m.today.AllTasks().Query() != "take" {
		t.Fatal("setup")
	}
	m = go5(m, "A", "A")
	if m.today.AllTasks().Query() != "" || len(m.today.AllTasks().Tasks()) != 10 {
		t.Errorf("the filter survived A, A: %q", m.today.AllTasks().Query())
	}
	// and a person switch
	m = typeSeq(go5(m, "/"), []string{"~take", "enter"})
	m = go5(m, "2", "1", "A")
	if m.today.AllTasks().Query() != "" {
		t.Errorf("the filter survived a person switch: %q", m.today.AllTasks().Query())
	}
}

// 3000 tasks: scrolling and drawing only touch the visible window. The time
// is reported, not asserted.
func TestAllTasksViewTimeWith3000Tasks(t *testing.T) {
	big := func(d *Data) {
		d.Tasks = nil
		day := time.Date(2025, 11, 26, 0, 0, 0, 0, time.UTC)
		for i := 0; i < 3000; i++ {
			d.Tasks = append(d.Tasks, domain.Task{ID: fmt.Sprintf("b%04d", i), Title: fmt.Sprintf("Task %d", i), Assignee: []string{"m1"},
				CreatedBy: "m1", Due: day.AddDate(0, 0, i/6-250).Add(time.Duration(i%6) * time.Hour).Format("2006-01-02 15:04:05.000Z"), Status: domain.StatusOpen})
		}
	}
	m := go5(newS6(t, noon, 100, 40, &fakeWriter{}, nil, big), "A")
	if n := len(m.today.AllTasks().Tasks()); n != 3000 {
		t.Fatalf("%d tasks", n)
	}
	start := time.Now()
	const reps = 50
	for i := 0; i < reps; i++ {
		_ = m.View()
	}
	t.Logf("View with 3000 tasks: %v each", time.Since(start)/reps)
	start = time.Now()
	for i := 0; i < 20; i++ {
		m = go5(m, "j")
	}
	t.Logf("key + sync + View with 3000 tasks: %v each", time.Since(start)/20)
}
