package screens

// The Connect screen (§5.1): the server URL, then the device-code sign-in
// (§9). It is a view model: it holds what is on screen and tells the root what
// the user asked for (ConnectIntent); the root runs the network calls and
// reports back through the setters. It never sees the token or the device
// code, only the user code the person has to type into the browser.

import (
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/ui/widgets"
)

// ConnectStage is the step the Connect screen is on.
type ConnectStage int

const (
	StageURL       ConnectStage = iota // typing the server address
	StageStarting                      // asking the server for a code
	StageWaiting                       // the code is shown; polling for approval
	StageFinishing                     // approved: fetching who this is
	StageFailed                        // an error, with a retry
	StagePick                          // signed in; choosing which space to open (§11.9)
)

// PickRow is one space on the picker.
type PickRow struct{ Name, ID string }

// ConnectIntent is what a key press asks the root to do.
type ConnectIntent struct {
	Submit bool   // enter on the URL step...
	Server string // ...with the text of the field
	Cancel bool   // esc while a sign-in runs, or on a failure: back to the URL field
	Retry  bool   // enter on a failure: a new code
	Picked bool   // enter on the picker: row Pick was chosen
	Pick   int
	// Name is the context-name field's text with Submit (§11.12.6; "" = none).
	Name string
	// Open is the context whose row enter was pressed on; NewLocal is enter on
	// "New local context".
	Open     string
	NewLocal bool
}

// Connect is the screen's state. Use NewConnect.
type Connect struct {
	th    *style.Theme
	input textinput.Model
	spin  spinner.Model
	stage ConnectStage

	host   string // the server being signed in to (display only)
	notice string // e.g. "signed out — sign in again"
	urlErr string // inline error under the field
	fail   string // the message of StageFailed

	picks []PickRow // StagePick's rows
	sel   int

	userCode, uri, complete string
	opened                  bool
	expires, now            time.Time

	w, h   int
	footer string

	// The contexts mode (§11.12.6): a name field and the file's contexts, shown
	// on the URL step when the screen is big enough (richActive).
	km      keymap.Map // the user's keys; the zero Map is the defaults
	rich    bool
	rows    []ContextRow
	canNew  bool // "New local context" is offered
	name    textinput.Model
	touched bool   // the name field was typed in: it no longer follows the server
	initial string // the server the field started with
	focus   int    // 0 the server, 1 the name, then the rows, then "New local context"
}

// NewConnect builds the screen on the URL step with server prefilled and an
// optional notice shown under the field.
func NewConnect(th *style.Theme, server, notice string) Connect {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = "https://vandag.example.com"
	in.CharLimit = 300
	in.Cursor.SetMode(cursor.CursorStatic)
	in.PlaceholderStyle = th.Muted
	in.TextStyle = th.Title
	in.SetValue(server)
	in.CursorEnd()
	in.Focus()
	sp := spinner.New(spinner.WithSpinner(spinner.Dot), spinner.WithStyle(th.Accented))
	return Connect{th: th, input: in, spin: sp, notice: notice}
}

// SetKeys gives the screen the user's keys.
func (c Connect) SetKeys(km keymap.Map) Connect { c.km = km; return c }

// keys is the keymap for ctx: the user's, or the defaults for a screen that
// was not given any.
func (c Connect) keys(ctx keymap.Context) keymap.Map {
	km := c.km
	if len(km.Up.Keys()) == 0 {
		km = keymap.Default(1)
	}
	return km.For(ctx)
}

// Stage is the current step.
func (c Connect) Stage() ConnectStage { return c.stage }

// Value is the text of the server field.
func (c Connect) Value() string { return c.input.Value() }

// SetLayout gives the screen its size and footer line.
func (c Connect) SetLayout(w, h int, footer string) Connect {
	c.w, c.h, c.footer = w, h, footer
	c.input.Width = max(w-8, 1)
	c.name.Width = max(w-8-richLabelW, 1)
	return c
}

// richLabelW is the width of "context name " in front of the name field.
const richLabelW = 14

// Minimum size of the contexts mode: below it the screen is the plain one.
const (
	richMinH = 14
	richMinW = 30
)

