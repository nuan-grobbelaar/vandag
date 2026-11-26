package screens

import (
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/ui/widgets"
)

// QAField is a focusable row of the quick-add panel.
type QAField int

const (
	QAFieldTitle QAField = iota
	QAFieldFor
	QAFieldWhen
	QAFieldAt
	// QAFieldNotes is only in the tab order of the Edit screen (QuickAdd.withNotes).
	QAFieldNotes
)

// The indices of the `when` chips.
const (
	whenNone = iota
	whenToday
	whenTomorrow
	whenDate
)

const (
	qaLabelW  = 6  // "for   ", "when  ", "at    "
	qaHintW   = 18 // " +/- day  [/] week", reserved when deciding whether `at` fits on the `when` line
	atMaxLen  = 5  // HH:MM
	atPlaceHr = "--:--"
)

// QuickAddProps is what opening the panel needs.
type QuickAddProps struct {
	Theme    *style.Theme
	Members  []domain.Member
	Viewing  domain.MemberID // the viewed member; "" = the INBOX tab
	Timezone string
	Now      time.Time
}

// QAIntent is what a key press asks the root to do.
type QAIntent struct {
	Cancel bool
	Submit *domain.QuickAddInput
}

// QuickAdd is the §5.7 panel: a title, a `for` row (members + INBOX, several
// allowed), a `when` row (NONE / TODAY / TOMORROW / a picked date) and an
// optional `at` time. It is plain state: the root decides what to write.
//
// Defaults follow the context it was opened from: `for` is the viewed member
// (INBOX on the INBOX tab) and `when` is TODAY, so the task shows up in the
// list you are looking at. (The web form's own defaults are an empty date
// and no assignee; on the INBOX tab, where tasks are an unscheduled pool,
// `when` defaults to NONE, the web's behaviour.)
type QuickAdd struct {
	th      *style.Theme
	members []domain.Member

	title, at textinput.Model
	forRow    widgets.Chips
	whenRow   widgets.Chips
	date      string // the date chip's yyyy-MM-dd
	field     QAField
	atSeen    bool // the time was left or submitted: show it red if invalid
	withNotes bool // Edit screen: `notes` is the last stop of the tab order
	labelW    int  // width of the label column; 0 = qaLabelW
	msg       string
	width     int
}

// NewQuickAdd opens the panel with the defaults described on QuickAdd.
func NewQuickAdd(p QuickAddProps) QuickAdd {
	q := QuickAdd{th: p.Theme, members: p.Members}

	q.title = textinput.New()
	q.title.Prompt = ""
	q.title.Placeholder = "What needs doing?"
	q.title.Cursor.SetMode(cursor.CursorStatic) // no blink timer to run or test around
	q.title.PlaceholderStyle = p.Theme.Muted
	q.title.Focus()

	q.at = textinput.New()
	q.at.Prompt = ""
	q.at.Placeholder = atPlaceHr
	q.at.CharLimit = atMaxLen
	q.at.Width = atMaxLen
	q.at.Cursor.SetMode(cursor.CursorStatic)
	q.at.PlaceholderStyle = p.Theme.Muted

	names := make([]string, 0, len(p.Members)+1)
	on := -1
	for i, m := range p.Members {
		names = append(names, strings.ToUpper(m.Name))
		if m.ID == p.Viewing {
			on = i
		}
	}
	names = append(names, "INBOX")
	q.forRow = widgets.NewChips(widgets.ChipMulti, names...).WithExclusive(len(p.Members))
	if on >= 0 {
		q.forRow = q.forRow.SetOn(on)
	}
	q.forRow = q.forRow.SetCursor(max(on, 0))
	if on < 0 {
		q.forRow = q.forRow.SetCursor(len(p.Members))
	}

	// The date chip starts two days out: today and tomorrow have chips of
	// their own. +/- and [/] move it from there. A date picker as typed
	// text (YYYY-MM-DD) was the alternative; stepping was chosen because it
	// needs no parsing and no error state, the chip always shows the
	// weekday so a wrong day is obvious, and the common case (a few days
	// ahead) is a handful of presses.
	q.date = domain.AddDaysToKey(domain.TodayKey(p.Now, p.Timezone), 2)
	q.whenRow = widgets.NewChips(widgets.ChipSingle, "NONE", "TODAY", "TOMORROW", "")
	q.whenRow = q.whenRow.SetLabel(whenDate, dateLabel(q.date))
	if p.Viewing == "" {
		q.whenRow = q.whenRow.SetCursor(whenNone)
	} else {
		q.whenRow = q.whenRow.SetCursor(whenToday)
	}
	return q.SetWidth(80)
}

