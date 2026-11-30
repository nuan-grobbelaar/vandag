package keymap

// User-configurable keys (docs/tui-design.md §12). An Action is the stable,
// user-facing name for one or more Map bindings that always carry the same
// keys. keys.json maps action names to key lists; Resolve checks that file's
// content and Config.Map builds the Map from it. The TUI only reads the file.

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

// CtrlC is the key that always quits. It cannot be rebound or given to
// another action.
const CtrlC = "ctrl+c"

// Action is one rebindable thing the app does.
type Action struct {
	Name string   // kebab-case, stable: what keys.json calls it
	Desc string   // one line for `vandag-tui keys` and the docs
	Keys []string // the default keys (the same as the defaults in Default)
	// Required actions can be rebound but not unbound: without them a screen
	// cannot be left, answered or navigated.
	Required bool
	// TextSafe actions may use a printable key even where a text field has
	// the focus: they only act on rows that are not text (the chip rows), or
	// on arrows (see For).
	TextSafe bool
	// NoDigits actions act on a row that also takes digits (`every N`), so
	// digits and ':' are refused as their keys.
	NoDigits bool

	targets func(m *Map) []*key.Binding
}

// Person actions are person-1 .. person-9; they have no targets of their own.
const personPrefix = "person-"

func one(f func(m *Map) *key.Binding) func(m *Map) []*key.Binding {
	return func(m *Map) []*key.Binding { return []*key.Binding{f(m)} }
}

// registry is every action, in the order `vandag-tui keys` lists them.
var registry = buildRegistry()

