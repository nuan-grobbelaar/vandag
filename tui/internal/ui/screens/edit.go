package screens

import (
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/ui/widgets"
)

// EditProps is what opening the Edit screen needs.
type EditProps struct {
	Keys     keymap.Map // the key names the hints show (zero: the defaults)
	Theme    *style.Theme
	Members  []domain.Member
	Task     domain.Task
	Timezone string
	// Now is "today" for the TODAY / TOMORROW chips. It is fixed while the
	// form is open, so leaving it open across midnight cannot turn an
	// untouched `when` into a change.
	Now time.Time
	// Crumb is the header's breadcrumb before EDIT, e.g. "ALEX'S DAY / TASK /".
	Crumb string
}

// EditIntent is what a key press asks the root to do.
type EditIntent struct {
	Cancel bool
	// Save is set when enter (or ctrl+s) passed validation. Patch holds only the fields
	// that differ from the task (see EditScreen.Patch); it is empty when
	// nothing changed.
	Save  bool
	Patch map[string]any
	// EditNotes asks for the notes to be opened in $EDITOR.
	EditNotes bool
}

// EditScreen is the §5.6 edit panel (port of TaskPage.tsx's edit mode). It is
// quick add's engine (title, `for`, `when`, `at`: the same chip rows, date
// stepping and time parsing) plus a `notes` stop, loaded from the task and
// saving only what changed.
type EditScreen struct {
	th   *style.Theme
	qa   QuickAdd
	task domain.Task
	tz   string
	loc  *time.Location
	now  time.Time

	// ta holds the notes, always: it is the editor while the notes stop is
	// focused and the preview's text otherwise. Its tabs are already four
	// spaces (the textarea's own sanitiser), like previewLines expands them.
	// Copies of an EditScreen share its text and scroll state, like the
	// textinputs' backing arrays do: one screen is live at a time.
	ta        textarea.Model
	notesInit string // the notes as the form first showed them, trimmed: Patch sends notes only when they differ
	origDate  string // the task's due as the form shows it: yyyy-MM-dd in the space zone, "" = none
	origClock string // HH:MM, "" = all day
	forInit   []int  // the `for` chips' click order as loaded; assignee is sent only when it differs
	recurring bool
	crumb     string

	w, h   int
	date   string // header date text
	footer string
	status string
}

// NewEditScreen loads the form from the task (loadFieldsFromTask in
// TaskPage.tsx): the date in the space zone as a TODAY / TOMORROW chip
// when it is one of those, else the date chip set to that day, the time as
// HH:MM or blank for an all-day task.
func NewEditScreen(p EditProps) EditScreen {
	tz := p.Timezone
	loc, err := domain.LoadHouseholdLocation(tz)
	if err != nil || loc == nil {
		loc = time.UTC
	}
	tk := p.Task
	e := EditScreen{th: p.Theme, task: tk, tz: tz, loc: loc, now: p.Now, ta: newNotesArea(p.Theme),
		recurring: tk.Recurrence != "", crumb: p.Crumb}

	q := NewQuickAdd(QuickAddProps{Keys: p.Keys, Theme: p.Theme, Members: p.Members, Timezone: tz, Now: p.Now})
	q.withNotes = true
	q.labelW = editLabelW
	q.title.SetValue(tk.Title)

	names := make([]string, 0, len(p.Members)+1)
	var on []int
	for _, m := range p.Members {
		names = append(names, strings.ToUpper(m.Name))
	}
	names = append(names, "INBOX")
	for _, id := range tk.Assignee { // click order = the record's order
		for i, m := range p.Members {
			if m.ID == id {
				on = append(on, i)
			}
		}
	}
	if e.recurring {
		// A recurring task stays single-assignee (the rotation advances one
		// person at a time server-side), so `for` picks one, like the web's
		// <select>.
		q.forRow = widgets.NewChips(widgets.ChipSingle, names...)
		pick := len(p.Members)
		if len(on) > 0 {
			pick = on[0]
		}
		q.forRow = q.forRow.SetCursor(pick)
	} else {
		q.forRow = widgets.NewChips(widgets.ChipMulti, names...).WithExclusive(len(p.Members)).SetOn(on...)
		q.forRow = q.forRow.SetCursor(len(p.Members))
		if len(on) > 0 {
			q.forRow = q.forRow.SetCursor(on[0])
		}
	}

	e.forInit = q.forRow.Order()
	e.origDate, e.origClock = dueParts(tk, loc)
	today := domain.TodayKey(p.Now, tz)
	switch e.origDate {
	case "":
		q.whenRow = q.whenRow.SetCursor(whenNone)
	case today:
		q.whenRow = q.whenRow.SetCursor(whenToday)
	case domain.AddDaysToKey(today, 1):
		q.whenRow = q.whenRow.SetCursor(whenTomorrow)
	default:
		q.date = e.origDate
		q.whenRow = q.whenRow.SetLabel(whenDate, dateLabel(q.date)).SetCursor(whenDate)
	}
	q.at.SetValue(e.origClock)
	e.ta.SetValue(cleanNotes(tk.Notes))
	e.notesInit = strings.TrimSpace(cleanNotes(e.ta.Value()))
	e.qa = q.focus(QAFieldTitle)
	return e.SetLayout(80, 24, "", "", "")
}

