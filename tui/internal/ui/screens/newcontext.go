package screens

// The New screen (§11.12): makes a context, and the space behind it. It is a
// view model like Account and Connect: it holds what is on screen, checks the
// form, and tells the root what was asked for (NewContextIntent); the root
// does the calls and the writes and reports back through the setters.

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/contexts"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/localstore"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/ui/widgets"
)

// NewStage is the step the New screen is on.
type NewStage int

const (
	NewStageKind     NewStage = iota // which kind of context
	NewStageExisting                 // which existing space
	NewStageForm                     // the fields
	NewStageWorking                  // the answer of a call is awaited
)

// NewKind is what is being made.
type NewKind int

const (
	NewLocal         NewKind = iota // a context with its tasks in a file here
	NewServerSpace                  // a new space on the server, and a context for it
	NewExistingSpace                // a context for a space the account is already in
)

// SpaceChoice is a space an existing-space context can be made for.
type SpaceChoice struct{ ID, Name string }

// NewContextProps is the shared state the root hands to the screen.
type NewContextProps struct {
	Keys  keymap.Map // the key names the hints show (zero: the defaults)
	Theme *style.Theme
	// Server is the server the session is signed in to ("" = no server kinds);
	// CanCreate says a new space can be made on it.
	Server    string
	CanCreate bool
	// Names are the contexts the file has now: taken, and uniqued against.
	Names []string
	// Zone is the machine's IANA zone (the default of a new space's zone).
	Zone string
	// Member is the running member's name, the default of "Your name".
	Member string
	// Made is a space an earlier try on this server made but could not save a
	// context for (§11.12.4): a new space then saves a context for it and never
	// makes another.
	Made   *SpaceChoice
	Width  int
	Height int
	Footer string
}

// NewContextForm is a valid form, ready to be carried out.
type NewContextForm struct {
	Kind    NewKind
	Context string
	Space   string // new space: its name
	Member  string // your name; "" is allowed for a local context
	Zone    string // "" is allowed for a local context
	SpaceID string // existing space: its id (and, with MadeID, a space made by an earlier try)
	// MadeID and MadeName are a space an earlier try made but could not save a
	// context for: nothing more is asked of the server for it.
	MadeID, MadeName string
}

// NewContextIntent is what a key press asks the root to do.
type NewContextIntent struct {
	Back   bool            // esc on the first step: leave the screen
	Submit *NewContextForm // enter on a valid form
}

type fieldID int

const (
	fContext fieldID = iota
	fSpace
	fMember
	fZone
)

type field struct {
	id    fieldID
	label string
	in    textinput.Model
}

// NewContext is the screen's state. Use OpenNewContext.
type NewContext struct {
	p         NewContextProps
	stage     NewStage
	localOnly bool // opened over Connect: the local form is the first step
	cur, off  int  // list cursor and scroll

	spaces  []SpaceChoice // the existing spaces that have no context here yet
	loading bool          // the spaces are being listed
	listErr string

	kind   NewKind
	chosen SpaceChoice // the existing space
	fields []field
	focus  int
	// touched says the person has typed in the context-name field: the default
	// then stops following the space name.
	touched bool
	made    *SpaceChoice // a space made by an earlier try (§11.12.4)
	err     string
	working string
}

// OpenNewContext opens the screen. With localOnly it starts on the local form
// and esc leaves it (the Connect screen's "New local context"); otherwise it
// starts on the kind step, and loading says the account's spaces are being
// listed.
func OpenNewContext(p NewContextProps, localOnly, loading bool) NewContext {
	n := NewContext{p: p, localOnly: localOnly, loading: loading && p.Server != ""}
	if localOnly {
		return n.enterForm(NewLocal, SpaceChoice{})
	}
	return n
}

// SetProps takes the shared state.
func (n NewContext) SetProps(p NewContextProps) NewContext { n.p = p; return n.clamp() }

// Stage is the current step.
func (n NewContext) Stage() NewStage { return n.stage }

// Context is the keymap context for the current step.
func (n NewContext) Context() keymap.Context {
	switch n.stage {
	case NewStageForm:
		return keymap.CtxNewForm
	case NewStageWorking:
		return keymap.CtxNewWorking
	}
	return keymap.CtxNewKind
}

// Kinds are the rows of the first step, in order.
func (n NewContext) Kinds() []NewKind {
	rows := []NewKind{NewLocal}
	if n.p.Server != "" {
		if n.p.CanCreate {
			rows = append(rows, NewServerSpace)
		}
		if len(n.spaces) > 0 {
			rows = append(rows, NewExistingSpace)
		}
	}
	return rows
}

