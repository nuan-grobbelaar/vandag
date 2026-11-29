package ui

// The Account screen (§11.4) in the root model: opening it from every list
// tab, its rows, the context picker, the sign-out question, and what each
// action asks of main (Config.Contexts). Every side effect is a fake.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/cache"
	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/writequeue"
)

// fakeContexts records what the Account screen asked main to do.
type fakeContexts struct {
	used      []string
	switched  []string
	signedOut []string
	useErr    error
	signErr   error
	shared    []string
}

func (f *fakeContexts) config(name string, rows ...screens.ContextRow) *ContextConfig {
	return &ContextConfig{
		Name: name, All: rows,
		Shared: func(string) []string { return f.shared },
		Use: func(n string) error {
			if f.useErr != nil {
				return f.useErr
			}
			f.used = append(f.used, n)
			return nil
		},
		SignOut: func(server string) error {
			if f.signErr != nil {
				return f.signErr
			}
			f.signedOut = append(f.signedOut, server)
			return nil
		},
		Switch: func(n string) { f.switched = append(f.switched, n) },
	}
}

var twoRows = []screens.ContextRow{
	{Name: "home", Kind: "server", Server: "https://pb.example.com"},
	{Name: "work", Kind: "server", Server: "https://work.example.com"},
	{Name: "solo", Kind: "local"},
}

func newAcct(t *testing.T, w, h int, cc *ContextConfig, edit func(*Config)) Model {
	t.Helper()
	cfg := Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(),
		Load:     func(context.Context) (Data, error) { return fixture(), nil },
		Account:  Identity{Server: "https://pb.example.com", User: "u1"},
		Email:    "alex@example.com",
		Contexts: cc,
	}
	if edit != nil {
		edit(&cfg)
	}
	var cur tea.Model = New(cfg)
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: w, Height: h})
	cur, _ = cur.Update(tasksLoadedMsg(fixture()))
	return cur.(Model)
}

func TestAccountOpensFromEveryTabAndEscCloses(t *testing.T) {
	for name, keys := range map[string][]string{
		"today": nil, "all tasks": {"A"}, "another person": {"2"}, "inbox": {"3"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newAcct(t, 80, 24, (&fakeContexts{}).config("home", twoRows...), nil)
			m = go5(m, keys...)
			before := view(m)
			m = go5(m, ",")
			if m.screen != ScreenAccount {
				t.Fatalf("`,` opened screen %v", m.screen)
			}
			v := view(m)
			if !strings.Contains(v, "ACCOUNT") || !strings.Contains(v, "alex@example.com") {
				t.Fatalf("not the account screen:\n%s", v)
			}
			if m = go5(m, "esc"); m.screen == ScreenAccount || view(m) != before {
				t.Fatalf("esc did not return to where it was:\n%s", view(m))
			}
			if m = go5(m, ",", ","); m.screen == ScreenAccount { // `,` again also closes
				t.Fatal("`,` did not close it")
			}
		})
	}
}

func TestAccountIsNotOpenedByTheOtherScreens(t *testing.T) {
	m := newAcct(t, 80, 24, nil, nil)
	for _, keys := range [][]string{{"?"}, {"u"}, {"a"}} { // help, updates, quick add own their keys
		got := go5(m, append(keys, ",")...)
		if got.screen == ScreenAccount {
			t.Errorf("%v then `,` opened the account screen", keys)
		}
	}
}

func TestAccountRows(t *testing.T) {
	fc := &fakeContexts{}
	m := newAcct(t, 100, 30, fc.config("home", twoRows...), func(c *Config) { c.Realtime = nil })
	m.syncedAt = time.Date(2025, 11, 26, 13, 2, 0, 0, time.UTC) // 14:02 in Amsterdam
	m = go5(m, ",")
	v := view(m)
	for _, want := range []string{
		"Context       home  (server)  [3 contexts]",
		"Signed in as  alex@example.com",
		"Server        https://pb.example.com",
		"Household     Home · 2 members",
		"Status        Live",
		"Pending       none",
		"Last synced   14:02",
		"s switch context  o sign out  esc back",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "eyJ") || strings.Contains(strings.ToLower(v), "token") {
		t.Errorf("screen mentions a token:\n%s", v)
	}

	// a single context has no [N contexts]; an unknown email falls back to the name
	m1 := newAcct(t, 100, 30, fc.config("home", twoRows[0]), func(c *Config) { c.Email = "" })
	v = view(go5(m1, ","))
	if strings.Contains(v, "contexts]") || !strings.Contains(v, "Signed in as  Alex") {
		t.Errorf("single context:\n%s", v)
	}
	// an ad-hoc session says so
	m2 := newAcct(t, 100, 30, fc.config(""), nil)
	if v = view(go5(m2, ",")); !strings.Contains(v, "none (--server)") {
		t.Errorf("ad hoc:\n%s", v)
	}
}

