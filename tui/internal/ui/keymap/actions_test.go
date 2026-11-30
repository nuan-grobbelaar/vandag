package keymap

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

func press(s string) tea.KeyMsg {
	switch s {
	case " ":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "ctrl+n":
		return tea.KeyMsg{Type: tea.KeyCtrlN}
	case "ctrl+p":
		return tea.KeyMsg{Type: tea.KeyCtrlP}
	case "ctrl+b":
		return tea.KeyMsg{Type: tea.KeyCtrlB}
	case "ctrl+k":
		return tea.KeyMsg{Type: tea.KeyCtrlK}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	case "f1":
		return tea.KeyMsg{Type: tea.KeyF1}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func resolve(t *testing.T, user map[string][]string) (Config, []Problem) {
	t.Helper()
	return Resolve(user)
}

func problemFor(ps []Problem, action string) string {
	for _, p := range ps {
		if p.Action == action {
			return p.Reason
		}
	}
	return ""
}

// The registry's defaults are the defaults of the bindings they drive, so
// there is one list of defaults to read in docs.
func TestRegistryDefaultsAreTheMapsDefaults(t *testing.T) {
	m := base(9)
	for _, a := range Actions() {
		if a.isPerson() {
			continue
		}
		for i, b := range a.targets(&m) {
			if !reflect.DeepEqual(b.Keys(), a.Keys) {
				t.Errorf("action %s target %d: keys %v, registry says %v", a.Name, i, b.Keys(), a.Keys)
			}
		}
	}
	d := Default(9)
	for i := 1; i <= 9; i++ {
		if k, ok := d.PersonIndex(press(string(rune('0' + i)))); !ok || k != i-1 {
			t.Errorf("person key %d -> %d, %v", i, k, ok)
		}
	}
	seen := map[string]bool{}
	for _, a := range Actions() {
		if seen[a.Name] || a.Name != strings.ToLower(a.Name) || strings.ContainsAny(a.Name, " _") {
			t.Errorf("action name %q is repeated or not kebab-case", a.Name)
		}
		seen[a.Name] = true
	}
}

func TestDefaultsHaveNoConflictsAndEveryActionIsLiveSomewhere(t *testing.T) {
	if c := Conflicts(); len(c) > 0 {
		t.Fatalf("default keys clash: %v", c)
	}
	for _, a := range Actions() {
		any := false
		for _, ctx := range allContexts {
			any = any || live(ctx)[a.Name]
		}
		if !any {
			t.Errorf("action %s is live in no context", a.Name)
		}
	}
	// The defaults are all valid by the same rules the user's keys are held to.
	user := map[string][]string{}
	for _, a := range Actions() {
		user[a.Name] = a.Keys
	}
	cfg, probs := Resolve(user)
	if len(probs) != 0 {
		t.Errorf("the defaults, given as a user file, are refused: %v", probs)
	}
	if len(cfg.over) != 0 {
		t.Errorf("a default counts as an override: %v", cfg.over)
	}
}

func TestResolveRefusesWhatCannotBeUsed(t *testing.T) {
	cases := []struct {
		name string
		user map[string][]string
		want string // part of the reason
	}{
		{"unknown action", map[string][]string{"frobnicate": {"x"}}, "unknown action"},
		{"unknown key", map[string][]string{"add": {"nosuchkey"}}, "unknown key"},
		{"garbled key", map[string][]string{"add": {"ctrl+"}}, "unknown key"},
		{"empty key", map[string][]string{"add": {""}}, "empty key"},
		{"ctrl+c to another action", map[string][]string{"add": {"ctrl+c"}}, "ctrl+c"},
		{"required unbound", map[string][]string{"back": {}}, "required"},
		{"help unbound", map[string][]string{"help": {}}, "required"},
		{"printable submit", map[string][]string{"submit": {"x"}}, "typed text"},
		{"printable cancel", map[string][]string{"cancel": {"q"}}, "typed text"},
		{"space on field-next", map[string][]string{"field-next": {"space"}}, "typed text"},
		{"printable edit-save", map[string][]string{"edit-save": {"s"}}, "typed text"},
		{"digit day-next", map[string][]string{"day-next": {"5"}}, "every"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, probs := Resolve(c.user)
			if len(probs) != 1 || !strings.Contains(probs[0].Reason, c.want) {
				t.Fatalf("problems = %v, want one containing %q", probs, c.want)
			}
			for a := range c.user {
				if cfg.Overridden(a) {
					t.Errorf("%s was applied", a)
				}
			}
		})
	}
}

func TestResolveAcceptsKeyNames(t *testing.T) {
	user := map[string][]string{
		"add":         {"n", "ctrl+n", "f2", "alt+a"},
		"chip-toggle": {"space", "x"},
		"quit":        {"Q", "ctrl+c"}, // ctrl+c is always there, so listing it is harmless
		"edit-notes":  {"ctrl+k"},
		"top":         {"Home", "ctrl+home"},
		"help":        {"F1"},
	}
	cfg, probs := Resolve(user)
	if len(probs) != 0 {
		t.Fatalf("problems: %v", probs)
	}
	if got := cfg.KeysFor("add"); !reflect.DeepEqual(got, []string{"n", "ctrl+n", "f2", "alt+a"}) {
		t.Errorf("add = %q", got)
	}
	if got := cfg.KeysFor("quit"); !reflect.DeepEqual(got, []string{"Q", "ctrl+c"}) {
		t.Errorf("quit = %q", got)
	}
	if got := cfg.KeysFor("top"); !reflect.DeepEqual(got, []string{"home", "ctrl+home"}) {
		t.Errorf("top = %q (names are lower-cased)", got)
	}
	m := cfg.Map(3).For(CtxToday)
	if !key.Matches(press("n"), m.Add) || key.Matches(press("a"), m.Add) {
		t.Error("add did not move to n")
	}
	if !key.Matches(press("f1"), m.Help) || key.Matches(press("?"), m.Help) {
		t.Error("help did not move to f1")
	}
	if !key.Matches(press("ctrl+c"), m.Quit) || !key.Matches(press("Q"), m.Quit) || key.Matches(press("q"), m.Quit) {
		t.Error("quit keys wrong")
	}
}

func TestOptionalActionsCanBeUnbound(t *testing.T) {
	cfg, probs := Resolve(map[string][]string{"top": {}, "claim": {}, "person-2": {}})
	if len(probs) != 0 {
		t.Fatal(probs)
	}
	m := cfg.Map(3).For(CtxInbox)
	if key.Matches(press("g"), m.Top) || m.Top.Enabled() {
		t.Error("top is still bound")
	}
	if key.Matches(press("c"), m.Claim) || m.Claim.Enabled() {
		t.Error("claim is still bound")
	}
	if strings.Contains(footer(m), "claim") {
		t.Errorf("an unbound claim is in the footer: %s", footer(m))
	}
	if _, ok := cfg.Map(3).PersonIndex(press("2")); ok {
		t.Error("2 still switches person")
	}
	if i, ok := cfg.Map(3).PersonIndex(press("3")); !ok || i != 2 {
		t.Error("3 stopped working")
	}
}

func TestConflictsPerScreen(t *testing.T) {
	t.Run("two live actions on one key: the override is dropped", func(t *testing.T) {
		// edit and toggle are both on every Today row.
		cfg, probs := Resolve(map[string][]string{"toggle": {"e"}})
		if cfg.Overridden("toggle") {
			t.Error("toggle moved onto edit's key")
		}
		if got := problemFor(probs, "toggle"); !strings.Contains(got, `"e"`) || !strings.Contains(got, "edit") {
			t.Errorf("problem = %q", got)
		}
		if k := cfg.KeysFor("toggle"); !reflect.DeepEqual(k, []string{" "}) {
			t.Errorf("default not kept: %q", k)
		}
	})
	t.Run("same key on actions never live together is fine", func(t *testing.T) {
		// delete is on the Task screen only; watching on the lists only.
		_, probs := Resolve(map[string][]string{"delete": {"w"}})
		if len(probs) != 0 {
			t.Errorf("refused: %v", probs)
		}
		// the defaults already do it: space is toggle and chip-toggle, esc is back, cancel and more.
		if len(Default(3).Toggle.Keys()) == 0 || !reflect.DeepEqual(Default(3).QAToggle.Keys(), Default(3).Toggle.Keys()) {
			t.Error("toggle and chip-toggle no longer share a key")
		}
	})
	t.Run("a clash on the inbox only", func(t *testing.T) {
		_, probs := Resolve(map[string][]string{"claim": {"A"}}) // All is handled on every list screen, the inbox too
		if problemFor(probs, "claim") == "" {
			t.Error("claim on A was accepted: the root would take A first")
		}
	})
	t.Run("a swap is not a clash", func(t *testing.T) {
		cfg, probs := Resolve(map[string][]string{"up": {"j"}, "down": {"k"}})
		if len(probs) != 0 {
			t.Fatal(probs)
		}
		m := cfg.Map(3).For(CtxToday)
		if !key.Matches(press("j"), m.Up) || !key.Matches(press("k"), m.Down) {
			t.Error("up and down did not swap")
		}
	})
	t.Run("of two overrides the later one goes", func(t *testing.T) {
		cfg, probs := Resolve(map[string][]string{"edit": {"x"}, "claim": {"x"}})
		if !cfg.Overridden("edit") || cfg.Overridden("claim") || len(probs) != 1 || probs[0].Action != "claim" {
			t.Errorf("cfg %v probs %v", cfg.over, probs)
		}
	})
	t.Run("the filter only gets the arrows of up and down", func(t *testing.T) {
		// j is typed in the filter, so up on j does not clash with filter-keep etc.; ctrl+n is an arrow there.
		cfg, probs := Resolve(map[string][]string{"up": {"ctrl+n"}, "filter-clear": {"ctrl+n"}})
		if len(probs) != 1 || probs[0].Action != "filter-clear" {
			t.Errorf("probs = %v", probs)
		}
		m := cfg.Map(3).For(CtxFilter)
		if !key.Matches(press("ctrl+n"), m.Up) {
			t.Error("up is not on ctrl+n in the filter")
		}
		cfg2, _ := Resolve(map[string][]string{"up": {"x"}})
		if cfg2.Map(3).For(CtxFilter).Up.Enabled() {
			t.Error("a typed key moves the cursor while filtering")
		}
	})
}

func TestCtrlCIsAlwaysQuit(t *testing.T) {
	for _, over := range []map[string][]string{{"quit": {"x"}}, {"quit": {"ctrl+c", "x"}}} {
		cfg, _ := Resolve(over)
		if !key.Matches(press("ctrl+c"), cfg.Map(3).For(CtxToday).Quit) {
			t.Errorf("ctrl+c does not quit with %v", over)
		}
	}
	for _, a := range Actions() {
		if a.Name == "quit" {
			continue
		}
		_, probs := Resolve(map[string][]string{a.Name: {"ctrl+c"}})
		if len(probs) != 1 {
			t.Errorf("%s: ctrl+c was accepted", a.Name)
		}
	}
	if Default(3).ConnQuit.Keys()[0] != CtrlC {
		t.Error("the Connect quit key is not ctrl+c")
	}
}

func TestRebindsReachFooterAndHelp(t *testing.T) {
	cfg, probs := Resolve(map[string][]string{
		"toggle": {"x"}, "up": {"ctrl+p"}, "down": {"ctrl+n"}, "help": {"f1"}, "add": {"n"},
		"back": {"ctrl+b"}, "all-tasks": {"T"}, "person-1": {"F"}, "top": {"home"}, "bottom": {"end"},
	})
	if len(probs) != 0 {
		t.Fatal(probs)
	}
	km := cfg.Map(3)
	today := footer(km.For(CtxToday))
	for _, want := range []string{"ctrl+n/ctrl+p move", "f1 help", "n add", "T all tasks", "home/end top/bottom"} {
		if !strings.Contains(today, want) {
			t.Errorf("Today footer %q lacks %q", today, want)
		}
	}
	if strings.Contains(today, "q quit") != true {
		t.Errorf("quit label lost: %s", today)
	}
	if !strings.Contains(footer(km.For(CtxAll)), "x done") {
		t.Errorf("All tasks footer: %s", footer(km.For(CtxAll)))
	}
	if !strings.Contains(footer(km.For(CtxWatching)), "w/ctrl+b back") {
		t.Errorf("drawer footer: %s", footer(km.For(CtxWatching)))
	}
	if !strings.Contains(footer(km.For(CtxHelp)), "f1 close") {
		t.Errorf("help footer: %s", footer(km.For(CtxHelp)))
	}
	var rows []string
	for _, col := range km.FullHelp() {
		for _, b := range col {
			rows = append(rows, b.Help().Key+" "+b.Help().Desc)
		}
	}
	all := strings.Join(rows, "\n")
	for _, want := range []string{"x done / undo", "n quick add", "ctrl+n/ctrl+p move cursor", "ctrl+b back", "f1 close help", "T all tasks / today", "F/2/3"} {
		if !strings.Contains(all, want) {
			t.Errorf("Help lacks %q:\n%s", want, all)
		}
	}
	if km.Label("back") != "ctrl+b" || km.Label("toggle") != "x" || (Map{}).Label("back") != "esc" {
		t.Errorf("labels: %q %q %q", km.Label("back"), km.Label("toggle"), (Map{}).Label("back"))
	}
}

func TestPersonLabel(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{nil, ""}, {[]string{"1"}, "1"}, {[]string{"1", "2", "3"}, "1-3"}, {[]string{"a", "b"}, "a-b"},
		{[]string{"F", "2"}, "F/2"}, {[]string{"f1", "f2"}, "f1/f2"}, {[]string{" "}, "space"},
	} {
		if got := personLabel(c.in); got != c.want {
			t.Errorf("personLabel(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNormalizeKey(t *testing.T) {
	good := map[string]string{"a": "a", "A": "A", "space": " ", " ": " ", "Space": " ", "ctrl+s": "ctrl+s", "Ctrl+S": "ctrl+s",
		"enter": "enter", "esc": "esc", "tab": "tab", "shift+tab": "shift+tab", "up": "up", "f1": "f1", "alt+x": "alt+x",
		"?": "?", ",": ",", "é": "é", "pgup": "pgup", "backspace": "backspace"}
	for in, want := range good {
		if got, err := NormalizeKey(in); err != nil || got != want {
			t.Errorf("NormalizeKey(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "ctrl+", "alt+", "nosuch", "ctrl+shift+q", "ab", "\x01", "enterr", "\u0085", "\u009b", "\u202e", "\u200b", "\u2066", "alt+\u202e", "\ufeff"} {
		if got, err := NormalizeKey(in); err == nil {
			t.Errorf("NormalizeKey(%q) = %q, want an error", in, got)
		}
	}
}
