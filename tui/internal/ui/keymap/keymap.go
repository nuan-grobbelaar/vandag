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
	CtxToday    Context = iota // Today, cursor on the next-up bar or a list row
	CtxWatching                // cursor inside the WATCHING drawer
	CtxTomorrow                // cursor inside the TOMORROW drawer
	CtxInbox                   // the INBOX tab
	CtxQuickAdd                // the quick-add panel is open (§5.7): it owns every key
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

	// Quick-add panel (CtxQuickAdd only). Whatever is not listed here is
	// typed into the focused text field.
	QANext, QAPrev       key.Binding // tab / shift+tab: move between fields
	QALeft, QARight      key.Binding // ←/→: change a chip
	QAToggle             key.Binding // space: toggle a chip in a multi row
	QASave               key.Binding // enter
	QACancel             key.Binding // esc
	QADayUp, QADayDown   key.Binding // +/-: shift the date chip by a day
	QAWeekUp, QAWeekDown key.Binding // ]/[: ... by a week

	// help-only combined entries (j/k shown as one item in the footer).
	moveHelp, topBotHelp, drawersHelp, qaChangeHelp key.Binding

	ctx Context
}

// Default builds the map for the Today context. tabs is the number of person
// tabs (members + inbox); it only affects the "1-N person" help text.
func Default(tabs int) Map {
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
		qaChangeHelp: key.NewBinding(key.WithKeys("left", "right"), key.WithHelp("←/→", "change")),
		moveHelp:     key.NewBinding(key.WithKeys("j", "k"), key.WithHelp("j/k", "move")),
		topBotHelp:   key.NewBinding(key.WithKeys("g", "G"), key.WithHelp("g/G", "top/bottom")),
		drawersHelp:  key.NewBinding(key.WithKeys("w", "t"), key.WithHelp("w/t", "drawers")),
	}
}

// For returns the map with only the bindings that apply in ctx enabled.
func (m Map) For(ctx Context) Map {
	m.ctx = ctx
	qa := ctx == CtxQuickAdd
	for _, b := range []*key.Binding{&m.QANext, &m.QAPrev, &m.QALeft, &m.QARight, &m.QAToggle, &m.QASave,
		&m.QACancel, &m.QADayUp, &m.QADayDown, &m.QAWeekUp, &m.QAWeekDown, &m.qaChangeHelp} {
		b.SetEnabled(qa)
	}
	if qa { // the panel owns every key: nothing else applies, and q is just a letter
		for _, b := range []*key.Binding{&m.Up, &m.Down, &m.Top, &m.Bot, &m.Person, &m.Help, &m.Quit, &m.Toggle,
			&m.Claim, &m.Watching, &m.Tomorrow, &m.Back, &m.Add, &m.moveHelp, &m.topBotHelp, &m.drawersHelp} {
			b.SetEnabled(false)
		}
		return m
	}
	m.Add.SetEnabled(true)
	inDrawer := ctx == CtxWatching || ctx == CtxTomorrow
	m.Toggle.SetEnabled(ctx == CtxToday || ctx == CtxTomorrow) // watching rows are read-only
	m.Claim.SetEnabled(ctx == CtxInbox)
	m.Watching.SetEnabled(ctx == CtxToday || inDrawer)
	m.Tomorrow.SetEnabled(ctx == CtxToday || inDrawer)
	m.drawersHelp.SetEnabled(ctx == CtxToday)
	m.Back.SetEnabled(inDrawer)
	switch ctx {
	case CtxWatching:
		m.Back.SetHelp("w/esc", "back")
	case CtxTomorrow:
		m.Back.SetHelp("t/esc", "back")
	}
	return m
}

// entry is one footer item. Lower drop values go first when the line is too
// narrow.
type entry struct {
	b    key.Binding
	drop int
}

func (m Map) entries() []entry {
	all := []entry{
		{m.moveHelp, 9},
		{m.topBotHelp, 1},
		{m.Toggle, 7},
		{m.Claim, 7},
		{m.Back, 9},
		{m.Person, 2},
		{m.Add, 0}, // the quick-add bar already shows `a`, so this goes first when the line is tight
		{m.drawersHelp, 3},
		{m.Help, 8},
		{m.Quit, 10},
		// quick-add panel: footer order is the order here
		{m.QANext, 6},
		{m.qaChangeHelp, 5},
		{m.QAToggle, 4},
		{m.QASave, 10},
		{m.QACancel, 9},
	}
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

// FullHelp implements help.KeyMap (columns: MOVE, ACT, VIEW). The full legend
// lists every key whatever the context, so it is built from enabled copies.
func (m Map) FullHelp() [][]key.Binding {
	on := func(b key.Binding) key.Binding { b.SetEnabled(true); return b }
	return [][]key.Binding{
		{on(m.moveHelp), on(m.topBotHelp), on(m.Person), on(m.Back)},
		{on(m.Toggle), on(m.Claim), on(m.Add)},
		{on(m.Watching), on(m.Tomorrow), on(m.Help), on(m.Quit)},
	}
}
