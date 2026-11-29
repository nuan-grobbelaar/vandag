package ui

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/style"
)

var update = flag.Bool("update", false, "rewrite golden files")

func TestMain(m *testing.M) {
	lipgloss.SetColorProfile(termenv.TrueColor) // emit ANSI even without a TTY
	os.Exit(m.Run())
}

// Wed 26 Nov 2025, 11:00 in Europe/Amsterdam.
var noon = time.Date(2025, 11, 26, 10, 0, 0, 0, time.UTC)

func fixture() Data {
	return Data{
		Household: domain.Household{ID: "h1", Name: "Home", Timezone: "Europe/Amsterdam"},
		Members: []domain.Member{
			{ID: "m1", Household: "h1", Name: "Alex", User: "u1", Sort: 1},
			{ID: "m2", Household: "h1", Name: "Kimberly", User: "u2", Sort: 2},
		},
		Tasks: []domain.Task{
			// timed, later today (23:19 local): the next-up task
			{ID: "t1", Title: "Test", Assignee: []string{"m1"}, CreatedBy: "m1", Due: "2025-11-26 22:19:00.000Z", Status: domain.StatusOpen},
			// timed, already past (09:30 local), undone: a list row, not next up
			{ID: "t0", Title: "Standup", Assignee: []string{"m1"}, CreatedBy: "m1", Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen},
			// anytime, overdue
			{ID: "a1", Title: "Fix light switch", Assignee: []string{"m1"}, CreatedBy: "m1", Due: "2025-09-25 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen},
			{ID: "a2", Title: "Take Out Paper Bin", Assignee: []string{"m1"}, CreatedBy: "m1", Due: "2025-10-09 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen},
			{ID: "a3", Title: "Take Out Trash", Assignee: []string{"m1"}, CreatedBy: "m1", Due: "2025-10-12 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen},
			// shared by both, Alex created it, Kimberly did her part: 1/2
			{ID: "s1", Title: "Pack bags", Assignee: []string{"m1", "m2"}, CreatedBy: "m1", Due: "2025-11-26 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen,
				CompletedBy: []domain.Completion{{Member: "m2", DoneAt: "2025-11-26 08:00:00.000Z"}}},
			// Alex created, Kimberly does it: Alex's "watching" drawer; Kimberly's own row
			{ID: "w1", Title: "Fix bike tyre", Assignee: []string{"m2"}, CreatedBy: "m1", Due: "2025-11-26 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen},
			// tomorrow, Alex
			{ID: "tm1", Title: "Book car service", Assignee: []string{"m1"}, CreatedBy: "m1", Due: "2025-11-27 08:00:00.000Z", Status: domain.StatusOpen},
			// inbox: two open unassigned + one done (must not count)
			{ID: "i1", Title: "Buy lightbulbs", CreatedBy: "m2", Due: "2025-11-26 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen},
			{ID: "i2", Title: "Call plumber", CreatedBy: "m1", Status: domain.StatusOpen},
			{ID: "i3", Title: "Old inbox thing", CreatedBy: "m1", Status: domain.StatusDone},
		},
	}
}

func plain(s string) string { return ansi.Strip(s) }

// newModel builds a loaded model at the given size and clock.
func newModel(t *testing.T, now time.Time, w, h int) Model {
	t.Helper()
	m := New(Config{
		Me:    "m1",
		Now:   func() time.Time { return now },
		Theme: style.Dark(),
		Load:  func(context.Context) (Data, error) { return fixture(), nil },
	})
	var next tea.Model = m
	next, _ = next.Update(tea.WindowSizeMsg{Width: w, Height: h})
	next, _ = next.Update(tasksLoadedMsg(fixture()))
	return next.(Model)
}

func press(m Model, keys ...string) Model {
	var cur tea.Model = m
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "ctrl+c":
			msg = tea.KeyMsg{Type: tea.KeyCtrlC}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "up":
			msg = tea.KeyMsg{Type: tea.KeyUp}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		cur, _ = cur.Update(msg)
	}
	return cur.(Model)
}

func view(m Model) string { return plain(m.View()) }

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if strings.TrimRight(string(want), "\n") != got {
		t.Errorf("%s differs from golden (run go test -update to accept):\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

func TestLoadingThenLoaded(t *testing.T) {
	m := New(Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark()})
	var cur tea.Model = m
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if v := plain(cur.View()); !strings.Contains(v, "Loading") {
		t.Fatalf("want loading line, got %q", v)
	}
	cur, _ = cur.Update(tasksLoadedMsg(fixture()))
	if v := plain(cur.View()); strings.Contains(v, "Loading") || !strings.Contains(v, "MY DAY") {
		t.Fatalf("want Today after load, got:\n%s", v)
	}
}

func TestInitRunsLoaderThroughMessages(t *testing.T) {
	m := New(Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(),
		Load: func(context.Context) (Data, error) { return fixture(), nil }})
	if msg := m.loadCmd()(); msg == nil {
		t.Fatal("nil msg")
	} else if _, ok := msg.(tasksLoadedMsg); !ok {
		t.Fatalf("got %T, want tasksLoadedMsg", msg)
	}
	if m.Init() == nil {
		t.Fatal("Init must return load + tick commands")
	}
}

func TestLoadErrorIsShown(t *testing.T) {
	m := New(Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(),
		Load: func(context.Context) (Data, error) { return Data{}, errors.New("pocketbase: HTTP 503") }})
	msg := m.loadCmd()()
	if _, ok := msg.(apiErrorMsg); !ok {
		t.Fatalf("got %T, want apiErrorMsg", msg)
	}
	var cur tea.Model = m
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	cur, _ = cur.Update(msg)
	v := plain(cur.View())
	if !strings.Contains(v, "COULD NOT LOAD") || !strings.Contains(v, "HTTP 503") {
		t.Fatalf("error not shown:\n%s", v)
	}
	// q still quits from the error screen
	if _, cmd := cur.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")}); cmd == nil {
		t.Fatal("q should quit from the error screen")
	}
}

func TestQuit(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	for _, msg := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune("q")}, {Type: tea.KeyCtrlC}} {
		_, cmd := m.Update(msg)
		if cmd == nil {
			t.Fatalf("%v: nil cmd", msg)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatalf("%v: cmd did not produce QuitMsg", msg)
		}
	}
}

