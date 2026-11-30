// Package keymap is the global key.Binding set. It also implements
// help.KeyMap, so the footer is generated from the same bindings that handle
// input. It is its own package (not ui/keymap.go) so screens can match keys
// without importing ui.
package keymap

import (
	"fmt"

	"github.com/charmbracelet/bubbles/key"
)

// Context says what the cursor is on, which decides which bindings apply and
// therefore what the footer shows (§4: "it changes with context").
type Context int

const (
	CtxToday          Context = iota // Today, cursor on a list row
	CtxWatching                      // cursor inside the WATCHING drawer
	CtxTomorrow                      // cursor inside the TOMORROW drawer
	CtxInbox                         // the INBOX tab
	CtxQuickAdd                      // the quick-add panel is open (§5.7): it owns every key
	CtxTask                          // the Task screen (§5.6)
	CtxConfirm                       // the Task screen asking "delete?": only y / n / esc
	CtxEdit                          // the Edit screen (§5.6): like quick add, it owns every key
	CtxAll                           // the All tasks mode of a member's tab (§5.3)
	CtxFilter                        // typing in All tasks' `/` filter: it owns every key
	CtxUpdates                       // the Updates screen (§5.5)
	CtxHelp                          // the Help screen (§5.8)
	CtxConnect                       // the Connect screen (§5.1): it owns every key but ctrl+c
	CtxConnectPick                   // its space picker: a list, not a text field
	CtxAccount                       // the Account screen (§11.4)
	CtxAccountPick                   // its context picker
	CtxAccountConfirm                // its "sign out?" question: only y / n / esc
	CtxNewKind                       // the New screen's lists: kind, or which existing space (§11.12)
	CtxNewForm                       // the New screen's form: it owns every key but ctrl+c
	CtxNewWorking                    // the New screen while a space is being made: only ctrl+c
)

// Map holds the bindings. Use For to get the set for one context: bindings
// that do not apply there are disabled, so key.Matches ignores them and the
// help footer leaves them out.
type Map struct {
	Up, Down   key.Binding
	Top, Bot   key.Binding
	Person     key.Binding // 1-9
	Help, Quit key.Binding

	Toggle   key.Binding // space: done / undo
	Claim    key.Binding // c: claim an inbox task
	Watching key.Binding // w: focus the WATCHING drawer (again: back)
	Tomorrow key.Binding // t: focus the TOMORROW drawer (again: back)
	Back     key.Binding // esc: leave a drawer
	Add      key.Binding // a: open the quick-add panel
	Open     key.Binding // enter: open the task under the cursor
	Edit     key.Binding // e: edit the task (from a row, or from the Task screen)
	All      key.Binding // A: toggle between Today and All tasks
	Updates  key.Binding // u: open the Updates screen
	Filter   key.Binding // /: filter All tasks by title
	Delete   key.Binding // d: ask to delete (Task screen)
	Yes, No  key.Binding // y / n,esc: answer "delete?" (CtxConfirm)

	// Quick-add panel (CtxQuickAdd only). Whatever is not listed here is
	// typed into the focused text field.
	QANext, QAPrev       key.Binding // tab / shift+tab: move between fields
	QALeft, QARight      key.Binding // ←/→: change a chip
	QAToggle             key.Binding // space: toggle a chip in a multi row
	QASave               key.Binding // enter
	QACancel             key.Binding // esc
	QADayUp, QADayDown   key.Binding // +/-: shift the date chip by a day
	QAWeekUp, QAWeekDown key.Binding // ]/[: ... by a week
	QARepeat             key.Binding // ctrl+r: turn repeating on/off (quick add only, not Edit)

	// Edit screen (CtxEdit only; it also uses the QA* bindings above).
	EditNotes key.Binding // ctrl+e: edit the notes in $EDITOR
	EditSave  key.Binding // ctrl+s: save from any field (enter is a newline inside the notes)

	// Typing in the All tasks filter (CtxFilter only). Whatever is not
	// listed here is typed into the filter.
	FilterKeep, FilterClear key.Binding // enter keeps the filter, esc clears it
	FilterOff               key.Binding // esc: clear an applied filter (see WithFilterOff)

	// Updates screen.
	MarkSeenBack key.Binding // esc: back, and mark everything seen
	HelpScroll   key.Binding // j/k: scroll the Help screen when it is taller than the terminal
	HelpEsc      key.Binding // esc: close the Help screen

	// Connect screen (CtxConnect only). Whatever is not listed is typed into
	// the server field.
	ConnEnter, ConnBack, ConnQuit key.Binding
	ConnMove                      key.Binding // tab / shift+tab / up / down: between the fields and the contexts (§11.12.6); footer only
	ConnNext, ConnPrev            key.Binding // the keys behind ConnMove (the field-next and field-prev actions)

	// Account screen (§11.4). Account (`,`) opens it from a list screen; the
	// rest apply on the screen itself.
	Account     key.Binding
	AcctSwitch  key.Binding // s: pick another context
	AcctSignOut key.Binding // o: sign out (asks first)
	AcctChoose  key.Binding // enter: take the context under the cursor
	AcctYes     key.Binding // y: yes, sign out
	AcctNo      key.Binding // n, esc: do not

	// help-only combined entries (j/k shown as one item in the footer).
	moveHelp, topBotHelp, drawersHelp, qaChangeHelp, scrollHelp, openFooter key.Binding

	ctx       Context
	editNotes bool // CtxEdit with the notes stop focused (see WithEditNotes)

	cfg     Config     // where the keys came from (Label reads it)
	persons [][]string // the keys of person-1 .. person-9 (Person is their union)
	tabs    int        // how many of them count
}