func buildRegistry() []Action {
	a := []Action{
		{Name: "up", Desc: "move the cursor up (also scrolls)", Keys: []string{"k", "up"}, Required: true, TextSafe: true,
			targets: one(func(m *Map) *key.Binding { return &m.Up })},
		{Name: "down", Desc: "move the cursor down (also scrolls)", Keys: []string{"j", "down"}, Required: true, TextSafe: true,
			targets: one(func(m *Map) *key.Binding { return &m.Down })},
		{Name: "top", Desc: "jump to the first row", Keys: []string{"g", "home"},
			targets: one(func(m *Map) *key.Binding { return &m.Top })},
		{Name: "bottom", Desc: "jump to the last row", Keys: []string{"G", "end"},
			targets: one(func(m *Map) *key.Binding { return &m.Bot })},
	}
	for i := 1; i <= 9; i++ {
		a = append(a, Action{Name: fmt.Sprintf("%s%d", personPrefix, i), Desc: fmt.Sprintf("switch to tab %d (a member, or the inbox)", i),
			Keys: []string{fmt.Sprint(i)}})
	}
	a = append(a,
		Action{Name: "help", Desc: "open or close the Help screen", Keys: []string{"?"}, Required: true,
			targets: one(func(m *Map) *key.Binding { return &m.Help })},
		Action{Name: "quit", Desc: "quit from a list screen (ctrl+c always quits, even with this unbound)", Keys: []string{"q", CtrlC},
			targets: one(func(m *Map) *key.Binding { return &m.Quit })},
		Action{Name: "account", Desc: "open the Account screen", Keys: []string{","},
			targets: one(func(m *Map) *key.Binding { return &m.Account })},
		Action{Name: "updates", Desc: "open the Updates screen", Keys: []string{"u"},
			targets: one(func(m *Map) *key.Binding { return &m.Updates })},
		Action{Name: "all-tasks", Desc: "switch between Today and All tasks", Keys: []string{"A"},
			targets: one(func(m *Map) *key.Binding { return &m.All })},
		Action{Name: "add", Desc: "open quick add", Keys: []string{"a"},
			targets: one(func(m *Map) *key.Binding { return &m.Add })},
		Action{Name: "open", Desc: "open the task under the cursor; choose in a list", Keys: []string{"enter"}, Required: true,
			targets: func(m *Map) []*key.Binding { return []*key.Binding{&m.Open, &m.openFooter, &m.AcctChoose} }},
		Action{Name: "edit", Desc: "edit the task", Keys: []string{"e"},
			targets: one(func(m *Map) *key.Binding { return &m.Edit })},
		Action{Name: "toggle", Desc: "mark the task done or not done", Keys: []string{" "},
			targets: one(func(m *Map) *key.Binding { return &m.Toggle })},
		Action{Name: "claim", Desc: "claim an unassigned task", Keys: []string{"c"},
			targets: one(func(m *Map) *key.Binding { return &m.Claim })},
		Action{Name: "watching", Desc: "focus the WATCHING drawer (again: back)", Keys: []string{"w"},
			targets: one(func(m *Map) *key.Binding { return &m.Watching })},
		Action{Name: "tomorrow", Desc: "focus the TOMORROW drawer (again: back)", Keys: []string{"t"},
			targets: one(func(m *Map) *key.Binding { return &m.Tomorrow })},
		Action{Name: "back", Desc: "go back; leave a drawer; close Help", Keys: []string{"esc"}, Required: true,
			targets: func(m *Map) []*key.Binding { return []*key.Binding{&m.Back, &m.MarkSeenBack, &m.HelpEsc} }},
		Action{Name: "filter", Desc: "filter All tasks by title", Keys: []string{"/"},
			targets: one(func(m *Map) *key.Binding { return &m.Filter })},
		Action{Name: "delete", Desc: "delete the task (asks first)", Keys: []string{"d"},
			targets: one(func(m *Map) *key.Binding { return &m.Delete })},
		Action{Name: "confirm-yes", Desc: "answer yes to delete? and sign out?", Keys: []string{"y"}, Required: true,
			targets: func(m *Map) []*key.Binding { return []*key.Binding{&m.Yes, &m.AcctYes} }},
		Action{Name: "confirm-no", Desc: "answer no to delete? and sign out?", Keys: []string{"n", "esc"}, Required: true,
			targets: func(m *Map) []*key.Binding { return []*key.Binding{&m.No, &m.AcctNo} }},
		Action{Name: "filter-keep", Desc: "keep the filter and stop typing", Keys: []string{"enter"}, Required: true,
			targets: one(func(m *Map) *key.Binding { return &m.FilterKeep })},
		Action{Name: "filter-clear", Desc: "clear the filter", Keys: []string{"esc"}, Required: true,
			targets: func(m *Map) []*key.Binding { return []*key.Binding{&m.FilterClear, &m.FilterOff} }},
		Action{Name: "account-switch", Desc: "Account screen: pick another context", Keys: []string{"s"},
			targets: one(func(m *Map) *key.Binding { return &m.AcctSwitch })},
		Action{Name: "account-sign-out", Desc: "Account screen: sign out (asks first)", Keys: []string{"o"},
			targets: one(func(m *Map) *key.Binding { return &m.AcctSignOut })},
		Action{Name: "submit", Desc: "add / save / create / continue in a form", Keys: []string{"enter"}, Required: true,
			targets: func(m *Map) []*key.Binding { return []*key.Binding{&m.QASave, &m.ConnEnter} }},
		Action{Name: "cancel", Desc: "leave a form without saving", Keys: []string{"esc"}, Required: true,
			targets: func(m *Map) []*key.Binding { return []*key.Binding{&m.QACancel, &m.ConnBack} }},
		Action{Name: "field-next", Desc: "next field in a form", Keys: []string{"tab", "down"}, Required: true,
			targets: func(m *Map) []*key.Binding { return []*key.Binding{&m.QANext, &m.ConnNext} }},
		Action{Name: "field-prev", Desc: "previous field in a form", Keys: []string{"shift+tab", "up"},
			targets: func(m *Map) []*key.Binding { return []*key.Binding{&m.QAPrev, &m.ConnPrev} }},
		Action{Name: "chip-left", Desc: "form: previous chip", Keys: []string{"left"}, Required: true, TextSafe: true,
			targets: one(func(m *Map) *key.Binding { return &m.QALeft })},
		Action{Name: "chip-right", Desc: "form: next chip", Keys: []string{"right"}, Required: true, TextSafe: true,
			targets: one(func(m *Map) *key.Binding { return &m.QARight })},
		Action{Name: "chip-toggle", Desc: "form: pick or drop the chip (several-of rows)", Keys: []string{" "}, Required: true, TextSafe: true,
			targets: one(func(m *Map) *key.Binding { return &m.QAToggle })},
		Action{Name: "day-next", Desc: "form: date one day later (every N up)", Keys: []string{"+", "="}, TextSafe: true, NoDigits: true,
			targets: one(func(m *Map) *key.Binding { return &m.QADayUp })},
		Action{Name: "day-prev", Desc: "form: date one day earlier (every N down)", Keys: []string{"-", "_"}, TextSafe: true, NoDigits: true,
			targets: one(func(m *Map) *key.Binding { return &m.QADayDown })},
		Action{Name: "week-next", Desc: "form: date one week later", Keys: []string{"]"}, TextSafe: true,
			targets: one(func(m *Map) *key.Binding { return &m.QAWeekUp })},
		Action{Name: "week-prev", Desc: "form: date one week earlier", Keys: []string{"["}, TextSafe: true,
			targets: one(func(m *Map) *key.Binding { return &m.QAWeekDown })},
		Action{Name: "repeat", Desc: "quick add: repeating on or off", Keys: []string{"ctrl+r"},
			targets: one(func(m *Map) *key.Binding { return &m.QARepeat })},
		Action{Name: "edit-notes", Desc: "Edit: edit the notes in $EDITOR", Keys: []string{"ctrl+e"},
			targets: one(func(m *Map) *key.Binding { return &m.EditNotes })},
		Action{Name: "edit-save", Desc: "Edit: save from any field", Keys: []string{"ctrl+s"},
			targets: one(func(m *Map) *key.Binding { return &m.EditSave })},
	)
	return a
}