func TestNextUpIsAnInlineRowBelowTheNowLine(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	if nu := m.today.NextUp(); nu == nil || nu.ID != "t1" {
		t.Fatalf("next up = %+v, want t1", nu)
	}
	// there is no pinned bar: 23:19 Test is a normal row of the list, in the
	// box, and the cursor starts on it
	rows := m.today.Rows()
	if rows[m.today.Cursor()].ID != "t1" {
		t.Fatalf("cursor starts on %q, want the next-up task", rows[m.today.Cursor()].ID)
	}
	var test string
	for _, l := range strings.Split(view(m), "\n") {
		if strings.Contains(l, "23:19   Test") {
			test = l
		}
	}
	if !strings.HasPrefix(test, "│┃ 23:19   Test") || !strings.HasSuffix(strings.TrimRight(test, " │"), "[ ]") {
		t.Fatalf("next-up row not found in the box: %q", test)
	}
	// with the cursor elsewhere the row carries the accent next-up bar
	m = press(m, "j")
	var bar string
	for _, l := range strings.Split(view(m), "\n") {
		if strings.Contains(l, "23:19   Test") {
			bar = l
		}
	}
	if !strings.HasPrefix(bar, "│▌ 23:19   Test") {
		t.Fatalf("next-up bar glyph missing: %q", bar)
	}
	// the three open late tasks lead the list; the past undone 09:30 task is a
	// plain row above the now line (which late rows do not count for), not next up
	if rows[0].ID != "a1" || rows[3].ID != "t0" || m.today.NowIndex() != 4 {
		t.Fatalf("rows[0]=%q rows[3]=%q now line before row %d", rows[0].ID, rows[3].ID, m.today.NowIndex())
	}

	// with a clock past 23:19 there is no next-up task
	late := time.Date(2025, 11, 26, 22, 30, 0, 0, time.UTC)
	m2 := newModel(t, late, 80, 24)
	if m2.today.NextUp() != nil {
		t.Fatalf("want no next-up after 23:19, got %+v", m2.today.NextUp())
	}
	if strings.Contains(m2.View(), "▌") {
		t.Fatal("no next-up task, so no next-up bar")
	}
}