// Default builds the map for the Today context with the default keys. tabs
// is the number of person tabs (members + inbox). A user's keys come from
// Config.Map.
func Default(tabs int) Map { return Config{}.Map(tabs) }

// base is the map with the default keys and the default help texts; Config.Map
// then puts the user's keys on it and finish rebuilds what depends on them.
func base(tabs int) Map {
	if tabs < 1 {
		tabs = 1
	}
	if tabs > 9 {
		tabs = 9
	}
	personKeys := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}[:tabs]
	label := "1"
	if tabs > 1 {
		label = fmt.Sprintf("1-%d", tabs)
	}
	return Map{
		Up:           key.NewBinding(key.WithKeys("k", "up")),
		Down:         key.NewBinding(key.WithKeys("j", "down")),
		Top:          key.NewBinding(key.WithKeys("g", "home")),
		Bot:          key.NewBinding(key.WithKeys("G", "end")),
		Person:       key.NewBinding(key.WithKeys(personKeys...), key.WithHelp(label, "person")),
		Help:         key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
		Quit:         key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit")),
		Toggle:       key.NewBinding(key.WithKeys(" "), key.WithHelp("space", "done")),
		Claim:        key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "claim")),
		Watching:     key.NewBinding(key.WithKeys("w"), key.WithHelp("w", "watching drawer")),
		Tomorrow:     key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "tomorrow drawer")),
		Back:         key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
		Add:          key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "add")),
		Open:         key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open")),
		Edit:         key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit")),
		All:          key.NewBinding(key.WithKeys("A"), key.WithHelp("A", "all tasks")),
		Updates:      key.NewBinding(key.WithKeys("u"), key.WithHelp("u", "updates")),
		Filter:       key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
		FilterKeep:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "keep")),
		FilterClear:  key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "clear")),
		FilterOff:    key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "clear filter")),
		MarkSeenBack: key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back + mark seen")),
		HelpScroll:   key.NewBinding(key.WithKeys("j", "k", "up", "down"), key.WithHelp("j/k", "scroll")),
		HelpEsc:      key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "close")),
		openFooter:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open")),
		ConnEnter:    key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "continue")),
		ConnBack:     key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
		ConnQuit:     key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("ctrl+c", "quit")),
		ConnMove:     key.NewBinding(key.WithKeys("tab", "shift+tab", "up", "down"), key.WithHelp("tab", "contexts")),
		ConnNext:     key.NewBinding(key.WithKeys("tab", "down")),
		ConnPrev:     key.NewBinding(key.WithKeys("shift+tab", "up")),
		Account:      key.NewBinding(key.WithKeys(","), key.WithHelp(",", "account")),
		AcctSwitch:   key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "switch context")),
		AcctSignOut:  key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "sign out")),
		AcctChoose:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "choose")),
		AcctYes:      key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "sign out")),
		AcctNo:       key.NewBinding(key.WithKeys("n", "esc"), key.WithHelp("n", "cancel")),
		Delete:       key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "delete")),
		Yes:          key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "delete")),
		No:           key.NewBinding(key.WithKeys("n", "esc"), key.WithHelp("n", "cancel")),
		EditNotes:    key.NewBinding(key.WithKeys("ctrl+e"), key.WithHelp("ctrl+e", "notes in $EDITOR")),
		EditSave:     key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", "save")),
		scrollHelp:   key.NewBinding(key.WithKeys("j", "k"), key.WithHelp("j/k", "scroll notes")),
		QANext:       key.NewBinding(key.WithKeys("tab", "down"), key.WithHelp("tab", "next field")),
		QAPrev:       key.NewBinding(key.WithKeys("shift+tab", "up"), key.WithHelp("shift+tab", "previous field")),
		QALeft:       key.NewBinding(key.WithKeys("left")),
		QARight:      key.NewBinding(key.WithKeys("right")),
		QAToggle:     key.NewBinding(key.WithKeys(" "), key.WithHelp("space", "toggle")),
		QASave:       key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "add")),
		QACancel:     key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
		QADayUp:      key.NewBinding(key.WithKeys("+", "="), key.WithHelp("+", "next day")),
		QADayDown:    key.NewBinding(key.WithKeys("-", "_"), key.WithHelp("-", "previous day")),
		QAWeekUp:     key.NewBinding(key.WithKeys("]"), key.WithHelp("]", "next week")),
		QAWeekDown:   key.NewBinding(key.WithKeys("["), key.WithHelp("[", "previous week")),
		QARepeat:     key.NewBinding(key.WithKeys("ctrl+r"), key.WithHelp("ctrl+r", "repeat")),
		qaChangeHelp: key.NewBinding(key.WithKeys("left", "right"), key.WithHelp("←/→", "change")),
		moveHelp:     key.NewBinding(key.WithKeys("j", "k"), key.WithHelp("j/k", "move")),
		topBotHelp:   key.NewBinding(key.WithKeys("g", "G"), key.WithHelp("g/G", "top/bottom")),
		drawersHelp:  key.NewBinding(key.WithKeys("w", "t"), key.WithHelp("w/t", "drawers")),
	}
}

