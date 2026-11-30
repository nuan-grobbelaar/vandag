package screens

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/style"
)

// UpdatesProps is the shared state the root hands to the Updates screen.
type UpdatesProps struct {
	Keys     keymap.Map // the key names the hints show (zero: the defaults)
	Theme    *style.Theme
	Members  []domain.Member
	Tasks    []domain.Task // the new tasks (domain.NewTasksFor), any order
	Timezone string
	Me       domain.MemberID
	Now      time.Time
	Crumb    string // the breadcrumb before UPDATES, e.g. "ALEX'S DAY /"
	Width    int
	Height   int
	Footer   string
	Status   string
	// Pending is the set of task ids with a queued write (the SYNC badge).
	Pending map[domain.TaskID]bool
}

// UpdatesIntent is what a key press asks the root to do.
type UpdatesIntent struct {
	Open  *domain.Task
	Claim *domain.Task
	Back  bool // esc: go back and mark everything seen
}

// Updates is the §5.5 screen (port of UpdatesView.tsx): the tasks someone
// else added to you or to the inbox since you last looked, newest first, two
// lines each.
type Updates struct {
	p      UpdatesProps
	loc    *time.Location
	sorted []domain.Task
	cur    int
	off    int // first visible row
}

// NewUpdates opens the screen with the cursor on the first row.
func NewUpdates() Updates { return Updates{} }

// SortNewestFirst orders tasks by created time, newest first; equal times
// keep their order (UpdatesView.tsx).
func SortNewestFirst(ts []domain.Task) []domain.Task {
	out := append([]domain.Task(nil), ts...)
	at := func(t domain.Task) time.Time { v, _ := domain.ParsePBTime(t.Created); return v }
	sort.SliceStable(out, func(i, j int) bool { return at(out[i]).After(at(out[j])) })
	return out
}

// Tasks is the rows in display order.
func (u Updates) Tasks() []domain.Task { return u.sorted }

// Cursor is the index of the highlighted row.
func (u Updates) Cursor() int { return u.cur }

func (u Updates) cursorTask() (domain.Task, bool) {
	if u.cur >= 0 && u.cur < len(u.sorted) {
		return u.sorted[u.cur], true
	}
	return domain.Task{}, false
}

// SetProps takes the shared state. The cursor stays on its task when the list
// changes under it.
func (u Updates) SetProps(p UpdatesProps) Updates {
	prev, had := u.cursorTask()
	u.p = p
	var err error
	u.loc, err = domain.LoadHouseholdLocation(p.Timezone)
	if err != nil || u.loc == nil {
		u.loc = time.UTC
	}
	u.sorted = SortNewestFirst(p.Tasks)
	if had {
		for i, t := range u.sorted {
			if t.ID == prev.ID {
				u.cur = i
			}
		}
	}
	return u.clamp()
}

type updatesLayout struct {
	header, rule bool
	boxH         int
	footerH      int
	statusH      int
}

func (u Updates) layout() updatesLayout {
	l := updatesLayout{footerH: max(lipgloss.Height(u.p.Footer), 1)}
	if u.p.Status != "" {
		l.statusH = 1
	}
	budget := u.p.Height - l.footerH - l.statusH
	if budget >= 1 {
		l.header = true
		budget--
	}
	if budget >= 3+1 { // the rule only when the box keeps its minimum
		l.rule = true
		budget--
	}
	if budget >= 3 {
		l.boxH = budget
	}
	return l
}

// rowH is how many lines a row takes: two, or one when the box is too short
// for a pair.
func (u Updates) rowH() int {
	if u.layout().boxH-2 >= 2 {
		return 2
	}
	return 1
}

func (u Updates) visibleRows() int {
	return max((u.layout().boxH-2)/u.rowH(), 1)
}

func (u Updates) clamp() Updates {
	n := len(u.sorted)
	if n == 0 {
		u.cur, u.off = 0, 0
		return u
	}
	vis := u.visibleRows()
	u.cur = min(max(u.cur, 0), n-1)
	if u.cur < u.off {
		u.off = u.cur
	}
	if u.cur >= u.off+vis {
		u.off = u.cur - vis + 1
	}
	u.off = min(max(u.off, 0), max(n-vis, 0))
	return u
}

// Update handles a key; km is the keymap of CtxUpdates.
func (u Updates) Update(msg tea.KeyMsg, km keymap.Map) (Updates, UpdatesIntent) {
	var in UpdatesIntent
	tk, has := u.cursorTask()
	switch {
	case key.Matches(msg, km.Back):
		in.Back = true
	case key.Matches(msg, km.Open) && has:
		in.Open = &tk
	case key.Matches(msg, km.Claim) && has && Claimable(tk):
		in.Claim = &tk
	default:
		u.cur = move(msg, km, u.cur, len(u.sorted))
	}
	return u.clamp(), in
}

// RelativeAge is "just now", "5m ago", "2h ago", "3d ago".
func RelativeAge(created string, now time.Time) string {
	at, ok := domain.ParsePBTime(created)
	if !ok {
		return ""
	}
	d := now.Sub(at)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
}

