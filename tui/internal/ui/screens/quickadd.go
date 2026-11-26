package screens

import (
	"fmt"
	"strconv"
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
	// The rows ctrl+r adds (repeating only): the frequency chips, the `every N`
	// field on that row, the weekday chips (weekly only) and the rotation.
	QAFieldRepeat
	QAFieldEvery
	QAFieldOn
	QAFieldRotate
)

// The indices of the `repeat` chips: OFF is the wireframe's first chip.
const (
	freqOff = iota
	freqDaily
	freqWeekly
	freqMonthly
)

const (
	everyMaxLen = 3
	nextCount   = 3 // dates in the `next` row (QuickAddRepeat.dc.html)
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
	qaLabelWR = 7  // while repeating: "repeat " is the longest label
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

	// Repeating (ctrl+r, §5.7). `for` is hidden while it is on and `rotate`
	// stands in for it; the `for` state is kept and comes back on ctrl+r.
	repeating  bool
	freqRow    widgets.Chips // OFF DAILY WEEKLY MONTHLY (single)
	every      textinput.Model
	onRow      widgets.Chips // MO..SU (multi; BYDAY in toggle order, like the web)
	rotRow     widgets.Chips // the members (ordered)
	whenForced bool          // `when` was NONE and repeating moved it to TODAY
	now        time.Time
	tz         string
	meta       *repeatMeta // cache of the wrapped layout's size; shared by copies, keyed so it cannot go stale
	rows       int         // compact view: show at most this many lines (0 = all)

	withNotes bool // Edit screen: `notes` is the last stop of the tab order
	labelW    int  // width of the label column; 0 = qaLabelW
	msg       string
	width     int
}