// For returns the map with only the bindings that apply in ctx enabled.
func (m Map) For(ctx Context) Map {
	m.ctx = ctx
	all := []*key.Binding{&m.Up, &m.Down, &m.Top, &m.Bot, &m.Person, &m.Help, &m.Quit, &m.Toggle,
		&m.Claim, &m.Watching, &m.Tomorrow, &m.Back, &m.Add, &m.Open, &m.Edit, &m.Delete, &m.Yes, &m.No,
		&m.All, &m.Updates, &m.Filter, &m.FilterKeep, &m.FilterClear, &m.FilterOff, &m.MarkSeenBack, &m.HelpScroll, &m.HelpEsc, &m.openFooter,
		&m.QANext, &m.QAPrev, &m.QALeft, &m.QARight, &m.QAToggle, &m.QASave, &m.QACancel,
		&m.QADayUp, &m.QADayDown, &m.QAWeekUp, &m.QAWeekDown, &m.QARepeat, &m.EditNotes, &m.EditSave,
		&m.ConnEnter, &m.ConnBack, &m.ConnQuit, &m.ConnMove, &m.ConnNext, &m.ConnPrev,
		&m.Account, &m.AcctSwitch, &m.AcctSignOut, &m.AcctChoose, &m.AcctYes, &m.AcctNo,
		&m.moveHelp, &m.topBotHelp, &m.drawersHelp, &m.qaChangeHelp, &m.scrollHelp}
	for _, b := range all {
		b.SetEnabled(false)
	}
	on := func(bs ...*key.Binding) {
		for _, b := range bs {
			b.SetEnabled(true)
		}
	}
	panel := []*key.Binding{&m.QANext, &m.QAPrev, &m.QALeft, &m.QARight, &m.QAToggle, &m.QASave,
		&m.QACancel, &m.QADayUp, &m.QADayDown, &m.QAWeekUp, &m.QAWeekDown, &m.qaChangeHelp}
	switch ctx {
	case CtxQuickAdd: // the panel owns every key: nothing else applies, and q is just a letter
		on(panel...)
		on(&m.QARepeat)
		return m
	case CtxEdit: // same: the screen owns every key
		on(panel...)
		on(&m.EditNotes, &m.EditSave)
		// ctrl+s works on every field but is in the footer only on the notes stop
		// (entries), where enter does not save.
		m.QASave.SetHelp(m.lbl(m.QASave), "save")
		return m
	case CtxTask:
		on(&m.Toggle, &m.Edit, &m.Delete, &m.scrollHelp, &m.Back, &m.Up, &m.Down, &m.Top, &m.Bot)
		m.Claim.SetEnabled(false) // the root turns it on for an inbox task
		return m
	case CtxConfirm:
		on(&m.Yes, &m.No)
		return m
	case CtxConnect:
		on(&m.ConnEnter, &m.ConnBack, &m.ConnQuit, &m.ConnNext, &m.ConnPrev)
		return m
	case CtxConnectPick: // the space picker: the arrows (j/k too) move, enter chooses
		on(&m.ConnEnter, &m.ConnBack, &m.ConnQuit, &m.Up, &m.Down)
		return m
	case CtxAccount:
		on(&m.AcctSwitch, &m.AcctSignOut, &m.Back)
		return m
	case CtxAccountPick:
		on(&m.Up, &m.Down, &m.moveHelp, &m.AcctChoose, &m.Back)
		m.Back.SetHelp(m.lbl(m.Back), "cancel")
		return m
	case CtxAccountConfirm:
		on(&m.AcctYes, &m.AcctNo)
		return m
	case CtxNewKind:
		on(&m.Up, &m.Down, &m.moveHelp, &m.AcctChoose, &m.Back)
		m.Back.SetHelp(m.lbl(m.Back), "back")
		return m
	case CtxNewForm:
		on(&m.QANext, &m.QAPrev, &m.QASave, &m.QACancel)
		m.QASave.SetHelp(m.lbl(m.QASave), "create")
		m.QACancel.SetHelp(m.lbl(m.QACancel), "back")
		return m
	case CtxNewWorking:
		on(&m.ConnQuit)
		return m
	case CtxFilter: // typing: enter keeps, esc clears, arrows still move; everything else is text
		on(&m.FilterKeep, &m.FilterClear)
		m.Up = keepNamed(m.Up) // the printable ones are typed into the filter
		m.Down = keepNamed(m.Down)
		return m
	case CtxUpdates:
		on(&m.Up, &m.Down, &m.Open, &m.moveHelp, &m.openFooter, &m.Claim, &m.MarkSeenBack)
		m.Back = m.MarkSeenBack
		return m
	case CtxHelp:
		on(&m.Help, &m.HelpEsc, &m.HelpScroll, &m.Up, &m.Down, &m.Top, &m.Bot)
		m.Help.SetHelp(m.lbl(m.Help), "close")
		m.HelpScroll.SetEnabled(false) // the root turns it on when the text is taller than the screen
		return m
	}
	// A list context.
	on(&m.Up, &m.Down, &m.Top, &m.Bot, &m.Person, &m.Help, &m.Quit, &m.moveHelp, &m.topBotHelp, &m.Add,
		&m.Open, &m.Edit, &m.Updates, &m.Account)
	inboxTab := ctx == CtxInbox
	m.All.SetEnabled(!inboxTab) // the INBOX tab has no All tasks
	m.Filter.SetEnabled(ctx == CtxAll)
	m.openFooter.SetEnabled(ctx == CtxAll)
	if ctx == CtxAll {
		m.All.SetHelp(m.lbl(m.All), "today")
	}
	inDrawer := ctx == CtxWatching || ctx == CtxTomorrow
	m.Toggle.SetEnabled(ctx == CtxToday || ctx == CtxTomorrow || ctx == CtxAll) // watching rows are read-only
	m.Claim.SetEnabled(ctx == CtxInbox)
	m.Watching.SetEnabled(ctx == CtxToday || inDrawer)
	m.Tomorrow.SetEnabled(ctx == CtxToday || inDrawer)
	m.drawersHelp.SetEnabled(ctx == CtxToday)
	m.Back.SetEnabled(inDrawer)
	switch ctx {
	case CtxWatching:
		m.Back.SetHelp(m.joinLbl(m.Watching, m.Back), "back")
	case CtxTomorrow:
		m.Back.SetHelp(m.joinLbl(m.Tomorrow, m.Back), "back")
	}
	return m
}