// WithContexts turns the contexts mode on: rows are the file's contexts, and
// canNewLocal offers "New local context". The server the field holds now is
// the one it started with: signing back in to it makes no new context.
func (c Connect) WithContexts(rows []ContextRow, canNewLocal bool) Connect {
	c.rich, c.rows, c.canNew = true, append([]ContextRow(nil), rows...), canNewLocal
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = "optional"
	in.CharLimit = 32
	in.Cursor.SetMode(cursor.CursorStatic)
	in.PlaceholderStyle = c.th.Muted
	in.TextStyle = c.th.Title
	c.name, c.touched, c.focus = in, false, 0
	c.initial = strings.TrimSpace(c.input.Value())
	return c
}

// RichActive says the contexts mode is on and showing (the URL step, big enough).
func (c Connect) RichActive() bool {
	return c.rich && c.stage == StageURL && c.h >= richMinH && c.w >= richMinW
}

// OnList says the focus is on the contexts list rather than a field.
func (c Connect) OnList() bool { return c.RichActive() && c.focus >= 2 }

// Focus is the focused item: 0 the server, 1 the name, 2 and up the list.
func (c Connect) Focus() int { return c.focus }

// NameValue is the text of the context-name field.
func (c Connect) NameValue() string { return c.name.Value() }

func (c Connect) listLen() int { return len(c.rows) + boolInt(c.canNew) }

func (c Connect) taken(name string) bool {
	for _, r := range c.rows {
		if r.Name == name {
			return true
		}
	}
	return false
}

// hostText is the host (and port) of what was typed into the server field.
func hostText(v string) string {
	if !strings.Contains(v, "://") {
		v = "https://" + v
	}
	if u, err := url.Parse(v); err == nil {
		return u.Host
	}
	return ""
}

// followServer sets the name field to the default for the server typed, until
// the name field has been edited. The default is the host's slug, made free;
// it is empty while the server is the one the field started with.
func (c Connect) followServer() Connect {
	if !c.rich || c.touched {
		return c
	}
	v := strings.TrimSpace(c.input.Value())
	name := ""
	if v != "" && v != c.initial {
		name = DefaultName(hostText(v), c.taken)
	}
	c.name.SetValue(name)
	c.name.CursorEnd()
	return c
}

func (c Connect) setFocus(i int) Connect {
	c.focus = i
	if i == 0 {
		c.input.Focus()
	} else {
		c.input.Blur()
	}
	if i == 1 {
		c.name.Focus()
	} else {
		c.name.Blur()
	}
	return c
}

// updateRich is a key on the URL step in the contexts mode.
func (c Connect) updateRich(msg tea.KeyMsg) (Connect, tea.Cmd, ConnectIntent) {
	total := 2 + c.listLen()
	km := c.keys(keymap.CtxConnect)
	switch { // the down arrow stops at the last row, the other next keys wrap
	case key.Matches(msg, km.ConnNext):
		if msg.Type == tea.KeyDown {
			return c.setFocus(min(c.focus+1, total-1)), nil, ConnectIntent{}
		}
		return c.setFocus((c.focus + 1) % total), nil, ConnectIntent{}
	case key.Matches(msg, km.ConnPrev):
		if msg.Type == tea.KeyUp {
			return c.setFocus(max(c.focus-1, 0)), nil, ConnectIntent{}
		}
		return c.setFocus((c.focus + total - 1) % total), nil, ConnectIntent{}
	case key.Matches(msg, km.ConnEnter):
		switch r := c.focus - 2; {
		case c.focus <= 1:
			return c, nil, ConnectIntent{Submit: true, Server: c.input.Value(), Name: strings.TrimSpace(c.name.Value())}
		case r < len(c.rows):
			return c, nil, ConnectIntent{Open: c.rows[r].Name}
		default:
			return c, nil, ConnectIntent{NewLocal: true}
		}
	}
	var cmd tea.Cmd
	switch c.focus {
	case 0:
		c.input, cmd = c.input.Update(msg)
		c.urlErr = ""
		c = c.followServer()
	case 1:
		if !c.touched && typesText(msg) {
			c.name.SetValue("") // typing replaces the suggested name
		}
		before := c.name.Value()
		c.name, cmd = c.name.Update(msg)
		c.urlErr = ""
		if c.name.Value() != before {
			c.touched = true
		}
	}
	return c, cmd, ConnectIntent{}
}

// SetNow updates the clock the countdown reads.
func (c Connect) SetNow(t time.Time) Connect { c.now = t; return c }

