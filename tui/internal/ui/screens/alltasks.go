package screens

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/widgets"
)

// Group is one heading of the All tasks list with its tasks (a port of the
// groups AllTasksView.tsx builds).
type Group struct {
	Key   string // "no-date" or the space-local day, yyyy-MM-dd
	Label string // NO DATE, THU 24 SEP, YESTERDAY, TODAY, TOMORROW
	IsDay bool   // a dated group
	IsNow bool   // the TODAY group (drawn in accent)
	Tasks []domain.Task
}

// GroupTasksFor ports the grouping of AllTasksView.tsx: every task relevant
// to member (assigned or created by them) is placed under the space-local
// calendar day of domain.EffectiveDueFor (so a task finished days late sits
// under the day it was done, and a shared task I finished sits under my own
// completion), oldest day first. Tasks with no due date form a NO DATE group
// that comes before all the days, as in the web view. Labels are TODAY /
// YESTERDAY / TOMORROW (compared as calendar days, so DST nights cannot
// shift them) or `THU 24 SEP`.
//
// A task whose effective due cannot be parsed is treated as having no date
// (the web view would throw).
func GroupTasksFor(tasks []domain.Task, member domain.MemberID, tz string, now time.Time) []Group {
	loc, err := domain.LoadHouseholdLocation(tz)
	if err != nil || loc == nil {
		loc = time.UTC
	}
	type dated struct {
		t  domain.Task
		at time.Time
	}
	var noDate []domain.Task
	var ds []dated
	for _, tk := range tasks {
		if !domain.IsRelevantToMember(tk, member) {
			continue
		}
		if tk.Due == "" {
			noDate = append(noDate, tk)
			continue
		}
		at, ok := domain.ParsePBTime(domain.EffectiveDueFor(tk, member))
		if !ok {
			noDate = append(noDate, tk)
			continue
		}
		ds = append(ds, dated{tk, at})
	}
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].at.Before(ds[j].at) })

	todayKey := now.In(loc).Format("2006-01-02")
	yesterdayKey := domain.AddDaysToKey(todayKey, -1)
	tomorrowKey := domain.AddDaysToKey(todayKey, 1)

	var groups []Group
	if len(noDate) > 0 {
		groups = append(groups, Group{Key: "no-date", Label: "NO DATE", Tasks: noDate})
	}
	var last *Group
	for _, d := range ds {
		key := d.at.In(loc).Format("2006-01-02")
		if last == nil || last.Key != key {
			label := strings.ToUpper(d.at.In(loc).Format("Mon 2 Jan"))
			switch key {
			case todayKey:
				label = "TODAY"
			case yesterdayKey:
				label = "YESTERDAY"
			case tomorrowKey:
				label = "TOMORROW"
			}
			groups = append(groups, Group{Key: key, Label: label, IsDay: true, IsNow: key == todayKey})
			last = &groups[len(groups)-1]
		}
		last.Tasks = append(last.Tasks, d.t)
	}
	return groups
}

// startGroup is the group the cursor opens on, like the web's scrollIntoView
// target: the TODAY group, else the nearest upcoming day, else the latest
// past day (the last one). -1 when there is no dated group.
func startGroup(groups []Group, todayKey string) int {
	for i, g := range groups {
		if g.IsDay && g.Key == todayKey {
			return i
		}
	}
	for i, g := range groups {
		if g.IsDay && g.Key > todayKey {
			return i
		}
	}
	for i := len(groups) - 1; i >= 0; i-- {
		if groups[i].IsDay {
			return i
		}
	}
	return -1
}

type allRow struct {
	task  domain.Task
	group int  // index into AllTasks.groups
	first bool // first task of its group: its heading sits on the line above
}

// Filter lifetime: the `/` filter belongs to one opening of the view. It
// survives opening a task (or Help) and coming back with esc, and it is
// dropped, with the cursor going back to today, when the view is left with A
// or by switching person (Today.setAll discards the view while it is not
// showing).
//
// AllTasks is the §5.3 view of one member's tab: every task of theirs, past
// and future, under day headings. It is a mode of Today, which draws the
// chrome around it; this type owns the list, its cursor, scrolling and the
// `/` filter.
type AllTasks struct {
	p      Props
	groups []Group // every group, filter not applied
	rows   []allRow
	cur    int // index into rows
	off    int // first visible line (headings count as lines)
	fresh  bool
	ready  bool // built by NewAllTasks (the zero value is "not showing")
	boxH   int  // the box's height, set by Today's layout

	filter textinput.Model
	typing bool

	todayKey string
	member   domain.MemberID

	// lineStart[i] is the line row i is drawn on (a heading line comes before
	// each group's first row); nLines is the total. Built by filtered(), so
	// scrolling is O(log n) however long the list.
	lineStart []int
	nLines    int
	timeW     int // width of the time column: set when any task is timed
}