// WithConnect returns the map with the Connect footer's `enter` and `esc`
// texts for the screen's step; an empty text turns that binding off (the
// server field has no esc, a running sign-in has no enter).
func (m Map) WithConnect(enter, esc string) Map {
	if enter == "" {
		m.ConnEnter.SetEnabled(false)
	} else {
		m.ConnEnter.SetHelp("enter", enter)
	}
	if esc == "" {
		m.ConnBack.SetEnabled(false)
	} else {
		m.ConnBack.SetHelp("esc", esc)
	}
	return m
}

// WithConnectMove returns the map with the Connect footer's `tab` text for what
// is focused ("contexts" on a field, "next" on a context row); an empty text
// turns it off (the screen has no contexts list, or a sign-in is running).
func (m Map) WithConnectMove(text string) Map {
	if text == "" {
		m.ConnMove.SetEnabled(false)
	} else {
		m.ConnMove.SetEnabled(true)
		m.ConnMove.SetHelp(m.lbl(m.ConnNext), text)
	}
	return m
}

// WithAccount returns the map with the Account screen's `s` and `o` turned on
// or off (a demo or a test has no contexts to switch to, a session with no
// server nothing to sign out of).
func (m Map) WithAccount(canSwitch, canSignOut bool) Map {
	m.AcctSwitch.SetEnabled(m.AcctSwitch.Enabled() && canSwitch)
	m.AcctSignOut.SetEnabled(m.AcctSignOut.Enabled() && canSignOut)
	return m
}