func TestNextUpSkipsDoneTask(t *testing.T) {
	d := fixture()
	d.Tasks = append(d.Tasks, domain.Task{ID: "t2", Title: "Dentist", Assignee: []string{"m1"}, CreatedBy: "m1",
		Due: "2025-11-26 12:00:00.000Z", Status: domain.StatusDone, DoneAt: "2025-11-26 09:00:00.000Z"})
	d.Tasks = append(d.Tasks, domain.Task{ID: "t3", Title: "Call mum", Assignee: []string{"m1"}, CreatedBy: "m1",
		Due: "2025-11-26 14:00:00.000Z", Status: domain.StatusOpen})
	var cur tea.Model = newModel(t, noon, 80, 24)
	cur, _ = cur.Update(tasksLoadedMsg(d))
	m := cur.(Model)
	if nu := m.today.NextUp(); nu == nil || nu.ID != "t3" {
		t.Fatalf("next up = %+v, want t3 (Dentist is done)", nu)
	}
}

func TestTickRefreshesClock(t *testing.T) {
	clock := noon
	m := New(Config{Me: "m1", Now: func() time.Time { return clock }, Theme: style.Dark()})
	var cur tea.Model = m
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	cur, _ = cur.Update(tasksLoadedMsg(fixture()))
	if v := plain(cur.View()); !strings.Contains(v, "WED 26 NOV") || !strings.Contains(v, "┃ 23:19   Test") || !strings.Contains(v, "── 11:00 ─") {
		t.Fatalf("unexpected initial view:\n%s", v)
	}
	// time passes: 23:30 local on the 26th
	clock = time.Date(2025, 11, 26, 22, 30, 0, 0, time.UTC)
	cur, cmd := cur.Update(tickMsg(clock))
	if cmd == nil {
		t.Fatal("tick must re-arm itself")
	}
	// the now line crossed 23:19: it moved below Test and shows the new time
	v := plain(cur.View())
	i, j := strings.Index(v, "23:19   Test"), strings.Index(v, "── 23:30 ─")
	if i < 0 || j < i {
		t.Fatalf("now line should sit below 23:19 Test at 23:30:\n%s", v)
	}
	if strings.Contains(v, "── 11:00") || strings.Contains(v, "▌") {
		t.Fatalf("stale now line or next-up bar:\n%s", v)
	}
	if cur.(Model).today.NextUp() != nil {
		t.Fatal("next-up should be nil once 23:19 has passed")
	}
	// ...and past midnight the date rolls over
	clock = time.Date(2025, 11, 26, 23, 30, 0, 0, time.UTC) // 00:30 on the 27th
	cur, _ = cur.Update(tickMsg(clock))
	if v := plain(cur.View()); !strings.Contains(v, "THU 27 NOV") {
		t.Fatalf("date did not roll over:\n%s", v)
	}
}

func TestCursorMovesAndClamps(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	n := len(m.today.Rows())
	if n < 4 {
		t.Fatalf("fixture should have several rows, got %d", n)
	}
	if m.today.Cursor() != 4 { // the next-up task (23:19 Test), below three late rows and Standup
		t.Fatalf("cursor starts at %d", m.today.Cursor())
	}
	m = press(m, "g", "k") // clamped at the first task: there is nothing above it
	if m.today.Cursor() != 0 {
		t.Fatalf("cursor should rest on the first task: %d", m.today.Cursor())
	}
	m = press(m, "j")
	if m.today.Cursor() != 1 {
		t.Fatalf("j: cursor = %d", m.today.Cursor())
	}
	m = press(m, "down")
	if m.today.Cursor() != 2 {
		t.Fatalf("down: cursor = %d", m.today.Cursor())
	}
	m = press(m, "k")
	if m.today.Cursor() != 1 {
		t.Fatalf("k: cursor = %d", m.today.Cursor())
	}
	for i := 0; i < n+5; i++ {
		m = press(m, "j")
	}
	if m.today.Cursor() != n-1 {
		t.Fatalf("cursor should clamp at %d, got %d", n-1, m.today.Cursor())
	}
	// the cursor bar is drawn on the highlighted row's title
	title := m.today.Rows()[n-1].Title
	for _, l := range strings.Split(plain(m.View()), "\n") {
		if strings.Contains(l, title) && !strings.Contains(l, "┃") {
			t.Fatalf("cursor row %q has no accent bar: %q", title, l)
		}
	}
	if got := strings.Count(plain(m.View()), "┃"); got != 1 {
		t.Fatalf("want exactly one cursor bar, got %d", got)
	}
}