func newFilterInput() textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = "type to filter by title"
	ti.Cursor.SetMode(cursor.CursorStatic)
	ti.CharLimit = 80
	return ti
}

// NewAllTasks returns the view in its just-opened state.
func NewAllTasks() AllTasks { return AllTasks{fresh: true, ready: true, filter: newFilterInput()} }

// pristine reports whether the view is still just opened (nothing to lose by
// discarding it).
func (a AllTasks) pristine() bool { return a.fresh && !a.typing && a.filter.Value() == "" }

// Typing reports whether the filter input has the keyboard.
func (a AllTasks) Typing() bool { return a.typing }

// Query is the filter text.
func (a AllTasks) Query() string { return a.filter.Value() }

// Filtering reports whether a filter is typed or applied.
func (a AllTasks) Filtering() bool { return a.typing || a.query() != "" }

func (a AllTasks) query() string { return strings.TrimSpace(a.filter.Value()) }

// Groups is every group (the filter not applied).
func (a AllTasks) Groups() []Group { return a.groups }

// Tasks is the visible tasks in display order (the filter applied).
func (a AllTasks) Tasks() []domain.Task {
	out := make([]domain.Task, len(a.rows))
	for i, r := range a.rows {
		out[i] = r.task
	}
	return out
}

// Cursor is the index of the highlighted task within Tasks.
func (a AllTasks) Cursor() int { return a.cur }

// Offset is the first visible line.
func (a AllTasks) Offset() int { return a.off }

func (a AllTasks) cursorTask() (domain.Task, bool) {
	if a.cur >= 0 && a.cur < len(a.rows) {
		return a.rows[a.cur].task, true
	}
	return domain.Task{}, false
}

// SetProps recomputes the groups from shared state. The cursor stays on its
// task when the data changes (a toggled task moves to its completion day);
// when the person changes, or the view was just opened, it starts on today.
func (a AllTasks) SetProps(p Props) AllTasks {
	if p.Viewing != a.member {
		a.fresh = true
	}
	prev, hadPrev := a.cursorTask()
	a.p, a.member = p, p.Viewing
	loc, err := domain.LoadHouseholdLocation(p.Timezone)
	if err != nil || loc == nil {
		loc = time.UTC
	}
	a.todayKey = p.Now.In(loc).Format("2006-01-02")
	a.groups = GroupTasksFor(p.Tasks, p.Viewing, p.Timezone, p.Now)
	a = a.filtered()
	switch {
	case a.fresh:
		a = a.placeAtStart()
	case hadPrev:
		a = a.relocate(prev)
	}
	return a.clamp()
}

// filtered rebuilds rows from groups and the filter text.
func (a AllTasks) filtered() AllTasks {
	q := strings.ToLower(a.query())
	a.rows = a.rows[:0:0]
	for gi, g := range a.groups {
		first := true
		for _, tk := range g.Tasks {
			if q != "" && !strings.Contains(strings.ToLower(tk.Title), q) {
				continue
			}
			a.rows = append(a.rows, allRow{task: tk, group: gi, first: first})
			first = false
		}
	}
	a.lineStart = make([]int, len(a.rows))
	n := 0
	for i, r := range a.rows {
		if r.first {
			n++ // the heading line
		}
		a.lineStart[i] = n
		n++
	}
	a.nLines = n
	a.timeW = 0
	for _, g := range a.groups {
		for _, tk := range g.Tasks {
			if a.rowFor(tk).Time != "" {
				a.timeW = widgets.TimeWidth
				break
			}
		}
		if a.timeW > 0 {
			break
		}
	}
	return a
}

// placeAtStart puts the cursor on the first task of the start group and
// scrolls that group's heading to the top, like the web's scrollIntoView.
func (a AllTasks) placeAtStart() AllTasks {
	a.fresh = false
	a.cur, a.off = 0, 0
	if gi := startGroup(a.groups, a.todayKey); gi >= 0 {
		for i, r := range a.rows {
			if r.group == gi {
				a.cur = i
				break
			}
		}
	}
	if a.cur < len(a.rows) && a.rows[a.cur].first {
		a.off = a.lineOf(a.cur) - 1
	}
	return a
}

// relocate keeps the cursor on the task it was on. A task that is gone
// leaves the index where it was; clamp pulls it into range.
func (a AllTasks) relocate(prev domain.Task) AllTasks {
	for i, r := range a.rows {
		if r.task.ID == prev.ID {
			a.cur = i
			return a
		}
	}
	return a
}