// WithRepeat returns the map with ctrl+r's footer text for the panel's state:
// `repeat` while it is off, `repeat off` while it is on.
func (m Map) WithRepeat(on bool) Map {
	if on {
		m.QARepeat.SetHelp(m.lbl(m.QARepeat), "repeat off")
	} else {
		m.QARepeat.SetHelp(m.lbl(m.QARepeat), "repeat")
	}
	return m
}

// WithEditNotes returns the Edit map for the notes stop being focused (or not).
// There `enter` is a newline, `ctrl+s` saves (shown in the footer), `ctrl+e`
// opens $EDITOR and `tab` moves on; the chip keys do not apply. The footer's
// order there is its own (see entries). The bindings still match the same
// keys whatever the flag says: the screen decides what a key does.
func (m Map) WithEditNotes(on bool) Map {
	if m.ctx != CtxEdit || !on {
		return m
	}
	m.editNotes = true
	m.QASave.SetHelp(m.lbl(m.QASave), "newline")
	m.EditNotes.SetHelp(m.lbl(m.EditNotes), "$EDITOR")
	m.QANext.SetHelp(m.lbl(m.QANext), "next")
	m.qaChangeHelp.SetEnabled(false)
	m.QAToggle.SetEnabled(false)
	return m
}

// WithClaim returns the map with `c claim` turned on or off (the Task screen
// shows it for an unclaimed task only).
func (m Map) WithClaim(on bool) Map { m.Claim.SetEnabled(on); return m }

// WithFilterOff returns the map with `esc clear filter` turned on or off (on
// in All tasks while a filter is applied).
func (m Map) WithFilterOff(on bool) Map { m.FilterOff.SetEnabled(on); return m }

// WithScroll returns the map with the Help screen's `j/k scroll` turned on or
// off (on only while the text does not fit).
func (m Map) WithScroll(on bool) Map { m.HelpScroll.SetEnabled(on); return m }

// WithToggle returns the map with `space` turned on or off (disabled for a
// non-assignee on a shared task, same canToggle rule as the web).
func (m Map) WithToggle(on bool) Map { m.Toggle.SetEnabled(on); return m }

// entry is one footer item. Lower drop values go first when the line is too
// narrow.
type entry struct {
	b    key.Binding
	drop int
}

