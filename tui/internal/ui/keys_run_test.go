package ui

// The app driven through a user's key set (docs/tui-design.md §12). Every
// scenario presses only the remapped keys, and the default ones must do
// nothing, which holds the screens to the keymap: a key hard-coded in a screen
// would still answer to its old name.

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/ui/style"
)

// remapped is a key set with no default key left on the screens it covers
// (the arrows aside, which the up/down actions give up).
var remapped = map[string][]string{
	"up": {"ctrl+p"}, "down": {"ctrl+n"}, "top": {"<"}, "bottom": {">"},
	"toggle": {"x"}, "claim": {"C"}, "add": {"n"}, "edit": {"i"}, "delete": {"D"},
	"all-tasks": {"T"}, "help": {"f1"}, "quit": {"Q"}, "account": {";"}, "updates": {"U"},
	"open": {"l"}, "back": {"ctrl+b"}, "confirm-yes": {"Y"}, "confirm-no": {"N"},
	"watching": {"W"}, "tomorrow": {"M"}, "filter": {"f"},
	"filter-keep": {"ctrl+j"}, "filter-clear": {"ctrl+g"},
	"submit": {"ctrl+j"}, "cancel": {"ctrl+g"}, "field-next": {"ctrl+n"}, "field-prev": {"ctrl+p"},
	"chip-left": {"h"}, "chip-right": {"l"}, "chip-toggle": {"s"},
	"edit-save": {"ctrl+x"}, "edit-notes": {"ctrl+k"},
	"person-1": {"f2"}, "person-2": {"f3"}, "person-3": {"f4"},
	"account-switch": {"S"}, "account-sign-out": {"O"},
}

func remappedConfig(t *testing.T) keymap.Config {
	t.Helper()
	cfg, probs := keymap.Resolve(remapped)
	if len(probs) != 0 {
		t.Fatalf("the remapped set is refused: %v", probs)
	}
	return cfg
}

// rk is a key press by name: runes, or a bubbletea key name.
func rk(name string) tea.KeyMsg {
	named := map[string]tea.KeyType{
		"enter": tea.KeyEnter, "esc": tea.KeyEsc, "tab": tea.KeyTab, "shift+tab": tea.KeyShiftTab,
		"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight,
		"backspace": tea.KeyBackspace, "space": tea.KeySpace,
		"f1": tea.KeyF1, "f2": tea.KeyF2, "f3": tea.KeyF3, "f4": tea.KeyF4,
		"ctrl+b": tea.KeyCtrlB, "ctrl+c": tea.KeyCtrlC, "ctrl+e": tea.KeyCtrlE, "ctrl+g": tea.KeyCtrlG,
		"ctrl+j": tea.KeyCtrlJ, "ctrl+k": tea.KeyCtrlK, "ctrl+n": tea.KeyCtrlN, "ctrl+p": tea.KeyCtrlP,
		"ctrl+r": tea.KeyCtrlR, "ctrl+s": tea.KeyCtrlS, "ctrl+x": tea.KeyCtrlX,
	}
	if tt, ok := named[name]; ok {
		if tt == tea.KeySpace {
			return tea.KeyMsg{Type: tt, Runes: []rune{' '}}
		}
		return tea.KeyMsg{Type: tt}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(name)}
}

// rkeys presses keys by name, running each command to completion.
func rkeys(m Model, ks ...string) Model {
	for _, k := range ks {
		next, cmd := m.Update(rk(k))
		m = settle(next.(Model), cmd)
	}
	return m
}

// typed types text one character at a time, as a terminal does.
func typed(m Model, s string) Model {
	for _, r := range s {
		m = rkeys(m, string(r))
	}
	return m
}

func keyModel(t *testing.T, cfg keymap.Config, fw *fakeWriter, edit func(*Config)) Model {
	t.Helper()
	d := fixture()
	fw.tasks = append([]domain.Task(nil), d.Tasks...)
	fc := &fakeContexts{}
	c := Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(), NewID: seqIDs(),
		Load: func(context.Context) (Data, error) { return d, nil }, Write: fw, Keys: cfg,
		Account:  Identity{Server: "https://pb.example.com", User: "u1"},
		Contexts: fc.config("home", twoRows...)}
	if edit != nil {
		edit(&c)
	}
	var cur tea.Model = New(c)
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	cur, _ = cur.Update(tasksLoadedMsg(d))
	return cur.(Model)
}