// SetNotice replaces the notice under the field.
func (c Connect) SetNotice(s string) Connect { c.notice = s; return c }

// Update handles a key or a spinner tick. ctrl+c is the root's.
func (c Connect) Update(msg tea.Msg) (Connect, tea.Cmd, ConnectIntent) {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		if c.stage == StageStarting || c.stage == StageWaiting || c.stage == StageFinishing {
			var cmd tea.Cmd
			c.spin, cmd = c.spin.Update(msg)
			return c, cmd, ConnectIntent{}
		}
	case tea.KeyMsg:
		switch c.stage {
		case StageURL:
			if c.RichActive() {
				return c.updateRich(msg)
			}
			if key.Matches(msg, c.keys(keymap.CtxConnect).ConnEnter) {
				return c, nil, ConnectIntent{Submit: true, Server: c.input.Value()}
			}
			var cmd tea.Cmd
			c.input, cmd = c.input.Update(msg)
			c.urlErr = "" // typing clears the last complaint
			return c, cmd, ConnectIntent{}
		case StagePick:
			km := c.keys(keymap.CtxConnectPick)
			switch {
			case key.Matches(msg, km.Up):
				c.sel = max(c.sel-1, 0)
			case key.Matches(msg, km.Down):
				c.sel = min(c.sel+1, len(c.picks)-1)
			case key.Matches(msg, km.ConnEnter):
				return c, nil, ConnectIntent{Picked: true, Pick: c.sel}
			case key.Matches(msg, km.ConnBack):
				return c, nil, ConnectIntent{Cancel: true}
			}
			return c, nil, ConnectIntent{}
		case StageFailed:
			km := c.keys(keymap.CtxConnect)
			switch {
			case key.Matches(msg, km.ConnEnter):
				return c, nil, ConnectIntent{Retry: true}
			case key.Matches(msg, km.ConnBack):
				return c, nil, ConnectIntent{Cancel: true}
			}
		default: // a sign-in is running
			if key.Matches(msg, c.keys(keymap.CtxConnect).ConnBack) {
				return c, nil, ConnectIntent{Cancel: true}
			}
		}
	}
	return c, nil, ConnectIntent{}
}

// BeginStarting shows "contacting <host>…" and returns the spinner's first tick.
func (c Connect) BeginStarting(host string) (Connect, tea.Cmd) {
	c.stage, c.host, c.urlErr, c.fail = StageStarting, host, "", ""
	return c, c.spin.Tick
}

// ShowCode shows the code box. expires is when the code stops working.
func (c Connect) ShowCode(userCode, uri, complete string, opened bool, expires time.Time) Connect {
	c.stage = StageWaiting
	// The client already refuses codes and links with control characters;
	// sanitising again is for whoever calls this with something else.
	c.userCode, c.uri, c.complete = domain.SanitizeText(userCode), domain.SanitizeText(uri), domain.SanitizeText(complete)
	c.opened, c.expires = opened, expires
	return c
}

// Finishing says the browser approved and the app is loading who signed in.
func (c Connect) Finishing() Connect { c.stage = StageFinishing; return c }

// ShowPick shows the space picker with rows.
func (c Connect) ShowPick(rows []PickRow) Connect {
	c.stage, c.picks, c.sel = StagePick, append([]PickRow(nil), rows...), 0
	return c
}

// BeginFinishing shows "opening…" while the chosen space's session is built.
func (c Connect) BeginFinishing() (Connect, tea.Cmd) {
	c.stage = StageFinishing
	return c, c.spin.Tick
}

// Fail shows msg with the retry hint.
func (c Connect) Fail(msg string) Connect { c.stage, c.fail = StageFailed, msg; return c }

// BackToURL returns to the server field, with an optional inline error.
func (c Connect) BackToURL(urlErr string) Connect {
	c.stage, c.urlErr, c.fail = StageURL, urlErr, ""
	c.userCode, c.uri, c.complete = "", "", ""
	c = c.setFocus(0)
	return c
}

type cline struct {
	text string
	pri  int // higher goes first when the screen is short
	grp  int // lines of one wrapped item share a group; 0 = alone
}

var grpSeq atomic.Int64

// protectedPri is the priority at and below which an item is never dropped
// whole: it is cut to what fits, with a visible ellipsis, instead.
const protectedPri = 1

