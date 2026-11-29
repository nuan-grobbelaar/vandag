package screens

// The Connect screen (§5.1): the server URL, then the device-code sign-in
// (§9). It is a view model: it holds what is on screen and tells the root what
// the user asked for (ConnectIntent); the root runs the network calls and
// reports back through the setters. It never sees the token or the device
// code, only the user code the person has to type into the browser.

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/domain"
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
	StagePick                          // signed in; choosing which household to open (§11.9)
)

// PickRow is one household on the picker.
type PickRow struct{ Name, ID string }

// ConnectIntent is what a key press asks the root to do.
type ConnectIntent struct {
	Submit bool   // enter on the URL step...
	Server string // ...with the text of the field
	Cancel bool   // esc while a sign-in runs, or on a failure: back to the URL field
	Retry  bool   // enter on a failure: a new code
	Picked bool   // enter on the picker: row Pick was chosen
	Pick   int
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

// Stage is the current step.
func (c Connect) Stage() ConnectStage { return c.stage }

// Value is the text of the server field.
func (c Connect) Value() string { return c.input.Value() }

// SetLayout gives the screen its size and footer line.
func (c Connect) SetLayout(w, h int, footer string) Connect {
	c.w, c.h, c.footer = w, h, footer
	c.input.Width = max(w-8, 1)
	return c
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
			if msg.String() == "enter" {
				return c, nil, ConnectIntent{Submit: true, Server: c.input.Value()}
			}
			var cmd tea.Cmd
			c.input, cmd = c.input.Update(msg)
			c.urlErr = "" // typing clears the last complaint
			return c, cmd, ConnectIntent{}
		case StagePick:
			switch msg.String() {
			case "up", "k":
				c.sel = max(c.sel-1, 0)
			case "down", "j":
				c.sel = min(c.sel+1, len(c.picks)-1)
			case "enter":
				return c, nil, ConnectIntent{Picked: true, Pick: c.sel}
			case "esc":
				return c, nil, ConnectIntent{Cancel: true}
			}
			return c, nil, ConnectIntent{}
		case StageFailed:
			switch msg.String() {
			case "enter":
				return c, nil, ConnectIntent{Retry: true}
			case "esc":
				return c, nil, ConnectIntent{Cancel: true}
			}
		default: // a sign-in is running
			if msg.String() == "esc" {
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

// ShowPick shows the household picker with rows.
func (c Connect) ShowPick(rows []PickRow) Connect {
	c.stage, c.picks, c.sel = StagePick, append([]PickRow(nil), rows...), 0
	return c
}

// BeginFinishing shows "opening…" while the chosen household's session is built.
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
	c.input.Focus()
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

	var label string
	var body []cline
	var intro, below []cline
	focused := false
	switch c.stage {
	case StageURL:
		label, focused = "SERVER", true
		body = []cline{{text: "  " + c.input.View(), pri: 0}, {text: "", pri: 8}, {text: "  " + th.Muted.Render("the address of your vandag server"), pri: 5}}
		intro = wrapped("Sign in with your browser. vandag never asks for a password here.", w-2, th.Muted, 6)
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
		label, focused = "CHOOSE A HOUSEHOLD", true
		for i, p := range c.picks {
			line := "  " + th.Muted.Render("  ") + domain.SanitizeText(p.Name)
			if i == c.sel {
				line = "  " + th.Accented.Render("▸ ") + th.Title.Render(domain.SanitizeText(p.Name))
			}
			body = append(body, cline{text: ansi.Truncate(line, tw, "…"), pri: 0})
		}
		body = append(body, blank)
		body = append(body, pad(wrapped("enter  choose    esc  change server", tw, th.Muted, 3))...)
		intro = wrapped("This account is in several households. The choice is kept for this context.", w-2, th.Muted, 6)
	case StageFailed:
		label = "SIGN-IN FAILED"
		body = append(body, pad(wrapped(c.fail, tw, th.LateBadge, 0))...)
		body = append(body, blank)
		body = append(body, pad(wrapped("enter  new code    esc  change server", tw, th.Muted, 3))...)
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