// NewQuickAdd opens the panel with the defaults described on QuickAdd.
func NewQuickAdd(p QuickAddProps) QuickAdd {
	q := QuickAdd{th: p.Theme, members: p.Members, now: p.Now, tz: p.Timezone, meta: &repeatMeta{}}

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
	q.rotRow = widgets.NewChips(widgets.ChipOrdered, names[:len(p.Members)]...)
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

	q.every = textinput.New()
	q.every.Prompt = ""
	q.every.Placeholder = "1"
	q.every.CharLimit = everyMaxLen
	q.every.Width = everyMaxLen
	q.every.Cursor.SetMode(cursor.CursorStatic)
	q.every.PlaceholderStyle = p.Theme.Muted
	q.freqRow = widgets.NewChips(widgets.ChipSingle, "OFF", "DAILY", "WEEKLY", "MONTHLY").SetCursor(freqDaily)
	q.onRow = widgets.NewChips(widgets.ChipMulti, "MO", "TU", "WE", "TH", "FR", "SA", "SU")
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

// SetNow tells the panel what time it is (the `next` preview resolves TODAY
// and TOMORROW from it).
func (q QuickAdd) SetNow(now time.Time) QuickAdd { q.now = now; return q }

// WithRows limits the compact form to n lines (the panel is clipped around the
// title and the focused row when the terminal is that short). 0 = no limit.
func (q QuickAdd) WithRows(n int) QuickAdd { q.rows = n; return q }

// Repeating reports whether ctrl+r has repeating on.
func (q QuickAdd) Repeating() bool { return q.repeating }

// FreqRow, OnRow and RotateRow expose the repeat chip rows (for tests).
func (q QuickAdd) FreqRow() widgets.Chips   { return q.freqRow }
func (q QuickAdd) OnRow() widgets.Chips     { return q.onRow }
func (q QuickAdd) RotateRow() widgets.Chips { return q.rotRow }

// Interval is `every N`: what was typed, never below 1 (NewTaskPage's
// Math.max(1, parseInt(v, 10) || 1)).
func (q QuickAdd) Interval() int {
	n := 0
	for _, r := range strings.TrimSpace(q.every.Value()) {
		if r >= '0' && r <= '9' {
			n = n*10 + int(r-'0')
		}
	}
	return min(max(n, 1), q.maxEvery())
}

// maxEvery is the largest `every N`: 999 (the field's three digits), but 52
// for WEEKLY. recurrence.pb.js looks for the next BYDAY match within 400 days
// only, so a weekly INTERVAL of 58 or more with BYDAY finds none and falls back
// to the completed task's own weekday. Capping at 52 keeps the TUI clear of
// that until the hook is fixed.
func (q QuickAdd) maxEvery() int {
	if q.freqRow.Cursor() == freqWeekly {
		return 52
	}
	return 999
}

// Rotation is the rotate chips' members, in the order they were toggled.
func (q QuickAdd) Rotation() []domain.MemberID {
	out := []domain.MemberID{}
	for _, i := range q.rotRow.Order() {
		if i < len(q.members) {
			out = append(out, q.members[i].ID)
		}
	}
	return out
}

// Repeat is what the repeat rows hold, or nil while repeating is off.
func (q QuickAdd) Repeat() *domain.Repeat {
	if !q.repeating {
		return nil
	}
	r := domain.Repeat{Freq: domain.Freqs[max(q.freqRow.Cursor()-1, 0)], Interval: q.Interval()}
	if r.Freq == domain.FreqWeekly {
		for _, i := range q.onRow.Order() {
			r.ByDay = append(r.ByDay, domain.WeekdayCodes[i])
		}
	}
	return &r
}

// timeUsed reports whether `at` applies: only with a date.
func (q QuickAdd) timeUsed() bool { return q.When() != domain.WhenNone }

// Input is what the panel currently holds, as the domain wants it. Clock is
// the normalised HH:MM, or the raw text when it does not parse.
func (q QuickAdd) Input() domain.QuickAddInput {
	in := domain.QuickAddInput{Title: q.title.Value(), Assignee: q.For(), When: q.When(), Date: q.date}
	if q.repeating {
		in.Repeat, in.Rotation = q.Repeat(), q.Rotation()
	}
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
	case key.Matches(msg, km.QARepeat):
		return q.toggleRepeat(), QAIntent{}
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
	case QAFieldRepeat:
		switch {
		case key.Matches(msg, km.QALeft):
			q.freqRow = q.freqRow.Move(-1)
		case key.Matches(msg, km.QARight):
			q.freqRow = q.freqRow.Move(1)
		}
		if q.freqRow.Cursor() == freqOff { // the OFF chip is ctrl+r again
			return q.stopRepeat(), QAIntent{}
		}
	case QAFieldEvery:
		switch {
		case key.Matches(msg, km.QADayUp):
			q = q.stepEvery(1)
		case key.Matches(msg, km.QADayDown):
			q = q.stepEvery(-1)
		default:
			if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
				var keep []rune
				for _, r := range msg.Runes {
					if r >= '0' && r <= '9' {
						keep = append(keep, r)
					}
				}
				if len(keep) == 0 {
					return q, QAIntent{}
				}
				msg.Runes = keep
			}
			q.every, _ = q.every.Update(msg)
			if n := q.Interval(); q.every.Value() != "" && strconv.Itoa(n) != strings.TrimLeft(q.every.Value(), "0") && n == q.maxEvery() {
				q.every.SetValue(strconv.Itoa(n)) // typed past the cap: show the cap
				q.every.CursorEnd()
			}
		}
	case QAFieldOn:
		switch {
		case key.Matches(msg, km.QALeft):
			q.onRow = q.onRow.Move(-1)
		case key.Matches(msg, km.QARight):
			q.onRow = q.onRow.Move(1)
		case key.Matches(msg, km.QAToggle):
			q.onRow = q.onRow.Toggle()
		}
	case QAFieldRotate:
		switch {
		case key.Matches(msg, km.QALeft):
			q.rotRow = q.rotRow.Move(-1)
		case key.Matches(msg, km.QARight):
			q.rotRow = q.rotRow.Move(1)
		case key.Matches(msg, km.QAToggle):
			q.rotRow = q.rotRow.Toggle()
		}
	case QAFieldWhen:
		q.whenForced = q.whenForced && !key.Matches(msg, km.QALeft, km.QARight)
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

// toggleRepeat is ctrl+r. Turning it on needs a date and a single assignee,
// as the web's "Repeats" toggle does ("pick a date first", "single assignee
// only"): a missing date is forced (TODAY, and the NONE chip is hidden while
// repeating), several assignees block it with a hint.
func (q QuickAdd) toggleRepeat() QuickAdd {
	if q.repeating {
		return q.stopRepeat()
	}
	if len(q.For()) > 1 {
		q.msg = "repeat: single assignee only"
		return q
	}
	q.repeating = true
	if q.When() == domain.WhenNone {
		q.whenRow = q.whenRow.SetCursor(whenToday)
		q.whenForced = true
	}
	q.whenRow = q.whenRow.WithHidden(whenNone, true)
	if q.freqRow.Cursor() == freqOff {
		q.freqRow = q.freqRow.SetCursor(freqDaily)
	}
	if q.field == QAFieldFor { // that row is hidden now
		q = q.focus(QAFieldWhen)
	}
	return q
}

// stopRepeat turns repeating off and restores the plain panel (a `when` that
// repeating forced goes back to NONE; one the user chose stays).
func (q QuickAdd) stopRepeat() QuickAdd {
	q.repeating = false
	q.whenRow = q.whenRow.WithHidden(whenNone, false)
	if q.whenForced && q.When() == domain.WhenToday {
		q.whenRow = q.whenRow.SetCursor(whenNone)
	}
	q.whenForced = false
	switch q.field {
	case QAFieldRepeat, QAFieldEvery, QAFieldOn, QAFieldRotate:
		q = q.focus(QAFieldWhen)
	}
	return q
}

// stepEvery changes `every N` by delta (never below 1).
func (q QuickAdd) stepEvery(delta int) QuickAdd {
	n := min(max(q.Interval()+delta, 1), q.maxEvery())
	q.every.SetValue(strconv.Itoa(n))
	q.every.CursorEnd()
	return q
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
	if q.repeating {
		fs = []QAField{QAFieldTitle, QAFieldWhen}
	}
	if q.timeUsed() {
		fs = append(fs, QAFieldAt)
	}
	if q.repeating {
		fs = append(fs, QAFieldRepeat, QAFieldEvery)
		if q.Repeat().Freq == domain.FreqWeekly {
			fs = append(fs, QAFieldOn)
		}
		fs = append(fs, QAFieldRotate)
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
	if q.field == QAFieldEvery && f != QAFieldEvery && q.every.Value() != "" {
		q.every.SetValue(strconv.Itoa(q.Interval())) // "007" and "0" read as 7 and 1
	}
	q.field = f
	q.title.Blur()
	q.at.Blur()
	q.every.Blur()
	switch f {
	case QAFieldTitle:
		q.title.Focus()
	case QAFieldAt:
		q.at.Focus()
	case QAFieldEvery:
		q.every.Focus()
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
	if q.repeating && q.When() == domain.WhenNone { // cannot happen (NONE is hidden); the web disables the toggle
		q.msg = "repeat needs a date"
		return q.focus(QAFieldWhen), QAIntent{}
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

// bodyRows is the number of content rows: title, for, when (+ at); while
// repeating, however many the wrapped repeat rows take.
func (q QuickAdd) bodyRows(w int) int {
	if q.repeating {
		n, _ := q.repeatSize(w)
		return n
	}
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

// MinHeight is the fewest rows the panel may be squeezed into (the compact
// form, clipped): the plain panel never goes below its compact height; the
// repeating one keeps just the input line when it must.
func (q QuickAdd) MinHeight(w int) int {
	if q.repeating {
		return 1
	}
	return q.Height(w, true)
}

// lw is the label column's width.
func (q QuickAdd) lw() int {
	switch {
	case q.labelW > 0:
		return q.labelW
	case q.repeating:
		return qaLabelWR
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
	if q.repeating {
		l, _ := q.repeatLines(w)
		return l
	}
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
		if q.rows > 0 && len(lines) > q.rows {
			focus := 0
			if q.repeating {
				_, focus = q.repeatSize(w)
			}
			lines = clipAround(lines, q.rows, focus)
		}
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
	label := "QUICK ADD"
	if q.repeating {
		label += " · REPEATING"
	}
	b := widgets.Box{Label: label, Hint: hint, HintBottom: true, Focused: true, Width: w, Body: strings.Join(lines, "\n")}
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

// ---- the repeating rows -------------------------------------------------------

// rowItem is one piece of a row that may move to the next line: gap is what
// precedes it when it stays on the line.
type rowItem struct{ gap, text string }

// packRow lays items out after lead+label, wrapping onto continuation lines
// that are indented to the same column, inner cells wide in all.
func packRow(lead, label string, items []rowItem, inner int) []string {
	prefix := lead + label
	indent := strings.Repeat(" ", lipgloss.Width(prefix))
	avail := max(inner-lipgloss.Width(prefix), 1)
	lines := []string{}
	cur, curW, first := "", 0, true
	flush := func() {
		p := indent
		if first {
			p = prefix
		}
		lines = append(lines, p+cur)
		cur, curW, first = "", 0, false
	}
	for _, it := range items {
		tw := lipgloss.Width(it.text)
		switch {
		case curW == 0:
			cur, curW = it.text, tw
		case curW+lipgloss.Width(it.gap)+tw <= avail:
			cur += it.gap + it.text
			curW += lipgloss.Width(it.gap) + tw
		default:
			flush()
			cur, curW = it.text, tw
			if it.gap != "" && strings.TrimSpace(ansi.Strip(it.gap)) == "" {
				cur, curW = " "+cur, curW+1 // line up with the chips' own padding
			}
		}
	}
	flush()
	return lines
}

func chipItems(parts []string) []rowItem {
	out := make([]rowItem, 0, len(parts))
	for _, p := range parts {
		out = append(out, rowItem{"", p})
	}
	return out
}

// repeatLines is the body while repeating, wrapped to w, and the index of the
// first line of the focused row:
//
//	> Bins out
//	when   TODAY  TOMORROW  SUN 29 NOV   at 20:00
//	repeat DAILY  WEEKLY  MONTHLY   every 1        (OFF is the first chip)
//	on     MO  TU  WE  TH  FR  SA  SU              (weekly only)
//	rotate 1 ALEX  2 KIMBERLY   replaces "for"
//	next   SUN 29 NOV alex · SUN 6 DEC kimberly · SUN 13 DEC alex
func (q QuickAdd) repeatLines(w int) (lines []string, focusLine int) {
	inner := max(w-2, 1)
	lead := " "
	add := func(f QAField, ls []string) {
		if q.field == f {
			focusLine = len(lines)
		}
		lines = append(lines, ls...)
	}
	add(QAFieldTitle, []string{q.titleLine()})

	// when ... at
	wi := chipItems(q.whenRow.Items(q.th, q.field == QAFieldWhen))
	if q.field == QAFieldWhen && q.whenRow.Cursor() == whenDate {
		wi = append(wi, rowItem{" ", q.th.Muted.Render("+/- day  [/] week")})
	}
	atSt := q.th.Muted
	if q.field == QAFieldAt {
		atSt = q.th.Accented
	}
	wi = append(wi, rowItem{"   ", atSt.Render("at") + " " + q.atValue()})
	whenLines := packRow(lead, q.rowLabel(QAFieldWhen, "when"), wi, inner)
	// focus on `at` points at the line holding it (the last one)
	if q.field == QAFieldAt {
		focusLine = len(lines) + len(whenLines) - 1
	}
	add(QAFieldWhen, whenLines)

	// repeat ... every
	ri := chipItems(q.freqRow.Items(q.th, q.field == QAFieldRepeat))
	evSt := q.th.Muted
	if q.field == QAFieldEvery {
		evSt = q.th.Accented
	}
	ri = append(ri, rowItem{"   ", evSt.Render("every") + " " + q.everyValue()})
	repLines := packRow(lead, q.rowLabel(QAFieldRepeat, "repeat"), ri, inner)
	if q.field == QAFieldEvery {
		focusLine = len(lines) + len(repLines) - 1
	}
	add(QAFieldRepeat, repLines)

	if q.Repeat().Freq == domain.FreqWeekly {
		add(QAFieldOn, packRow(lead, q.rowLabel(QAFieldOn, "on"), chipItems(q.onRow.Items(q.th, q.field == QAFieldOn)), inner))
	}

	ro := chipItems(q.rotRow.Items(q.th, q.field == QAFieldRotate))
	if len(q.members) == 0 {
		ro = []rowItem{{"", q.th.Muted.Render("no members")}}
	}
	ro = append(ro, rowItem{"   ", q.th.Muted.Render(`replaces "for"`)})
	add(QAFieldRotate, packRow(lead, q.rowLabel(QAFieldRotate, "rotate"), ro, inner))

	lines = append(lines, packRow(lead, q.th.Muted.Render("next")+strings.Repeat(" ", max(q.lw()-3, 1)), q.nextItems(), inner)...)
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, inner, "…")
	}
	return lines, focusLine
}

// everyValue is the `every` field's text: the input while focused, otherwise
// what was typed, or a dim 1.
func (q QuickAdd) everyValue() string {
	if q.field == QAFieldEvery {
		return q.every.View()
	}
	if q.every.Value() == "" {
		return q.th.Muted.Render("1")
	}
	return q.th.Title.Render(strconv.Itoa(q.Interval()))
}

// dateKey is the chosen day (yyyy-MM-dd), "" for NONE.
func (q QuickAdd) dateKey() string { return domain.DateKey(q.When(), q.date, q.now, q.tz) }

// NextPreview is the `next` row's occurrences as plain text, one per entry:
// "SUN 29 NOV alex". The dates come from the hook's own arithmetic (what the
// server will really create, see domain.HookSequence), the names from its
// rotation.
func (q QuickAdd) NextPreview() []string {
	var out []string
	for _, it := range q.nextItems() {
		if it.text != "" {
			out = append(out, ansi.Strip(it.text))
		}
	}
	return out
}

func (q QuickAdd) nextItems() []rowItem {
	r := q.Repeat()
	date := q.dateKey()
	if r == nil || date == "" {
		return []rowItem{{"", q.th.Muted.Render("-")}}
	}
	start, err := domain.FloatingDtstart(date, "")
	if err != nil {
		return []rowItem{{"", q.th.Muted.Render("-")}}
	}
	dates := domain.HookSequence(*r, start, nextCount)
	rot := q.Rotation()
	turns := domain.TurnsFor(rot, domain.SeriesAssignee(rot, q.For()), len(dates))
	var items []rowItem
	for i, d := range dates {
		text := q.th.Title.Render(strings.ToUpper(d.Format("Mon 2 Jan")))
		if name := q.memberName(turns[i]); name != "" {
			text += " " + q.th.Muted.Render(name)
		}
		gap := q.th.Muted.Render(" · ")
		items = append(items, rowItem{gap, text})
	}
	return items
}

func (q QuickAdd) memberName(id domain.MemberID) string {
	for _, m := range q.members {
		if m.ID == id {
			return strings.ToLower(m.Name)
		}
	}
	return ""
}

// clipAround keeps n lines of lines: the first (the input line) and a window
// of the rest that holds line focus.
func clipAround(lines []string, n, focus int) []string {
	if n >= len(lines) || n < 1 {
		return lines
	}
	if n == 1 {
		return lines[:1]
	}
	span := n - 1
	start := min(max(focus-span+1, 1), len(lines)-span)
	if focus == 0 {
		start = 1
	}
	return append([]string{lines[0]}, lines[start:start+span]...)
}

// repeatMeta caches repeatSize. The layout asks for the panel's height several
// times per key (Today.clamp, layout), and rendering every row each time was
// most of the UI's run time. The key lists everything the wrapped layout
// depends on, so a hit is always exact.
type repeatMeta struct {
	key      string
	n, focus int
	valid    bool
}

// repeatSize is the number of lines of the repeating body at width w and the
// first line of the focused row, cached.
func (q QuickAdd) repeatSize(w int) (n, focus int) {
	if q.meta == nil {
		l, f := q.repeatLines(w)
		return len(l), f
	}
	key := fmt.Sprint(w, q.field, q.whenRow.Cursor(), q.date, q.at.Value(), q.every.Value(), q.freqRow.Cursor(),
		q.onRow.Order(), q.rotRow.Order(), q.forRow.Order(), q.now.Unix(), q.tz, len(q.members), q.labelW)
	if q.meta.valid && q.meta.key == key {
		return q.meta.n, q.meta.focus
	}
	l, f := q.repeatLines(w)
	*q.meta = repeatMeta{key: key, n: len(l), focus: f, valid: true}
	return len(l), f
}