func TestGAndShiftG(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	n := len(m.today.Rows())
	m = press(m, "G")
	if m.today.Cursor() != n-1 {
		t.Fatalf("G: cursor = %d, want %d", m.today.Cursor(), n-1)
	}
	m = press(m, "g")
	if m.today.Cursor() != 0 {
		t.Fatalf("g: cursor = %d, want 0", m.today.Cursor())
	}
}

func TestCursorScrollsInShortTerminal(t *testing.T) {
	m := newModel(t, noon, 80, 16) // list box ~4 rows for 6 tasks
	m = press(m, "G")
	v := view(m)
	last := m.today.Rows()[len(m.today.Rows())-1].Title
	if !strings.Contains(v, last) {
		t.Fatalf("cursor row %q must be scrolled into view:\n%s", last, v)
	}
	m = press(m, "g")
	if v = view(m); !strings.Contains(v, m.today.Rows()[0].Title) || !strings.Contains(v, "more") {
		t.Fatalf("top row visible and a '↓ N more' hint expected:\n%s", v)
	}
}

func TestSwitchPerson(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	v1 := view(m)
	if !strings.Contains(v1, "MY DAY") || !strings.Contains(v1, "Fix light switch") {
		t.Fatalf("Alex view wrong:\n%s", v1)
	}
	m = press(m, "j", "j")
	m = press(m, "2")
	v2 := view(m)
	if !strings.Contains(v2, "KIMBERLY'S DAY") {
		t.Fatalf("2 should show Kimberly:\n%s", v2)
	}
	if strings.Contains(v2, "Fix light switch") || !strings.Contains(v2, "Fix bike tyre") {
		t.Fatalf("content did not change to Kimberly's tasks:\n%s", v2)
	}
	if m.today.Cursor() != 0 {
		t.Fatalf("cursor should reset on person switch, got %d", m.today.Cursor())
	}
	m = press(m, "1")
	if !strings.Contains(view(m), "MY DAY") {
		t.Fatal("1 should return to Alex")
	}
	// out-of-range digits are ignored
	m = press(m, "7")
	if !strings.Contains(view(m), "MY DAY") {
		t.Fatal("7 has no tab; viewing must not change")
	}
}

func TestInboxTabCountAndList(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	tabs := strings.Split(view(m), "\n")[1]
	for _, want := range []string{"1 ALEX", "2 KIMBERLY", "3 INBOX·2"} {
		if !strings.Contains(tabs, want) {
			t.Fatalf("tab row %q missing %q", tabs, want)
		}
	}
	m = press(m, "3")
	v := view(m)
	if !strings.Contains(v, "UNCLAIMED · ANYONE CAN TAKE") || !strings.Contains(v, "Buy lightbulbs") {
		t.Fatalf("inbox list missing:\n%s", v)
	}
	if strings.Contains(v, "WATCHING") {
		t.Fatalf("inbox tab should not show drawers:\n%s", v)
	}
}

func TestTomorrowDrawerHiddenBefore18AndShownAfter(t *testing.T) {
	before := time.Date(2025, 11, 26, 16, 59, 0, 0, time.UTC) // 17:59 Amsterdam
	m := newModel(t, before, 80, 24)
	v := view(m)
	if !strings.Contains(v, "TOMORROW") || !strings.Contains(v, "after 18:00") {
		t.Fatalf("drawer should say 'after 18:00':\n%s", v)
	}
	if strings.Contains(v, "Book car service") {
		t.Fatalf("tomorrow's task shown before 18:00:\n%s", v)
	}

	after := time.Date(2025, 11, 26, 17, 0, 0, 0, time.UTC) // 18:00 Amsterdam
	m = newModel(t, after, 80, 24)
	v = view(m)
	if !strings.Contains(v, "09:00") || !strings.Contains(v, "Book car service") || strings.Contains(v, "after 18:00") {
		t.Fatalf("tomorrow content missing after 18:00:\n%s", v)
	}
}