// fitLines keeps at most n lines. It drops whole items, highest pri first (the
// last of equals first). What is left but protected (the code, and the link
// the person has to open) is shortened from its end with a visible "…", never
// silently cut.
func fitLines(ls []cline, n int) []string {
	ls = append([]cline(nil), ls...)
	groupOf := func(i int) (lo, hi int) { // the half-open range of i's item
		lo, hi = i, i+1
		if ls[i].grp != 0 {
			for lo > 0 && ls[lo-1].grp == ls[i].grp {
				lo--
			}
			for hi < len(ls) && ls[hi].grp == ls[i].grp {
				hi++
			}
		}
		return
	}
	for len(ls) > n && len(ls) > 0 {
		drop := -1
		for i, l := range ls {
			if l.pri > protectedPri && (drop < 0 || l.pri >= ls[drop].pri) {
				drop = i
			}
		}
		if drop >= 0 {
			lo, hi := groupOf(drop)
			ls = append(ls[:lo], ls[hi:]...)
			continue
		}
		// only protected items remain: shorten the least important multi-line one
		cut := -1
		for i := range ls {
			if lo, hi := groupOf(i); hi-lo > 1 && (cut < 0 || ls[i].pri >= ls[cut].pri) {
				cut = i
			}
		}
		if cut < 0 { // all single lines: drop the least important
			cut = 0
			for i, l := range ls {
				if l.pri >= ls[cut].pri {
					cut = i
				}
			}
			ls = append(ls[:cut], ls[cut+1:]...)
			continue
		}
		_, hi := groupOf(cut)
		last := hi - 2 // the line that becomes the end of the item
		ls[last].text = ansi.Truncate(ls[last].text, max(lipgloss.Width(ls[last].text)-1, 0), "") + "…"
		ls = append(ls[:hi-1], ls[hi:]...)
	}
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.text
	}
	return out
}

// wrapped splits text to width w (words, then hard) and styles each line.
func wrapped(text string, w int, st lipgloss.Style, pri int) []cline {
	var out []cline
	g := int(grpSeq.Add(1))
	for _, l := range strings.Split(ansi.Wrap(text, max(w, 1), ""), "\n") {
		out = append(out, cline{st.Render(l), pri, g})
	}
	return out
}