// SetSpaces gives the existing spaces that have no context on the server yet,
// or the reason they could not be listed.
func (n NewContext) SetSpaces(spaces []SpaceChoice, err string) NewContext {
	n.spaces, n.listErr, n.loading = append([]SpaceChoice(nil), spaces...), err, false
	if err != "" {
		n.spaces = nil
	}
	return n.clamp()
}

// Cursor is the highlighted row of a list step.
func (n NewContext) Cursor() int { return n.cur }

// Focus is the focused field of the form.
func (n NewContext) Focus() int { return n.focus }

// Value is the text of the form's field number i ("" when there is none).
func (n NewContext) Value(i int) string {
	if i < 0 || i >= len(n.fields) {
		return ""
	}
	return n.fields[i].in.Value()
}

// FieldLabels are the labels of the form's fields, in order.
func (n NewContext) FieldLabels() []string {
	out := make([]string, len(n.fields))
	for i, f := range n.fields {
		out[i] = f.label
	}
	return out
}

// BeginWorking shows text while the root's call is out.
func (n NewContext) BeginWorking(text string) NewContext {
	n.stage, n.working, n.err = NewStageWorking, text, ""
	return n
}

// Fail goes back to the form with msg under it and every value kept.
func (n NewContext) Fail(msg string) NewContext {
	n.stage, n.working, n.err = NewStageForm, "", msg
	return n
}

// FailSaved is Fail for a space that was made but whose context could not be
// saved: the retry skips making it again.
func (n NewContext) FailSaved(made SpaceChoice, msg string) NewContext {
	n.made = &made
	n = n.Fail(msg)
	for i, f := range n.fields {
		if f.id == fContext {
			n = n.setFocus(i)
		}
	}
	return n
}

func (n NewContext) newInput(value, placeholder string, limit int) textinput.Model {
	th := n.p.Theme
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = placeholder
	in.CharLimit = limit
	in.Cursor.SetMode(cursor.CursorStatic)
	if th != nil {
		in.PlaceholderStyle = th.Muted
		in.TextStyle = th.Title
	}
	in.SetValue(value)
	in.CursorEnd()
	return in
}

func (n NewContext) taken(name string) bool {
	for _, t := range n.p.Names {
		if t == name {
			return true
		}
	}
	return false
}

// DefaultName is the context name suggested for base (a space name): the slug
// of it, made free. It is "" for an empty base, and "space" when the base has
// no letters or digits to make a slug of.
func DefaultName(base string, taken func(string) bool) string {
	if strings.TrimSpace(base) == "" {
		return ""
	}
	s := contexts.Slug(base)
	if s == "" {
		s = "space"
	}
	return contexts.FreeIn(s, taken)
}

// escAction is the action the screen's esc hint names: leaving the form is
// cancel, going back up the lists is back.
func (n NewContext) escAction() string {
	if n.stage == NewStageForm {
		return "cancel"
	}
	return "back"
}

func (n NewContext) enterForm(kind NewKind, sp SpaceChoice) NewContext {
	n.kind, n.chosen, n.stage, n.err, n.touched, n.made, n.focus = kind, sp, NewStageForm, "", false, nil, 0
	ctx := func(value string) field {
		return field{fContext, "Context name", n.newInput(value, "a short name, e.g. home", 32)}
	}
	switch kind {
	case NewLocal:
		zone := "blank = this computer's"
		if n.p.Zone != "" {
			zone = "blank = " + n.p.Zone
		}
		n.fields = []field{
			ctx(DefaultName("local", n.taken)),
			{fMember, "Your name", n.newInput("", "optional (Me)", 64)},
			{fZone, "Time zone", n.newInput("", zone, 64)},
		}
	case NewServerSpace:
		ctxDefault := ""
		if n.p.Made != nil {
			made := *n.p.Made
			ctxDefault = DefaultName(made.Name, n.taken)
			n.made = &made
			n.err = fmt.Sprintf("space %q was already created: %s saves its context", clean(made.Name), n.p.Keys.Label("submit"))
		}
		n.fields = []field{
			{fSpace, "Space name", n.newInput("", "e.g. Home", 64)},
			{fMember, "Your name", n.newInput(n.p.Member, "how others see you", 64)},
			{fZone, "Time zone", n.newInput(n.p.Zone, "e.g. Europe/London", 64)},
			ctx(ctxDefault),
		}
	case NewExistingSpace:
		n.fields = []field{ctx(DefaultName(sp.Name, n.taken))}
	}
	return n.setFocus(0)
}