// cleanNotes is text as the notes hold it: CRLF and a lone CR are line breaks
// (as editorNotes treats them), then control and escape sequences are removed.
func cleanNotes(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return domain.SanitizeText(s)
}

// newNotesArea is the notes editor: no prompt, no line numbers, no limits of
// its own, a static cursor (no blink timer), plain text in the theme's colour,
// and no clipboard read on ctrl+v (a terminal paste arrives as keys and goes
// through Update's sanitising instead). It starts blurred.
func newNotesArea(th *style.Theme) textarea.Model {
	ta := textarea.New()
	ta.Prompt = ""
	ta.ShowLineNumbers = false
	ta.CharLimit = 0
	ta.MaxHeight = 0
	ta.MaxWidth = 0
	ta.KeyMap.Paste.SetEnabled(false)
	text := lipgloss.NewStyle().Foreground(th.FG)
	st := textarea.Style{Text: text, CursorLine: text}
	ta.FocusedStyle, ta.BlurredStyle = st, st
	ta.Cursor.SetMode(cursor.CursorStatic)
	ta.Blur()
	return ta
}

// dueParts is the task's due as the form's date and time inputs hold it: the
// space day (domain.TaskDayKey) and, unless all-day, 'HH:mm'.
func dueParts(tk domain.Task, loc *time.Location) (date, clock string) {
	due, ok := domain.ParsePBTime(tk.Due)
	if tk.Due == "" || !ok {
		return "", ""
	}
	date, _ = domain.TaskDayKey(tk, tk.Due, loc) // all-day at UTC midnight keeps its UTC date
	if !tk.AllDay {
		clock = due.In(loc).Format("15:04")
	}
	return date, clock
}

// SetLayout sets the size, the pre-rendered footer and status line and the
// header's date text.
func (e EditScreen) SetLayout(w, h int, footer, status, dateText string) EditScreen {
	e.w, e.h, e.footer, e.status, e.date = w, h, footer, status, dateText
	return e
}

// Task is the task the form was loaded from.
func (e EditScreen) Task() domain.Task { return e.task }

// Field is the focused row.
func (e EditScreen) Field() QAField { return e.qa.field }

// Title, Notes, For, When, Date and Clock are what the form holds.
func (e EditScreen) Title() string          { return e.qa.Title() }
func (e EditScreen) Notes() string          { return cleanNotes(e.ta.Value()) }
func (e EditScreen) For() []domain.MemberID { return e.qa.For() }
func (e EditScreen) When() domain.When      { return e.qa.When() }
func (e EditScreen) Date() string           { return e.qa.Date() }
func (e EditScreen) Clock() string          { return e.qa.Clock() }
func (e EditScreen) ForRow() widgets.Chips  { return e.qa.ForRow() }
func (e EditScreen) WhenRow() widgets.Chips { return e.qa.WhenRow() }
func (e EditScreen) Message() string        { return e.qa.Message() }
func (e EditScreen) SetMessage(s string) EditScreen {
	e.qa = e.qa.SetMessage(s)
	return e
}

