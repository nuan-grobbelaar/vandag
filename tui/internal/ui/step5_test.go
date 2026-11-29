package ui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/screens"
)

// DeleteTask is the server side of delete: it records the id and, unless
// delErr is set, forgets the task.
func (f *fakeWriter) DeleteTask(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, id)
	if f.delErr != nil {
		return f.delErr
	}
	for i, t := range f.tasks {
		if t.ID == id {
			f.tasks = append(f.tasks[:i:i], f.tasks[i+1:]...)
			break
		}
	}
	return nil
}

// ---- helpers --------------------------------------------------------------

// Notes used by the goldens: the wireframe's.
const lightSwitchNotes = "Upstairs landing — the **left** one flickers, the right is fine.\n\n- breaker is `#7`\n- spare switch in the hall cupboard"

// withNotes gives Fix light switch (a1) notes and a creation date, like the
// Task wireframe.
func withNotes(d *Data) {
	for i := range d.Tasks {
		if d.Tasks[i].ID == "a1" {
			d.Tasks[i].Notes = lightSwitchNotes
			d.Tasks[i].Created = "2025-09-20 08:00:00.000Z"
			d.Tasks[i].CreatedBy = "m2"
		}
	}
}

// setTask upserts a task in the fixture.
func setTask(t domain.Task) func(*Data) {
	return func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == t.ID {
				d.Tasks[i] = t
				return
			}
		}
		d.Tasks = append(d.Tasks, t)
	}
}

func all(fs ...func(*Data)) func(*Data) {
	return func(d *Data) {
		for _, f := range fs {
			f(d)
		}
	}
}

// k5 is qk plus ctrl+e.
func k5(k string) tea.KeyMsg {
	if k == "ctrl+e" {
		return tea.KeyMsg{Type: tea.KeyCtrlE}
	}
	return qk(k)
}

// do presses keys without running commands (the last command is returned).
func do(m Model, ks ...string) (Model, tea.Cmd) {
	var cmd tea.Cmd
	for _, k := range ks {
		next, c := m.Update(k5(k))
		m, cmd = next.(Model), c
	}
	return m, cmd
}

// go5 presses keys, running each write command to completion.
func go5(m Model, ks ...string) Model {
	for _, k := range ks {
		var cmd tea.Cmd
		m, cmd = do(m, k)
		m = settle(m, cmd)
	}
	return m
}

func newW5(t *testing.T, w, h int, fw *fakeWriter, edit func(*Data)) Model {
	t.Helper()
	return newWModel(t, noon, w, h, fw, edit)
}

// cursorTo moves the cursor to the task with id: to the top (g), then down (j).
func cursorTo(t *testing.T, m Model, id string) Model {
	t.Helper()
	m = go5(m, "g")
	for i := 0; i < 30 && m.today.CursorID() != id; i++ {
		m = go5(m, "j")
	}
	if m.today.CursorID() != id {
		t.Fatalf("cursor never reached %s (on %q)", id, m.today.CursorID())
	}
	return m
}

func openTaskScreen(t *testing.T, m Model, id string) Model {
	t.Helper()
	m = cursorTo(t, m, id)
	m = go5(m, "enter")
	if m.screen != ScreenTask || m.taskID != id {
		t.Fatalf("enter did not open %s: screen %v task %q\n%s", id, m.screen, m.taskID, view(m))
	}
	return m
}

// taskIn is the model's copy of a task.
func taskIn(m Model, id string) (domain.Task, bool) { return m.taskByID(id) }

func countIn(m Model, id string) int {
	n := 0
	for _, t := range m.tasks {
		if t.ID == id {
			n++
		}
	}
	return n
}