// Actions lists every action in display order.
func Actions() []Action { return append([]Action(nil), registry...) }

// Lookup finds an action by name.
func Lookup(name string) (Action, bool) {
	for _, a := range registry {
		if a.Name == name {
			return a, true
		}
	}
	return Action{}, false
}

func (a Action) isPerson() bool { return strings.HasPrefix(a.Name, personPrefix) }

// personIndex is 0..8 for person-1..9.
func (a Action) personIndex() int { return int(a.Name[len(a.Name)-1] - '1') }

// Problem is one thing in keys.json that was ignored.
type Problem struct {
	Action string // "" when it is about the file
	Reason string
}

func (p Problem) String() string {
	if p.Action == "" {
		return p.Reason
	}
	a := p.Action // a name from the file may hold anything: show it escaped unless it is plain
	if strings.ContainsFunc(a, func(r rune) bool { return !unicode.IsPrint(r) }) {
		a = strconv.QuoteToASCII(a)
	}
	return a + ": " + p.Reason
}

// Config is the user's overrides after checking: only valid bindings, each a
// complete replacement for that action's default keys. The zero value is the
// defaults.
type Config struct {
	over map[string][]string
}

// Overridden reports whether the user changed action name.
func (c Config) Overridden(name string) bool { _, ok := c.over[name]; return ok }

// KeysFor is the keys action name has now (the user's, else the defaults).
// quit always includes ctrl+c.
func (c Config) KeysFor(name string) []string {
	a, ok := Lookup(name)
	if !ok {
		return nil
	}
	return append([]string(nil), c.keysOf(a)...)
}

func (c Config) keysOf(a Action) []string {
	if k, ok := c.over[a.Name]; ok {
		if a.Name == "quit" {
			return append(append([]string(nil), k...), CtrlC)
		}
		return k
	}
	return a.Keys
}

// Map builds the keymap for a view with tabs person tabs.
func (c Config) Map(tabs int) Map {
	m := base(tabs)
	m.cfg = c
	m.persons = make([][]string, 9)
	for _, a := range registry {
		keys := c.keysOf(a)
		if a.isPerson() {
			m.persons[a.personIndex()] = keys
			continue
		}
		for _, b := range a.targets(&m) {
			if len(keys) == 0 {
				b.SetKeys() // nil: the binding is off
			} else {
				b.SetKeys(keys...)
			}
		}
	}
	m.finish(tabs)
	return m
}

// ---- key names ----------------------------------------------------------

var keyNames = func() map[string]bool {
	out := map[string]bool{}
	for i := -300; i < 300; i++ {
		if s := tea.KeyType(i).String(); s != "" && s != "runes" {
			out[s] = true
		}
	}
	return out
}()

// NormalizeKey turns what the file says into the string bubbletea gives for
// that key press, or reports why it cannot. "space" is " ".
func NormalizeKey(s string) (string, error) {
	if s == "" {
		return "", fmt.Errorf("empty key name")
	}
	if s == " " {
		return " ", nil
	}
	orig := s
	alt := ""
	if strings.HasPrefix(strings.ToLower(s), "alt+") {
		alt, s = "alt+", s[4:]
		if s == "" {
			return "", fmt.Errorf("unknown key %q", orig)
		}
	}
	if utf8.RuneCountInString(s) == 1 {
		r, _ := utf8.DecodeRuneInString(s)
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError { // C0, DEL, C1, bidi and other format characters
			return "", fmt.Errorf("unknown key %q", orig)
		}
		return alt + s, nil
	}
	l := strings.ToLower(s)
	if l == "space" {
		return alt + " ", nil
	}
	if keyNames[l] && l != " " {
		return alt + l, nil
	}
	return "", fmt.Errorf("unknown key %q", orig)
}