// SetNotes replaces the notes (after $EDITOR returned); the cursor goes to the
// end.
func (e EditScreen) SetNotes(s string) EditScreen {
	e.ta.SetValue(cleanNotes(s))
	e.ta = e.sized()
	return e
}

// focusNotes gives the editor the keys while the notes stop is focused.
func (e EditScreen) focusNotes() EditScreen {
	if e.qa.field == QAFieldNotes {
		_ = e.ta.Focus()
	} else {
		e.ta.Blur()
	}
	e.ta = e.sized()
	return e
}

// Update handles one key. km must be the keymap for keymap.CtxEdit. Whatever
// the keymap does not claim is typed into the focused text field, so q, 1, ?
// and friends are just letters here. On the notes stop the keys are the
// editor's: enter is a newline, up/down move between lines, tab and shift+tab
// still leave, esc cancels, ctrl+s saves and ctrl+e opens $EDITOR.
func (e EditScreen) Update(msg tea.KeyMsg, km keymap.Map) (EditScreen, EditIntent) {
	if key.Matches(msg, km.EditNotes) {
		e.qa = e.qa.SetMessage("")
		return e, EditIntent{EditNotes: true}
	}
	if key.Matches(msg, km.EditSave) { // from any field
		var in QAIntent
		e.qa, in = e.qa.SetMessage("").submit()
		e = e.focusNotes() // a failed check moves focus to the field at fault
		if in.Submit != nil {
			return e, EditIntent{Save: true, Patch: e.Patch()}
		}
		return e, EditIntent{}
	}
	if e.qa.field == QAFieldNotes {
		e.qa = e.qa.SetMessage("")
		switch {
		case key.Matches(msg, km.QACancel):
			return e, EditIntent{Cancel: true}
		case key.Matches(msg, km.QANext) && e.leavesNotes(msg, km.QANext, tea.KeyDown):
			e.qa = e.qa.moveField(1)
			return e.focusNotes(), EditIntent{}
		case key.Matches(msg, km.QAPrev) && e.leavesNotes(msg, km.QAPrev, tea.KeyUp):
			e.qa = e.qa.moveField(-1)
			return e.focusNotes(), EditIntent{}
		}
		if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
			// A paste is one message: control and escape sequences never get in.
			msg.Runes = []rune(cleanNotes(string(msg.Runes)))
			if len(msg.Runes) == 0 {
				return e, EditIntent{}
			}
		}
		e.ta = e.sized()
		e.ta, _ = e.ta.Update(msg)
		e.ta = e.sized()
		return e, EditIntent{}
	}
	var in QAIntent
	e.qa, in = e.qa.Update(msg, km)
	e = e.focusNotes()
	switch {
	case in.Cancel:
		return e, EditIntent{Cancel: true}
	case in.Submit != nil:
		return e, EditIntent{Save: true, Patch: e.Patch()}
	}
	return e, EditIntent{}
}

// leavesNotes says whether msg, which matched b (field-next or field-prev),
// moves on from the notes stop. A key that is not the arrow always does. The
// arrow (arrowType: down for next, up for previous) is a line in the notes, so
// it only does when it is the one way out (b has no other key) and the cursor
// is already on the last (first) row of the text; otherwise it moves in the
// text.
func (e EditScreen) leavesNotes(msg tea.KeyMsg, b key.Binding, arrowType tea.KeyType) bool {
	if msg.Type != arrowType {
		return true
	}
	arrow := msg.String()
	for _, k := range b.Keys() {
		if k != arrow {
			return false // another key leaves; the arrow stays in the text
		}
	}
	ta := e.sized()
	li := ta.LineInfo()
	if arrowType == tea.KeyDown {
		return ta.Line() >= ta.LineCount()-1 && li.RowOffset+1 >= li.Height
	}
	return ta.Line() == 0 && li.RowOffset == 0
}