// dueText is the task's due in the space zone, lower case as in the
// wireframe: `thu 26 nov 09:00`, or `fri 27 nov` for an all-day task. "" when
// it has no due.
func (u Updates) dueText(tk domain.Task) string {
	if tk.Due == "" {
		return ""
	}
	at, ok := domain.ParsePBTime(tk.Due)
	if !ok {
		return ""
	}
	layout := "Mon 2 Jan 15:04"
	if tk.AllDay {
		layout = "Mon 2 Jan"
	}
	return strings.ToLower(at.In(u.loc).Format(layout))
}

// subline is `due · for you|inbox · by <creator>`; the due part is left out
// when there is none, as on the web.
func (u Updates) subline(tk domain.Task) string {
	var parts []string
	if d := u.dueText(tk); d != "" {
		parts = append(parts, d)
	}
	for_ := "inbox"
	if len(tk.Assignee) > 0 {
		for_ = "for you"
	}
	by := "Someone"
	for _, m := range u.p.Members {
		if m.ID == tk.CreatedBy {
			by = m.Name
		}
	}
	parts = append(parts, for_, "by "+by)
	return strings.Join(parts, " · ")
}

// View renders exactly Width x Height cells.
func (u Updates) View() string {
	p, th := u.p, u.p.Theme
	l := u.layout()
	w := p.Width
	var out []string
	if l.header {
		date := strings.ToUpper(p.Now.In(u.loc).Format("Mon 2 Jan"))
		out = append(out, pageHeader(th, w, p.Crumb, "UPDATES", date, "["+p.Keys.Label("back")+"]", "← BACK"))
	}
	if l.rule {
		out = append(out, lipgloss.NewStyle().Foreground(th.Line).Render(strings.Repeat("─", w)))
	}
	if l.boxH > 0 {
		out = append(out, u.box(w, l.boxH))
	}
	body := clipLines(strings.Split(strings.Join(out, "\n"), "\n"), max(p.Height-l.footerH-l.statusH, 0))
	if l.statusH > 0 {
		body = append(body, ansi.Truncate(lipgloss.NewStyle().Foreground(th.Late).Render(p.Status), w, "…"))
	}
	for _, fl := range strings.Split(p.Footer, "\n") {
		body = append(body, ansi.Truncate(fl, w, ""))
	}
	return strings.Join(clipLines(body, p.Height), "\n")
}

func (u Updates) box(w, h int) string {
	th := u.p.Theme
	b := widgetsBox(fmt.Sprintf("ADDED BY OTHERS SINCE YOU LAST LOOKED · %d", len(u.sorted)), w, h)
	inner := b.InnerWidth()
	if len(u.sorted) == 0 {
		b.Body = "  " + th.Muted.Render("No updates.")
		return b.Render(th)
	}
	rh := u.rowH()
	vis := u.visibleRows()
	end := min(u.off+vis, len(u.sorted))
	var lines []string
	for i := u.off; i < end; i++ {
		lines = append(lines, u.row(u.sorted[i], inner, rh, i == u.cur)...)
	}
	b.Body = strings.Join(lines, "\n")
	b.Hint, b.BottomHint = moreHints(u.off, len(u.sorted)-end)
	return b.Render(th)
}

// row draws one update: the title with its age at the right, then (when
// there is room) the dim `due · for you · by Kimberly` line. A cursor row
// gets the list cursor on both lines.
func (u Updates) row(tk domain.Task, inner, rowH int, cursor bool) []string {
	th := u.p.Theme
	cw := inner - 3 // [bar|space] pad content pad, as widgets.RenderRow
	seg := func(s lipgloss.Style) lipgloss.Style {
		if cursor {
			return s.Background(th.CursorBG)
		}
		return s
	}
	finish := func(content string) string {
		if lipgloss.Width(content) > cw {
			content = ansi.Truncate(content, cw, "…")
		}
		content += seg(lipgloss.NewStyle()).Render(strings.Repeat(" ", max(cw-lipgloss.Width(content), 0)))
		pad := seg(lipgloss.NewStyle()).Render(" ")
		if cursor {
			return th.CursorRow.Render(pad + content + pad)
		}
		return "  " + content + " "
	}

	age := RelativeAge(tk.Created, u.p.Now)
	right, rightW := seg(th.Muted).Render(age), lipgloss.Width(age)
	if u.p.Pending[tk.ID] { // a queued write: the same SYNC badge as on a row
		sync := seg(th.Accented).Render("SYNC")
		if age != "" {
			sync += seg(lipgloss.NewStyle()).Render("  ")
			rightW += 2
		}
		right, rightW = sync+right, rightW+4
	}
	title := tk.Title
	ageW := rightW
	if ageW > 0 {
		ageW += 2
	}
	if avail := max(cw-ageW, 1); lipgloss.Width(title) > avail {
		title = ansi.Truncate(title, avail, "…")
	}
	gap := max(cw-lipgloss.Width(title)-rightW, 1)
	first := seg(lipgloss.NewStyle().Foreground(th.FG)).Render(title) +
		seg(lipgloss.NewStyle()).Render(strings.Repeat(" ", gap)) + right
	if lipgloss.Width(title)+gap+rightW > cw { // too narrow for the age
		first = seg(lipgloss.NewStyle().Foreground(th.FG)).Render(title)
	}
	lines := []string{finish(first)}
	if rowH >= 2 {
		lines = append(lines, finish(seg(th.Muted).Render(u.subline(tk))))
	}
	return lines
}