// IsPrintable reports whether k is a single typed character (space too): the
// keys a text field must keep receiving.
func IsPrintable(k string) bool { return utf8.RuneCountInString(k) == 1 }

func isDigitKey(k string) bool { return len(k) == 1 && (k[0] >= '0' && k[0] <= '9' || k[0] == ':') }

// DisplayKey is how a key is written in the footer, Help and `keys`.
func DisplayKey(k string) string {
	if k == " " {
		return "space"
	}
	return k
}

// glyphKey is DisplayKey with arrows drawn as arrows (for paired labels).
func glyphKey(k string) string {
	switch k {
	case "left":
		return "←"
	case "right":
		return "→"
	case "up":
		return "↑"
	case "down":
		return "↓"
	}
	return DisplayKey(k)
}

// ---- contexts: where an action is live ------------------------------------

var allContexts = []Context{CtxToday, CtxWatching, CtxTomorrow, CtxInbox, CtxQuickAdd, CtxTask, CtxConfirm,
	CtxEdit, CtxAll, CtxFilter, CtxUpdates, CtxHelp, CtxConnect, CtxConnectPick, CtxAccount, CtxAccountPick,
	CtxAccountConfirm, CtxNewKind, CtxNewForm, CtxNewWorking}

// textContexts are the contexts where a text field has the focus: the
// bindings that are checked before a key is typed must not be printable.
var textContexts = map[Context]bool{CtxQuickAdd: true, CtxEdit: true, CtxFilter: true, CtxConnect: true, CtxNewForm: true}

var ctxNames = map[Context]string{
	CtxToday: "Today", CtxWatching: "the WATCHING drawer", CtxTomorrow: "the TOMORROW drawer", CtxInbox: "the inbox",
	CtxQuickAdd: "quick add", CtxTask: "the Task screen", CtxConfirm: "the delete question", CtxEdit: "Edit",
	CtxAll: "All tasks", CtxFilter: "the All tasks filter", CtxUpdates: "Updates", CtxHelp: "Help", CtxConnect: "Connect",
	CtxConnectPick: "Connect (choosing a space)", CtxAccount: "Account", CtxAccountPick: "the Account context list",
	CtxAccountConfirm: "the sign-out question", CtxNewKind: "New context", CtxNewForm: "the New context form",
	CtxNewWorking: "New context",
}

var (
	liveOnce sync.Once
	liveSets map[Context]map[string]bool // ctx -> action names that can act there
)

// live is the set of actions that can act in ctx, at their most permissive
// (a conditional binding counts as on).
func live(ctx Context) map[string]bool {
	liveOnce.Do(func() {
		liveSets = map[Context]map[string]bool{}
		for _, c := range allContexts {
			set := map[string]bool{}
			for _, notes := range []bool{false, true} {
				m := Config{}.Map(9)
				m = m.For(c) // the conditions the root adds, at their most permissive:
				switch c {
				case CtxTask:
					m = m.WithClaim(true).WithToggle(true)
				case CtxAll:
					m = m.WithFilterOff(true)
				case CtxHelp:
					m = m.WithScroll(true)
				case CtxAccount:
					m = m.WithAccount(true, true)
				case CtxConnect, CtxConnectPick:
					m = m.WithConnect("x", "x").WithConnectMove("x")
				case CtxEdit:
					m = m.WithEditNotes(notes)
				}
				for _, a := range registry {
					if a.isPerson() {
						if m.Person.Enabled() {
							set[a.Name] = true
						}
						continue
					}
					for _, b := range a.targets(&m) {
						if b.Enabled() {
							set[a.Name] = true
						}
					}
				}
			}
			switch c { // handled by the root on the base map, in every list context
			case CtxToday, CtxWatching, CtxTomorrow, CtxInbox, CtxAll:
				set["all-tasks"] = true
			}
			liveSets[c] = set
		}
	})
	return liveSets[ctx]
}