// dateLabel is the date chip's text: "SAT 28 NOV".
func dateLabel(key string) string {
	d, err := time.Parse("2006-01-02", key)
	if err != nil {
		return "DATE"
	}
	return strings.ToUpper(d.Format("Mon 2 Jan"))
}

// SetWidth tells the panel how wide it will be drawn (text fields scroll).
func (q QuickAdd) SetWidth(w int) QuickAdd {
	q.width = w
	q.title.Width = max(w-8, 1)
	return q
}

// SetMessage shows text in the panel's border (an error), replacing any.
func (q QuickAdd) SetMessage(s string) QuickAdd { q.msg = s; return q }

// Message is the inline hint/error currently shown ("" = none).
func (q QuickAdd) Message() string { return q.msg }

// Field is the focused row.
func (q QuickAdd) Field() QAField { return q.field }

// Title is the title as typed.
func (q QuickAdd) Title() string { return q.title.Value() }

// Clock is the time as typed.
func (q QuickAdd) Clock() string { return q.at.Value() }

// For returns the chosen members' ids; empty = INBOX.
func (q QuickAdd) For() []domain.MemberID {
	out := []domain.MemberID{}
	for _, i := range q.forRow.Order() { // click order, like the web
		if i < len(q.members) {
			out = append(out, q.members[i].ID)
		}
	}
	return out
}

// When is the chosen `when` chip.
func (q QuickAdd) When() domain.When {
	switch q.whenRow.Cursor() {
	case whenToday:
		return domain.WhenToday
	case whenTomorrow:
		return domain.WhenTomorrow
	case whenDate:
		return domain.WhenDate
	}
	return domain.WhenNone
}

// Date is the date chip's day (yyyy-MM-dd), chosen or not.
func (q QuickAdd) Date() string { return q.date }

// ForRow and WhenRow expose the chip rows (for tests and for step 7).
func (q QuickAdd) ForRow() widgets.Chips  { return q.forRow }
func (q QuickAdd) WhenRow() widgets.Chips { return q.whenRow }

// timeUsed reports whether `at` applies: only with a date.
func (q QuickAdd) timeUsed() bool { return q.When() != domain.WhenNone }

// Input is what the panel currently holds, as the domain wants it. Clock is
// the normalised HH:MM, or the raw text when it does not parse.
func (q QuickAdd) Input() domain.QuickAddInput {
	in := domain.QuickAddInput{Title: q.title.Value(), Assignee: q.For(), When: q.When(), Date: q.date}
	if q.timeUsed() {
		in.Clock = strings.TrimSpace(q.at.Value())
		if c, ok := domain.ParseClock(in.Clock); ok {
			in.Clock = c
		}
	}
	return in
}

// clockBad is true when a time was typed that is not HH:MM / H:MM / HHMM.
func (q QuickAdd) clockBad() bool {
	s := strings.TrimSpace(q.at.Value())
	if s == "" || !q.timeUsed() {
		return false
	}
	_, ok := domain.ParseClock(s)
	return !ok
}