// toRow puts the cursor on task id with the remapped keys.
func toRow(t *testing.T, m Model, id string) Model {
	t.Helper()
	m = rkeys(m, "<")
	for i := 0; i < 30 && m.today.CursorID() != id; i++ {
		m = rkeys(m, "ctrl+n")
	}
	if m.today.CursorID() != id {
		t.Fatalf("cursor never reached %s (on %q)", id, m.today.CursorID())
	}
	return m
}

func TestRemappedNavigationAndToggle(t *testing.T) {
	fw := &fakeWriter{}
	m := keyModel(t, remappedConfig(t), fw, nil)
	m = rkeys(m, "<")
	top := m.today.CursorID()
	// the old keys are not bound any more
	m = rkeys(m, "j", "down", "G")
	if m.today.CursorID() != top {
		t.Fatalf("an old key moved the cursor off %s to %s", top, m.today.CursorID())
	}
	m = rkeys(m, "ctrl+n")
	second := m.today.CursorID()
	if second == top {
		t.Fatalf("ctrl+n did not move (cursor stays on %s)", top)
	}
	m = rkeys(m, "ctrl+p")
	if m.today.CursorID() != top {
		t.Errorf("ctrl+p: on %s, want %s", m.today.CursorID(), top)
	}
	m = rkeys(m, ">")
	if m.today.CursorID() == top {
		t.Error("> did not go to the bottom")
	}
	m = rkeys(m, "k", "g", "up") // the old up, top and the arrow
	if m.today.CursorID() == top {
		t.Error("an old key moved the cursor")
	}

	m = toRow(t, m, "t0")
	m = rkeys(m, "space", " ", "enter", "e", "c") // the defaults: nothing
	if fw.n() != 0 || m.screen != ScreenToday {
		t.Fatalf("a default key acted: writes %d screen %v", fw.n(), m.screen)
	}
	m = rkeys(m, "x")
	if fw.n() != 1 || fw.calls[0].id != "t0" {
		t.Fatalf("x did not toggle: %+v", fw.calls)
	}
	if got := taskByID(m, "t0"); got.Status != domain.StatusDone {
		t.Errorf("status %q", got.Status)
	}

	// the footer says so
	foot := lastLine(m)
	for _, want := range []string{"x done", "ctrl+n/ctrl+p move", "f1 help", "T all tasks", "Q quit"} {
		if !strings.Contains(foot, want) {
			t.Errorf("footer lacks %q: %q", want, foot)
		}
	}
	for _, old := range []string{"space", "j/k", "? help", "q quit", "A all tasks"} {
		if strings.Contains(foot, old) {
			t.Errorf("footer still names %q: %q", old, foot)
		}
	}
	v := view(m)
	for _, want := range []string{"[T] ALL TASKS", "[ + QUICK ADD ]"} {
		if !strings.Contains(v, want) {
			t.Errorf("screen lacks %q:\n%s", want, v)
		}
	}
	if !strings.Contains(line(m, "QUICK ADD"), "n") || strings.Contains(line(m, "QUICK ADD"), " a ") {
		t.Errorf("the quick add bar's key: %q", line(m, "QUICK ADD"))
	}
}

func TestRemappedQuitAndCtrlC(t *testing.T) {
	m := keyModel(t, remappedConfig(t), &fakeWriter{}, nil)
	if _, cmd := m.Update(rk("q")); cmd != nil {
		t.Error("q still quits")
	}
	if _, cmd := m.Update(rk("Q")); cmd == nil {
		t.Error("Q does not quit")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("Q did not give tea.Quit")
	}
	if _, cmd := m.Update(rk("ctrl+c")); cmd == nil {
		t.Error("ctrl+c does not quit")
	}
	// giving ctrl+c to another action is refused; unbinding quit is fine
	// because ctrl+c still quits
	cfg, probs := keymap.Resolve(map[string][]string{"add": {"ctrl+c"}})
	if len(probs) != 1 {
		t.Errorf("problems: %v", probs)
	}
	if _, cmd := keyModel(t, cfg, &fakeWriter{}, nil).Update(rk("ctrl+c")); cmd == nil {
		t.Error("ctrl+c lost")
	}
	for _, over := range []map[string][]string{{"quit": {}}, {"quit": {"ctrl+c"}}} {
		cfg, probs := keymap.Resolve(over)
		if len(probs) != 0 {
			t.Fatalf("%v refused: %v", over, probs)
		}
		m2 := keyModel(t, cfg, &fakeWriter{}, nil)
		if _, cmd := m2.Update(rk("q")); cmd != nil {
			t.Errorf("%v: q still quits", over)
		}
		if _, cmd := m2.Update(rk("ctrl+c")); cmd == nil {
			t.Errorf("%v: ctrl+c lost", over)
		}
		if foot := lastLine(m2); !strings.Contains(foot, "ctrl+c quit") || strings.Contains(foot, "q quit") {
			t.Errorf("%v: footer = %q", over, foot)
		}
		h := rkeys(m2, "?")
		if v := plainSpaces(view(h)); !strings.Contains(v, "ctrl+c quit") {
			t.Errorf("%v: Help does not show ctrl+c quit:\n%s", over, v)
		}
	}
}