// effective is the keys of action a that can act in ctx: the Filter context
// only takes the arrows (the rest is typed).
func effective(ctx Context, a Action, keys []string) []string {
	if ctx == CtxFilter && (a.Name == "up" || a.Name == "down") {
		var out []string
		for _, k := range keys {
			if !IsPrintable(k) {
				out = append(out, k)
			}
		}
		return out
	}
	return keys
}

// ---- Resolve --------------------------------------------------------------

// Resolve checks the user's bindings (action name to key names) and returns
// the ones that can be used, with a Problem for each one that was ignored.
// It never fails: a bad binding leaves its action on the defaults.
//
// A binding is ignored when: the action is unknown; a key name is unknown;
// the list is empty for a required action; ctrl+c is listed for an action
// other than quit; a key that is typed text would be taken from a focused
// text field; or it makes two actions that are live on the same screen use
// the same key (then the override goes, the default stays).
func Resolve(user map[string][]string) (Config, []Problem) {
	var probs []Problem
	over := map[string][]string{}
	names := make([]string, 0, len(user))
	for n := range user {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if _, ok := Lookup(n); !ok {
			probs = append(probs, Problem{n, "unknown action"})
		}
	}
	for _, a := range registry {
		raw, ok := user[a.Name]
		if !ok {
			continue
		}
		keys, why := checkKeys(a, raw)
		if why != "" {
			probs = append(probs, Problem{a.Name, why})
			continue
		}
		if reflect.DeepEqual(Config{over: map[string][]string{a.Name: keys}}.keysOf(a), a.Keys) {
			continue // what the defaults already say is not a change
		}
		over[a.Name] = keys
	}
	cfg := Config{over: over}

	// Conflicts: drop the later override of a clashing pair until none is left.
	for {
		ctx, k, a, b, found := cfg.conflict()
		if !found {
			break
		}
		victim := b
		if !cfg.Overridden(b) {
			victim = a
		}
		if !cfg.Overridden(victim) {
			break // two defaults: Test keeps this from happening
		}
		other := a
		if victim == a {
			other = b
		}
		probs = append(probs, Problem{victim, fmt.Sprintf("key %q is also %s on %s", DisplayKey(k), other, ctxNames[ctx])})
		delete(cfg.over, victim)
	}
	if len(cfg.over) == 0 {
		cfg.over = nil
	}
	return cfg, probs
}

// checkKeys normalises raw and says why it cannot be used ("" if it can).
func checkKeys(a Action, raw []string) ([]string, string) {
	var keys []string
	seen := map[string]bool{}
	for _, r := range raw {
		k, err := NormalizeKey(r)
		if err != nil {
			return nil, err.Error()
		}
		if k == CtrlC {
			if a.Name == "quit" {
				continue // always there
			}
			return nil, "ctrl+c always quits and cannot be given to another action"
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		keys = append(keys, k)
	}
	if len(keys) == 0 && a.Required {
		return nil, "is required and cannot be unbound"
	}
	for _, k := range keys {
		if a.NoDigits && isDigitKey(k) {
			return nil, fmt.Sprintf("key %q is typed into the `every` field", k)
		}
		if IsPrintable(k) && !a.TextSafe {
			for _, ctx := range allContexts {
				if textContexts[ctx] && live(ctx)[a.Name] {
					return nil, fmt.Sprintf("key %q is typed text on %s; use a ctrl, alt or named key", DisplayKey(k), ctxNames[ctx])
				}
			}
		}
	}
	if keys == nil {
		keys = []string{}
	}
	return keys, ""
}

// conflict finds two actions live in one context that share a key.
func (c Config) conflict() (ctx Context, k, a, b string, found bool) {
	for _, ctx = range allContexts {
		owner := map[string]string{}
		for _, act := range registry {
			if !live(ctx)[act.Name] {
				continue
			}
			for _, key := range effective(ctx, act, c.keysOf(act)) {
				if prev, ok := owner[key]; ok && prev != act.Name {
					return ctx, key, prev, act.Name, true
				}
				owner[key] = act.Name
			}
		}
	}
	return 0, "", "", "", false
}

// Conflicts lists the clashes in the default keys (there are none; a test
// holds that).
func Conflicts() []string {
	var out []string
	c := Config{}
	if ctx, k, a, b, ok := c.conflict(); ok {
		out = append(out, fmt.Sprintf("%s: %q is %s and %s", ctxNames[ctx], k, a, b))
	}
	return out
}