func TestAccountStatusAndPending(t *testing.T) {
	fc := &fakeContexts{}
	q := writequeue.NewMemory()
	for i := 0; i < 2; i++ {
		if _, err := q.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	m := newAcct(t, 100, 30, fc.config("home", twoRows...), func(c *Config) { c.Queue = q })
	if v := view(go5(m, ",")); !strings.Contains(v, "Pending       2 changes waiting to send") {
		t.Errorf("pending:\n%s", v)
	}
	m.offline = true
	if v := view(go5(m, ",")); !strings.Contains(v, "Status        Offline") {
		t.Errorf("offline:\n%s", v)
	}
	m.offline, m.rtDown = false, true
	if v := view(go5(m, ",")); !strings.Contains(v, "Status        Reconnecting") {
		t.Errorf("reconnecting:\n%s", v)
	}
	// the stream's own events move it
	m.rtDown = false
	next, _ := m.Update(realtimeDisconnectedMsg{})
	if next.(Model).accountStatus() != "Reconnecting" {
		t.Error("a lost stream is not Reconnecting")
	}
	next, _ = next.Update(realtimeConnectedMsg{})
	if next.(Model).accountStatus() != "Live" {
		t.Error("a reconnected stream is not Live")
	}
}

func TestAccountSanitisesServerText(t *testing.T) {
	fc := &fakeContexts{}
	evil := "\x1b]52;c;SGVsbG8=\x07Evil\x1b[2J"
	m := newAcct(t, 100, 30, fc.config("home", twoRows...), func(c *Config) {
		c.Email = evil
		c.Account.Server = "https://pb.example.com/" + evil
	})
	next, _ := m.Update(tasksLoadedMsg(func() Data { d := fixture(); d.Household.Name = evil; return d }()))
	m = go5(next.(Model), ",")
	raw := m.View()
	if strings.Contains(raw, "\x1b]") || strings.Contains(raw, "\x07") || strings.Contains(raw, "\x1b[2J") {
		t.Fatalf("an escape sequence reached the screen: %q", raw)
	}
}

func TestAccountLayoutAtNarrowAndWideWidths(t *testing.T) {
	fc := &fakeContexts{shared: []string{"kids", "other"}}
	for _, size := range [][2]int{{20, 6}, {24, 8}, {30, 10}, {40, 12}, {60, 24}, {80, 24}, {160, 50}} {
		w, h := size[0], size[1]
		m := newAcct(t, w, h, fc.config("home", twoRows...), nil)
		m = go5(m, ",")
		for step, keys := range [][]string{nil, {"s"}, {"esc", "o"}} {
			m = go5(m, keys...)
			lines := strings.Split(view(m), "\n")
			if len(lines) != h {
				t.Fatalf("%dx%d step %d: %d lines, want %d:\n%s", w, h, step, len(lines), h, view(m))
			}
			for i, l := range lines {
				if n := len([]rune(l)); n > w {
					t.Errorf("%dx%d step %d line %d is %d cells wide: %q", w, h, step, i, n, l)
				}
			}
		}
		if w >= 60 && !strings.Contains(view(m), "kids, other share this sign-in") {
			t.Errorf("%dx%d: the question does not name the shared contexts:\n%s", w, h, view(m))
		}
	}
	// the wide layout shows full values; the narrow one cuts with an ellipsis
	wide := view(go5(newAcct(t, 100, 24, fc.config("home", twoRows...), nil), ","))
	narrow := view(go5(newAcct(t, 30, 12, fc.config("home", twoRows...), nil), ","))
	if !strings.Contains(wide, "https://pb.example.com") || strings.Contains(narrow, "https://pb.example.com") || !strings.Contains(narrow, "…") {
		t.Errorf("wide:\n%s\nnarrow:\n%s", wide, narrow)
	}
}

func TestAccountPicker(t *testing.T) {
	fc := &fakeContexts{}
	m := newAcct(t, 80, 24, fc.config("home", twoRows...), nil)
	m = go5(m, ",", "s")
	v := view(m)
	if !strings.Contains(v, "SWITCH CONTEXT") || !strings.Contains(v, "* home") || !strings.Contains(v, "work") ||
		!strings.Contains(v, "solo") || !strings.Contains(v, "(not supported yet)") ||
		!strings.Contains(v, "j/k move  enter choose  esc cancel") {
		t.Fatalf("picker:\n%s", v)
	}
	if m.acct.Cursor() != 0 { // starts on the running context
		t.Fatalf("cursor %d", m.acct.Cursor())
	}
	// esc leaves the picker, not the screen, and asks for nothing
	if m = go5(m, "esc"); m.screen != ScreenAccount || strings.Contains(view(m), "SWITCH CONTEXT") || len(fc.switched) != 0 {
		t.Fatal("esc in the picker")
	}
	// choosing the running one changes nothing
	m = go5(m, "s", "enter")
	if len(fc.used)+len(fc.switched) != 0 || strings.Contains(view(m), "SWITCH CONTEXT") {
		t.Fatalf("running context: used %v switched %v", fc.used, fc.switched)
	}
	// a local context is shown but not selectable
	m = go5(m, "s", "j", "j", "enter")
	if len(fc.used)+len(fc.switched) != 0 || !strings.Contains(view(m), "local contexts are not supported in this version yet") ||
		!strings.Contains(view(m), "SWITCH CONTEXT") {
		t.Fatalf("local: used %v switched %v\n%s", fc.used, fc.switched, view(m))
	}
	// the cursor clamps at the ends
	m = go5(m, "j", "j", "j")
	if m.acct.Cursor() != 2 {
		t.Fatalf("cursor %d after j j j", m.acct.Cursor())
	}
	m = go5(m, "k", "k", "k", "k")
	if m.acct.Cursor() != 0 {
		t.Fatalf("cursor %d after k k k k", m.acct.Cursor())
	}
	// choosing another: current is written, the switch message is emitted and
	// the program is asked to start over on it
	m = go5(m, "esc", "s", "down", "enter")
	if len(fc.used) != 1 || fc.used[0] != "work" || len(fc.switched) != 1 || fc.switched[0] != "work" {
		t.Fatalf("used %v switched %v", fc.used, fc.switched)
	}
}

func TestPickingEmitsSwitchContextMsgAndQuits(t *testing.T) {
	fc := &fakeContexts{}
	m := newAcct(t, 80, 24, fc.config("home", twoRows...), nil)
	m, cmd := qtap(go5(m, ",", "s"), "down", "enter")
	if len(fc.used) != 1 || cmd == nil {
		t.Fatalf("used %v cmd %v", fc.used, cmd)
	}
	msg := cmd()
	if sm, ok := msg.(switchContextMsg); !ok || sm.name != "work" {
		t.Fatalf("msg = %#v", msg)
	}
	if len(fc.switched) != 0 {
		t.Fatal("Switch ran before the message was handled")
	}
	_, quit := m.Update(msg)
	if quit == nil || quit() != tea.Quit() {
		t.Fatal("the model did not quit on the switch message")
	}
	if len(fc.switched) != 1 || fc.switched[0] != "work" {
		t.Fatalf("switched %v", fc.switched)
	}
}

func TestPickerSurvivesAFailedWriteOfCurrent(t *testing.T) {
	fc := &fakeContexts{useErr: errors.New("disk full \x1b[2J")}
	m := newAcct(t, 80, 24, fc.config("home", twoRows...), nil)
	m = go5(m, ",", "s", "down", "enter")
	v := view(m)
	if !strings.Contains(v, "could not switch: disk full") || strings.Contains(m.View(), "\x1b[2J") || len(fc.switched) != 0 {
		t.Fatalf("%v\n%s", fc.switched, v)
	}
	if m.screen != ScreenAccount {
		t.Fatal("left the screen")
	}
}

func TestSignOutQuestion(t *testing.T) {
	fc := &fakeContexts{shared: []string{"kids"}}
	q := writequeue.NewMemory()
	_, _ = q.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "x"})
	_, _ = q.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "y"})
	m := newAcct(t, 100, 30, fc.config("home", twoRows...), func(c *Config) { c.Queue = q })
	m = go5(m, ",", "o")
	v := view(m)
	for _, want := range []string{"SIGN OUT", "Sign out of https://pb.example.com on this machine?",
		"kids shares this sign-in and will be signed out too.", "2 unsent changes will be lost.", "y sign out  n cancel"} {
		if !strings.Contains(v, want) {
			t.Errorf("lacks %q:\n%s", want, v)
		}
	}
	// n and esc both cancel, and nothing is signed out
	for _, k := range []string{"n", "esc"} {
		c := go5(m, k)
		if c.screen != ScreenAccount || strings.Contains(view(c), "SIGN OUT") || len(fc.signedOut) != 0 {
			t.Fatalf("%s: %v", k, fc.signedOut)
		}
	}
	// other keys do nothing
	if c := go5(m, "x", "j"); !strings.Contains(view(c), "SIGN OUT") {
		t.Fatal("a stray key closed the question")
	}
	// one change reads in the singular, no shared contexts: no line for them
	fc1 := &fakeContexts{}
	q1 := writequeue.NewMemory()
	_, _ = q1.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "x"})
	v = view(go5(newAcct(t, 100, 30, fc1.config("home", twoRows...), func(c *Config) { c.Queue = q1 }), ",", "o"))
	if !strings.Contains(v, "1 unsent change will be lost.") || strings.Contains(v, "shares this sign-in") {
		t.Errorf("singular:\n%s", v)
	}
	// and with nothing queued, no warning
	if v = view(go5(newAcct(t, 100, 30, fc1.config("home", twoRows...), nil), ",", "o")); strings.Contains(v, "will be lost") {
		t.Errorf("warned about nothing:\n%s", v)
	}
}