// remaining is the countdown text.
func (c Connect) remaining() string {
	d := c.expires.Sub(c.now)
	if c.expires.IsZero() || d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

// View renders the screen at exactly Width x Height.
func (c Connect) View() string {
	th, w, h := c.th, c.w, c.h
	if w <= 0 || h <= 0 {
		return ""
	}
	head := th.Title.Render("VANDAG") + th.Muted.Render(" / SIGN IN")
	lines := []string{ansi.Truncate(head, w, "…")}
	rows := h - 2 // header and footer
	if rows >= 7 {
		lines = append(lines, th.Muted.Render(strings.Repeat("─", w)))
		rows--
	}

	iw := w - 2 // inside the box
	tw := max(iw-2, 1)
	pad := func(ls []cline) []cline {
		for i := range ls {
			ls[i].text = "  " + ls[i].text
		}
		return ls
	}
	blank := cline{text: "", pri: 9}
	if c.RichActive() {
		return c.viewRich(lines, rows)
	}

	var label string
	var body []cline
	var intro, below []cline
	focused := false
	switch c.stage {
	case StageURL:
		label, focused = "SERVER", true
		body = []cline{{text: "  " + c.input.View(), pri: 0}, {text: "", pri: 8}, {text: "  " + th.Muted.Render("the address of your vandag server"), pri: 5}}
		intro = wrapped("Sign in with your browser. vandag never asks for a password here.", w-2, th.Muted, 6)
		below = c.urlBelow(rows)
	case StageStarting:
		label = "SIGN IN"
		body = pad(wrapped(c.spin.View()+"contacting "+c.host+"…", tw, lipgloss.NewStyle(), 0))
	case StageWaiting:
		label, focused = "SIGN IN", true
		wait := "waiting for approval in your browser…"
		if tw < 41 {
			wait = "waiting for approval…"
		}
		linkPri := protectedPri // the link to open matters most when no browser opened
		uriPri, introPri := 6, 5
		if !c.opened {
			uriPri, introPri = 7, 6
		} else {
			uriPri = protectedPri
		}
		body = append(body, blank)
		body = append(body, pad(wrapped("Open this link and approve the sign-in:", tw, th.Muted, introPri))...)
		body = append(body, pad(wrapped(c.uri, tw, th.Title, uriPri))...)
		body = append(body, blank)
		chip := th.ChipOn.Render(c.userCode)
		codeLine := "  " + chip
		if lipgloss.Width(chip)+6 <= tw { // room for the "code" label
			codeLine = "  " + th.Muted.Render("code ") + " " + chip
		}
		body = append(body, cline{text: codeLine, pri: 0})
		body = append(body, blank)
		spinPri, expPri := 3, 4
		if c.opened {
			spinPri, expPri = 2, 3
		}
		body = append(body, pad(wrapped(c.spin.View()+wait, tw, lipgloss.NewStyle(), spinPri))...)
		body = append(body, pad(wrapped("expires in "+c.remaining(), tw, th.Muted, expPri))...)
		if c.opened {
			body = append(body, blank)
			body = append(body, pad(wrapped("Opened in your browser.", tw, th.Muted, 4))...)
		} else if c.complete != "" {
			body = append(body, blank)
			body = append(body, pad(wrapped("Or open this link, the code is filled in:", tw, th.Muted, 2))...)
			body = append(body, pad(wrapped(c.complete, tw, th.Muted, linkPri))...)
		}
	case StageFinishing:
		label = "SIGN IN"
		body = pad(wrapped(c.spin.View()+"approved — signing you in…", tw, lipgloss.NewStyle(), 0))
	case StagePick:
		label, focused = "CHOOSE A SPACE", true
		for i, p := range c.picks {
			line := "  " + th.Muted.Render("  ") + domain.SanitizeText(p.Name)
			if i == c.sel {
				line = "  " + th.Accented.Render("▸ ") + th.Title.Render(domain.SanitizeText(p.Name))
			}
			body = append(body, cline{text: ansi.Truncate(line, tw, "…"), pri: 0})
		}
		body = append(body, blank)
		body = append(body, pad(wrapped(c.km.Label("submit")+"  choose    "+c.km.Label("cancel")+"  change server", tw, th.Muted, 3))...)
		intro = wrapped("This account is in several spaces. The choice is kept for this context.", w-2, th.Muted, 6)
	case StageFailed:
		label = "SIGN-IN FAILED"
		body = append(body, pad(wrapped(c.fail, tw, th.LateBadge, 0))...)
		body = append(body, blank)
		body = append(body, pad(wrapped(c.km.Label("submit")+"  new code    "+c.km.Label("cancel")+"  change server", tw, th.Muted, 3))...)
	}

	// Space: the box is the minimum; then the lines under it (errors and the
	// notice), then the intro above it, then blank rows inside the box.
	boxMin := 3
	belowN := min(len(below), max(rows-boxMin, 0))
	boxRows := rows - belowN
	introN := 0
	if n := len(intro); n > 0 && boxRows-(len(body)+2) >= n+1 && rows >= 11 {
		introN = n + 1 // the text and a blank line
	}
	boxH := max(boxRows-introN, boxMin)
	inner := fitLines(body, boxH-2)
	boxH = len(inner) + 2
	box := widgets.Box{Label: label, Focused: focused, Width: w, Height: boxH, Body: strings.Join(inner, "\n")}
	if introN > 0 {
		for _, l := range fitLines(intro, introN-1) {
			lines = append(lines, " "+l)
		}
		lines = append(lines, "")
	}
	lines = append(lines, strings.Split(box.Render(th), "\n")...)
	for _, l := range fitLines(below, belowN) {
		lines = append(lines, " "+l)
	}

	for len(lines) < h-1 {
		lines = append(lines, "")
	}
	lines = lines[:min(len(lines), h-1)]
	lines = append(lines, c.footer)
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, w, "…")
	}
	return strings.Join(lines, "\n")
}