// Update handles one key. km must be the keymap for keymap.CtxQuickAdd.
// Everything the keymap does not claim is typed into the focused text field
// (so q, 1, w, c and friends are just letters here).
func (q QuickAdd) Update(msg tea.KeyMsg, km keymap.Map) (QuickAdd, QAIntent) {
	q.msg = ""
	switch {
	case key.Matches(msg, km.QACancel):
		return q, QAIntent{Cancel: true}
	case key.Matches(msg, km.QASave):
		return q.submit()
	case key.Matches(msg, km.QANext):
		return q.moveField(1), QAIntent{}
	case key.Matches(msg, km.QAPrev):
		return q.moveField(-1), QAIntent{}
	}
	switch q.field {
	case QAFieldTitle:
		q.title, _ = q.title.Update(msg)
	case QAFieldAt:
		// Keys, not meaning: only digits and ':' go in. Whether it is a real
		// HH:MM is checked on save.
		if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
			var keep []rune
			for _, r := range msg.Runes {
				if (r >= '0' && r <= '9') || r == ':' {
					keep = append(keep, r)
				}
			}
			if len(keep) == 0 {
				return q, QAIntent{}
			}
			msg.Runes = keep
		}
		q.at, _ = q.at.Update(msg)
	case QAFieldFor:
		switch {
		case key.Matches(msg, km.QALeft):
			q.forRow = q.forRow.Move(-1)
		case key.Matches(msg, km.QARight):
			q.forRow = q.forRow.Move(1)
		case key.Matches(msg, km.QAToggle):
			q.forRow = q.forRow.Toggle()
		}
	case QAFieldWhen:
		switch {
		case key.Matches(msg, km.QALeft):
			q.whenRow = q.whenRow.Move(-1)
		case key.Matches(msg, km.QARight):
			q.whenRow = q.whenRow.Move(1)
		case q.whenRow.Cursor() == whenDate: // the date chip's own keys
			switch {
			case key.Matches(msg, km.QADayUp):
				q = q.shiftDate(1)
			case key.Matches(msg, km.QADayDown):
				q = q.shiftDate(-1)
			case key.Matches(msg, km.QAWeekUp):
				q = q.shiftDate(7)
			case key.Matches(msg, km.QAWeekDown):
				q = q.shiftDate(-7)
			}
		}
	}
	return q, QAIntent{}
}

func (q QuickAdd) shiftDate(days int) QuickAdd {
	if d := domain.AddDaysToKey(q.date, days); d != "" {
		q.date = d
		q.whenRow = q.whenRow.SetLabel(whenDate, dateLabel(d))
	}
	return q
}

// fields in tab order; `at` is skipped while it does not apply.
func (q QuickAdd) fields() []QAField {
	fs := []QAField{QAFieldTitle, QAFieldFor, QAFieldWhen}
	if q.timeUsed() {
		fs = append(fs, QAFieldAt)
	}
	if q.withNotes {
		fs = append(fs, QAFieldNotes)
	}
	return fs
}

func (q QuickAdd) moveField(dir int) QuickAdd {
	fs := q.fields()
	i := 0
	for j, f := range fs {
		if f == q.field {
			i = j
		}
	}
	return q.focus(fs[((i+dir)%len(fs)+len(fs))%len(fs)])
}

func (q QuickAdd) focus(f QAField) QuickAdd {
	if q.field == QAFieldAt && f != QAFieldAt {
		q.atSeen = true
		// show what will be sent: "0930" becomes "09:30"
		if c, ok := domain.ParseClock(q.at.Value()); ok {
			q.at.SetValue(c)
		}
	}
	q.field = f
	q.title.Blur()
	q.at.Blur()
	switch f {
	case QAFieldTitle:
		q.title.Focus()
	case QAFieldAt:
		q.at.Focus()
	}
	return q
}

// submit checks the form. An empty title or a bad time stays in the panel
// with a message and moves focus to the offending field.
func (q QuickAdd) submit() (QuickAdd, QAIntent) {
	if strings.TrimSpace(q.title.Value()) == "" {
		q.msg = "title required"
		return q.focus(QAFieldTitle), QAIntent{}
	}
	if q.clockBad() {
		q.msg = "time: use HH:MM"
		q.atSeen = true
		return q.focus(QAFieldAt), QAIntent{}
	}
	in := q.Input()
	return q, QAIntent{Submit: &in}
}

// ---- layout and rendering ---------------------------------------------

// stacked reports whether `at` needs a row of its own at width w.
func (q QuickAdd) stacked(w int) bool {
	inner := w - 2
	need := 1 + qaLabelW + q.whenRow.Width(q.th) + qaHintW + 3 + 3 + atMaxLen
	return need > inner
}

// bodyRows is the number of content rows: title, for, when (+ at).
func (q QuickAdd) bodyRows(w int) int {
	if q.stacked(w) {
		return 4
	}
	return 3
}