func TestRemappedQuickAddStillTypesEveryCharacter(t *testing.T) {
	fw := &fakeWriter{}
	m := keyModel(t, remappedConfig(t), fw, nil)
	m = rkeys(m, "a")
	if m.quickAddOpen {
		t.Fatal("a still opens quick add")
	}
	m = rkeys(m, "n")
	if !m.quickAddOpen {
		t.Fatal("n does not open quick add")
	}
	// n, x, s, h, l, f, i, D, T, Q, U, ; and the rest of the user's keys are text in the title
	m = typed(m, "nxshlfiDTQU;?,")
	if got := m.qa.Input().Title; got != "nxshlfiDTQU;?," {
		t.Fatalf("title = %q", got)
	}
	if !strings.Contains(lastLine(m), "ctrl+j add") && !strings.Contains(view(m), "ctrl+j add") {
		t.Errorf("the panel's hint does not name the submit key:\n%s", view(m))
	}
	if !strings.Contains(lastLine(m), "ctrl+g cancel") {
		t.Errorf("footer = %q", lastLine(m))
	}
	// enter and esc do nothing; the configured keys do
	m = rkeys(m, "enter", "esc")
	if !m.quickAddOpen || len(createsOf(fw)) != 0 {
		t.Fatal("a default key acted in quick add")
	}
	m = rkeys(m, "ctrl+g")
	if m.quickAddOpen {
		t.Fatal("ctrl+g did not cancel")
	}
	m = rkeys(m, "n")
	m = typed(m, "nap")
	m = rkeys(m, "ctrl+j")
	if m.quickAddOpen {
		t.Fatal("ctrl+j did not submit")
	}
	cs := createsOf(fw)
	if len(cs) != 1 || cs[0]["title"] != "nap" {
		t.Fatalf("creates = %v", cs)
	}
}

func TestRemappedChipRowsAndFieldKeys(t *testing.T) {
	m := keyModel(t, remappedConfig(t), &fakeWriter{}, nil)
	m = rkeys(m, "n", "ctrl+n") // field-next: ctrl+n here, the cursor-down key elsewhere
	if m.qa.Field() == screens.QAFieldTitle {
		t.Fatal("ctrl+n did not leave the title")
	}
	f := m.qa.Field()
	m = rkeys(m, "ctrl+p")
	if m.qa.Field() == f {
		t.Error("ctrl+p did not go back a field")
	}
	m = rkeys(m, "tab") // not bound any more
	if m.qa.Field() != screens.QAFieldTitle {
		t.Error("tab still moves between fields")
	}
}

func TestRemappedEditAndSave(t *testing.T) {
	fw := &fakeWriter{}
	m := keyModel(t, remappedConfig(t), fw, nil)
	m = toRow(t, m, "a1")
	m = rkeys(m, "e")
	if m.screen != ScreenToday {
		t.Fatal("e still edits")
	}
	m = rkeys(m, "i")
	if m.screen != ScreenEdit {
		t.Fatalf("i did not open Edit: %v", m.screen)
	}
	if v := view(m); !strings.Contains(v, "[ctrl+g] CANCEL") {
		t.Errorf("header does not name the cancel key:\n%s", v)
	}
	m = typed(m, " xs?")
	m = rkeys(m, "ctrl+s") // the old save key
	if fw.n() != 0 {
		t.Fatal("ctrl+s still saves")
	}
	m = rkeys(m, "ctrl+x")
	if fw.n() != 1 || fw.calls[0].patch["title"] != "Fix light switch xs?" {
		t.Fatalf("calls %+v", fw.calls)
	}
	// esc is no longer cancel; ctrl+g is
	m = toRow(t, m, "a2")
	m = rkeys(m, "i", "esc")
	if m.screen != ScreenEdit {
		t.Fatal("esc still cancels the edit")
	}
	m = rkeys(m, "ctrl+g")
	if m.screen != ScreenToday {
		t.Fatalf("ctrl+g: %v", m.screen)
	}
}