func TestWatchingDrawerShowsAssignee(t *testing.T) {
	v := view(newModel(t, noon, 80, 24))
	var line string
	for _, l := range strings.Split(v, "\n") {
		if strings.Contains(l, "Fix bike tyre") {
			line = l
		}
	}
	if line == "" || !strings.Contains(line, "KIMBERLY") {
		t.Fatalf("watching row should show the assignee, got %q in:\n%s", line, v)
	}
}

func TestLayoutExactSizes(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {60, 24}, {120, 40}, {40, 18}, {100, 14}, {80, 14}, {40, 12}, {20, 8}} {
		m := newModel(t, noon, sz[0], sz[1])
		for _, key := range []string{"", "G", "3", "?"} {
			if key != "" {
				m = press(m, key)
			}
			lines := strings.Split(view(m), "\n")
			if len(lines) != sz[1] {
				t.Errorf("%dx%d after %q: %d lines, want %d", sz[0], sz[1], key, len(lines), sz[1])
			}
			for i, l := range lines {
				if w := lipgloss.Width(l); w > sz[0] {
					t.Errorf("%dx%d after %q: line %d is %d wide: %q", sz[0], sz[1], key, i, w, l)
				}
			}
		}
	}
}

// Footer and quick-add bar must survive however short the terminal is.
func TestShortTerminalsKeepFooterAndQuickAdd(t *testing.T) {
	for _, c := range []struct {
		w, h   int
		footer string
	}{{80, 14, "q quit"}, {40, 12, "j/k"}, {20, 8, "j/k"}} {
		out := view(newModel(t, noon, c.w, c.h))
		lines := strings.Split(out, "\n")
		if len(lines) != c.h {
			t.Fatalf("%dx%d: %d lines", c.w, c.h, len(lines))
		}
		if !strings.Contains(lines[len(lines)-1], c.footer) {
			t.Errorf("%dx%d: footer missing from last line:\n%s", c.w, c.h, out)
		}
		if !strings.Contains(lines[len(lines)-3], "QUICK ADD") || !strings.HasPrefix(lines[len(lines)-4], "┌") {
			t.Errorf("%dx%d: quick-add bar missing or cut:\n%s", c.w, c.h, out)
		}
	}
	// priority: at 80x14 the list shrinks, drawers go before the rule.
	out := view(newModel(t, noon, 80, 14))
	if !strings.Contains(out, "TODAY") || !strings.Contains(out, "23:19   Test") || !strings.Contains(out, "───") {
		t.Errorf("80x14 should keep the list, the next-up task and the rule:\n%s", out)
	}
	if strings.Contains(out, "WATCHING") {
		t.Errorf("80x14 should have dropped the drawers:\n%s", out)
	}
}

func TestTinyTerminalsNeverOverflow(t *testing.T) {
	for w := 1; w <= 24; w++ {
		for h := 1; h <= 8; h++ {
			for _, loaded := range []bool{false, true} {
				m := New(Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark()})
				var cur tea.Model = m
				cur, _ = cur.Update(tea.WindowSizeMsg{Width: w, Height: h})
				if loaded {
					cur, _ = cur.Update(tasksLoadedMsg(fixture()))
				}
				lines := strings.Split(plain(cur.View()), "\n")
				if w < 20 || h < 6 {
					if lines[0] == "" && w >= 2 {
						t.Errorf("%dx%d: expected too-small message", w, h)
					}
				}
				if loaded && len(lines) != h {
					t.Errorf("%dx%d: %d lines, want %d", w, h, len(lines), h)
				}
				for i, l := range lines {
					if lipgloss.Width(l) > w {
						t.Errorf("%dx%d loaded=%v: line %d is %d wide: %q", w, h, loaded, i, lipgloss.Width(l), l)
					}
				}
			}
		}
	}
	if v := view(newModel(t, noon, 19, 24)); !strings.HasPrefix(v, "terminal too small\n") {
		t.Errorf("19 cols should show the too-small line, got %q", v)
	}
	if v := view(newModel(t, noon, 10, 24)); !strings.HasPrefix(v, "terminal t…\n") && !strings.HasPrefix(v, "terminal …\n") {
		t.Errorf("10 cols should truncate the too-small line, got %q", v)
	}
}