// Patch is the updateTask body for what the form holds, built like
// TaskPage.tsx's handleSubmit but with only the fields that changed:
//
//	title:  title.trim()
//	notes:  notes.trim()                (the web leaves it out when empty; here
//	                                     clearing the notes sends ""; the
//	                                     editor's text is sanitised first)
//	assignee: the chips in click order
//	due:    date ? fromZonedTime(`${date}T${time || '00:00'}`, tz).toISOString() : null
//	all_day: date ? !time : undefined
//
// Due and all_day are compared as the form's own date and time, not as
// instants: an all-day task stored at UTC midnight and one stored at local
// midnight both show the same date and blank time, and neither counts as
// changed until you touch them.
func (e EditScreen) Patch() map[string]any {
	in := e.qa.Input()
	var ed domain.TaskEditInput

	if title := strings.TrimSpace(in.Title); title != strings.TrimSpace(e.task.Title) {
		ed.Title = &title
	}
	if notes := strings.TrimSpace(e.Notes()); notes != e.notesInit {
		ed.Notes = &notes
	}
	if !sameInts(e.qa.forRow.Order(), e.forInit) { // only when the chips were changed
		a := e.assigneeWithUnknowns(in.Assignee)
		ed.Assignee = &a
	}

	date := domain.DateKey(in.When, in.Date, e.now, e.tz)
	clock := in.Clock
	if date != e.origDate || clock != e.origClock {
		if date == "" {
			var none *string // due: null; all_day is left out, as the web does
			ed.Due = &none
		} else if inst, err := domain.ZonedInstant(date, clock, e.loc); err == nil {
			s := domain.ISOUTC(inst)
			p := &s
			ed.Due = &p
			if allDay := clock == ""; allDay != e.task.AllDay {
				ed.AllDay = &allDay
			}
		}
	}
	return domain.TaskEditPatch(ed)
}