// lineOf is the line a row is drawn on.
func (a AllTasks) lineOf(row int) int {
	if row < 0 || row >= len(a.lineStart) {
		return 0
	}
	return a.lineStart[row]
}

func (a AllTasks) lineCount() int { return a.nLines }

// rowAt returns the first row drawn on or after line (len(rows) if none).
func (a AllTasks) rowAt(line int) int {
	return sort.SearchInts(a.lineStart, line)
}

// Layout rule, shared by scrolling and drawing: the filter text gets its own
// body line only when the box has room for it and at least two list lines
// (one task and the heading pinned above it). In a smaller box the filter is
// shown in the box title instead, so the list keeps every row it can; and
// with a single list line the group heading goes in the title too, so no
// visible task is ever without its group.
func (a AllTasks) filterInBody(boxH int) bool {
	return a.Filtering() && boxH-2 >= 3
}

// bodyRows is how many lines of the box body show list lines.
func (a AllTasks) bodyRows(boxH int) int {
	n := max(boxH-2, 0)
	if a.filterInBody(boxH) {
		n--
	}
	return max(n, 0)
}

// SetHeight is told how tall the box is (borders included), so scrolling can
// keep the cursor visible. Today calls it from its own clamp.
func (a AllTasks) SetHeight(h int) AllTasks {
	a.boxH = h
	return a
}

// clampTo keeps cur in range and the cursor inside the window of vis lines.
// When the window starts on a task (its group's heading is above it), that
// heading is pinned to the window's first line in the task's place, so every
// row on screen is under the heading that says what group it is in; the
// cursor is never the line that gets replaced.
func (a AllTasks) clampTo(vis int) AllTasks {
	if len(a.rows) == 0 {
		a.cur, a.off = 0, 0
		return a
	}
	a.cur = min(max(a.cur, 0), len(a.rows)-1)
	vis = max(vis, 1)
	l := a.lineOf(a.cur)
	if l < a.off {
		a.off = l
	}
	if l >= a.off+vis {
		a.off = l - vis + 1
	}
	a.off = min(max(a.off, 0), max(a.lineCount()-vis, 0))
	if vis >= 2 && a.pinned() && l == a.off {
		a.off-- // the line above the cursor is its heading, or a task the pinned heading replaces
	}
	return a
}

// pinned reports whether the window's first line is a task, so the group's
// heading is drawn in its place.
func (a AllTasks) pinned() bool {
	if a.off <= 0 {
		return false
	}
	i := a.rowAt(a.off)
	return i < len(a.rows) && a.lineStart[i] == a.off
}

// clamp is clampTo for the height the last SetProps was given.
func (a AllTasks) clamp() AllTasks { return a.clampTo(a.bodyRows(a.boxH)) }

// ---- keys ----------------------------------------------------------------

// Update handles a key. km is the keymap of CtxAll, or CtxFilter while
// Typing; the root picks it, and also decides what is a global key.
func (a AllTasks) Update(msg tea.KeyMsg, km keymap.Map) (AllTasks, Intent) {
	var in Intent
	if a.typing {
		return a.updateTyping(msg, km)
	}
	if tk, ok := a.cursorTask(); ok {
		switch {
		case key.Matches(msg, km.Open):
			in.Open = &tk
			return a, in
		case key.Matches(msg, km.Edit):
			in.Edit = &tk
			return a, in
		case key.Matches(msg, km.Toggle):
			if !domain.IsObserverRow(tk, a.p.Viewing) {
				in.Toggle = &tk
			}
			return a, in
		}
	}
	switch {
	case key.Matches(msg, km.Filter):
		a.typing = true
		a.filter.Focus()
		a.filter.CursorEnd()
	case key.Matches(msg, km.FilterOff):
		a = a.clearFilter()
	default:
		a.cur = move(msg, km, a.cur, len(a.rows))
	}
	return a.clamp(), in
}

func (a AllTasks) clearFilter() AllTasks {
	prev, had := a.cursorTask()
	a.filter.SetValue("")
	a.filter.Blur()
	a.typing = false
	a = a.filtered()
	if had {
		a = a.relocate(prev)
	}
	return a.clamp()
}

func (a AllTasks) updateTyping(msg tea.KeyMsg, km keymap.Map) (AllTasks, Intent) {
	var in Intent
	switch {
	case key.Matches(msg, km.FilterClear):
		return a.clearFilter(), in
	case key.Matches(msg, km.FilterKeep):
		a.typing = false
		a.filter.Blur()
		return a.clamp(), in
	case key.Matches(msg, km.Down):
		a.cur++
	case key.Matches(msg, km.Up):
		a.cur--
	default:
		prev, had := a.cursorTask()
		before := a.filter.Value()
		a.filter, _ = a.filter.Update(msg)
		if a.filter.Value() != before { // live: the list follows every keystroke
			a = a.filtered()
			a.cur = 0
			if had {
				a = a.relocate(prev)
			}
			a.off = 0
		}
	}
	return a.clamp(), in
}