func hasLine(v, sub string) bool {
	for _, l := range strings.Split(v, "\n") {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

func lastCall(t *testing.T, fw *fakeWriter) writeCall {
	t.Helper()
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if len(fw.calls) == 0 {
		t.Fatal("no UpdateTask call was made")
	}
	return fw.calls[len(fw.calls)-1]
}

func frameOK(t *testing.T, label, v string, w, h int) {
	t.Helper()
	ls := strings.Split(v, "\n")
	if len(ls) != h {
		t.Errorf("%s: %d lines, want %d:\n%s", label, len(ls), h, v)
		return
	}
	for i, l := range ls {
		if lw := lipgloss.Width(l); lw > w {
			t.Errorf("%s: line %d is %d wide, max %d: %q", label, i+1, lw, w, l)
		}
	}
}

// ---- opening a task ----------------------------------------------------------

func TestEnterOpensFromAListRowAndEscReturnsToTheSameCursor(t *testing.T) {
	m := newW5(t, 80, 24, &fakeWriter{}, nil)
	m, _ = do(m, "j", "j") // third row: Take Out Paper Bin? no: Standup, Fix light switch, ...
	id, cur := m.today.CursorID(), m.today.Cursor()
	m, _ = do(m, "enter")
	if m.screen != ScreenTask || m.taskID != id {
		t.Fatalf("screen %v task %q, want Task %q", m.screen, m.taskID, id)
	}
	v := view(m)
	if !strings.HasPrefix(v, "MY DAY / TASK") || !strings.Contains(strings.Split(v, "\n")[0], "[esc] ← BACK") {
		t.Errorf("header is not the breadcrumb:\n%s", v)
	}
	if strings.Contains(v, "QUICK ADD") || strings.Contains(v, "1 ALEX") {
		t.Errorf("tabs / quick-add bar still shown:\n%s", v)
	}
	m, _ = do(m, "esc")
	if m.screen != ScreenToday || m.today.Cursor() != cur || m.today.CursorID() != id {
		t.Errorf("after esc: screen %v cursor %d (%q), want Today %d (%q)", m.screen, m.today.Cursor(), m.today.CursorID(), cur, id)
	}
	if len(m.history) != 0 {
		t.Errorf("history not popped: %v", m.history)
	}
}

func TestEnterOpensTheNextUpRow(t *testing.T) {
	m := cursorTo(t, newW5(t, 80, 24, &fakeWriter{}, nil), "t1") // the next-up task
	m, _ = do(m, "enter")
	if m.screen != ScreenTask || m.taskID != "t1" || !strings.Contains(view(m), "Test") {
		t.Fatalf("enter did not open t1: %v %q", m.screen, m.taskID)
	}
	m, _ = do(m, "esc")
	if m.today.Rows()[m.today.Cursor()].ID != "t1" {
		t.Error("esc should put the cursor back on the next-up row")
	}
}

func TestEnterOpensDrawerRows(t *testing.T) {
	m := newWModel(t, evening, 80, 24, &fakeWriter{}, nil)
	m, _ = do(m, "t") // TOMORROW drawer
	m, _ = do(m, "enter")
	if m.screen != ScreenTask || m.taskID != "tm1" {
		t.Fatalf("tomorrow drawer row: %v %q", m.screen, m.taskID)
	}
	m, _ = do(m, "esc")
	if m.screen != ScreenToday || m.today.Focus() != screens.FocusTomorrow {
		t.Errorf("esc should return into the TOMORROW drawer, focus %v", m.today.Focus())
	}
	m, _ = do(m, "esc", "w", "enter") // leave drawer, enter WATCHING
	if m.screen != ScreenTask || m.taskID != "w1" {
		t.Fatalf("watching drawer row: %v %q", m.screen, m.taskID)
	}
	if !strings.Contains(view(m), "Fix bike tyre") {
		t.Errorf("watching row not shown:\n%s", view(m))
	}
	m, _ = do(m, "esc")
	if m.today.Focus() != screens.FocusWatching {
		t.Errorf("esc should return into the WATCHING drawer, focus %v", m.today.Focus())
	}
}

func TestEnterOpensInboxRowAndEscRestoresItsCursor(t *testing.T) {
	m := newW5(t, 80, 24, &fakeWriter{}, nil)
	m, _ = do(m, "3", "j")
	if m.today.InboxCursor() != 1 {
		t.Fatalf("setup: inbox cursor %d", m.today.InboxCursor())
	}
	m, _ = do(m, "enter")
	if m.screen != ScreenTask || m.taskID != "i2" {
		t.Fatalf("inbox row: %v %q", m.screen, m.taskID)
	}
	if !strings.HasPrefix(view(m), "INBOX / TASK") {
		t.Errorf("breadcrumb from the inbox tab:\n%s", view(m))
	}
	m, _ = do(m, "esc")
	if m.screen != ScreenToday || m.viewing != "" || m.today.InboxCursor() != 1 {
		t.Errorf("after esc: %v viewing %q cursor %d", m.screen, m.viewing, m.today.InboxCursor())
	}
}

func TestATemporaryTaskCannotBeOpenedOrEdited(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	m = typ(m, "Fresh")
	m, _ = qtap(m, "enter") // POST not settled: the task is temporary
	if !strings.HasPrefix(m.today.CursorID(), "tmp-") {
		t.Fatalf("setup: cursor on %q", m.today.CursorID())
	}
	for _, k := range []string{"enter", "e"} {
		m2, _ := do(m, k)
		if m2.screen != ScreenToday {
			t.Errorf("%s opened a temporary task: screen %v", k, m2.screen)
		}
	}
}

// ---- the detail screen -------------------------------------------------------

func TestDetailFields(t *testing.T) {
	timedLate := domain.Task{ID: "late", Title: "Pay invoice", Assignee: []string{"m1"}, CreatedBy: "m1",
		Due: "2025-11-24 08:30:00.000Z", Status: domain.StatusOpen, Created: "2025-11-01 12:00:00.000Z"}
	doneLate := timedLate
	doneLate.ID, doneLate.Title, doneLate.Status, doneLate.DoneAt = "donelate", "Paid invoice", domain.StatusDone, "2025-11-26 08:00:00.000Z"
	ghost := domain.Task{ID: "ghost", Title: "Who made me", Assignee: []string{"m1"}, CreatedBy: "gone",
		Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen}
	edit := all(withNotes, setTask(timedLate), setTask(doneLate), setTask(ghost))

	cases := []struct {
		name   string
		id     string
		tab    string // key that selects the tab the task is on
		cursor string
		want   []string
		absent []string
	}{
		{name: "anytime and late", id: "a1", want: []string{
			"DUE       Thu 25 Sep · anytime 62d late", "FOR       Alex", "ADDED BY  Kimberly · sat 20 sep", "[ ]"}},
		{name: "timed and late", id: "late", want: []string{
			"DUE       Mon 24 Nov · 09:30 2d late", "ADDED BY  Alex · sat 1 nov"}},
		{name: "done is not late", id: "donelate", want: []string{"DUE       Mon 24 Nov · 09:30", "[x]"}, absent: []string{"late"}},
		{name: "due today is not late", id: "t0", want: []string{"DUE       Wed 26 Nov · 09:30"}, absent: []string{"late"}},
		{name: "no due, inbox", id: "i2", tab: "3", want: []string{"DUE       No date", "FOR       Inbox"}},
		{name: "shared", id: "s1", want: []string{"FOR       Alex, Kimberly"}},
		{name: "unknown creator", id: "ghost", want: []string{"ADDED BY  ?"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newW5(t, 80, 30, &fakeWriter{}, edit)
			if c.tab != "" {
				m, _ = do(m, c.tab)
			}
			m = openTaskScreen(t, m, c.id)
			v := view(m)
			for _, w := range c.want {
				if !strings.Contains(v, w) {
					t.Errorf("view lacks %q:\n%s", w, v)
				}
			}
			for _, a := range c.absent {
				if strings.Contains(v, a) {
					t.Errorf("view has %q:\n%s", a, v)
				}
			}
		})
	}
}

func TestLateBadgeIsInTheLateColour(t *testing.T) {
	m := newW5(t, 80, 24, &fakeWriter{}, nil)
	m = openTaskScreen(t, m, "a1")
	raw := ""
	for _, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(ansi.Strip(l), "62d late") {
			raw = l
		}
	}
	if !strings.Contains(raw, "224;120;89") { // #e0785a
		t.Errorf("62d late is not coral: %q", raw)
	}
}

func TestSharedCompletionBreakdownFollowsTaskPagesRule(t *testing.T) {
	// Alex (me) created s1 for Alex + Kimberly; Kimberly is done.
	m := openTaskScreen(t, newW5(t, 80, 24, &fakeWriter{}, nil), "s1")
	v := view(m)
	if !strings.Contains(v, "COMPLETION") || !hasLine(v, "Alex") || !regexpLine(v, `Kimberly\s+Done`) || !regexpLine(v, `Alex\s+Not yet`) {
		t.Errorf("creator should see the breakdown:\n%s", v)
	}
	// Created by someone else: no breakdown for me, even though I am assigned.
	other := func(d *Data) {
		setTask(domain.Task{ID: "s1", Title: "Pack bags", Assignee: []string{"m1", "m2"}, CreatedBy: "m2",
			Due: "2025-11-26 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen})(d)
	}
	m = openTaskScreen(t, newW5(t, 80, 24, &fakeWriter{}, other), "s1")
	if strings.Contains(view(m), "COMPLETION") || strings.Contains(view(m), "Not yet") {
		t.Errorf("non-creator sees the breakdown:\n%s", view(m))
	}
	// A single-assignee task never has one, whoever created it.
	m = openTaskScreen(t, newW5(t, 80, 24, &fakeWriter{}, nil), "a1")
	if strings.Contains(view(m), "COMPLETION") {
		t.Errorf("single-assignee task shows a breakdown")
	}
}

func regexpLine(v, pattern string) bool {
	for _, l := range strings.Split(v, "\n") {
		if ok, _ := regexpMatch(pattern, l); ok {
			return true
		}
	}
	return false
}

func TestMarkdownNotesRender(t *testing.T) {
	m := openTaskScreen(t, newW5(t, 80, 24, &fakeWriter{}, withNotes), "a1")
	v := view(m)
	for _, want := range []string{"NOTES", "the left one flickers", "• breaker is", "#7", "• spare switch in the hall cupboard"} {
		if !strings.Contains(v, want) {
			t.Errorf("notes lack %q:\n%s", want, v)
		}
	}
	for _, raw := range []string{"**", "`", "- breaker"} {
		if strings.Contains(v, raw) {
			t.Errorf("markdown syntax %q leaked into the render:\n%s", raw, v)
		}
	}
	// bold is really bold
	bold := false
	for _, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(ansi.Strip(l), "the left one") && strings.Contains(l, "1mleft") {
			bold = true
		}
	}
	if !bold {
		t.Error("**left** is not drawn bold")
	}
	// no notes
	m = openTaskScreen(t, newW5(t, 80, 24, &fakeWriter{}, nil), "a2")
	if !strings.Contains(view(m), "No notes.") {
		t.Errorf("empty notes:\n%s", view(m))
	}
}

func longNotes(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "- item %02d\n", i)
	}
	return b.String()
}

func TestNotesScroll(t *testing.T) {
	withLong := func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "a1" {
				d.Tasks[i].Notes = longNotes(40)
			}
		}
	}
	m := openTaskScreen(t, newW5(t, 80, 24, &fakeWriter{}, withLong), "a1")
	v := view(m)
	if !strings.Contains(v, "item 01") || strings.Contains(v, "item 40") || !strings.Contains(v, "↓ ") {
		t.Fatalf("top of long notes:\n%s", v)
	}
	if m.task.ScrollOffset() != 0 {
		t.Fatal("starts scrolled")
	}
	m, _ = do(m, "j", "j", "j")
	if m.task.ScrollOffset() != 3 || strings.Contains(view(m), "item 01") || !strings.Contains(view(m), "item 04") {
		t.Errorf("after 3 j: offset %d\n%s", m.task.ScrollOffset(), view(m))
	}
	if !strings.Contains(view(m), "↑ 3 more") {
		t.Errorf("no ↑ hint:\n%s", view(m))
	}
	m, _ = do(m, "k")
	if m.task.ScrollOffset() != 2 {
		t.Errorf("k: offset %d", m.task.ScrollOffset())
	}
	m, _ = do(m, "G")
	if !strings.Contains(view(m), "item 40") || strings.Contains(view(m), "↓ ") {
		t.Errorf("G should reach the end:\n%s", view(m))
	}
	m, _ = do(m, "j", "j") // cannot scroll past the end
	if !strings.Contains(view(m), "item 40") {
		t.Errorf("scrolled past the end:\n%s", view(m))
	}
	m, _ = do(m, "g")
	if m.task.ScrollOffset() != 0 {
		t.Errorf("g: offset %d", m.task.ScrollOffset())
	}
	frameOK(t, "scrolled", view(m), 80, 24)
}