func (m Map) entries() []entry {
	if m.ctx == CtxEdit && m.editNotes {
		return filterEnabled([]entry{
			{m.QASave, 7}, {m.EditSave, 10}, {m.EditNotes, 5}, {m.QANext, 4}, {m.QACancel, 9},
		})
	}
	if m.ctx == CtxAll {
		// AllTasks.dc.html's order: j/k, space, enter, e, g/G, /, A, q. Person,
		// help and add go first when the line is tight, then g/G and e.
		return filterEnabled([]entry{
			{m.moveHelp, 9}, {m.Toggle, 8}, {m.openFooter, 7}, {m.Edit, 4}, {m.topBotHelp, 3},
			{m.Filter, 6}, {m.FilterOff, 6}, {m.Person, 1}, {m.Add, 0}, {m.All, 5}, {m.Help, 2}, {m.Quit, 10},
		})
	}
	all := []entry{
		{m.moveHelp, 9},
		{m.topBotHelp, 1},
		{m.Toggle, 7},
		{m.openFooter, 6},
		{m.Claim, 7},
		{m.Edit, 0}, // dropped first: Today's footer keeps g/G and the rest at 80 columns
		{m.Filter, 5},
		{m.FilterOff, 5},
		{m.HelpScroll, 8},
		{m.Delete, 8},
		{m.scrollHelp, 9},
		{m.AcctSwitch, 8},
		{m.AcctSignOut, 9},
		{m.AcctChoose, 10},
		{m.Back, 9},
		{m.AcctYes, 10},
		{m.AcctNo, 9},
		{m.Yes, 10},
		{m.No, 9},
		{m.Person, 2},
		{m.Add, 0}, // the quick-add bar already shows `a`, so this goes first when the line is tight
		{m.All, 4},
		{m.drawersHelp, 3},
		{m.Help, 8},
		{m.Account, -1}, // dropped first: it only shows where the line has room
		{m.HelpEsc, 9},
		{m.Quit, 10},
		{m.ConnEnter, 10}, {m.ConnMove, 8}, {m.ConnBack, 9}, {m.ConnQuit, 10},
		// quick-add panel: footer order is the order here
		{m.QANext, 6},
		{m.qaChangeHelp, 5},
		{m.QAToggle, 4},
		{m.QARepeat, 5}, // "ctrl+r repeat off" is longer: at 80 columns while repeating, `space toggle` goes first
		{m.EditNotes, 5},
		{m.QASave, 10},
		{m.QACancel, 9},
		{m.FilterKeep, 10},
		{m.FilterClear, 9},
	}
	return filterEnabled(all)
}

func filterEnabled(all []entry) []entry {
	var out []entry
	for _, e := range all {
		if e.b.Enabled() {
			out = append(out, e)
		}
	}
	return out
}

// ShortHelp implements help.KeyMap: the footer items for the current context.
func (m Map) ShortHelp() []key.Binding {
	var out []key.Binding
	for _, e := range m.entries() {
		out = append(out, e.b)
	}
	return out
}

// Short is ShortHelp, shortened until fits reports the line fits: the least
// important items (g/G, then the person keys, then the drawer keys) go first,
// so q, j/k and ? stay longest.
func (m Map) Short(fits func([]key.Binding) bool) []key.Binding {
	es := m.entries()
	for {
		bs := make([]key.Binding, len(es))
		for i, e := range es {
			bs[i] = e.b
		}
		if len(es) <= 1 || fits(bs) {
			return bs
		}
		lo := 0
		for i, e := range es {
			if e.drop < es[lo].drop {
				lo = i
			}
		}
		es = append(es[:lo:lo], es[lo+1:]...)
	}
}

// HelpRow is one line of the Help screen: the binding to show and the Map
// fields it stands for (j/k stands for Down and Up).
type HelpRow struct {
	Fields  []string
	Binding key.Binding
}