func TestCursorOnNextUpRowStaysLegibleAndNeverLeavesTasks(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	// cursor on the next-up row: the thick cursor edge, the accent text, and
	// exactly one cursor mark
	if strings.Count(view(m), "┃") != 1 || strings.Contains(view(m), "▌") {
		t.Fatalf("one cursor edge and no separate next-up bar expected:\n%s", view(m))
	}
	if !strings.Contains(m.View(), "243;220;127") { // accent still drawn
		t.Fatal("next-up row lost its accent")
	}
	// k walks up over the now line to the 09:30 task
	m = press(m, "k")
	if m.today.Cursor() != 3 || !strings.Contains(line(m, "Standup"), "┃") {
		t.Fatalf("k: cursor = %d", m.today.Cursor())
	}
	m = press(m, "g", "k")
	if m.today.Cursor() != 0 {
		t.Fatal("cannot go above the first task")
	}
	// the next-up row is marked with ▌ while the cursor is elsewhere
	if !strings.Contains(line(m, "Test"), "▌") {
		t.Fatalf("next-up bar missing:\n%s", view(m))
	}

	// no next-up task: the cursor starts on the first task
	late := newModel(t, time.Date(2025, 11, 26, 22, 30, 0, 0, time.UTC), 80, 24)
	if late.today.Cursor() != 0 {
		t.Fatalf("no next-up, cursor = %d", late.today.Cursor())
	}
	// a tick that moves the now line past the cursor's task leaves the cursor on that task
	m = press(newModel(t, noon, 80, 24), "j", "j")
	id := m.today.Rows()[m.today.Cursor()].ID
	clock := time.Date(2025, 11, 26, 22, 30, 0, 0, time.UTC)
	m.cfg.Now = func() time.Time { return clock }
	var cur tea.Model = m
	cur, _ = cur.Update(tickMsg(clock))
	if mm := cur.(Model); mm.today.Rows()[mm.today.Cursor()].ID != id {
		t.Fatal("the cursor must stay on its task when the line moves")
	}
}

func TestScrolledListShowsUpAndDownHints(t *testing.T) {
	m := press(newModel(t, noon, 80, 16), "g")
	if v := view(m); strings.Contains(v, "↑") {
		t.Fatalf("no up hint at the top:\n%s", v)
	}
	m = press(m, "G")
	v := view(m)
	if !strings.Contains(v, "↑ ") || !strings.Contains(v, " more") {
		t.Fatalf("scrolled list should show ↑ N more:\n%s", v)
	}
	if !strings.Contains(strings.Split(v, "\n")[3], "↑ ") && !strings.Contains(v, "─ ↑ 1 more") && !strings.Contains(v, "↑ 2 more") && !strings.Contains(v, "↑ 3 more") {
		t.Fatalf("up hint not on the top border:\n%s", v)
	}
}

func TestRefreshErrorKeepsData(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	var cur tea.Model = m
	cur, _ = cur.Update(apiErrorMsg{err: errors.New("network down")})
	v := plain(cur.View())
	if !strings.Contains(v, "Fix light switch") || !strings.Contains(v, "MY DAY") {
		t.Fatalf("data must stay on screen:\n%s", v)
	}
	lines := strings.Split(v, "\n")
	if len(lines) != 24 || !strings.Contains(lines[22], "network down") || !strings.Contains(lines[23], "q quit") {
		t.Fatalf("error line should sit just above the footer:\n%s", v)
	}
	if strings.Contains(v, "COULD NOT LOAD") {
		t.Fatal("first-load box must not appear after a successful load")
	}
	// a later successful load clears it
	cur, _ = cur.Update(tasksLoadedMsg(fixture()))
	if strings.Contains(plain(cur.View()), "network down") {
		t.Fatal("error should clear after a good load")
	}
}