func (n NewContext) setFocus(i int) NewContext {
	fs := append([]field(nil), n.fields...)
	for j := range fs {
		if j == i {
			fs[j].in.Focus()
			fs[j].in.CursorEnd() // typing goes after what is there, a default included
		} else {
			fs[j].in.Blur()
		}
	}
	n.fields, n.focus = fs, i
	return n
}

// Update handles a key. ctrl+c is the root's.
func (n NewContext) Update(msg tea.KeyMsg, km keymap.Map) (NewContext, tea.Cmd, NewContextIntent) {
	switch n.stage {
	case NewStageKind, NewStageExisting:
		return n.updateList(msg, km)
	case NewStageForm:
		return n.updateForm(msg, km)
	}
	return n, nil, NewContextIntent{}
}

func (n NewContext) listLen() int {
	if n.stage == NewStageExisting {
		return len(n.spaces)
	}
	return len(n.Kinds())
}

func (n NewContext) updateList(msg tea.KeyMsg, km keymap.Map) (NewContext, tea.Cmd, NewContextIntent) {
	switch {
	case key.Matches(msg, km.Back):
		if n.stage == NewStageExisting {
			n.stage, n.cur = NewStageKind, 0
			for i, k := range n.Kinds() {
				if k == NewExistingSpace {
					n.cur = i
				}
			}
			return n.clamp(), nil, NewContextIntent{}
		}
		return n, nil, NewContextIntent{Back: true}
	case key.Matches(msg, km.Up):
		n.cur--
	case key.Matches(msg, km.Down):
		n.cur++
	case key.Matches(msg, km.AcctChoose):
		if n.cur < 0 || n.cur >= n.listLen() {
			return n, nil, NewContextIntent{}
		}
		if n.stage == NewStageExisting {
			return n.enterForm(NewExistingSpace, n.spaces[n.cur]), nil, NewContextIntent{}
		}
		switch k := n.Kinds()[n.cur]; k {
		case NewExistingSpace:
			n.stage, n.cur, n.off = NewStageExisting, 0, 0
		default:
			return n.enterForm(k, SpaceChoice{}), nil, NewContextIntent{}
		}
	}
	return n.clamp(), nil, NewContextIntent{}
}

func (n NewContext) updateForm(msg tea.KeyMsg, km keymap.Map) (NewContext, tea.Cmd, NewContextIntent) {
	last := len(n.fields) - 1
	switch {
	case key.Matches(msg, km.QACancel):
		switch {
		case n.localOnly:
			return n, nil, NewContextIntent{Back: true}
		case n.kind == NewExistingSpace:
			n.stage = NewStageExisting
		default:
			n.stage, n.cur = NewStageKind, 0
			for i, k := range n.Kinds() {
				if k == n.kind {
					n.cur = i
				}
			}
		}
		n.err = ""
		return n.clamp(), nil, NewContextIntent{}
	case key.Matches(msg, km.QANext): // the down arrow stops at the last field, the others wrap
		if msg.Type == tea.KeyDown {
			return n.setFocus(min(n.focus+1, last)), nil, NewContextIntent{}
		}
		return n.setFocus((n.focus + 1) % len(n.fields)), nil, NewContextIntent{}
	case key.Matches(msg, km.QAPrev):
		if msg.Type == tea.KeyUp {
			return n.setFocus(max(n.focus-1, 0)), nil, NewContextIntent{}
		}
		return n.setFocus((n.focus + last) % len(n.fields)), nil, NewContextIntent{}
	case key.Matches(msg, km.QASave):
		form, errText, at := n.validate()
		if errText != "" {
			n.err = errText
			return n.setFocus(at), nil, NewContextIntent{}
		}
		return n, nil, NewContextIntent{Submit: &form}
	}
	// Anything else is text for the focused field.
	fs := append([]field(nil), n.fields...)
	var cmd tea.Cmd
	if fs[n.focus].id == fContext && !n.touched && typesText(msg) {
		fs[n.focus].in.SetValue("") // typing replaces a suggested name
	}
	before := fs[n.focus].in.Value()
	fs[n.focus].in, cmd = fs[n.focus].in.Update(msg)
	n.fields, n.err = fs, ""
	if fs[n.focus].in.Value() != before {
		switch fs[n.focus].id {
		case fContext:
			n.touched = true
		case fSpace:
			if !n.touched {
				for i := range n.fields {
					if n.fields[i].id == fContext {
						n.fields[i].in.SetValue(DefaultName(fs[n.focus].in.Value(), n.taken))
						n.fields[i].in.CursorEnd()
					}
				}
			}
		}
	}
	return n, cmd, NewContextIntent{}
}