func TestNotesReflowOnResize(t *testing.T) {
	para := strings.Repeat("alpha beta gamma delta ", 12) + "omega"
	withPara := func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "a1" {
				d.Tasks[i].Notes = para
			}
		}
	}
	m := openTaskScreen(t, newW5(t, 100, 24, &fakeWriter{}, withPara), "a1")
	wide := strings.Count(view(m), "alpha")
	next, _ := m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	m = next.(Model)
	narrow := view(m)
	frameOK(t, "40 wide", narrow, 40, 24)
	if !strings.Contains(narrow, "omega") {
		t.Errorf("text lost on resize:\n%s", narrow)
	}
	if strings.Count(narrow, "alpha") != wide {
		t.Errorf("word count changed on reflow: %d -> %d", wide, strings.Count(narrow, "alpha"))
	}
	if n := len(strings.Split(strings.TrimSpace(narrow), "\n")); n != 24 {
		t.Errorf("lines %d", n)
	}
	rows := 0
	for _, l := range strings.Split(narrow, "\n") {
		if strings.Contains(l, "alpha") || strings.Contains(l, "gamma") {
			rows++
		}
	}
	rowsWide := 0
	for _, l := range strings.Split(view(openTaskScreen(t, newW5(t, 100, 24, &fakeWriter{}, withPara), "a1")), "\n") {
		if strings.Contains(l, "alpha") || strings.Contains(l, "gamma") {
			rowsWide++
		}
	}
	if rows <= rowsWide {
		t.Errorf("narrow notes use %d rows, wide %d: not reflowed", rows, rowsWide)
	}
}

// ---- space and c on the detail screen -------------------------------------------

func TestSpaceOnTheDetailScreenTogglesDone(t *testing.T) {
	fw := &fakeWriter{}
	m := openTaskScreen(t, newW5(t, 80, 24, fw, nil), "a1")
	m, cmd := do(m, "space")
	if !strings.Contains(line(m, "Fix light switch"), "[x]") {
		t.Errorf("not optimistic:\n%s", view(m))
	}
	if tk, _ := taskIn(m, "a1"); tk.Status != domain.StatusDone {
		t.Errorf("model task %+v", tk)
	}
	m = settle(m, cmd)
	call := lastCall(t, fw)
	if call.id != "a1" || call.patch["status"] != "done" || call.patch["done_at"] == nil {
		t.Errorf("patch %+v", call)
	}
	if m.screen != ScreenTask {
		t.Errorf("toggling should stay on the screen: %v", m.screen)
	}
	if strings.Contains(view(m), "late") {
		t.Errorf("a done task is not late:\n%s", view(m))
	}
	// and back
	m = go5(m, "space")
	if call := lastCall(t, fw); call.patch["status"] != "open" || call.patch["done_at"] != nil {
		t.Errorf("undo patch %+v", call)
	}
	if !strings.Contains(line(m, "Fix light switch"), "[ ]") {
		t.Errorf("not undone:\n%s", view(m))
	}
}

func TestSpaceOnASharedTaskGetsBeforePatchingMyPartOnly(t *testing.T) {
	fw := &fakeWriter{}
	m := openTaskScreen(t, newW5(t, 80, 24, fw, nil), "s1")
	// the server's copy has a completion the model has not seen
	fw.tasks[indexOf(fw.tasks, "s1")].CompletedBy = append(fw.tasks[indexOf(fw.tasks, "s1")].CompletedBy,
		domain.Completion{Member: "m3", DoneAt: "2025-11-26 07:00:00.000Z"})
	m = go5(m, "space")
	if fw.gets != 1 {
		t.Errorf("GET before PATCH: %d gets", fw.gets)
	}
	got := lastCall(t, fw).patch["completed_by"].([]domain.Completion)
	if !reflect.DeepEqual(completionMembers(got), []string{"m2", "m3", "m1"}) {
		t.Errorf("completed_by %v", completionMembers(got))
	}
	if !regexpLine(view(m), `Alex\s+Done`) {
		t.Errorf("breakdown not updated:\n%s", view(m))
	}
}

func indexOf(ts []domain.Task, id string) int {
	for i, t := range ts {
		if t.ID == id {
			return i
		}
	}
	return -1
}