// Reveal puts the cursor on task id when it is visible, and says whether it
// did.
func (a AllTasks) Reveal(id domain.TaskID) (AllTasks, bool) {
	for i, r := range a.rows {
		if r.task.ID == id {
			a.cur = i
			return a.clamp(), true
		}
	}
	return a, false
}

// ---- drawing ---------------------------------------------------------------

// Box draws the list in a box w wide and h tall (borders included).
func (a AllTasks) Box(w, h int) string {
	th := a.p.Theme
	vis := a.bodyRows(h)
	a = a.clampTo(vis)
	count := fmt.Sprintf("ALL · %d", len(a.rows))
	if a.query() != "" {
		total := 0
		for _, g := range a.groups {
			total += len(g.Tasks)
		}
		count = fmt.Sprintf("ALL · %d/%d", len(a.rows), total)
	}
	b := widgets.Box{Width: w, Height: h}
	inner := b.InnerWidth()
	inBody := a.filterInBody(h)

	// A cramped box carries what does not fit in its title: the group of the
	// one visible task, then the filter, then the count.
	label := count
	if !inBody {
		parts := []string{}
		if vis == 1 && len(a.rows) > 0 {
			parts = append(parts, a.groups[a.rows[a.rowAt(a.off)].group].Label)
		}
		if a.Filtering() {
			f := "/ " + a.filter.Value()
			if a.typing {
				f += "█"
			}
			parts = append(parts, f)
		}
		label = strings.Join(append(parts, count), " · ")
	}
	b.Label = label

	var body []string
	if inBody {
		body = append(body, a.filterLine(inner))
	}
	switch {
	case len(a.rows) == 0 && a.query() != "":
		body = append(body, "  "+th.Muted.Render("No tasks match."))
	case len(a.rows) == 0:
		body = append(body, "  "+th.Muted.Render("No tasks yet."))
	default:
		end := min(a.off+vis, a.nLines)
		hidden := a.off // lines above the window
		for l := a.off; l < end; l++ {
			i := a.rowAt(l)
			switch {
			case i < len(a.rows) && a.lineStart[i] == l: // a task line
				if l == a.off && vis >= 2 && l > 0 {
					body = append(body, a.headingText(a.rows[i].group)) // pinned in this task's place
					hidden++
				} else {
					body = append(body, widgets.RenderRow(th, a.rowFor(a.rows[i].task), inner, a.timeW, i == a.cur))
				}
			default: // the heading of row i
				body = append(body, a.headingText(a.rows[i].group))
			}
		}
		b.Hint, b.BottomHint = moreHints(a.rowAt(hidden), len(a.rows)-a.rowAt(end))
		// A cramped title keeps the whole top border: both hints go below.
		if !inBody && b.Hint != "" && lipgloss.Width(label)+lipgloss.Width(b.Hint)+8 > inner {
			b.BottomHint = strings.TrimSpace(b.Hint + "  " + b.BottomHint)
			b.Hint = ""
		}
	}
	b.Body = strings.Join(body, "\n")
	return b.Render(th)
}

// headingText is a group's heading line: dim, or accent for TODAY.
func (a AllTasks) headingText(group int) string {
	g := a.groups[group]
	st := a.p.Theme.Label
	if g.IsNow {
		st = a.p.Theme.Accented
	}
	return "  " + st.Render(g.Label)
}

// rowFor is the widget row for a task, from the viewed member's side. As on
// the web, the time shown is the effective one (a done task shows when it
// was finished).
func (a AllTasks) rowFor(tk domain.Task) widgets.Row {
	r := rowFor(a.p, tk, domain.IsObserverRow(tk, a.p.Viewing))
	if r.TimeLate || r.Was != "" { // late date / completion time, as on Today
		return r
	}
	r.Time = ""
	if tk.Due != "" && !tk.AllDay {
		r.Time = domain.FormatTaskTime(domain.EffectiveDueFor(tk, a.p.Viewing), a.p.Timezone)
	}
	return r
}

func (a AllTasks) filterLine(inner int) string {
	th := a.p.Theme
	if !a.typing {
		return " " + th.Accented.Render("/") + " " + th.Muted.Render(a.filter.Value())
	}
	ti := a.filter
	ti.Width = max(inner-4, 1)
	return " " + th.Accented.Render("/") + " " + ti.View()
}