// assigneeWithUnknowns is the chips' choice (click order) with the task's
// ids that have no chip (a member that no longer exists) kept at their
// original positions: the form cannot show them, but it must not drop them.
// A recurring task's single-select `for` replaces the list outright.
func (e EditScreen) assigneeWithUnknowns(chosen []domain.MemberID) []domain.MemberID {
	out := append([]domain.MemberID{}, chosen...)
	if e.recurring {
		return out
	}
	known := map[domain.MemberID]bool{}
	for _, m := range e.qa.members {
		known[m.ID] = true
	}
	for i, id := range e.task.Assignee {
		if !known[id] {
			at := min(i, len(out))
			out = append(out[:at], append([]domain.MemberID{id}, out[at:]...)...)
		}
	}
	return out
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ---- rendering ---------------------------------------------------------------

const (
	editLeadW  = 3 // " > " focus marker
	editLabelW = 8 // "title   "
)

// forHints are tried longest first; the wireframe's is the first.
func forHints(km keymap.Map) []string {
	toggle := km.Label("chip-toggle") + " toggles"
	return []string{
		toggle + " · several = each does their part",
		"several = each does their part",
		toggle,
	}
}

func (e EditScreen) lead(f QAField) string {
	if e.qa.field == f {
		return " " + e.th.Accented.Render(">") + " "
	}
	return "   "
}

// stacked reports whether `at` needs a row of its own at body width wd.
func (e EditScreen) stacked(wd int) bool {
	need := editLeadW + editLabelW + e.qa.whenRow.Width(e.th) + qaHintW + 3 + 3 + atMaxLen
	return need > wd
}

// fixedRows is the number of rows above the notes at body width wd.
func (e EditScreen) fixedRows(wd int) int {
	n := 3
	if e.stacked(wd) {
		n++
	}
	if e.recurring {
		n++
	}
	return n
}

// fieldLines are the title, for and when (+ at) rows, and the recurring note.
func (e EditScreen) fieldLines(wd int) []string {
	th, q := e.th, e.qa
	var lines []string

	t := q.title
	if wd < 34 { // no room for the label: the marker alone
		t.Width = max(wd-editLeadW-1, 1)
		lines = append(lines, e.lead(QAFieldTitle)+t.View())
	} else {
		t.Width = max(wd-editLeadW-editLabelW-1, 1)
		lines = append(lines, e.lead(QAFieldTitle)+q.rowLabel(QAFieldTitle, "title")+t.View())
	}

	forL := q.forLineWith(e.lead(QAFieldFor))
	if !e.recurring {
		for _, h := range forHints(e.qa.km) {
			if hint := th.Muted.Render(h); lipgloss.Width(forL)+3+lipgloss.Width(hint) <= wd {
				forL += "   " + hint
				break
			}
		}
	}
	lines = append(lines, forL)

	stacked := e.stacked(wd)
	whenLead := e.lead(QAFieldWhen)
	if !stacked && q.field == QAFieldAt {
		whenLead = e.lead(QAFieldAt)
	}
	whenL := q.whenTextWith(whenLead)
	if stacked {
		lines = append(lines, whenL, e.lead(QAFieldAt)+q.rowLabel(QAFieldAt, "at")+q.atValue())
	} else {
		st := th.Muted
		if q.field == QAFieldAt {
			st = th.Accented
		}
		lines = append(lines, whenL+"   "+st.Render("at")+" "+q.atValue())
	}
	if e.recurring {
		lines = append(lines, "   "+th.Muted.Render("recurring: edits apply to this occurrence only"))
	}
	return lines
}

// previewLines is the raw notes, one string per line, tabs expanded.
func previewLines(notes string) []string {
	notes = strings.ReplaceAll(strings.TrimRight(cleanNotes(notes), "\n"), "\t", "    ")
	if strings.TrimSpace(notes) == "" {
		return nil
	}
	return strings.Split(notes, "\n")
}

// notesGeom is where the notes go in the plan: the editor's width and rows
// (the box's inside, or the inline line).
func (e EditScreen) notesGeom() (width, rows int) {
	pick, _ := e.plan()
	wd := e.w
	if pick.boxed {
		wd -= 2
	}
	if pick.notes >= 3 {
		return max(wd-editLeadW-editLabelW-1, 4) - 3, pick.notes - 2
	}
	return max(wd-editLeadW-editLabelW, 1), 1
}

// sized is the notes editor sized for the current layout, scrolled so the
// cursor shows. The scroll state lives behind a pointer the copies share.
func (e EditScreen) sized() textarea.Model {
	ta := e.ta
	w, h := e.notesGeom()
	ta.SetWidth(max(w, 1))
	ta.SetHeight(h)
	if ta.Focused() {
		// The textarea scrolls against the content its last View gave the
		// viewport, so render first, then let an empty update move the view
		// onto the cursor (after typing, after a resize).
		_ = ta.View()
		ta, _ = ta.Update(nil)
	}
	return ta
}

// editorLines is the editor's rows, each cut to w cells.
func (e EditScreen) editorLines(w int) []string {
	ls := strings.Split(strings.TrimRight(e.sized().View(), "\n"), "\n")
	for i, l := range ls {
		ls[i] = ansi.Truncate(l, w, "")
	}
	return ls
}

// notesLines is the `notes` row: while focused the editor, else the raw
// markdown in a read-only box (k >= 3 rows), or as plain lines when there is
// less room.
func (e EditScreen) notesLines(wd, k int) []string {
	th := e.th
	focused := e.qa.field == QAFieldNotes
	label := e.lead(QAFieldNotes) + e.qa.rowLabel(QAFieldNotes, "notes")
	pad := strings.Repeat(" ", editLeadW+editLabelW)
	raw := previewLines(e.Notes())
	if k >= 3 { // the box has room for the whole width: wrap long lines instead of cutting them
		boxW := max(wd-editLeadW-editLabelW-1, 4)
		var wrapped []string
		for _, l := range raw {
			wrapped = append(wrapped, strings.Split(ansi.Wrap(l, max(boxW-3, 1), ""), "\n")...)
		}
		raw = wrapped
	}
	text := lipgloss.NewStyle().Foreground(th.FG)
	show := func(rows int) []string {
		if len(raw) == 0 {
			return []string{th.Muted.Render("(empty)")}
		}
		lines := raw
		if len(lines) > rows {
			lines = append(append([]string{}, raw[:rows-1]...), "…")
		}
		out := make([]string, len(lines))
		for i, l := range lines {
			out[i] = text.Render(l)
		}
		return out
	}
	if k >= 3 {
		b := widgets.Box{Width: max(wd-editLeadW-editLabelW-1, 4), Height: k, Focused: focused}
		var body []string
		if focused {
			for _, l := range e.editorLines(b.Width - 3) {
				body = append(body, " "+l)
			}
		} else {
			for _, l := range show(k - 2) {
				body = append(body, " "+l)
			}
		}
		b.Body = strings.Join(body, "\n")
		if focused {
			b.Hint = e.qa.km.Label("edit-notes")
		}
		var out []string
		for i, l := range strings.Split(b.Render(th), "\n") {
			if i == 0 {
				out = append(out, label+l)
			} else {
				out = append(out, pad+l)
			}
		}
		return out
	}
	lines := show(k)
	if focused {
		lines = e.editorLines(max(wd-editLeadW-editLabelW, 1))
	}
	out := make([]string, 0, len(lines))
	for i, l := range lines {
		if i == 0 {
			out = append(out, label+l)
		} else {
			out = append(out, pad+l)
		}
	}
	return out
}

type editTier struct {
	header, boxed bool
	notes         int
}

// plan picks the tier and says how many rows the body has: the first tier
// that fits, the boxed panel with the notes in a box, the boxed panel with one
// notes line, the panel without its box, the same without the header, and
// last without notes.
func (e EditScreen) plan() (pick editTier, avail int) {
	w, h := e.w, e.h
	footerH := max(lipgloss.Height(e.footer), 1)
	statusH := 0
	if e.status != "" {
		statusH = 1
	}
	avail = max(h-footerH-statusH, 0)

	tiers := []editTier{{true, true, 3}, {true, true, 1}, {true, false, 1}, {false, false, 1}, {false, false, 0}}
	pick = tiers[len(tiers)-1]
	for _, tr := range tiers {
		wd, frame, hh := w, 0, 0
		if tr.boxed {
			wd, frame = w-2, 2
		}
		if tr.header {
			hh = 1
		}
		if total := hh + frame + e.fixedRows(wd) + tr.notes; total <= avail {
			pick = tr
			if tr.boxed && tr.notes >= 3 {
				pick.notes += avail - total
			}
			break
		}
	}
	return pick, avail
}

// View renders exactly w x h cells (see plan for the tiers).
func (e EditScreen) View() string {
	th, w, h := e.th, e.w, e.h
	pick, avail := e.plan()
	statusH := 0
	if e.status != "" {
		statusH = 1
	}

	var out []string
	if pick.header {
		out = append(out, pageHeader(th, w, e.crumb, "EDIT", e.date, "["+e.qa.km.Label("cancel")+"]", "CANCEL"))
	}
	wd := w
	if pick.boxed {
		wd = w - 2
	}
	lines := e.fieldLines(wd)
	if pick.notes > 0 {
		lines = append(lines, e.notesLines(wd, pick.notes)...)
	}
	msg := e.qa.msg
	if pick.boxed {
		hint := e.qa.km.Label("submit") + " save"
		if e.qa.field == QAFieldNotes { // enter is a newline there
			hint = e.qa.km.Label("edit-save") + " save"
		}
		if msg != "" {
			hint = th.LateBadge.Render(ansi.Truncate(msg, max(wd-8, 1), "…"))
		}
		out = append(out, widgets.Box{Label: "EDIT TASK", Hint: hint, HintBottom: true, Focused: true,
			Width: w, Height: len(lines) + 2, Body: strings.Join(lines, "\n")}.Render(th))
	} else {
		if msg != "" {
			lines[0] = overlayRight(lines[0], th.LateBadge.Render(msg)+" ", w)
		}
		for i, l := range lines {
			lines[i] = ansi.Truncate(l, w, "…")
		}
		out = append(out, strings.Join(lines, "\n"))
	}
	body := clipLines(strings.Split(strings.Join(out, "\n"), "\n"), avail)
	if statusH > 0 {
		body = append(body, ansi.Truncate(lipgloss.NewStyle().Foreground(th.Late).Render(e.status), w, "…"))
	}
	for _, fl := range strings.Split(e.footer, "\n") {
		body = append(body, ansi.Truncate(fl, w, ""))
	}
	return strings.Join(clipLines(body, h), "\n")
}

// PreviewLinesForTest exposes previewLines to the package's black-box tests.
func PreviewLinesForTest(s string) []string { return previewLines(s) }