func TestHouseholdTimezoneNotProcessTimezone(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("TZ", "America/Los_Angeles")
	old := time.Local
	time.Local = la // time.Local is cached at startup; set it explicitly
	t.Cleanup(func() { time.Local = old })

	// 23:30Z: Amsterdam is already Thu 27 Nov 00:30, Los Angeles is Wed 26 15:30.
	m := newModel(t, time.Date(2025, 11, 26, 23, 30, 0, 0, time.UTC), 80, 24)
	if v := view(m); !strings.Contains(v, "THU 27 NOV") || strings.Contains(v, "WED 26 NOV") {
		t.Fatalf("header date should follow Amsterdam:\n%s", v)
	}
	// 17:30Z: Amsterdam 18:30 (Tomorrow shown), Los Angeles 09:30.
	m = newModel(t, time.Date(2025, 11, 26, 17, 30, 0, 0, time.UTC), 80, 24)
	if v := view(m); !strings.Contains(v, "Book car service") || strings.Contains(v, "after 18:00") {
		t.Fatalf("18:00 cutoff should follow Amsterdam:\n%s", v)
	}
	// 16:30Z: Amsterdam 17:30 -> hidden even though it is 08:30 in LA.
	m = newModel(t, time.Date(2025, 11, 26, 16, 30, 0, 0, time.UTC), 80, 24)
	if v := view(m); strings.Contains(v, "Book car service") {
		t.Fatalf("tomorrow must stay hidden before 18:00 Amsterdam:\n%s", v)
	}
}

func TestInvalidHouseholdTimezoneMarker(t *testing.T) {
	good := view(newModel(t, noon, 80, 24))
	if strings.Contains(good, "tz?") {
		t.Fatal("valid timezone must not show the marker")
	}
	d := fixture()
	d.Household.Timezone = "Mars/Olympus"
	var cur tea.Model = newModel(t, noon, 80, 24)
	cur, _ = cur.Update(tasksLoadedMsg(d))
	v := plain(cur.View())
	if !strings.Contains(strings.Split(v, "\n")[0], "WED 26 NOV tz?") {
		t.Fatalf("header should flag the bad timezone:\n%s", v)
	}
}

func TestDrawersSideBySideAt80AndStackedAt60(t *testing.T) {
	wide := strings.Split(view(newModel(t, noon, 80, 24)), "\n")
	var both, stackedW, stackedT int
	for i, l := range wide {
		if strings.Contains(l, "WATCHING") && strings.Contains(l, "TOMORROW") {
			both++
		}
		_ = i
	}
	if both != 1 {
		t.Fatalf("80 cols: drawers should share a line:\n%s", strings.Join(wide, "\n"))
	}
	narrow := strings.Split(view(newModel(t, noon, 60, 24)), "\n")
	for i, l := range narrow {
		if strings.Contains(l, "WATCHING") && strings.Contains(l, "TOMORROW") {
			t.Fatalf("60 cols: drawers must stack, but share line %d: %q", i, l)
		}
		if strings.Contains(l, "WATCHING") {
			stackedW = i
		}
		if strings.Contains(l, "TOMORROW") {
			stackedT = i
		}
	}
	if stackedW == 0 || stackedT <= stackedW {
		t.Fatalf("60 cols: TOMORROW must be below WATCHING (%d, %d)", stackedW, stackedT)
	}
}

func TestHelpKeyOpensTheHelpScreenAndClosesIt(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	short := view(m)
	for _, want := range []string{"j/k", "move", "1-3", "person", "A", "all tasks", "?", "help", "q", "quit"} {
		if !strings.Contains(short, want) {
			t.Fatalf("footer missing %q:\n%s", want, short)
		}
	}
	m = press(m, "?")
	if m.screen != ScreenHelp || !strings.Contains(view(m), "KEYS") {
		t.Fatalf("? should open the Help screen (screen %v):\n%s", m.screen, view(m))
	}
	if len(strings.Split(view(m), "\n")) != 24 {
		t.Fatal("height must stay exact on the Help screen")
	}
	m = press(m, "?")
	if m.screen != ScreenToday || strings.Contains(view(m), "KEYS") {
		t.Fatal("second ? should close it")
	}
}

func TestGolden(t *testing.T) {
	golden(t, "today_80x24.golden", view(newModel(t, noon, 80, 24)))
	golden(t, "today_60x24.golden", view(newModel(t, noon, 60, 24)))
	evening := time.Date(2025, 11, 26, 17, 30, 0, 0, time.UTC)
	golden(t, "today_80x24_evening.golden", view(newModel(t, evening, 80, 24)))
	// the cursor on a row above the now line: the next-up row shows its accent bar
	golden(t, "today_80x24_nextup_bar.golden", view(press(newModel(t, noon, 80, 24), "k")))
	// a long day opens scrolled to the now line
	golden(t, "today_60x24_long.golden", view(dayModel(t, "11:00", 60, 24, longDay(15, "m1")...)))
}