func TestRemappedTaskScreenAndDeleteConfirm(t *testing.T) {
	fw := &fakeWriter{}
	m := keyModel(t, remappedConfig(t), fw, nil)
	m = toRow(t, m, "a1")
	m = rkeys(m, "enter")
	if m.screen != ScreenToday {
		t.Fatal("enter still opens")
	}
	m = rkeys(m, "l")
	if m.screen != ScreenTask {
		t.Fatalf("l did not open the task: %v", m.screen)
	}
	if v := view(m); !strings.Contains(v, "[ctrl+b] ← BACK") {
		t.Errorf("header:\n%s", v)
	}
	m = rkeys(m, "d")
	if strings.Contains(view(m), "delete? y/n") {
		t.Fatal("d still asks")
	}
	m = rkeys(m, "D")
	if !strings.Contains(view(m), "delete?") {
		t.Fatalf("D did not ask:\n%s", view(m))
	}
	if foot := strings.TrimSpace(lastLine(m)); foot != "Y delete  N cancel" {
		t.Errorf("confirm footer = %q", foot)
	}
	m = rkeys(m, "y", "n", "esc") // the old answers
	if len(fw.deletes) != 0 || !strings.Contains(view(m), "delete?") {
		t.Fatal("an old key answered the question")
	}
	m = rkeys(m, "N")
	if strings.Contains(view(m), "delete?") || len(fw.deletes) != 0 {
		t.Fatal("N did not cancel")
	}
	m = rkeys(m, "D", "Y")
	if !reflect.DeepEqual(fw.deletes, []string{"a1"}) {
		t.Fatalf("deletes = %v", fw.deletes)
	}
	// ctrl+b goes back from a Task screen
	m = toRow(t, m, "a2")
	m = rkeys(m, "l")
	m = rkeys(m, "esc")
	if m.screen != ScreenTask {
		t.Fatal("esc still goes back")
	}
	m = rkeys(m, "ctrl+b")
	if m.screen != ScreenToday {
		t.Fatalf("ctrl+b: %v", m.screen)
	}
}

func TestRemappedHelpScreenShowsTheKeys(t *testing.T) {
	m := keyModel(t, remappedConfig(t), &fakeWriter{}, nil)
	m = rkeys(m, "?")
	if m.screen == ScreenHelp {
		t.Fatal("? still opens help")
	}
	m = rkeys(m, "f1")
	if m.screen != ScreenHelp {
		t.Fatal("f1 does not open help")
	}
	v := view(m)
	for _, want := range []string{"x  done / undo", "n  quick add", "T  all tasks / today", "l  open task", "ctrl+b  back",
		"f2/f3/f4  switch person", "D  delete (Y to confirm)", "i  edit", "W  watching drawer", "M  tomorrow drawer",
		"U  updates", ";  account/context", "f1  close help", "Q  quit", "</>  top / bottom"} {
		if !strings.Contains(plainSpaces(v), plainSpaces(want)) {
			t.Errorf("Help lacks %q:\n%s", want, v)
		}
	}
	if !strings.Contains(plainSpaces(v), plainSpaces("ctrl+n/ctrl+p")) {
		t.Errorf("Help lacks the move keys:\n%s", v)
	}
	if foot := lastLine(m); !strings.Contains(foot, "f1 close") {
		t.Errorf("footer = %q", foot)
	}
	m = rkeys(m, "?", "esc")
	if m.screen != ScreenHelp {
		t.Fatal("an old key closed help")
	}
	m = rkeys(m, "ctrl+b")
	if m.screen != ScreenToday {
		t.Fatalf("ctrl+b did not close help: %v", m.screen)
	}
	m = rkeys(m, "f1", "f1")
	if m.screen != ScreenToday {
		t.Fatal("f1 did not close help")
	}
}