func TestSignOutYesRunsSignOutThenStartsOver(t *testing.T) {
	fc := &fakeContexts{}
	stopped := 0
	m := newAcct(t, 100, 30, fc.config("home", twoRows...), func(c *Config) { c.Stop = func() { stopped++ } })
	m, cmd := qtap(go5(m, ",", "o"), "y")
	if len(fc.signedOut) != 0 || cmd == nil || !m.syncBlocked {
		t.Fatalf("signed out too early: %v", fc.signedOut)
	}
	msg := cmd()
	if stopped != 1 {
		t.Fatalf("the session was not stopped (stopped %d)", stopped)
	}
	if len(fc.signedOut) != 1 || fc.signedOut[0] != "https://pb.example.com" {
		t.Fatalf("SignOut got %v", fc.signedOut)
	}
	_, quit := m.Update(msg)
	if quit == nil || quit() != tea.Quit() {
		t.Fatal("the model did not quit")
	}
	if len(fc.switched) != 1 || fc.switched[0] != "" {
		t.Fatalf("Switch got %q, want the same context (\"\")", fc.switched)
	}
}

// Before SignOut deletes anything, the session's own writers are shut: the
// stream and refresher stop, the queue is closed (a drain still running
// cannot put its entries back) and the cache stops writing.
func TestSignOutQuiescesTheSessionBeforeDeleting(t *testing.T) {
	dir := t.TempDir()
	q, err := writequeue.Open(filepath.Join(dir, "queue.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "x"}); err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(dir, "cache.json")
	cs := cache.New(cachePath)
	var order []string
	fc := &fakeContexts{}
	cc := fc.config("home", twoRows...)
	cc.SignOut = func(string) error {
		// what main's sign-out does: delete the files. Whatever the session
		// does after this must not bring them back.
		_, _ = writequeue.Discard(filepath.Join(dir, "queue.json"), true)
		_ = os.Remove(cachePath)
		order = append(order, "signout")
		return nil
	}
	m := newAcct(t, 100, 30, cc, func(c *Config) {
		c.Queue, c.Cache = q, cs
		c.Stop = func() { order = append(order, "stop") }
	})
	m, cmd := qtap(go5(m, ",", "o"), "y")
	cmd()
	if strings.Join(order, ",") != "stop,signout" {
		t.Fatalf("order %v", order)
	}
	// a late change, a late drain result and a late load: none writes a file
	if _, err := q.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "y"}); !errors.Is(err, writequeue.ErrClosed) {
		t.Fatalf("Enqueue after sign-out: %v", err)
	}
	if err := q.Remove("x"); !errors.Is(err, writequeue.ErrClosed) {
		t.Fatalf("Remove after sign-out: %v", err)
	}
	if err := cs.Save(cache.Snapshot{Me: "m1"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(dir, "queue.json"), cachePath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s came back after sign-out", p)
		}
	}
	_ = m
}