// typesText reports whether msg inserts text (typed or pasted), as opposed
// to editing or moving within it. Used to let the first character typed
// replace a suggested name, while backspace and arrows still edit it.
func typesText(msg tea.Msg) bool {
	k, ok := msg.(tea.KeyMsg)
	return ok && (k.Type == tea.KeyRunes || k.Type == tea.KeySpace)
}

// printable is the rule of a space name and of a member name: 1 to 64
// characters, none that SanitizeText would change, no newline or tab.
func printable(s string) bool {
	c := utf8.RuneCountInString(s)
	return c >= 1 && c <= 64 && domain.SanitizeText(s) == s && !strings.ContainsAny(s, "\n\t")
}

// validate checks the form (§11.12.3): the first problem in field order comes
// back as text with the field to focus.
func (n NewContext) validate() (form NewContextForm, msg string, at int) {
	form = NewContextForm{Kind: n.kind, SpaceID: n.chosen.ID}
	if n.made != nil {
		form.MadeID, form.MadeName, form.SpaceID = n.made.ID, n.made.Name, n.made.ID
	}
	for i, f := range n.fields {
		v := strings.TrimSpace(f.in.Value())
		bad := func(m string) (NewContextForm, string, int) { return NewContextForm{}, m, i }
		switch f.id {
		case fContext:
			if err := contexts.ValidName(v); err != nil {
				return bad(err.Error())
			}
			if n.taken(v) {
				return bad(fmt.Sprintf("context %q already exists", v))
			}
			form.Context = v
		case fSpace:
			if n.made != nil {
				form.Space = n.made.Name
				continue
			}
			if !printable(v) {
				return bad("the space name must be 1 to 64 printable characters")
			}
			form.Space = v
		case fMember:
			if n.made != nil {
				continue
			}
			if v == "" && n.kind == NewLocal {
				continue
			}
			if !printable(v) {
				return bad("your name must be 1 to 64 printable characters")
			}
			form.Member = v
		case fZone:
			if n.made != nil {
				continue
			}
			if v == "" {
				if n.kind == NewServerSpace {
					v = n.p.Zone
					if v == "" {
						return bad("enter a time zone (an IANA name such as Europe/London)")
					}
				} else {
					continue
				}
			}
			if !localstore.ValidZone(v) {
				return bad(fmt.Sprintf("%q is not a time zone (use an IANA name such as Europe/London)", v))
			}
			form.Zone = v
		}
	}
	if n.kind == NewExistingSpace {
		form.Space = n.chosen.Name
	}
	return form, "", 0
}

// ---- layout ----------------------------------------------------------------

func (n NewContext) budget() int { return n.p.Height - max(lipgloss.Height(n.p.Footer), 1) }

// errLines is the error wrapped to the width, at most three lines.
func (n NewContext) errLines() []string {
	if n.err == "" {
		return nil
	}
	w := max(n.p.Width-2, 1)
	ls := strings.Split(ansi.Wrap(clean(n.err), w, ""), "\n")
	return ls[:min(len(ls), min(3, max(n.budget()-3, 0)))]
}

func (n NewContext) boxHeight() int {
	rem := n.budget() - len(n.errLines())
	h := rem
	if rem >= 1+3 {
		h--
	}
	if rem >= 2+3 {
		h--
	}
	return max(h, 3)
}

func (n NewContext) visible() int { return max(n.boxHeight()-2, 1) }

func (n NewContext) clamp() NewContext {
	n.cur = min(max(n.cur, 0), max(n.listLen()-1, 0))
	vis := n.visible()
	if n.cur < n.off {
		n.off = n.cur
	}
	if n.cur >= n.off+vis {
		n.off = n.cur - vis + 1
	}
	n.off = min(max(n.off, 0), max(n.listLen()-vis, 0))
	return n
}

func (n NewContext) kindText(k NewKind) string {
	server := clean(n.p.Server)
	switch k {
	case NewServerSpace:
		return "Space on " + server
	case NewExistingSpace:
		return "Existing space on " + server
	}
	return "Local (this computer only)"
}