// helpRows is the Help screen's table, the single source of FullHelp and of
// HelpFields. The wording is the Help wireframe's, which is longer than the
// footer's ("done / undo", not "done"). A binding added to Map must get a
// row here or an entry in helpOnly, or TestFullHelpCoversEveryBinding fails.
func (m Map) helpRows() [][]HelpRow {
	full := func(b key.Binding, k, desc string, fields ...string) HelpRow {
		b.SetEnabled(true)
		b.SetHelp(k, desc)
		return HelpRow{Fields: fields, Binding: b}
	}
	// j/k and g/G are two bindings each; the Help rows stand for both.
	moves := key.NewBinding(key.WithKeys(union(m.Down.Keys(), m.Up.Keys())...))
	ends := key.NewBinding(key.WithKeys(union(m.Top.Keys(), m.Bot.Keys())...))
	return [][]HelpRow{
		{
			full(moves, m.moveLabel(true), "move cursor", "Down", "Up"),
			full(ends, m.topBotHelp.Help().Key, "top / bottom", "Top", "Bot"),
			full(m.Person, m.Person.Help().Key, "switch person", "Person"),
			full(m.All, m.lbl(m.All), "all tasks / today", "All"),
			full(m.Updates, m.lbl(m.Updates), "updates", "Updates"),
			full(m.Open, m.lbl(m.Open), "open task", "Open"),
			full(m.Back, m.lbl(m.Back), "back", "Back"),
		},
		{
			full(m.Toggle, m.lbl(m.Toggle), "done / undo", "Toggle"),
			full(m.Add, m.lbl(m.Add), "quick add", "Add"),
			full(m.Claim, m.lbl(m.Claim), "claim (inbox)", "Claim"),
			full(m.Edit, m.lbl(m.Edit), "edit", "Edit"),
			full(m.Delete, m.lbl(m.Delete), "delete ("+m.lbl(m.Yes)+" to confirm)", "Delete"),
		},
		{
			full(m.Watching, m.lbl(m.Watching), "watching drawer", "Watching"),
			full(m.Tomorrow, m.lbl(m.Tomorrow), "tomorrow drawer", "Tomorrow"),
			full(m.Filter, m.lbl(m.Filter), "filter", "Filter"),
			full(m.Account, m.lbl(m.Account), "account/context", "Account"),
			full(m.Help, m.lbl(m.Help), "close help", "Help"),
			full(m.Quit, m.lbl(m.Quit), "quit", "Quit"),
		},
	}
}

// HelpTitles are the Help screen's column headings, one per FullHelp column.
var HelpTitles = []string{"MOVE", "ACT", "VIEW"}

// FullHelp implements help.KeyMap (columns: MOVE, ACT, VIEW; see HelpTitles).
// It lists every key a list screen answers to, whatever the context, as
// enabled copies of the bindings.
func (m Map) FullHelp() [][]key.Binding {
	var out [][]key.Binding
	for _, col := range m.helpRows() {
		var bs []key.Binding
		for _, r := range col {
			bs = append(bs, r.Binding)
		}
		out = append(out, bs)
	}
	return out
}

// HelpFields lists, per FullHelp column, the Map field names each row stands
// for.
func (m Map) HelpFields() [][][]string {
	var out [][][]string
	for _, col := range m.helpRows() {
		var c [][]string
		for _, r := range col {
			c = append(c, r.Fields)
		}
		out = append(out, c)
	}
	return out
}

// helpOnly lists Map's bindings that FullHelp deliberately leaves out, with
// the reason; TestFullHelpCoversEveryBinding holds every other one to it.
var helpOnly = map[string]string{
	"Yes": "part of delete (y to confirm)", "No": "part of delete (y to confirm)",
	"QANext": "panel keys: ? is text there", "QAPrev": "panel keys", "QALeft": "panel keys", "QARight": "panel keys",
	"QAToggle": "panel keys", "QASave": "panel keys", "QACancel": "panel keys", "QADayUp": "panel keys",
	"QADayDown": "panel keys", "QAWeekUp": "panel keys", "QAWeekDown": "panel keys", "QARepeat": "quick add only", "EditNotes": "Edit screen only", "EditSave": "Edit screen only",
	"FilterKeep": "typing in the filter", "FilterClear": "typing in the filter", "FilterOff": "esc while a filter is applied",
	"ConnEnter": "Connect screen only", "ConnBack": "Connect screen only", "ConnQuit": "Connect screen only", "ConnMove": "Connect screen only",
	"ConnNext": "Connect screen only", "ConnPrev": "Connect screen only",
	"AcctSwitch": "Account screen only", "AcctSignOut": "Account screen only", "AcctChoose": "Account screen only",
	"AcctYes": "Account screen only", "AcctNo": "Account screen only",
	"MarkSeenBack": "esc on Updates; listed as back", "HelpScroll": "Help screen's own", "HelpEsc": "Help screen's own",
}

// HelpOnly reports which Map fields FullHelp leaves out, and why (for tests).
func HelpOnly() map[string]string { return helpOnly }