// urlBelow is what stands under the URL step's boxes: the inline error and the
// notice. rows is the height available to the screen's body.
func (c Connect) urlBelow(rows int) []cline {
	th, w := c.th, c.w
	var below []cline
	if c.urlErr != "" {
		below = append(below, wrapped(c.urlErr, w-2, th.LateBadge, 0)...)
	}
	if c.notice != "" {
		full := wrapped(c.notice, w-2, th.Accented, 1)
		// On a short screen keep the part that matters most (what is kept
		// for the person) rather than the first words of the notice.
		if room := rows - 3 - len(below); len(full) > room {
			if i := strings.LastIndex(c.notice, "; "); i >= 0 {
				if short := wrapped(c.notice[i+2:], w-2, th.Accented, 1); len(short) <= max(room, 1) || len(short) < len(full) {
					full = short
				}
			}
		}
		below = append(below, full...)
	}
	return below
}

// newLocalText is the CONTEXTS box's last row; listRow colours its "New".
const newLocalText = "New local context"

// listRow is row text as shown, its "New" in the accent colour; rest styles
// everything else (bold for the cursor row).
func (c Connect) listRow(text string, rest lipgloss.Style) string {
	if text == newLocalText {
		return newLabel(c.th, rest, strings.TrimPrefix(newLocalText, "New"))
	}
	return rest.Render(text)
}

// listTexts are the rows of the CONTEXTS box, without the cursor.
func (c Connect) listTexts() []string {
	out := make([]string, 0, c.listLen())
	out = append(out, contextColumns(c.rows)...)
	if c.canNew {
		out = append(out, newLocalText)
	}
	return out
}

// viewRich is the URL step in the contexts mode (§11.12.6): the SERVER box with
// the context-name field in it, and the CONTEXTS box under it. lines holds the
// header; rows is the room left for the body (the footer is not in it).
func (c Connect) viewRich(lines []string, rows int) string {
	th, w, h := c.th, c.w, c.h
	tw := max(w-4, 1)
	below := c.urlBelow(rows)
	intro := wrapped("Sign in with your browser. vandag never asks for a password here.", w-2, th.Muted, 6)
	texts := c.listTexts()

	// Space, in the order it is given out: both boxes at their least, what is
	// under them, the list at full height, the server hint, then the intro.
	const aMin, bMin = 4, 3
	belowN := min(len(below), max(rows-aMin-bMin, 0))
	rem := rows - belowN - aMin - bMin
	aH, bH := aMin, bMin
	grow := min(max(len(texts)+2-bMin, 0), max(rem, 0))
	bH += grow
	rem -= grow
	hint := rem >= 1
	if hint {
		aH++
		rem--
	}
	introN := 0
	if n := len(intro); rem >= n+1 {
		introN = n + 1
	}

	a := []string{"  " + c.input.View()}
	if hint {
		a = append(a, "  "+th.Muted.Render("the address of your vandag server"))
	}
	a = append(a, "  "+th.Muted.Render(fmt.Sprintf("%-*s", richLabelW, "context name"))+c.name.View())

	vis := max(bH-2, 1)
	off := 0
	if f := c.focus - 2; f >= 0 {
		off = min(max(f-vis+1, 0), max(len(texts)-vis, 0))
	}
	var b []string
	for i := off; i < min(off+vis, len(texts)); i++ {
		switch {
		case c.focus-2 == i:
			b = append(b, " "+th.Accented.Render("▸ ")+ansi.Truncate(c.listRow(texts[i], th.Title), max(tw-1, 1), "…"))
		default:
			b = append(b, "   "+ansi.Truncate(c.listRow(texts[i], lipgloss.NewStyle()), max(tw-1, 1), "…"))
		}
	}
	if introN > 0 {
		for _, l := range fitLines(intro, introN-1) {
			lines = append(lines, " "+l)
		}
		lines = append(lines, "")
	}
	boxA := widgets.Box{Label: "ADD SERVER", Focused: c.focus <= 1, Width: w, Height: aH, Body: strings.Join(a, "\n")}
	boxB := widgets.Box{Label: "CONTEXTS", Focused: c.focus >= 2, Width: w, Height: bH, Body: strings.Join(b, "\n")}
	lines = append(lines, strings.Split(boxA.Render(th), "\n")...)
	lines = append(lines, strings.Split(boxB.Render(th), "\n")...)
	for _, l := range fitLines(below, belowN) {
		lines = append(lines, " "+l)
	}
	for len(lines) < h-1 {
		lines = append(lines, "")
	}
	lines = lines[:min(len(lines), h-1)]
	lines = append(lines, c.footer)
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, w, "…")
	}
	return strings.Join(lines, "\n")
}