// Height is the panel's height at width w: boxed (borders around the body),
// or compact (the body alone, for short terminals).
func (q QuickAdd) Height(w int, compact bool) int {
	if compact {
		return q.bodyRows(w)
	}
	return q.bodyRows(w) + 2
}

// lw is the label column's width.
func (q QuickAdd) lw() int {
	if q.labelW > 0 {
		return q.labelW
	}
	return qaLabelW
}

func (q QuickAdd) rowLabel(f QAField, text string) string {
	st := q.th.Muted
	if q.field == f {
		st = q.th.Accented
	}
	return st.Render(text) + strings.Repeat(" ", max(q.lw()-len(text), 1))
}

func (q QuickAdd) titleLine() string {
	t := q.title
	t.Width = max(q.width-8, 1)
	return " " + q.th.Accented.Render(">") + " " + t.View()
}

func (q QuickAdd) forLine() string { return q.forLineWith(" ") }

// forLineWith is the `for` row after lead (the Edit screen puts its `>` focus
// marker there).
func (q QuickAdd) forLineWith(lead string) string {
	return lead + q.rowLabel(QAFieldFor, "for") + q.forRow.View(q.th, q.field == QAFieldFor)
}

func (q QuickAdd) whenText() string { return q.whenTextWith(" ") }

func (q QuickAdd) whenTextWith(lead string) string {
	focused := q.field == QAFieldWhen
	s := lead + q.rowLabel(QAFieldWhen, "when") + q.whenRow.View(q.th, focused)
	if focused && q.whenRow.Cursor() == whenDate {
		s += q.th.Muted.Render(" +/- day  [/] week")
	}
	return s
}

// atValue is the time field's text: the input while focused, otherwise what
// was typed, or a dim "--:--" (also while `at` does not apply).
func (q QuickAdd) atValue() string {
	if !q.timeUsed() {
		return q.th.Muted.Render(atPlaceHr)
	}
	bad := q.atSeen && q.clockBad()
	if q.field == QAFieldAt {
		t := q.at
		if bad {
			t.TextStyle = q.th.LateBadge
		}
		return t.View()
	}
	switch {
	case q.at.Value() == "":
		return q.th.Muted.Render(atPlaceHr)
	case bad:
		return q.th.LateBadge.Render(q.at.Value())
	}
	return q.th.Title.Render(q.at.Value())
}

func (q QuickAdd) bodyLines(w int) []string {
	lines := []string{q.titleLine(), q.forLine()}
	if q.stacked(w) {
		lines = append(lines, q.whenText(), " "+q.rowLabel(QAFieldAt, "at")+q.atValue())
	} else {
		st := q.th.Muted
		if q.field == QAFieldAt {
			st = q.th.Accented
		}
		lines = append(lines, q.whenText()+"   "+st.Render("at")+" "+q.atValue())
	}
	return lines
}

// View renders the panel w cells wide. Boxed: an accent box titled QUICK ADD
// with `enter add` (or the error) on the bottom border. Compact: the body
// rows alone, with any error at the right of the title row.
func (q QuickAdd) View(w int, compact bool) string {
	q.width = w
	lines := q.bodyLines(w)
	if compact {
		if q.msg != "" {
			lines[0] = overlayRight(lines[0], q.th.LateBadge.Render(q.msg)+" ", w)
		}
		for i, l := range lines {
			lines[i] = ansi.Truncate(l, w, "…")
		}
		return strings.Join(lines, "\n")
	}
	hint := "enter add"
	if q.msg != "" {
		hint = q.th.LateBadge.Render(q.msg)
	}
	b := widgets.Box{Label: "QUICK ADD", Hint: hint, HintBottom: true, Focused: true, Width: w, Body: strings.Join(lines, "\n")}
	return b.Render(q.th)
}

// overlayRight puts s at the right edge of line, truncating line to make room.
func overlayRight(line, s string, w int) string {
	sw := lipgloss.Width(s)
	if sw >= w {
		return ansi.Truncate(s, w, "")
	}
	left := ansi.Truncate(line, w-sw-1, "")
	return left + strings.Repeat(" ", max(w-sw-lipgloss.Width(left), 1)) + s
}