func plainSpaces(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestRemappedAccount(t *testing.T) {
	fc := &fakeContexts{}
	m := keyModel(t, remappedConfig(t), &fakeWriter{}, func(c *Config) { c.Contexts = fc.config("home", twoRows...) })
	m = rkeys(m, ",")
	if m.screen == ScreenAccount {
		t.Fatal(", still opens Account")
	}
	m = rkeys(m, ";")
	if m.screen != ScreenAccount {
		t.Fatal("; does not open Account")
	}
	if v := view(m); !strings.Contains(v, "[ctrl+b] ← BACK") || !strings.Contains(v, "S switch context") || !strings.Contains(v, "O sign out") {
		t.Errorf("account screen does not show the keys:\n%s", v)
	}
	m = rkeys(m, "s", "o")
	if m.acct.Picking() || m.acct.Confirming() {
		t.Fatal("old keys act on Account")
	}
	m = rkeys(m, "S")
	if !m.acct.Picking() {
		t.Fatal("S does not open the picker")
	}
	m = rkeys(m, "ctrl+n", "ctrl+n", "ctrl+b") // down, down, back out of the picker
	if m.acct.Picking() || m.screen != ScreenAccount {
		t.Fatalf("picker: picking %v screen %v", m.acct.Picking(), m.screen)
	}
	m = rkeys(m, "O")
	if !m.acct.Confirming() {
		t.Fatal("O did not ask")
	}
	m = rkeys(m, "y", "n", "esc")
	if !m.acct.Confirming() {
		t.Fatal("an old answer closed the question")
	}
	m = rkeys(m, "N")
	if m.acct.Confirming() {
		t.Fatal("N did not cancel")
	}
	m = rkeys(m, "O", "Y")
	if len(fc.signedOut) != 1 {
		t.Errorf("signed out: %v", fc.signedOut)
	}
	// ; again closes it
	m2 := keyModel(t, remappedConfig(t), &fakeWriter{}, nil)
	if m2 = rkeys(m2, ";", ";"); m2.screen == ScreenAccount {
		t.Error("; did not close Account")
	}
}

func TestRemappedPeopleInboxAndClaim(t *testing.T) {
	fw := &fakeWriter{}
	m := keyModel(t, remappedConfig(t), fw, nil)
	m = rkeys(m, "2")
	if m.viewing != "m1" {
		t.Fatal("2 still switches person")
	}
	m = rkeys(m, "f3")
	if m.viewing != "m2" {
		t.Fatalf("f3 -> %q", m.viewing)
	}
	m = rkeys(m, "f4")
	if m.viewing != "" {
		t.Fatalf("f4 -> %q (the inbox)", m.viewing)
	}
	if v := view(m); !strings.Contains(strings.Split(v, "\n")[1], "INBOX") {
		t.Errorf("tabs:\n%s", v)
	}
	m = rkeys(m, "c")
	if fw.n() != 0 {
		t.Fatal("c still claims")
	}
	m = rkeys(m, "C")
	if fw.n() != 1 || !reflect.DeepEqual(fw.calls[0].patch, domain.ClaimPatch("m1")) {
		t.Fatalf("calls %+v", fw.calls)
	}
	if foot := lastLine(m); !strings.Contains(foot, "C claim") {
		t.Errorf("footer = %q", foot)
	}
	m = rkeys(m, "f2")
	if m.viewing != "m1" {
		t.Errorf("f2 -> %q", m.viewing)
	}
}

func TestRemappedAllTasksAndFilter(t *testing.T) {
	m := keyModel(t, remappedConfig(t), &fakeWriter{}, nil)
	m = rkeys(m, "A")
	if m.screen == ScreenAllTasks {
		t.Fatal("A still opens All tasks")
	}
	m = rkeys(m, "T")
	if m.screen != ScreenAllTasks {
		t.Fatal("T does not open All tasks")
	}
	if foot := lastLine(m); !strings.Contains(foot, "f filter") || !strings.Contains(foot, "T today") {
		t.Errorf("footer = %q", foot)
	}
	m = rkeys(m, "/")
	if m.today.Typing() {
		t.Fatal("/ still starts the filter")
	}
	m = rkeys(m, "f")
	if !m.today.Typing() {
		t.Fatal("f does not start the filter")
	}
	// everything typed is the filter's, the user's keys and j/k included
	m = typed(m, "jxnTQ")
	if q := m.today.AllTasks().Query(); q != "jxnTQ" {
		t.Fatalf("query = %q", q)
	}
	m = rkeys(m, "enter", "esc")
	if !m.today.Typing() {
		t.Fatal("an old key ended the filter")
	}
	m = rkeys(m, "ctrl+j")
	if m.today.Typing() || m.today.AllTasks().Query() != "jxnTQ" {
		t.Fatalf("ctrl+j: typing %v query %q", m.today.Typing(), m.today.AllTasks().Query())
	}
	if foot := lastLine(m); !strings.Contains(foot, "ctrl+g clear filter") {
		t.Errorf("footer = %q", foot)
	}
	m = rkeys(m, "ctrl+g")
	if m.today.AllTasks().Query() != "" {
		t.Error("ctrl+g did not clear the filter")
	}
	m = rkeys(m, "T")
	if m.screen != ScreenToday {
		t.Error("T did not go back to Today")
	}
}

func TestRemappedDrawers(t *testing.T) {
	m := keyModel(t, remappedConfig(t), &fakeWriter{}, nil)
	m = rkeys(m, "w")
	if m.today.Focus() != screens.FocusList {
		t.Fatal("w still focuses the drawer")
	}
	before := view(m)
	m = rkeys(m, "W")
	if view(m) == before {
		t.Error("W did not focus the WATCHING drawer")
	}
	if foot := lastLine(m); !strings.Contains(foot, "W/ctrl+b back") {
		t.Errorf("drawer footer = %q", foot)
	}
	m = rkeys(m, "esc")
	if !strings.Contains(lastLine(m), "W/ctrl+b back") {
		t.Error("esc left the drawer")
	}
	m = rkeys(m, "ctrl+b")
	if strings.Contains(lastLine(m), "back") {
		t.Errorf("ctrl+b did not leave the drawer: %q", lastLine(m))
	}
	if !strings.Contains(view(m), "▾ WATCHING") {
		t.Error("the drawer is gone")
	}
	if l := line(m, "▾ WATCHING"); !strings.Contains(l, "W") {
		t.Errorf("drawer corner hint: %q", l)
	}
}

func TestUnboundOptionalActionsDoNothingAndLeaveTheFooter(t *testing.T) {
	cfg, probs := keymap.Resolve(map[string][]string{"top": {}, "bottom": {}, "claim": {}, "all-tasks": {}, "add": {}, "updates": {}})
	if len(probs) != 0 {
		t.Fatal(probs)
	}
	fw := &fakeWriter{}
	m := keyModel(t, cfg, fw, nil)
	foot := lastLine(m)
	for _, gone := range []string{"top/bottom", "all tasks", "add"} {
		if strings.Contains(foot, gone) {
			t.Errorf("footer still shows %q: %q", gone, foot)
		}
	}
	m = rkeys(m, "a", "A", "u", "g", "G")
	if m.quickAddOpen || m.screen != ScreenToday {
		t.Errorf("an unbound key acted: qa %v screen %v", m.quickAddOpen, m.screen)
	}
	if v := view(m); strings.Contains(v, "ALL TASKS") {
		t.Errorf("the All tasks hint is still drawn:\n%s", v)
	}
	if !strings.Contains(view(m), "[ + QUICK ADD ]") {
		t.Error("the quick add bar is gone")
	}
}

// The notice for a bad keys file is the model's first status line and goes
// with the first key.
func TestKeysNoticeIsShownOnce(t *testing.T) {
	m := keyModel(t, keymap.Config{}, &fakeWriter{}, func(c *Config) { c.Notice = "keys.json: ignored 2 bindings — see vandag-tui keys" })
	if !strings.Contains(view(m), "keys.json: ignored 2 bindings — see vandag-tui keys") {
		t.Errorf("notice missing:\n%s", view(m))
	}
	m = rkeys(m, "j")
	if strings.Contains(view(m), "keys.json") {
		t.Error("the notice stayed after a key")
	}
}

func TestRemappedNotesStopKeepsItsTextAndLeavesOnFieldNext(t *testing.T) {
	m := keyModel(t, remappedConfig(t), &fakeWriter{}, nil)
	m = toRow(t, m, "a1")
	m = rkeys(m, "i")
	for i := 0; i < 12 && m.edit.Field() != screens.QAFieldNotes; i++ {
		m = rkeys(m, "ctrl+n") // field-next
	}
	if m.edit.Field() != screens.QAFieldNotes {
		t.Fatalf("ctrl+n never reached the notes: %v", m.edit.Field())
	}
	m = typed(m, "jkxsh;") // the user's keys and the old ones are text
	if got := m.edit.Notes(); got != "jkxsh;" {
		t.Fatalf("notes = %q", got)
	}
	if foot := lastLine(m); !strings.Contains(foot, "ctrl+x save") || !strings.Contains(foot, "ctrl+k $EDITOR") {
		t.Errorf("notes footer = %q", foot)
	}
	m = rkeys(m, "ctrl+n")
	if m.edit.Field() == screens.QAFieldNotes {
		t.Error("field-next did not leave the notes")
	}
}

func TestRemappedConnectScreen(t *testing.T) {
	km := remappedConfig(t).Map(1)
	c := screens.NewConnect(style.Dark(), "https://pb.example.com", "").SetKeys(km)

	_, _, in := c.Update(rk("enter"))
	if in.Submit {
		t.Error("enter still continues")
	}
	_, _, in = c.Update(rk("ctrl+j"))
	if !in.Submit || in.Server != "https://pb.example.com" {
		t.Errorf("ctrl+j: %+v", in)
	}
	// text keeps coming: the user's keys and letters are typed into the field
	typedC := screens.NewConnect(style.Dark(), "", "").SetKeys(km)
	for _, r := range "xnQ;h" {
		typedC, _, _ = typedC.Update(rk(string(r)))
	}
	if typedC.Value() != "xnQ;h" {
		t.Errorf("field = %q", typedC.Value())
	}

	p := c.ShowPick([]screens.PickRow{{Name: "A", ID: "a"}, {Name: "B", ID: "b"}, {Name: "C", ID: "c"}})
	for _, k := range []string{"j", "down", "enter", "esc"} {
		var in screens.ConnectIntent
		p, _, in = p.Update(rk(k))
		if in.Picked || in.Cancel {
			t.Errorf("%s acted on the picker: %+v", k, in)
		}
	}
	p, _, _ = p.Update(rk("ctrl+n"))
	p, _, _ = p.Update(rk("ctrl+n"))
	_, _, in = p.Update(rk("ctrl+j"))
	if !in.Picked || in.Pick != 2 {
		t.Errorf("ctrl+n, ctrl+n, ctrl+j: %+v", in)
	}
	_, _, in = p.Update(rk("ctrl+g"))
	if !in.Cancel {
		t.Errorf("ctrl+g: %+v", in)
	}

	f := c.Fail("nope")
	if _, _, in := f.Update(rk("enter")); in.Retry {
		t.Error("enter retries")
	}
	if _, _, in := f.Update(rk("ctrl+j")); !in.Retry {
		t.Error("ctrl+j does not retry")
	}
	if _, _, in := f.Update(rk("ctrl+g")); !in.Cancel {
		t.Error("ctrl+g does not cancel")
	}
	if v := plain(f.SetLayout(80, 24, "").View()); !strings.Contains(v, "ctrl+j  new code    ctrl+g  change server") {
		t.Errorf("failure text does not name the keys:\n%s", v)
	}
}

func TestRemappedNewContextScreen(t *testing.T) {
	fn := &fakeNew{zone: "Europe/London"}
	fc := &fakeContexts{}
	m := newModelWith(t, 100, 30, fc, fn, func(c *Config) { c.Keys = remappedConfig(t) })
	m = rkeys(m, ";", "S", "ctrl+n", "ctrl+n", "ctrl+n") // three contexts, then the New row
	m = rkeys(m, "enter")
	if m.screen == ScreenNewContext {
		t.Fatal("enter still chooses")
	}
	m = rkeys(m, "l")
	if m.screen != ScreenNewContext {
		t.Fatalf("l did not open the New screen: %v\n%s", m.screen, view(m))
	}
	if v := view(m); !strings.Contains(v, "[ctrl+b] ← BACK") {
		t.Errorf("list header:\n%s", v)
	}
	m = rkeys(m, "esc")
	if m.screen != ScreenNewContext || m.newctx.Context() != keymap.CtxNewKind {
		t.Fatal("esc still goes back")
	}
	m = rkeys(m, "l") // the first kind: the form
	if m.newctx.Context() != keymap.CtxNewForm {
		t.Fatalf("not on the form:\n%s", view(m))
	}
	if v := view(m); !strings.Contains(v, "[ctrl+g] ← BACK") {
		t.Errorf("form header:\n%s", v)
	}
	focus := m.newctx.Focus()
	m = typed(m, "sxn;")
	if m.newctx.Focus() != focus {
		t.Error("a typed key moved the focus")
	}
	m = rkeys(m, "ctrl+n")
	if m.newctx.Focus() == focus {
		t.Error("field-next did not move the focus")
	}
	m = rkeys(m, "tab", "enter", "esc")
	if m.newctx.Context() != keymap.CtxNewForm || len(fn.locals) != 0 {
		t.Fatal("an old key acted on the form")
	}
	if foot := lastLine(m); !strings.Contains(foot, "ctrl+j create") || !strings.Contains(foot, "ctrl+g back") {
		t.Errorf("form footer = %q", foot)
	}
	m = rkeys(m, "ctrl+g")
	if m.newctx.Context() != keymap.CtxNewKind {
		t.Error("ctrl+g did not leave the form")
	}
}

func TestRemappedUpdatesScreen(t *testing.T) {
	m := keyModel(t, remappedConfig(t), &fakeWriter{}, nil)
	m = rkeys(m, "u")
	if m.screen == ScreenUpdates {
		t.Fatal("u still opens Updates")
	}
	m = rkeys(m, "U")
	if m.screen != ScreenUpdates {
		t.Fatal("U does not open Updates")
	}
	if v := view(m); !strings.Contains(v, "[ctrl+b] ← BACK") {
		t.Errorf("header:\n%s", v)
	}
	if !strings.Contains(lastLine(m), "ctrl+b back + mark seen") {
		t.Errorf("footer = %q", lastLine(m))
	}
	m = rkeys(m, "esc")
	if m.screen != ScreenUpdates {
		t.Fatal("esc still goes back")
	}
	m = rkeys(m, "ctrl+b")
	if m.screen != ScreenToday {
		t.Fatalf("ctrl+b: %v", m.screen)
	}
}

// With field-next only on the down arrow the notes stop must still be
// leavable: down moves in the text until the last row, then moves on.
func TestNotesStopLeavableWithArrowOnlyFieldKeys(t *testing.T) {
	cfg, probs := keymap.Resolve(map[string][]string{"field-next": {"down"}, "field-prev": {"up"}})
	if len(probs) != 0 {
		t.Fatal(probs)
	}
	m := keyModel(t, cfg, &fakeWriter{}, nil)
	m = rkeys(m, "g", "down", "down", "e") // a1: the row after the first
	if m.screen != ScreenEdit {
		t.Fatalf("screen %v", m.screen)
	}
	for i := 0; i < 12 && m.edit.Field() != screens.QAFieldNotes; i++ {
		m = rkeys(m, "down")
	}
	if m.edit.Field() != screens.QAFieldNotes {
		t.Fatalf("down never reached the notes: %v", m.edit.Field())
	}
	if foot := lastLine(m); !strings.Contains(foot, "down next") {
		t.Errorf("footer = %q", foot)
	}
	m = typed(m, "ab")
	m = rkeys(m, "enter") // a newline
	m = typed(m, "cd")
	if m.edit.Notes() != "ab\ncd" {
		t.Fatalf("notes %q", m.edit.Notes())
	}
	m = rkeys(m, "up") // to the first row: still in the notes
	if m.edit.Field() != screens.QAFieldNotes {
		t.Fatal("up left the notes from the second row")
	}
	m = rkeys(m, "up") // on the first row: leaves
	if m.edit.Field() == screens.QAFieldNotes {
		t.Fatal("up on the first row did not leave the notes")
	}
	m = rkeys(m, "down")
	if m.edit.Field() != screens.QAFieldNotes {
		t.Fatal("down did not return to the notes")
	}
	moved := 0
	for m.edit.Field() == screens.QAFieldNotes && moved < 4 { // rows first, then out
		m = rkeys(m, "down")
		moved++
	}
	if m.edit.Field() == screens.QAFieldNotes || moved < 2 {
		t.Fatalf("down left after %d presses, still in notes: %v (want it to cross both rows first)", moved, m.edit.Field() == screens.QAFieldNotes)
	}
}

// With a non-arrow key on field-next, the arrows stay in the text and that key
// always leaves.
func TestNotesStopNonArrowFieldKeyAlwaysLeaves(t *testing.T) {
	cfg, probs := keymap.Resolve(map[string][]string{"field-next": {"ctrl+n", "down"}})
	if len(probs) != 0 {
		t.Fatal(probs)
	}
	m := keyModel(t, cfg, &fakeWriter{}, nil)
	m = rkeys(m, "g", "down", "down", "e") // a1: the row after the first
	if m.screen != ScreenEdit {
		t.Fatalf("screen %v", m.screen)
	}
	for i := 0; i < 12 && m.edit.Field() != screens.QAFieldNotes; i++ {
		m = rkeys(m, "ctrl+n")
	}
	m = rkeys(m, "down")
	if m.edit.Field() != screens.QAFieldNotes {
		t.Fatal("down left the notes though ctrl+n is bound")
	}
	m = rkeys(m, "ctrl+n")
	if m.edit.Field() == screens.QAFieldNotes {
		t.Fatal("ctrl+n did not leave the notes")
	}
}