func (n NewContext) listLines(w int, texts []string, extra []string) []string {
	th := n.p.Theme
	var out []string
	end := min(n.off+n.visible(), len(texts))
	for i := n.off; i < end; i++ {
		if i == n.cur {
			out = append(out, th.Accented.Render("▸ ")+ansi.Truncate(th.Title.Render(texts[i]), max(w-2, 1), "…"))
		} else {
			out = append(out, "  "+ansi.Truncate(texts[i], max(w-2, 1), "…"))
		}
	}
	if len(out) < n.visible() {
		for _, l := range extra {
			out = append(out, " "+ansi.Truncate(l, max(w-1, 1), "…"))
		}
	}
	return out
}

// formLines is the form's text and the line the focused field is on.
func (n NewContext) formLines(w int) (lines []string, focusLine int) {
	th := n.p.Theme
	inline := w >= 44
	const labelW = 14
	if n.kind == NewExistingSpace {
		lines = append(lines, " "+th.Muted.Render(fmt.Sprintf("%-*s", labelW, "Space"))+ansi.Truncate(th.Title.Render(clean(n.chosen.Name)), max(w-labelW-2, 1), "…"))
	}
	for i, f := range n.fields {
		in := f.in
		if inline {
			in.Width = max(w-labelW-3, 1)
			if i == n.focus {
				focusLine = len(lines)
			}
			lines = append(lines, " "+th.Muted.Render(fmt.Sprintf("%-*s", labelW, f.label))+in.View())
			continue
		}
		in.Width = max(w-3, 1)
		lines = append(lines, " "+th.Muted.Render(f.label))
		if i == n.focus {
			focusLine = len(lines)
		}
		lines = append(lines, " "+in.View())
	}
	return lines, focusLine
}

// View renders the screen at exactly Width x Height.
func (n NewContext) View() string {
	th, w, h := n.p.Theme, n.p.Width, n.p.Height
	if th == nil || w <= 0 || h <= 0 {
		return ""
	}
	n = n.clamp()
	errs := n.errLines()
	boxH := n.boxHeight()
	room := n.budget() - len(errs)
	var lines []string
	if room >= boxH+1 {
		lines = append(lines, pageHeader(th, w, "VANDAG /", "NEW CONTEXT", "", "["+n.p.Keys.Label(n.escAction())+"]", "← BACK"))
		if room >= boxH+2 {
			lines = append(lines, th.Muted.Render(strings.Repeat("─", w)))
		}
	}
	iw := w - 2
	label, focused := "NEW CONTEXT", true
	var body []string
	switch n.stage {
	case NewStageKind:
		var texts, extra []string
		for _, k := range n.Kinds() {
			texts = append(texts, n.kindText(k))
		}
		switch {
		case n.loading:
			extra = []string{"", th.Muted.Render("checking your spaces…")}
		case n.listErr != "":
			extra = []string{"", th.Muted.Render("could not list your spaces: " + clean(n.listErr))}
		}
		body = n.listLines(iw, texts, extra)
	case NewStageExisting:
		label = "EXISTING SPACE"
		texts := make([]string, len(n.spaces))
		for i, s := range n.spaces {
			texts[i] = clean(s.Name)
		}
		body = n.listLines(iw, texts, nil)
	case NewStageForm:
		switch n.kind {
		case NewLocal:
			label = "LOCAL CONTEXT"
		case NewServerSpace:
			label = "NEW SPACE"
		}
		all, at := n.formLines(iw)
		vis := max(boxH-2, 1)
		off := min(max(at-vis+1, 0), max(len(all)-vis, 0))
		body = all[off:min(off+vis, len(all))]
	case NewStageWorking:
		label, focused = "WORKING", false
		body = []string{"", "  " + n.working}
	}
	box := widgets.Box{Label: label, Focused: focused, Width: w, Height: boxH, Body: strings.Join(body, "\n")}
	lines = append(lines, strings.Split(box.Render(th), "\n")...)
	lines = clipLines(lines, max(room, 0))
	for _, l := range errs {
		lines = append(lines, " "+lipgloss.NewStyle().Foreground(th.Late).Render(l))
	}
	lines = append(lines, strings.Split(n.p.Footer, "\n")...)
	lines = clipLines(lines, h)
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, w, "…")
	}
	return strings.Join(lines, "\n")
}
