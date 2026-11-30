package screens

// The Account screen (§11.4): who is signed in to which context and server,
// the state of the sync, and the two actions that leave the session: switching
// context and signing out. It is a view model like Connect: it holds what is
// on screen and tells the root what was asked for (AccountIntent); the root
// writes the contexts file and ends the program. Every string that came from
// a server or a file is sanitised and cut to the width; the token is never
// given to this screen at all.

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/ui/widgets"
)

// ContextRow is one context of the file, as the picker lists it.
type ContextRow struct {
	Name, Kind, Server string
	// Space is the context's space id ("" = none chosen); the New screen uses
	// it to tell which spaces already have a context (§11.12).
	Space string
}

// contextColumns lays rows out as aligned columns: "name  kind  server", the
// name and kind padded to the widest of each so every row lines up. Values
// are sanitised; trailing padding is trimmed.
func contextColumns(rows []ContextRow) []string {
	nameW, kindW := 0, 0
	for _, r := range rows {
		nameW = max(nameW, ansi.StringWidth(clean(r.Name)))
		kindW = max(kindW, ansi.StringWidth(clean(r.Kind)))
	}
	pad := func(s string, w int) string { return s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0)) }
	out := make([]string, len(rows))
	for i, r := range rows {
		t := pad(clean(r.Name), nameW) + "  " + pad(clean(r.Kind), kindW)
		if r.Kind == "server" {
			t += "  " + clean(r.Server)
		}
		out[i] = strings.TrimRight(t, " ")
	}
	return out
}

// newLabel is a "New…" row's text: the word "New" in the accent colour so the
// action stands out from the contexts above it, the rest in style rest.
func newLabel(th *style.Theme, rest lipgloss.Style, tail string) string {
	return th.Accented.Render("New") + rest.Render(tail)
}

// AccountProps is the shared state the root hands to the screen.
type AccountProps struct {
	Keys  keymap.Map // the key names the hints show (zero: the defaults)
	Theme *style.Theme
	// Context is the running context's name, "" for an ad-hoc --server
	// session; Contexts is the file's list (the picker's rows).
	Context  string
	Contexts []ContextRow
	// CanNew adds the picker's last row, "New…" (§11.12).
	CanNew bool
	// Who is the signed-in email (or the member's name when it is unknown).
	Who     string
	Server  string
	Space   string
	Members int
	// Zone is the time zone in use; ZoneFallback says it is the machine's
	// because the space has none set.
	Zone         string
	ZoneFallback bool
	Status       string // Live, Offline, Reconnecting or Local
	// File is the tasks file of a local context ("" for a server one): the
	// screen then has no Signed in, Server, Space, Pending or Last synced
	// rows (§11.8).
	File    string
	Pending int    // changes waiting to send; the sign-out question says they are lost
	Synced  string // last successful sync, "14:02"; "" = none yet
	// Shared are the other contexts on this server: they share the sign-in.
	Shared  []string
	Width   int
	Height  int
	Footer  string
	Message string // one line above the footer (a failed sign-out)
}

// AccountIntent is what a key press asks the root to do.
type AccountIntent struct {
	Back    bool
	Pick    string // the context chosen in the picker
	New     bool   // "New…" was chosen in the picker
	SignOut bool   // y on the sign-out question
}

type accountMode int

const (
	acctView accountMode = iota
	acctPick
	acctConfirm
)

// Account is the screen's state.
type Account struct {
	p    AccountProps
	mode accountMode
	cur  int // picker cursor
	off  int // picker scroll
	msg  string
}

// NewAccount opens the screen on its rows.
func NewAccount() Account { return Account{} }

// SetProps takes the shared state.
func (a Account) SetProps(p AccountProps) Account { a.p = p; return a.clamp() }

// Context is the keymap context for the current step.
func (a Account) Context() keymap.Context {
	switch a.mode {
	case acctPick:
		return keymap.CtxAccountPick
	case acctConfirm:
		return keymap.CtxAccountConfirm
	}
	return keymap.CtxAccount
}

// Picking says the context picker is open.
func (a Account) Picking() bool { return a.mode == acctPick }

// Confirming says the sign-out question is open.
func (a Account) Confirming() bool { return a.mode == acctConfirm }

// Cursor is the picker's highlighted row.
func (a Account) Cursor() int { return a.cur }

// CloseConfirm leaves the sign-out question.
func (a Account) CloseConfirm() Account {
	if a.mode == acctConfirm {
		a.mode = acctView
	}
	return a
}

// SetMessage shows msg above the footer until the next key.
func (a Account) SetMessage(msg string) Account { a.msg = msg; return a }