func TestSignOutFailureStaysOnTheScreenAndSaysSo(t *testing.T) {
	fc := &fakeContexts{signErr: errors.New("keychain locked \x1b[2J")}
	m := newAcct(t, 100, 30, fc.config("home", twoRows...), nil)
	m = go5(m, ",", "o", "y")
	v := view(m)
	if m.screen != ScreenAccount || !strings.Contains(v, "could not sign out: keychain locked") || strings.Contains(m.View(), "\x1b[2J") || len(fc.switched) != 0 {
		t.Fatalf("%v\n%s", fc.switched, v)
	}
	// the question is closed: another `y` does not run SignOut again
	if m.acct.Confirming() || strings.Contains(v, "SIGN OUT") {
		t.Fatalf("still on the question:\n%s", v)
	}
	fc.signErr = nil
	if m = go5(m, "y"); len(fc.signedOut) != 0 {
		t.Fatalf("`y` signed out without asking again: %v", fc.signedOut)
	}
}

func TestAccountActionsAreOffWithoutContexts(t *testing.T) {
	m := go5(newAcct(t, 80, 24, nil, nil), ",")
	v := view(m)
	if strings.Contains(v, "switch context") || strings.Contains(v, "sign out") || !strings.Contains(v, "esc back") {
		t.Fatalf("footer:\n%s", v)
	}
	if c := go5(m, "s", "o"); c.acct.Picking() || c.acct.Confirming() {
		t.Fatal("an action ran with nothing behind it")
	}
	// no server (a session that has not signed in): no sign-out
	fc := &fakeContexts{}
	m = go5(newAcct(t, 80, 24, fc.config("home"), func(c *Config) { c.Account = Identity{} }), ",")
	if v := view(m); strings.Contains(v, "o sign out") {
		t.Fatalf("sign out offered with no server:\n%s", v)
	}
}