func TestSpaceIsDisabledForANonAssigneeOfASharedTask(t *testing.T) {
	fw := &fakeWriter{}
	third := func(d *Data) {
		d.Members = append(d.Members, domain.Member{ID: "m3", Household: "h1", Name: "Oma", Sort: 3})
		setTask(domain.Task{ID: "s2", Title: "Oma's thing", Assignee: []string{"m2", "m3"}, CreatedBy: "m2",
			Due: "2025-11-26 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen})(d)
	}
	m := newW5(t, 80, 24, fw, third)
	m, _ = do(m, "2") // Kimberly's day: the task is hers
	m = cursorTo(t, m, "s2")
	m, _ = do(m, "enter")
	if m.task.Task().ID != "s2" {
		t.Fatalf("not on s2: %v", m.taskID)
	}
	// I (Alex) am neither assignee: no toggling, and the footer does not offer it
	m, cmd := do(m, "space")
	if cmd != nil || fw.n() != 0 {
		t.Errorf("space acted: %d calls", fw.n())
	}
	if f := lastLine(m); strings.Contains(f, "space") || !strings.Contains(f, "e edit") {
		t.Errorf("footer %q", f)
	}
}

func TestClaimOnTheDetailScreenOfAnInboxTask(t *testing.T) {
	fw := &fakeWriter{}
	m := newW5(t, 80, 24, fw, nil)
	m, _ = do(m, "3")
	m, _ = do(m, "enter")
	if m.taskID != "i1" {
		t.Fatalf("task %q", m.taskID)
	}
	if f := lastLine(m); !strings.Contains(f, "c claim") {
		t.Errorf("footer lacks c claim: %q", f)
	}
	m = go5(m, "c")
	call := lastCall(t, fw)
	if call.id != "i1" || !reflect.DeepEqual(call.patch["assignee"], []string{"m1"}) {
		t.Errorf("claim patch %+v", call)
	}
	if !strings.Contains(view(m), "FOR       Alex") {
		t.Errorf("FOR not updated:\n%s", view(m))
	}
	if f := lastLine(m); strings.Contains(f, "claim") {
		t.Errorf("claimed, but footer still offers it: %q", f)
	}
	// c does nothing on a task that already has an owner
	n := fw.n()
	m = go5(m, "c")
	if fw.n() != n {
		t.Error("c claimed an owned task")
	}
	// ... and 1-3, a, q, ? are not bound here
	for _, k := range []string{"2", "a", "q", "?", "w", "t"} {
		m2, cmd := do(m, k)
		if m2.screen != ScreenTask || m2.quickAddOpen || m2.viewing != "" || cmd != nil && fmt.Sprint(cmd()) == fmt.Sprint(tea.Quit()) {
			t.Errorf("%s leaked into the Task screen", k)
		}
	}
}

func TestFootersOfTaskAndConfirm(t *testing.T) {
	m := openTaskScreen(t, newW5(t, 120, 24, &fakeWriter{}, nil), "a1")
	if f := strings.TrimSpace(lastLine(m)); f != "space done  e edit  d delete  j/k scroll notes  esc back" {
		t.Errorf("task footer %q", f)
	}
	m, _ = do(m, "d")
	if f := strings.TrimSpace(lastLine(m)); f != "y delete  n cancel" {
		t.Errorf("confirm footer %q", f)
	}
	m, _ = do(m, "n")
	if f := strings.TrimSpace(lastLine(m)); !strings.HasPrefix(f, "space done") {
		t.Errorf("footer after n %q", f)
	}
}

func regexpMatch(pattern, s string) (bool, error) { return regexp.MatchString(pattern, s) }

// ---- delete ------------------------------------------------------------------------

func TestDeleteAsksThenYDeletes(t *testing.T) {
	fw := &fakeWriter{}
	m := openTaskScreen(t, newW5(t, 80, 24, fw, nil), "a1")
	m, cmd := do(m, "d")
	if cmd != nil || len(fw.deletes) != 0 {
		t.Fatal("d must only ask")
	}
	if !strings.Contains(view(m), "delete? y/n") {
		t.Errorf("no prompt:\n%s", view(m))
	}
	m, cmd = do(m, "y")
	if cmd == nil {
		t.Fatal("y issued no command")
	}
	// optimistic: already back on the list and the row is gone
	if m.screen != ScreenToday || countIn(m, "a1") != 0 || strings.Contains(view(m), "Fix light switch") {
		t.Errorf("not optimistic: screen %v\n%s", m.screen, view(m))
	}
	if !m.deleting["a1"] || m.inflight["a1"] == nil {
		t.Errorf("unsettled delete not tracked: %v %v", m.deleting, m.inflight)
	}
	m = settle(m, cmd)
	if !reflect.DeepEqual(fw.deletes, []string{"a1"}) {
		t.Errorf("deletes %v", fw.deletes)
	}
	if m.deleting["a1"] || len(m.inflight) != 0 || countIn(m, "a1") != 0 {
		t.Errorf("not settled: %v %v", m.deleting, m.inflight)
	}
	if fw.n() != 0 {
		t.Error("delete should not PATCH")
	}
	frameOK(t, "after delete", view(m), 80, 24)
}

func TestDeleteCancelled(t *testing.T) {
	for _, no := range []string{"n", "esc"} {
		fw := &fakeWriter{}
		m := openTaskScreen(t, newW5(t, 80, 24, fw, nil), "a1")
		m, _ = do(m, "d", no)
		if m.screen != ScreenTask || len(fw.deletes) != 0 || countIn(m, "a1") != 1 || strings.Contains(view(m), "delete? y/n") {
			t.Errorf("%s: screen %v deletes %v\n%s", no, m.screen, fw.deletes, view(m))
		}
		// other keys do nothing while asking
		m, _ = do(m, "d")
		m, cmd := do(m, "space")
		if cmd != nil || fw.n() != 0 || !strings.Contains(view(m), "delete? y/n") {
			t.Errorf("space acted while confirming")
		}
		m, _ = do(m, "e")
		if m.screen != ScreenTask {
			t.Errorf("e acted while confirming")
		}
	}
}

func TestFailedDeleteRestoresTheRowOnceWithTheError(t *testing.T) {
	fw := &fakeWriter{delErr: errors.New("HTTP 403")}
	m := newW5(t, 80, 24, fw, nil)
	idx := indexOf(m.tasks, "a1")
	m = openTaskScreen(t, m, "a1")
	m = go5(m, "d", "y")
	if countIn(m, "a1") != 1 || indexOf(m.tasks, "a1") != idx {
		t.Errorf("row not restored in place: count %d index %d (was %d)", countIn(m, "a1"), indexOf(m.tasks, "a1"), idx)
	}
	if !strings.Contains(view(m), "Fix light switch") || !strings.Contains(statusLine(m), "could not delete: HTTP 403") {
		t.Errorf("row or error missing:\n%s", view(m))
	}
	if m.deleting["a1"] || len(m.inflight) != 0 || m.screen != ScreenToday {
		t.Errorf("state: %v %v %v", m.deleting, m.inflight, m.screen)
	}
	// a key acknowledges the error
	m, _ = do(m, "j")
	if strings.Contains(statusLine(m), "could not delete") {
		t.Error("error not cleared by a key")
	}
	// a network failure queues the delete: the row stays gone (offline8_test.go)
	fw2 := &fakeWriter{delErr: &url.Error{Op: "Delete", URL: "http://pb.invalid/x", Err: &net.DNSError{Err: "no such host", Name: "pb.invalid"}}}
	m = go5(openTaskScreen(t, newW5(t, 80, 24, fw2, nil), "a1"), "d", "y")
	if countIn(m, "a1") != 0 || m.queue.Len() != 1 || strings.Contains(statusLine(m), "could not") {
		t.Errorf("offline delete should hide the row and queue the DELETE:\n%s", view(m))
	}
}

func TestReloadDuringAnInflightDeleteDoesNotResurrectIt(t *testing.T) {
	fw := &fakeWriter{}
	m := openTaskScreen(t, newW5(t, 80, 24, fw, nil), "a1")
	m, cmd := do(m, "d", "y") // DELETE has not answered
	m = reload(m, nil)        // the server still has it
	if countIn(m, "a1") != 0 || strings.Contains(view(m), "Fix light switch") {
		t.Fatalf("a reload resurrected the task:\n%s", view(m))
	}
	// other rows came back as usual
	if countIn(m, "a2") != 1 {
		t.Error("reload dropped other tasks")
	}
	m = settle(m, cmd)
	if countIn(m, "a1") != 0 {
		t.Error("task back after the delete settled")
	}
	// and when the delete fails after a reload, it comes back exactly once
	fw2 := &fakeWriter{delErr: errors.New("boom")}
	m = openTaskScreen(t, newW5(t, 80, 24, fw2, nil), "a1")
	m, cmd = do(m, "d", "y")
	m = reload(m, nil)
	m = reload(m, nil)
	m = settle(m, cmd)
	if countIn(m, "a1") != 1 {
		t.Errorf("failed delete after reloads: %d copies", countIn(m, "a1"))
	}
	if !strings.Contains(statusLine(m), "could not delete: boom") {
		t.Errorf("no error:\n%s", view(m))
	}
}

func TestDeleteWithoutAWriterIsRefused(t *testing.T) {
	m := openTaskScreen(t, newW5(t, 80, 24, nil, nil), "a1")
	m, cmd := do(m, "d", "y")
	if cmd != nil || countIn(m, "a1") != 1 || m.screen != ScreenTask || !strings.Contains(statusLine(m), "read-only") {
		t.Errorf("screen %v:\n%s", m.screen, view(m))
	}
}

func TestDeleteWaitsForAWriteInFlight(t *testing.T) {
	fw := &fakeWriter{}
	m := openTaskScreen(t, newW5(t, 80, 24, fw, nil), "a1")
	m, _ = do(m, "space") // PATCH not answered
	m, cmd := do(m, "d", "y")
	if cmd != nil || countIn(m, "a1") != 1 || len(fw.deletes) != 0 {
		t.Errorf("delete raced a write: %v", fw.deletes)
	}
}

func TestTaskThatDisappearsSendsYouBack(t *testing.T) {
	m := openTaskScreen(t, newW5(t, 80, 24, &fakeWriter{}, nil), "a1")
	m = reload(m, func(d *Data) { d.Tasks = withoutTask(d.Tasks, "a1") })
	if m.screen != ScreenToday || len(m.history) != 0 {
		t.Errorf("Task screen stayed: %v %v", m.screen, m.history)
	}
	// Edit on top of Task: both go
	m = openTaskScreen(t, newW5(t, 80, 24, &fakeWriter{}, nil), "a1")
	m, _ = do(m, "e")
	if m.screen != ScreenEdit {
		t.Fatalf("setup: %v", m.screen)
	}
	m = reload(m, func(d *Data) { d.Tasks = withoutTask(d.Tasks, "a1") })
	if m.screen != ScreenToday || len(m.history) != 0 {
		t.Errorf("Edit stayed: %v %v", m.screen, m.history)
	}
	frameOK(t, "after", view(m), 80, 24)
	// an unrelated reload does not move you
	m = openTaskScreen(t, newW5(t, 80, 24, &fakeWriter{}, nil), "a1")
	m = reload(m, func(d *Data) { d.Tasks = withoutTask(d.Tasks, "a2") })
	if m.screen != ScreenTask {
		t.Error("left for an unrelated reload")
	}
}

// ---- edit: prefill ----------------------------------------------------------------

func TestEditPrefill(t *testing.T) {
	// Unassigned, so the Inbox tab lists it whatever its date.
	tomorrowAllDay := domain.Task{ID: "tma", Title: "Bins", CreatedBy: "m1", AllDay: true,
		Due: "2025-11-26 23:00:00.000Z", Status: domain.StatusOpen} // local midnight Fri 27 Nov
	edit := setTask(tomorrowAllDay)
	cases := []struct {
		name    string
		id      string
		tab     string
		forOn   []int
		when    domain.When
		date    string // only for WhenDate
		clock   string
		title   string
		markers []string // chips lit in the rendered view
	}{
		{"today timed", "t0", "", []int{0}, domain.WhenToday, "", "09:30", "Standup", []string{"⟦ ALEX ⟧", "⟦ TODAY ⟧"}},
		{"tomorrow all-day", "tma", "3", []int{2}, domain.WhenTomorrow, "", "", "Bins", []string{"⟦ INBOX ⟧", "⟦ TOMORROW ⟧"}},
		{"far date", "a1", "", []int{0}, domain.WhenDate, "2025-09-25", "", "Fix light switch", []string{"⟦ THU 25 SEP ⟧"}},
		{"no due", "i2", "3", []int{2}, domain.WhenNone, "", "", "Call plumber", []string{"⟦ INBOX ⟧", "⟦ NONE ⟧"}},
		{"inbox with a date", "i1", "3", []int{2}, domain.WhenToday, "", "", "Buy lightbulbs", []string{"⟦ INBOX ⟧", "⟦ TODAY ⟧"}},
		{"shared", "s1", "", []int{0, 1}, domain.WhenToday, "", "", "Pack bags", []string{"⟦ ALEX ⟧⟦ KIMBERLY ⟧"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newW5(t, 100, 30, &fakeWriter{}, edit)
			if c.tab != "" {
				m, _ = do(m, c.tab)
			}
			m = cursorTo(t, m, c.id)
			m, _ = do(m, "enter", "e") // from the Task screen
			if m.screen != ScreenEdit {
				t.Fatalf("screen %v", m.screen)
			}
			e := m.edit
			if e.Title() != c.title || e.Clock() != c.clock || e.When() != c.when ||
				!reflect.DeepEqual(e.ForRow().Selected(), c.forOn) {
				t.Errorf("title %q clock %q when %v for %v", e.Title(), e.Clock(), e.When(), e.ForRow().Selected())
			}
			if c.when == domain.WhenDate && e.Date() != c.date {
				t.Errorf("date %q, want %q", e.Date(), c.date)
			}
			if p := e.Patch(); len(p) != 0 {
				t.Errorf("an untouched form has a patch: %v", p)
			}
			marked := markOn(m.View())
			for _, w := range c.markers {
				if !strings.Contains(marked, w) {
					t.Errorf("chips: lacks %q:\n%s", w, marked)
				}
			}
		})
	}
}

func TestEditFromARowOpensDirectlyAndEscReturnsToTheList(t *testing.T) {
	m := newW5(t, 80, 24, &fakeWriter{}, nil)
	m, _ = do(m, "j")
	id, cur := m.today.CursorID(), m.today.Cursor()
	m, _ = do(m, "e")
	if m.screen != ScreenEdit || m.taskID != id {
		t.Fatalf("e: %v %q", m.screen, m.taskID)
	}
	if !strings.HasPrefix(view(m), "MY DAY / EDIT") || !strings.Contains(view(m), "[esc] CANCEL") {
		t.Errorf("breadcrumb:\n%s", view(m))
	}
	m, _ = do(m, "esc")
	if m.screen != ScreenToday || m.today.Cursor() != cur {
		t.Errorf("esc: %v cursor %d want %d", m.screen, m.today.Cursor(), cur)
	}
	// from the Task screen the crumb has TASK in it and esc goes back to the Task screen
	m = openTaskScreen(t, m, id)
	m, _ = do(m, "e")
	if !strings.HasPrefix(view(m), "MY DAY / TASK / EDIT") {
		t.Errorf("breadcrumb from Task:\n%s", view(m))
	}
	m, _ = do(m, "esc")
	if m.screen != ScreenTask {
		t.Errorf("esc from Edit opened from Task: %v", m.screen)
	}
	// the inbox row opens Edit as well
	m, _ = do(newW5(t, 80, 24, &fakeWriter{}, nil), "3", "e")
	if m.screen != ScreenEdit || m.taskID != "i1" {
		t.Errorf("inbox e: %v %q", m.screen, m.taskID)
	}
}

// ---- edit: saving ------------------------------------------------------------------

// editing opens Edit for task id (from the Task screen).
func editing(t *testing.T, fw *fakeWriter, edit func(*Data), id, tab string) Model {
	t.Helper()
	m := newW5(t, 100, 30, fw, edit)
	if tab != "" {
		m, _ = do(m, tab)
	}
	m = cursorTo(t, m, id)
	m, _ = do(m, "enter", "e")
	if m.screen != ScreenEdit {
		t.Fatalf("not editing: %v", m.screen)
	}
	return m
}

func TestSaveSendsOnlyTheChangedKeys(t *testing.T) {
	fut := func(id, due string, allDay bool) domain.Task {
		return domain.Task{ID: id, Title: id, CreatedBy: "m1", Due: due, AllDay: allDay, Status: domain.StatusOpen} // inbox: listed whatever its date
	}
	extra := all(
		setTask(fut("spring", "2026-03-29 00:00:00.000Z", true)), // 01:00 CET on the spring-forward day
		setTask(fut("autumn", "2026-10-25 00:00:00.000Z", true)), // 02:00 CEST on the fall-back day
		setTask(domain.Task{ID: "rec", Title: "Recurring", Assignee: []string{"m1"}, CreatedBy: "m1", Recurrence: "FREQ=DAILY",
			Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen}),
	)
	clear := "ctrl+u" // test shorthand: backspace out the focused text field
	cases := []struct {
		name string
		id   string
		tab  string
		keys []string
		want map[string]any // nil = no write at all
	}{
		{"nothing changed", "a1", "", []string{"enter"}, nil},
		{"title", "a1", "", []string{" ", "p", "l", "u", "s", "enter"}, map[string]any{"title": "Fix light switch plus"}},
		{"only whitespace added to the title", "a1", "", []string{" ", " ", "enter"}, nil},
		{"title and a person", "t0", "", []string{"!", "tab", "right", "space", "enter"},
			map[string]any{"title": "Standup!", "assignee": []string{"m1", "m2"}}},
		{"time of a timed task", "t0", "", []string{"tab", "tab", "tab", clear, "1", "0", "4", "5", "enter"},
			map[string]any{"due": "2025-11-26T09:45:00.000Z"}},
		{"timed to all-day", "t0", "", []string{"tab", "tab", "tab", clear, "enter"},
			map[string]any{"due": "2025-11-25T23:00:00.000Z", "all_day": true}},
		{"all-day to timed, in summer time", "a1", "", []string{"tab", "tab", "tab", "0", "8", "0", "0", "enter"},
			map[string]any{"due": "2025-09-25T06:00:00.000Z", "all_day": false}},
		{"timed and back again before saving", "a1", "", []string{"tab", "tab", "tab", "0", "8", "0", "0", clear, "enter"}, nil},
		{"no date", "t0", "", []string{"tab", "tab", "left", "enter"}, map[string]any{"due": nil}},
		{"a date for a task without one", "i2", "3", []string{"tab", "tab", "right", "enter"},
			map[string]any{"due": "2025-11-25T23:00:00.000Z", "all_day": true}},
		{"tomorrow keeps the time", "t0", "", []string{"tab", "tab", "right", "enter"},
			map[string]any{"due": "2025-11-27T08:30:00.000Z"}},
		{"spring-forward day, 09:00 CEST", "spring", "3", []string{"tab", "tab", "tab", "0", "9", "0", "0", "enter"},
			map[string]any{"due": "2026-03-29T07:00:00.000Z", "all_day": false}},
		{"the day before it, 09:00 CET", "spring", "3", []string{"tab", "tab", "-", "tab", "0", "9", "0", "0", "enter"},
			map[string]any{"due": "2026-03-28T08:00:00.000Z", "all_day": false}},
		{"a time that does not exist on the gap", "spring", "3", []string{"tab", "tab", "tab", "0", "2", "3", "0", "enter"},
			map[string]any{"due": "2026-03-29T00:30:00.000Z", "all_day": false}},
		{"fall-back day, 08:00 CET", "autumn", "3", []string{"tab", "tab", "tab", "0", "8", "0", "0", "enter"},
			map[string]any{"due": "2026-10-25T07:00:00.000Z", "all_day": false}},
		{"the day before it, 08:00 CEST", "autumn", "3", []string{"tab", "tab", "-", "tab", "0", "8", "0", "0", "enter"},
			map[string]any{"due": "2026-10-24T06:00:00.000Z", "all_day": false}},
		{"add a person", "t0", "", []string{"tab", "right", "space", "enter"},
			map[string]any{"assignee": []string{"m1", "m2"}}},
		{"click order is kept", "t0", "", []string{"tab", "space", "right", "space", "left", "space", "enter"},
			map[string]any{"assignee": []string{"m2", "m1"}}},
		{"to the inbox", "t0", "", []string{"tab", "right", "right", "space", "enter"},
			map[string]any{"assignee": []string{}}},
		{"recurring: one person", "rec", "", []string{"tab", "right", "enter"},
			map[string]any{"assignee": []string{"m2"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fw := &fakeWriter{}
			m := editing(t, fw, extra, c.id, c.tab)
			for _, k := range c.keys {
				if k == clear {
					for i := 0; i < 8; i++ {
						m, _ = do(m, "backspace")
					}
					continue
				}
				var cmd tea.Cmd
				m, cmd = do(m, k)
				if k == "enter" {
					m = settle(m, cmd)
				}
			}
			if c.want == nil {
				if fw.n() != 0 {
					t.Errorf("a write was sent: %v", fw.calls)
				}
				if m.screen != ScreenTask {
					t.Errorf("screen %v after saving nothing", m.screen)
				}
				return
			}
			if fw.n() != 1 {
				t.Fatalf("%d writes (screen %v, msg %q):\n%s", fw.n(), m.screen, m.edit.Message(), view(m))
			}
			if got := lastCall(t, fw); got.id != c.id || !reflect.DeepEqual(got.patch, c.want) {
				t.Errorf("patch %#v, want %#v", got.patch, c.want)
			}
			if fw.gets != 0 {
				t.Errorf("an edit should not GET first (%d)", fw.gets)
			}
			if m.screen != ScreenTask {
				t.Errorf("after saving from Task: %v", m.screen)
			}
		})
	}
}

func TestSaveIsOptimisticWithRevert(t *testing.T) {
	fw := &fakeWriter{}
	m := editing(t, fw, nil, "a1", "")
	m = typ(m, " plus")
	m, cmd := do(m, "enter")
	if cmd == nil || m.screen != ScreenTask || !strings.Contains(view(m), "Fix light switch plus") {
		t.Fatalf("not optimistic: %v\n%s", m.screen, view(m))
	}
	if m.inflight["a1"] == nil {
		t.Error("no inflight entry")
	}
	// a second edit waits for the first
	m2, _ := do(m, "e")
	m2 = typ(m2, "x")
	m2, c2 := do(m2, "enter")
	if c2 != nil || m2.screen != ScreenEdit || !strings.Contains(m2.edit.Message(), "still saving") {
		t.Errorf("second save while in flight: %v %q", m2.screen, m2.edit.Message())
	}
	m = settle(m, cmd)
	if tk, _ := taskIn(m, "a1"); tk.Title != "Fix light switch plus" || tk.Updated != "server" {
		t.Errorf("server record not applied: %+v", tk)
	}

	// failure: the edit is undone, only the keys it touched
	fw = &fakeWriter{err: errors.New("HTTP 400")}
	m = editing(t, fw, nil, "t0", "")
	m = typ(m, "!")
	m, _ = do(m, "tab", "right", "space")
	m, cmd = do(m, "enter")
	m = reload(m, func(d *Data) { // someone else changed the notes meanwhile
		for i := range d.Tasks {
			if d.Tasks[i].ID == "t0" {
				d.Tasks[i].Notes = "theirs"
			}
		}
	})
	m = settle(m, cmd)
	tk, _ := taskIn(m, "t0")
	if tk.Title != "Standup" || !reflect.DeepEqual(tk.Assignee, []string{"m1"}) || tk.Notes != "theirs" {
		t.Errorf("revert: %+v", tk)
	}
	if !strings.Contains(statusLine(m), "could not save: HTTP 400") {
		t.Errorf("error line:\n%s", view(m))
	}
	if len(m.inflight) != 0 {
		t.Errorf("inflight %v", m.inflight)
	}
}

func TestSaveFromARowReturnsToTheList(t *testing.T) {
	fw := &fakeWriter{}
	m := newW5(t, 80, 24, fw, nil)
	m, _ = do(m, "j")
	id := m.today.CursorID()
	m, _ = do(m, "e")
	m = typ(m, "?")
	m = go5(m, "enter")
	if m.screen != ScreenToday {
		t.Fatalf("screen %v", m.screen)
	}
	if tk, _ := taskIn(m, id); !strings.HasSuffix(tk.Title, "?") || lastCall(t, fw).id != id {
		t.Errorf("not saved: %+v", tk)
	}
}

func TestEditWithoutAWriterKeepsThePanelOpen(t *testing.T) {
	m := editing(t, nil, nil, "a1", "")
	m = typ(m, "x")
	m, cmd := do(m, "enter")
	if cmd != nil || m.screen != ScreenEdit || !strings.Contains(view(m), "read-only: not saved") {
		t.Errorf("screen %v\n%s", m.screen, view(m))
	}
}

func TestEscDiscardsEdits(t *testing.T) {
	fw := &fakeWriter{}
	m := editing(t, fw, withNotes, "a1", "")
	m = typ(m, " junk")
	m, _ = do(m, "tab", "right", "space")
	next, _ := m.Update(editorFinishedMsg{path: tempNotes(t, "changed")})
	m = next.(Model)
	m, cmd := do(m, "esc")
	if cmd != nil || fw.n() != 0 || m.screen != ScreenTask {
		t.Fatalf("esc: %v %d writes", m.screen, fw.n())
	}
	if tk, _ := taskIn(m, "a1"); tk.Title != "Fix light switch" || tk.Notes != lightSwitchNotes || !reflect.DeepEqual(tk.Assignee, []string{"m1"}) {
		t.Errorf("task changed: %+v", tk)
	}
	// opening again reloads from the live record
	m, _ = do(m, "e")
	if m.edit.Title() != "Fix light switch" || m.edit.Notes() != lightSwitchNotes {
		t.Errorf("form not reloaded: %q %q", m.edit.Title(), m.edit.Notes())
	}
}

// ---- edit: notes in $EDITOR ---------------------------------------------------------

// tempNotes is a notes file as the editor would have left it.
func tempNotes(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCtrlEHandsTheNotesToTheEditorAndTheResultComesBack(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("EDITOR", "true") // never run: the test only builds the command
	m := editing(t, &fakeWriter{}, withNotes, "a1", "")
	m, cmd := do(m, "ctrl+e")
	if cmd == nil || m.screen != ScreenEdit {
		t.Fatalf("ctrl+e: cmd %v screen %v", cmd != nil, m.screen)
	}
	files, _ := filepath.Glob(filepath.Join(tmp, "vandag-notes-*.md"))
	if len(files) != 1 {
		t.Fatalf("temp files %v", files)
	}
	if b, _ := os.ReadFile(files[0]); string(b) != lightSwitchNotes+"\n" {
		t.Errorf("file holds %q", b)
	}
	// the editor saved something new
	if err := os.WriteFile(files[0], []byte("New **notes**\nsecond line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	next, _ := m.Update(editorFinishedMsg{path: files[0]})
	m = next.(Model)
	if m.edit.Notes() != "New **notes**\nsecond line" {
		t.Errorf("notes %q", m.edit.Notes())
	}
	if _, err := os.Stat(files[0]); !os.IsNotExist(err) {
		t.Errorf("temp file not removed: %v", err)
	}
	if v := view(m); !strings.Contains(v, "New **notes**") || !strings.Contains(v, "second line") {
		t.Errorf("preview not updated:\n%s", v)
	}
	// ... and saves as the only change
	fw := &fakeWriter{}
	m.cfg.Write = fw
	fw.tasks = append([]domain.Task(nil), m.tasks...)
	m = go5(m, "enter")
	if got := lastCall(t, fw); !reflect.DeepEqual(got.patch, map[string]any{"notes": "New **notes**\nsecond line"}) {
		t.Errorf("patch %#v", got.patch)
	}
}

func TestEditorErrorLeavesTheNotesAlone(t *testing.T) {
	m := editing(t, &fakeWriter{}, withNotes, "a1", "")
	p := tempNotes(t, "half-written")
	next, _ := m.Update(editorFinishedMsg{path: p, err: errors.New("exit status 1")})
	m = next.(Model)
	if m.edit.Notes() != lightSwitchNotes {
		t.Errorf("notes changed to %q", m.edit.Notes())
	}
	if v := view(m); !strings.Contains(v, "editor failed: exit status 1") {
		t.Errorf("no error shown:\n%s", v)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("temp file kept after an error: %v", err)
	}
	// the next key acknowledges it
	m, _ = do(m, "tab")
	if strings.Contains(view(m), "editor failed") {
		t.Error("error survives a key")
	}
	// an unreadable file is an error too
	next, _ = m.Update(editorFinishedMsg{path: filepath.Join(t.TempDir(), "missing.md")})
	m = next.(Model)
	if m.edit.Notes() != lightSwitchNotes || !strings.Contains(view(m), "could not read notes") {
		t.Errorf("missing file:\n%s", view(m))
	}
	// a result that arrives when Edit is not showing is dropped, file removed
	m, _ = do(m, "esc", "esc")
	p = tempNotes(t, "late")
	_, _ = m.Update(editorFinishedMsg{path: p})
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Error("late result left its file")
	}
}

func TestNotesEditorCommand(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	cases := []struct {
		name string
		env  map[string]string
		args []string
	}{
		{"EDITOR first", map[string]string{"EDITOR": "nano", "VISUAL": "emacs"}, []string{"nano"}},
		{"then VISUAL", map[string]string{"VISUAL": "emacs"}, []string{"emacs"}},
		{"then vi", map[string]string{}, []string{"vi"}},
		{"blank EDITOR is unset", map[string]string{"EDITOR": "  ", "VISUAL": "joe"}, []string{"joe"}},
		{"with arguments", map[string]string{"EDITOR": "code -w --new-window"}, []string{"code", "-w", "--new-window"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			cmd, path, err := notesEditorCmd(env(c.env), dir, "hello\n\nworld\n\n")
			if err != nil {
				t.Fatal(err)
			}
			if want := append(append([]string{}, c.args...), path); !reflect.DeepEqual(cmd.Args, want) {
				t.Errorf("args %v, want %v", cmd.Args, want)
			}
			st, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if st.Mode().Perm() != 0o600 {
				t.Errorf("mode %v, want 0600", st.Mode().Perm())
			}
			if filepath.Dir(path) != dir || !strings.HasSuffix(path, ".md") {
				t.Errorf("path %s", path)
			}
			if b, _ := os.ReadFile(path); string(b) != "hello\n\nworld\n" {
				t.Errorf("contents %q", b)
			}
		})
	}
	// empty notes make an empty file
	_, path, _ := notesEditorCmd(env(nil), t.TempDir(), "")
	if b, _ := os.ReadFile(path); len(b) != 0 {
		t.Errorf("contents %q", b)
	}
	// nothing is left behind when the file cannot be made
	if _, _, err := notesEditorCmd(env(nil), filepath.Join(t.TempDir(), "nope", "nope"), "x"); err == nil {
		t.Error("no error for a missing directory")
	}
}

// ---- edit: keys ------------------------------------------------------------------------

func TestGlobalKeysDoNotFireWhileEditing(t *testing.T) {
	fw := &fakeWriter{}
	m := editing(t, fw, nil, "a1", "")
	viewing := m.viewing
	for _, k := range []string{"q", "1", "2", "3", "?", "a", "w", "t", "c", "e", "j", "k", "d", "y", "n", "g", "G", "A", "u"} {
		next, cmd := m.Update(k5(k))
		m = next.(Model)
		if cmd != nil {
			if _, quit := cmd().(tea.QuitMsg); quit {
				t.Fatalf("%s quit", k)
			}
		}
		if m.screen != ScreenEdit || m.quickAddOpen || m.viewing != viewing || m.help.ShowAll {
			t.Fatalf("%s leaked: screen %v qa %v viewing %q", k, m.screen, m.quickAddOpen, m.viewing)
		}
	}
	if got := m.edit.Title(); got != "Fix light switch"+"q123?awtcejkdyngGAu" {
		t.Errorf("letters did not go into the title: %q", got)
	}
	// on a chip row they are simply ignored
	m, _ = do(m, "tab")
	for _, k := range []string{"q", "1", "?", "a", "e", "d"} {
		next, cmd := m.Update(k5(k))
		m = next.(Model)
		if cmd != nil {
			t.Errorf("%s on the for row produced a command", k)
		}
		if m.screen != ScreenEdit {
			t.Fatalf("%s left the screen", k)
		}
	}
	if fw.n() != 0 || len(fw.deletes) != 0 {
		t.Error("something wrote")
	}
	// ctrl+c still quits
	_, cmd := do(m, "ctrl+c")
	if cmd == nil {
		t.Fatal("ctrl+c did nothing")
	}
	if _, quit := cmd().(tea.QuitMsg); !quit {
		t.Error("ctrl+c did not quit")
	}
}

func TestQDoesNotQuitFromTheTaskScreen(t *testing.T) {
	m := openTaskScreen(t, newW5(t, 80, 24, &fakeWriter{}, nil), "a1")
	if _, cmd := do(m, "q"); cmd != nil {
		t.Error("q produced a command on the Task screen")
	}
	if _, cmd := do(m, "ctrl+c"); cmd == nil {
		t.Error("ctrl+c should quit")
	}
	if _, cmd := do(newW5(t, 80, 24, nil, nil), "q"); cmd == nil {
		t.Error("q should still quit from a list")
	}
}

func TestEditFooter(t *testing.T) {
	wide := newW5(t, 120, 30, &fakeWriter{}, nil)
	wide = cursorTo(t, wide, "a1")
	wide, _ = do(wide, "e")
	if f := strings.TrimSpace(lastLine(wide)); f != "tab next field  ←/→ change  space toggle  ctrl+e notes in $EDITOR  enter save  esc cancel" {
		t.Errorf("edit footer %q", f)
	}
	narrow := newW5(t, 80, 24, &fakeWriter{}, nil)
	narrow = cursorTo(t, narrow, "a1")
	narrow, _ = do(narrow, "e")
	f := lastLine(narrow)
	for _, w := range []string{"tab next field", "ctrl+e notes in $EDITOR", "enter save", "esc cancel"} {
		if !strings.Contains(f, w) {
			t.Errorf("80-col footer %q lacks %q", f, w)
		}
	}
	if lipgloss.Width(f) > 80 {
		t.Errorf("footer too wide: %q", f)
	}
}

func TestEditValidationKeepsThePanelOpen(t *testing.T) {
	fw := &fakeWriter{}
	m := editing(t, fw, nil, "a1", "")
	for i := 0; i < 20; i++ {
		m, _ = do(m, "backspace")
	}
	m, cmd := do(m, "enter")
	if cmd != nil || m.screen != ScreenEdit || !strings.Contains(view(m), "title required") {
		t.Errorf("empty title: %v\n%s", m.screen, view(m))
	}
	m = typ(m, "Fixed")
	m, _ = do(m, "tab", "tab", "tab", "9", "9", "enter")
	if m.screen != ScreenEdit || !strings.Contains(view(m), "time: use HH:MM") || fw.n() != 0 {
		t.Errorf("bad time: %v\n%s", m.screen, view(m))
	}
}

func TestRecurringTaskIsSingleSelectWithANote(t *testing.T) {
	rec := domain.Task{ID: "rec", Title: "Recurring", Assignee: []string{"m1"}, CreatedBy: "m1", Recurrence: "FREQ=DAILY",
		Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen}
	m := editing(t, &fakeWriter{}, setTask(rec), "rec", "")
	if !strings.Contains(view(m), "edits apply to this occurrence only") {
		t.Errorf("no recurring note:\n%s", view(m))
	}
	if strings.Contains(view(m), "several = each") {
		t.Error("multi hint on a single-select row")
	}
	m, _ = do(m, "tab", "right")
	if got := m.edit.ForRow().Selected(); !reflect.DeepEqual(got, []int{1}) {
		t.Errorf("single select: %v", got)
	}
	m, _ = do(m, "right", "space")
	if got := m.edit.For(); len(got) != 0 { // INBOX
		t.Errorf("inbox: %v", got)
	}
	// the Task screen says it is part of a series
	m, _ = do(m, "esc")
	if !strings.Contains(view(m), "recurring series") {
		t.Errorf("task screen:\n%s", view(m))
	}
}

// ---- layout ----------------------------------------------------------------------------

// The full 20-140 x 6-30 sweep would make -race slow, so both axes are
// sampled: 20, 40, 60, 80 and 120 columns are always in, and so is every
// height below 15 (where the layout tiers change).
var sweepWidths = []int{20, 24, 31, 34, 40, 50, 60, 70, 80, 100, 120, 140}

func sweepHeights() []int {
	return []int{6, 7, 8, 9, 10, 11, 12, 13, 14, 16, 18, 20, 24, 30}
}

func TestTaskScreenLayoutSweep(t *testing.T) {
	if testing.Short() {
		t.Skip("exhaustive layout sweep: runs without -short")
	}
	long := all(withNotes, func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "a1" {
				d.Tasks[i].Notes += "\n\n" + longNotes(30)
			}
			if d.Tasks[i].ID == "s1" {
				d.Tasks[i].Notes = "shared **notes**"
			}
		}
		setTask(domain.Task{ID: "rec", Title: "Recurring chore", Assignee: []string{"m1"}, CreatedBy: "m1", Recurrence: "FREQ=DAILY",
			Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen})(d)
	})
	states := []struct {
		name  string
		id    string
		keys  []string
		title string
		post  func(Model) Model
	}{
		{"notes", "a1", nil, "Fix", nil},
		{"shared with breakdown", "s1", nil, "Pack", nil},
		{"recurring", "rec", nil, "Recu", nil},
		{"confirm", "a1", []string{"d"}, "Fix", nil},
		{"error line", "a1", nil, "Fix", func(m Model) Model { m.writeErr = "could not save: something went wrong"; return m.sync() }},
		{"scrolled", "a1", []string{"G"}, "Fix", nil},
	}
	for _, st := range states {
		for _, w := range sweepWidths {
			for _, h := range sweepHeights() {
				m := newW5(t, w, h, &fakeWriter{}, long)
				m = openTaskScreen(t, m, st.id)
				m, _ = do(m, st.keys...)
				if st.post != nil {
					m = st.post(m)
				}
				v := view(m)
				label := fmt.Sprintf("%s %dx%d", st.name, w, h)
				frameOK(t, label, v, w, h)
				if !strings.Contains(v, st.title) {
					t.Errorf("%s: title not visible:\n%s", label, v)
				}
				if t.Failed() {
					return
				}
			}
		}
	}
}

func TestEditScreenLayoutSweep(t *testing.T) {
	if testing.Short() {
		t.Skip("exhaustive layout sweep: runs without -short")
	}
	long := all(withNotes, func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "a1" {
				d.Tasks[i].Notes += "\n\n" + longNotes(30) + strings.Repeat("wordy ", 40)
			}
		}
		setTask(domain.Task{ID: "rec", Title: "Recurring chore", Assignee: []string{"m1"}, CreatedBy: "m1", Recurrence: "FREQ=DAILY",
			Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen})(d)
	})
	states := []struct {
		name  string
		id    string
		keys  []string
		title string
		post  func(Model) Model
	}{
		{"fresh", "a1", nil, "Fix", nil},
		{"for focused", "a1", []string{"tab"}, "Fix", nil},
		{"date chip focused", "a1", []string{"tab", "tab"}, "Fix", nil},
		{"at focused", "a1", []string{"tab", "tab", "tab", "0", "9"}, "Fix", nil},
		{"notes focused", "a1", []string{"tab", "tab", "tab", "tab"}, "Fix", nil},
		{"recurring", "rec", nil, "Recu", nil},
		{"message", "a1", []string{"backspace", "enter"}, "", nil}, // title emptied below
		{"error line", "a1", nil, "Fix", func(m Model) Model { m.writeErr = "could not save: something went wrong"; return m.sync() }},
	}
	for _, st := range states {
		for _, w := range sweepWidths {
			for _, h := range sweepHeights() {
				m := newW5(t, w, h, &fakeWriter{}, long)
				m = cursorTo(t, m, st.id)
				m, _ = do(m, "enter", "e")
				if st.name == "message" {
					for i := 0; i < 20; i++ {
						m, _ = do(m, "backspace")
					}
					m, _ = do(m, "enter")
				} else {
					m, _ = do(m, st.keys...)
				}
				if st.post != nil {
					m = st.post(m)
				}
				v := view(m)
				label := fmt.Sprintf("%s %dx%d", st.name, w, h)
				frameOK(t, label, v, w, h)
				if st.title != "" && !strings.Contains(v, st.title) {
					t.Errorf("%s: title not visible:\n%s", label, v)
				}
				if st.name == "message" && !strings.Contains(v, "title") {
					t.Errorf("%s: no message:\n%s", label, v)
				}
				if t.Failed() {
					return
				}
			}
		}
	}
}

// ---- goldens -----------------------------------------------------------------------------

func TestGoldenStep5(t *testing.T) {
	fw := &fakeWriter{}
	m := openTaskScreen(t, newW5(t, 80, 24, fw, withNotes), "a1")
	golden(t, "task_80x24.golden", view(m))
	golden(t, "task_delete_80x24.golden", view(go5(m, "d")))
	m, _ = do(m, "e")
	golden(t, "edit_80x24.golden", view(m))
	// shared task, creator's view
	golden(t, "task_shared_80x24.golden", view(openTaskScreen(t, newW5(t, 80, 24, fw, nil), "s1")))
}

func TestTodayFooterOffersEditWhenThereIsRoom(t *testing.T) {
	m := newW5(t, 120, 24, &fakeWriter{}, nil)
	if f := lastLine(m); !strings.Contains(f, "e edit") || !strings.Contains(f, "space done") {
		t.Errorf("120-col footer %q", f)
	}
}

func TestKeymapContextsForTheNewScreens(t *testing.T) {
	km := keymap.Default(3)
	for _, c := range []struct {
		ctx  keymap.Context
		keys []string
		not  []string
	}{
		{keymap.CtxTask, []string{"space", "e", "d", "esc", "j", "k"}, []string{"y", "enter", "tab"}},
		{keymap.CtxConfirm, []string{"y", "n", "esc"}, []string{"space", "e", "d", "j"}},
		{keymap.CtxEdit, []string{"tab", "enter", "esc", "ctrl+e", "left", "right", " "}, []string{"q", "1", "?", "a"}},
	} {
		k := km.For(c.ctx)
		for _, key := range c.keys {
			if !matchesAny(k, key) {
				t.Errorf("ctx %v does not bind %q", c.ctx, key)
			}
		}
		for _, key := range c.not {
			if matchesAny(k, key) {
				t.Errorf("ctx %v binds %q", c.ctx, key)
			}
		}
	}
}

func matchesAny(km keymap.Map, k string) bool {
	msg := k5(k)
	if k == " " {
		msg = k5("space")
	}
	for _, b := range km.ShortHelp() {
		for _, key := range b.Keys() {
			if key == msg.String() && b.Enabled() {
				return true
			}
		}
	}
	for _, b := range []interface {
		Keys() []string
		Enabled() bool
	}{km.Up, km.Down, km.Quit, km.Person, km.Help, km.Add, km.Open, km.Yes, km.No, km.Back, km.Edit, km.Delete,
		km.QANext, km.QASave, km.QACancel, km.QALeft, km.QARight, km.QAToggle, km.EditNotes, km.Toggle} {
		for _, key := range b.Keys() {
			if key == msg.String() && b.Enabled() {
				return true
			}
		}
	}
	return false
}