// Update handles a key.
func (a Account) Update(msg tea.KeyMsg, km keymap.Map) (Account, AccountIntent) {
	a.msg = ""
	switch a.mode {
	case acctPick:
		return a.updatePick(msg, km)
	case acctConfirm:
		switch {
		case key.Matches(msg, km.AcctYes):
			return a, AccountIntent{SignOut: true}
		case key.Matches(msg, km.AcctNo):
			a.mode = acctView
		}
		return a, AccountIntent{}
	}
	switch {
	case key.Matches(msg, km.Back):
		return a, AccountIntent{Back: true}
	case key.Matches(msg, km.AcctSwitch):
		a.mode, a.cur = acctPick, 0
		for i, c := range a.p.Contexts {
			if c.Name == a.p.Context {
				a.cur = i
			}
		}
		return a.clamp(), AccountIntent{}
	case key.Matches(msg, km.AcctSignOut):
		a.mode = acctConfirm
	}
	return a, AccountIntent{}
}

func (a Account) updatePick(msg tea.KeyMsg, km keymap.Map) (Account, AccountIntent) {
	switch {
	case key.Matches(msg, km.Back):
		a.mode = acctView
	case key.Matches(msg, km.Up):
		a.cur--
	case key.Matches(msg, km.Down):
		a.cur++
	case key.Matches(msg, km.AcctChoose):
		if a.p.CanNew && a.cur == len(a.p.Contexts) {
			return a, AccountIntent{New: true}
		}
		if a.cur < 0 || a.cur >= len(a.p.Contexts) {
			return a, AccountIntent{}
		}
		c := a.p.Contexts[a.cur]
		switch {
		case c.Name == a.p.Context:
			a.mode = acctView // already on it
		default:
			return a, AccountIntent{Pick: c.Name}
		}
	}
	return a.clamp(), AccountIntent{}
}

// pickLen is the number of picker rows: the contexts, and "New…" when offered.
func (a Account) pickLen() int { return len(a.p.Contexts) + boolInt(a.p.CanNew) }

// pickRows is how many picker rows fit.
func (a Account) pickRows() int { return max(a.boxHeight()-2, 1) }

func (a Account) clamp() Account {
	a.cur = min(max(a.cur, 0), max(a.pickLen()-1, 0))
	vis := a.pickRows()
	if a.cur < a.off {
		a.off = a.cur
	}
	if a.cur >= a.off+vis {
		a.off = a.cur - vis + 1
	}
	a.off = min(max(a.off, 0), max(a.pickLen()-vis, 0))
	return a
}

// budget is the height left for the header, the box and the status line.
func (a Account) budget() int { return a.p.Height - max(lipgloss.Height(a.p.Footer), 1) }

func (a Account) status() string {
	if a.msg != "" {
		return a.msg
	}
	return a.p.Message
}

// boxHeight is what the box gets: the header takes a row when there is one to
// spare, the rule another when the box keeps its minimum of 3 rows.
func (a Account) boxHeight() int {
	h := a.budget()
	if a.status() != "" {
		h--
	}
	if h >= 1+3 {
		h--
	}
	if h >= 1+3 {
		h--
	}
	return max(h, 3)
}

func clean(s string) string { return domain.SanitizeText(strings.ReplaceAll(s, "\n", " ")) }

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// contextValue is "home  (server)  [2 contexts]".
func (a Account) contextValue() string {
	th := a.p.Theme
	if a.p.Context == "" {
		return th.Muted.Render("none (--server)")
	}
	kind := "server"
	for _, c := range a.p.Contexts {
		if c.Name == a.p.Context {
			kind = clean(c.Kind)
		}
	}
	v := th.Title.Render(clean(a.p.Context)) + th.Muted.Render("  ("+kind+")")
	if n := len(a.p.Contexts); n > 1 {
		v += th.Muted.Render(fmt.Sprintf("  [%d contexts]", n))
	}
	return v
}

func (a Account) rows() []string {
	th, p := a.p.Theme, a.p
	row := func(label, value string) string {
		return " " + th.Muted.Render(fmt.Sprintf("%-14s", label)) + value
	}
	dim := func(s string) string { return th.Muted.Render(s) }
	or := func(s, none string) string {
		if s == "" {
			return dim(none)
		}
		return clean(s)
	}
	space := dim("—")
	if p.Space != "" || p.Members > 0 {
		space = clean(p.Space) + dim(" · "+plural(p.Members, "member", "members"))
	}
	pending := dim("none")
	if p.Pending > 0 {
		pending = th.Accented.Render(plural(p.Pending, "change", "changes") + " waiting to send")
	}
	if p.File != "" {
		return []string{"", row("Context", a.contextValue()), row("File", or(p.File, "—")), row("Status", clean(p.Status))}
	}
	return []string{
		"",
		row("Context", a.contextValue()),
		row("Signed in as", or(p.Who, "—")),
		row("Server", or(p.Server, "—")),
		row("Space", space),
		row("Time zone", a.zoneValue()),
		row("Status", clean(p.Status)),
		row("Pending", pending),
		row("Last synced", or(p.Synced, "not yet")),
	}
}