func TestHeaderShowsTheContextNameOnlyWithSeveralContexts(t *testing.T) {
	fc := &fakeContexts{}
	many := newAcct(t, 100, 24, fc.config("home", twoRows...), nil)
	if first := strings.Split(view(many), "\n")[0]; !strings.Contains(first, "home · ALEX'S DAY") {
		t.Errorf("several contexts: %q", first)
	}
	one := newAcct(t, 100, 24, fc.config("home", twoRows[0]), nil)
	if first := strings.Split(view(one), "\n")[0]; strings.Contains(first, "home") || !strings.Contains(first, "ALEX'S DAY") {
		t.Errorf("one context: %q", first)
	}
	adhoc := newAcct(t, 100, 24, fc.config("", twoRows...), nil)
	if first := strings.Split(view(adhoc), "\n")[0]; strings.Contains(first, "·") {
		t.Errorf("ad hoc: %q", first)
	}
	// on a tight line the name goes first, the title stays
	tight := newAcct(t, 42, 24, fc.config("home", twoRows...), nil)
	if first := strings.Split(view(tight), "\n")[0]; strings.Contains(first, "home ·") || !strings.Contains(first, "ALEX'S DAY") {
		t.Errorf("tight: %q", first)
	}
	// and a hostile name cannot carry an escape into it
	evil := newAcct(t, 100, 24, fc.config("a\x1b[2Jb", twoRows...), nil)
	if strings.Contains(evil.View(), "\x1b[2J") {
		t.Error("escape in the header")
	}
}

func TestFooterListsTheAccountKeyWhenThereIsRoom(t *testing.T) {
	m := newAcct(t, 160, 24, nil, nil)
	if v := view(m); !strings.Contains(v, ", account") {
		t.Errorf("wide footer lacks `, account`:\n%s", v)
	}
}

func TestSwitchContextMsgWithoutContextsJustQuits(t *testing.T) {
	m := newAcct(t, 80, 24, nil, nil)
	_, cmd := m.Update(switchContextMsg{name: "x"})
	if cmd == nil || cmd() != tea.Quit() {
		t.Fatal("no quit")
	}
}