// zoneValue is the Time zone row: the zone, and when the space has none set,
// that this computer's stands in for it.
func (a Account) zoneValue() string {
	if a.p.Zone == "" {
		return a.p.Theme.Muted.Render("—")
	}
	if a.p.ZoneFallback {
		return clean(a.p.Zone) + a.p.Theme.Muted.Render(" · this computer's (the space has none set)")
	}
	return clean(a.p.Zone)
}

func (a Account) pickLines(w int) []string {
	th := a.p.Theme
	if a.pickLen() == 0 {
		return []string{"", " " + th.Muted.Render("no contexts yet: vandag-tui context add NAME --server URL")}
	}
	var out []string
	cols := contextColumns(a.p.Contexts)
	end := min(a.off+a.pickRows(), a.pickLen())
	for i := a.off; i < end; i++ {
		cursor := " "
		if i == a.cur {
			cursor = th.Accented.Render("▸")
		}
		if i >= len(a.p.Contexts) { // "New…", under the marks, in line with the names
			rest := lipgloss.NewStyle()
			if i == a.cur {
				rest = th.Title
			}
			out = append(out, cursor+ansi.Truncate("  "+newLabel(th, rest, "…"), max(w-1, 1), "…"))
			continue
		}
		mark := " "
		if a.p.Contexts[i].Name == a.p.Context {
			mark = "*"
		}
		text := mark + " " + cols[i]
		if i == a.cur {
			text = th.Title.Render(text)
		}
		out = append(out, cursor+ansi.Truncate(text, max(w-1, 1), "…"))
	}
	return out
}

// confirmLines is the sign-out question (§11.4): it names the contexts that
// share the server's sign-in and the changes that would be lost.
func (a Account) confirmLines(w int) []string {
	th, p := a.p.Theme, a.p
	wrap := func(text string, st lipgloss.Style) []string {
		var out []string
		for _, l := range strings.Split(ansi.Wrap(text, max(w-2, 1), ""), "\n") {
			out = append(out, " "+st.Render(l))
		}
		return out
	}
	out := []string{""}
	out = append(out, wrap("Sign out of "+clean(p.Server)+" on this machine?", th.Title)...)
	if len(p.Shared) > 0 {
		names := make([]string, len(p.Shared))
		for i, n := range p.Shared {
			names[i] = clean(n)
		}
		verb := "shares"
		if len(names) > 1 {
			verb = "share"
		}
		out = append(out, wrap(strings.Join(names, ", ")+" "+verb+" this sign-in and will be signed out too.", th.Muted)...)
	}
	if p.Pending > 0 {
		unsent := "unsent change will be lost."
		if p.Pending > 1 {
			unsent = "unsent changes will be lost."
		}
		out = append(out, wrap(fmt.Sprintf("%d %s", p.Pending, unsent), th.LateBadge)...)
	}
	out = append(out, "")
	out = append(out, wrap("y  sign out    n  cancel", th.Muted)...)
	return out
}

// View renders the screen at exactly Width x Height.
func (a Account) View() string {
	th, w, h := a.p.Theme, a.p.Width, a.p.Height
	if th == nil || w <= 0 || h <= 0 {
		return ""
	}
	var lines []string
	boxH := a.boxHeight()
	room := a.budget() - boolInt(a.status() != "")
	if room >= boxH+1 {
		lines = append(lines, pageHeader(th, w, "VANDAG /", "ACCOUNT", "", "["+a.p.Keys.Label("back")+"]", "← BACK"))
		if room >= boxH+2 {
			lines = append(lines, th.Muted.Render(strings.Repeat("─", w)))
		}
	}
	label, body := "ACCOUNT", a.rows()
	switch a.mode {
	case acctPick:
		label, body = "SWITCH CONTEXT", a.pickLines(w-2)
	case acctConfirm:
		label, body = "SIGN OUT", a.confirmLines(w-2)
	}
	box := widgets.Box{Label: label, Focused: a.mode != acctView, Width: w, Height: boxH, Body: strings.Join(body, "\n")}
	lines = append(lines, strings.Split(box.Render(th), "\n")...)
	lines = clipLines(lines, max(room, 0))
	if st := a.status(); st != "" {
		lines = append(lines, lipgloss.NewStyle().Foreground(th.Late).Render(clean(st)))
	}
	lines = append(lines, strings.Split(a.p.Footer, "\n")...)
	lines = clipLines(lines, h)
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, w, "…")
	}
	return strings.Join(lines, "\n")
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
