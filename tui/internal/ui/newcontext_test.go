package ui

// The New screen (§11.12) from the account picker: what it offers, the form,
// the order of the calls and the writes, and what an error or esc leaves
// behind. Every side effect is a fake; nothing touches a file or a network.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui/screens"
)

const (
	spaceA   = "spaceaaaaaaaaaa"
	spaceB   = "spacebbbbbbbbbb"
	newSpace = "newspace0000001"
)

// fakeNew records what the New screen asked for, in order.
type fakeNew struct {
	mu        sync.Mutex
	zone      string
	opts      []SpaceOption
	listErr   error
	listed    []string
	createErr error
	created   []pbapi.NewSpace
	createdOn []string
	localErr  error
	serverErr error
	locals    [][3]string // name, member, zone
	servers   [][3]string // name, server, space
	log       []string
	noCreate  bool
	noList    bool
}

func (f *fakeNew) config() *NewContextConfig {
	c := &NewContextConfig{Zone: f.zone}
	c.AddLocal = func(name, member, zone string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.log = append(f.log, "addlocal")
		if f.localErr != nil {
			return f.localErr
		}
		f.locals = append(f.locals, [3]string{name, member, zone})
		return nil
	}
	c.AddServer = func(name, server, space string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.log = append(f.log, "addserver")
		if f.serverErr != nil {
			return f.serverErr
		}
		f.servers = append(f.servers, [3]string{name, server, space})
		return nil
	}
	if !f.noList {
		c.ListSpaces = func(_ context.Context, server string) ([]SpaceOption, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.listed = append(f.listed, server)
			return f.opts, f.listErr
		}
	}
	if !f.noCreate {
		c.CreateSpace = func(_ context.Context, server string, in pbapi.NewSpace) (SpaceOption, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.log = append(f.log, "create")
			if f.createErr != nil {
				return SpaceOption{}, f.createErr
			}
			f.created, f.createdOn = append(f.created, in), append(f.createdOn, server)
			return SpaceOption{ID: newSpace, Name: in.Name, Member: domain.Member{Name: in.MemberName}}, nil
		}
	}
	return c
}

func twoSpaces() []SpaceOption {
	return []SpaceOption{{ID: spaceA, Name: "Home"}, {ID: spaceB, Name: "Work trips"}}
}

// newPicker is the account screen on the picker's "+ New…" row, with the
// contexts of twoRows (home on the session's server is running).
func newModelWith(t *testing.T, w, h int, fc *fakeContexts, fn *fakeNew, edit func(*Config)) Model {
	t.Helper()
	cc := fc.config("home", twoRows...)
	cc.New = fn.config()
	return newAcct(t, w, h, cc, edit)
}

// rowsWithSpaces are the contexts of the file, the first two on the session's
// server with the given spaces.
func rowsWithSpaces(server string, spaces ...string) []screens.ContextRow {
	var rows []screens.ContextRow
	for i, sp := range spaces {
		rows = append(rows, screens.ContextRow{Name: fmt.Sprintf("ctx%d", i+1), Kind: "server", Server: server, Space: sp})
	}
	return rows
}

// toNew opens the New screen: `,`, `s`, down to "+ New…", enter. The list of
// spaces, if one was asked for, has been answered.
func toNew(t *testing.T, m Model, rows int) Model {
	t.Helper()
	keys := []string{",", "s"}
	for i := 0; i < rows; i++ {
		keys = append(keys, "j")
	}
	m = go5(m, append(keys, "enter")...)
	if m.screen != ScreenNewContext {
		t.Fatalf("screen %v, not the New screen:\n%s", m.screen, view(m))
	}
	return m
}

// finishAll runs cmd and every command its answer returns, feeding the answers.
func finishAll(m Model, cmd tea.Cmd) Model {
	for cmd != nil {
		msg := cmd()
		if msg == nil {
			break
		}
		if _, ok := msg.(tea.BatchMsg); ok {
			break
		}
		var next tea.Model
		next, cmd = m.Update(msg)
		m = next.(Model)
	}
	return m
}

// press presses keys and runs every command to its end (the last key's too).
func pressK(m Model, ks ...string) Model {
	for _, k := range ks {
		var cmd tea.Cmd
		m, cmd = do(m, k)
		m = finishAll(m, cmd)
	}
	return m
}

func backspaces(m Model, n int) Model {
	for i := 0; i < n; i++ {
		m = pressK(m, "backspace")
	}
	return m
}

func rowTexts(m Model) []string {
	var out []string
	for _, k := range m.newctx.Kinds() {
		switch k {
		case screens.NewLocal:
			out = append(out, "local")
		case screens.NewServerSpace:
			out = append(out, "space")
		case screens.NewExistingSpace:
			out = append(out, "existing")
		}
	}
	return out
}

func sameStrings(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

// ---- the picker's row --------------------------------------------------------

func TestPickerShowsNewRowLast(t *testing.T) {
	m := newModelWith(t, 80, 24, &fakeContexts{}, &fakeNew{}, nil)
	m = go5(m, ",", "s")
	v := view(m)
	if !strings.Contains(v, "+ New…") {
		t.Fatalf("no + New… row:\n%s", v)
	}
	// it is the last row: after the three contexts
	lines := strings.Split(v, "\n")
	var at = map[string]int{}
	for i, l := range lines {
		for _, w := range []string{"home", "work", "solo", "+ New…"} {
			if strings.Contains(l, w) && !strings.Contains(l, "SWITCH") {
				at[w] = i
			}
		}
	}
	if !(at["home"] < at["work"] && at["work"] < at["solo"] && at["solo"] < at["+ New…"]) {
		t.Fatalf("row order %v:\n%s", at, v)
	}
	if !strings.Contains(v, "j/k move  enter choose  esc cancel") {
		t.Fatalf("picker footer changed:\n%s", v)
	}
	// the cursor reaches it and stops there
	m = go5(m, "j", "j", "j", "j", "j")
	if m.acct.Cursor() != 3 {
		t.Fatalf("cursor %d", m.acct.Cursor())
	}
	// a session with no New config has no row, and the picker is as before
	plain := newAcct(t, 80, 24, (&fakeContexts{}).config("home", twoRows...), nil)
	if v := view(go5(plain, ",", "s")); strings.Contains(v, "+ New…") {
		t.Fatalf("a row without New:\n%s", v)
	}
}

func TestNewRowAloneWhenThereAreNoContexts(t *testing.T) {
	fc := &fakeContexts{}
	cc := fc.config("")
	cc.New = (&fakeNew{}).config()
	m := newAcct(t, 80, 24, cc, nil)
	m = go5(m, ",", "s")
	v := view(m)
	if !strings.Contains(v, "+ New…") || strings.Contains(v, "no contexts yet") {
		t.Fatalf("empty picker:\n%s", v)
	}
	m = go5(m, "enter")
	if m.screen != ScreenNewContext {
		t.Fatalf("screen %v:\n%s", m.screen, view(m))
	}
}

// ---- what the first step offers ----------------------------------------------

func TestKindsOffered(t *testing.T) {
	const srv = "https://pb.example.com"
	cases := []struct {
		name  string
		fn    *fakeNew
		rows  []screens.ContextRow
		edit  func(*Config)
		local bool // a local session: no server
		want  []string
		note  string
	}{
		{"signed in, spaces without a context", &fakeNew{opts: twoSpaces()}, rowsWithSpaces(srv, spaceA), nil, false,
			[]string{"local", "space", "existing"}, ""},
		{"every space has a context", &fakeNew{opts: twoSpaces()}, rowsWithSpaces(srv, spaceA, spaceB), nil, false,
			[]string{"local", "space"}, ""},
		{"a context on another server does not cover", &fakeNew{opts: twoSpaces()},
			[]screens.ContextRow{{Name: "other", Kind: "server", Server: "https://other.example.com", Space: spaceA}}, nil, false,
			[]string{"local", "space", "existing"}, ""},
		{"a context with no space covers the only space", &fakeNew{opts: []SpaceOption{{ID: spaceA, Name: "Home"}}},
			rowsWithSpaces(srv, ""), nil, false, []string{"local", "space"}, ""},
		{"a context with no space covers nothing when there are several", &fakeNew{opts: twoSpaces()},
			rowsWithSpaces(srv, ""), nil, false, []string{"local", "space", "existing"}, ""},
		{"the account has no spaces yet", &fakeNew{}, nil, nil, false, []string{"local", "space"}, ""},
		{"listing fails", &fakeNew{listErr: errors.New("boom \x1b[2J")}, nil, nil, false,
			[]string{"local", "space"}, "could not list your spaces: boom"},
		{"no way to create a space", &fakeNew{opts: twoSpaces(), noCreate: true}, nil, nil, false,
			[]string{"local", "existing"}, ""},
		{"signed in to no server (a local run)", &fakeNew{opts: twoSpaces()}, nil,
			func(c *Config) { c.Account = Identity{} }, true, []string{"local"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeContexts{}
			cc := fc.config("home", append(append([]screens.ContextRow(nil), twoRows[:0]...), tc.rows...)...)
			cc.New = tc.fn.config()
			m := newAcct(t, 80, 24, cc, tc.edit)
			m = toNew(t, m, len(tc.rows))
			if got := rowTexts(m); !sameStrings(got, tc.want) {
				t.Fatalf("kinds %v, want %v\n%s", got, tc.want, view(m))
			}
			v := view(m)
			if !strings.Contains(v, "Local (this computer only)") {
				t.Errorf("no local row:\n%s", v)
			}
			if tc.local {
				if len(tc.fn.listed) != 0 || strings.Contains(v, "Space on") {
					t.Errorf("a local run asked the server:\n%s", v)
				}
			} else if tc.fn.noCreate == false && !strings.Contains(v, "Space on "+srv) {
				t.Errorf("no space row:\n%s", v)
			}
			if tc.note != "" && !strings.Contains(v, tc.note) {
				t.Errorf("lacks %q:\n%s", tc.note, v)
			}
			if strings.Contains(m.View(), "\x1b[2J") {
				t.Error("an escape sequence reached the screen")
			}
			if !tc.local && !tc.fn.noList && (len(tc.fn.listed) != 1 || tc.fn.listed[0] != srv) {
				t.Errorf("listed %v", tc.fn.listed)
			}
		})
	}
}

func TestSpacesAreListedInTheBackgroundAndTheRowAppears(t *testing.T) {
	fn := &fakeNew{opts: twoSpaces()}
	m := newModelWith(t, 80, 24, &fakeContexts{}, fn, nil)
	m = go5(m, ",", "s", "j", "j", "j")
	m, cmd := do(m, "enter") // opened, not yet answered
	if v := view(m); !strings.Contains(v, "checking your spaces…") || sameStrings(rowTexts(m), []string{"local", "space", "existing"}) {
		t.Fatalf("before the answer:\n%s", v)
	}
	m = go5(m, "j") // the cursor is on the second row when the answer arrives
	m = finishAll(m, cmd)
	if got := rowTexts(m); !sameStrings(got, []string{"local", "space", "existing"}) || m.newctx.Cursor() != 1 || strings.Contains(view(m), "checking") {
		t.Fatalf("%v cursor %d:\n%s", got, m.newctx.Cursor(), view(m))
	}
}

func TestAnAnswerAfterLeavingIsDropped(t *testing.T) {
	fn := &fakeNew{opts: twoSpaces()}
	m := newModelWith(t, 80, 24, &fakeContexts{}, fn, nil)
	m = go5(m, ",", "s", "j", "j", "j")
	m, cmd := do(m, "enter")
	m = go5(m, "esc") // back to the picker before the answer
	if m.screen != ScreenAccount {
		t.Fatalf("screen %v", m.screen)
	}
	m = finishAll(m, cmd)
	m = go5(m, "j", "j", "j", "j", "enter") // and open it again: a fresh listing
	if m.screen != ScreenNewContext || len(fn.listed) != 2 {
		t.Fatalf("screen %v listed %v", m.screen, fn.listed)
	}
}

func TestUncovered(t *testing.T) {
	opts := twoSpaces()
	rows := []screens.ContextRow{
		{Name: "a", Kind: "server", Server: "s", Space: spaceA},
		{Name: "l", Kind: "local"},
		{Name: "o", Kind: "server", Server: "other", Space: spaceB},
	}
	got := uncovered(opts, rows, "s")
	if len(got) != 1 || got[0].ID != spaceB {
		t.Fatalf("%+v", got)
	}
	if got = uncovered(opts[:1], []screens.ContextRow{{Name: "d", Kind: "server", Server: "s"}}, "s"); len(got) != 0 {
		t.Fatalf("one space, a context with none: %+v", got)
	}
	if got = uncovered(opts, []screens.ContextRow{{Name: "d", Kind: "server", Server: "s"}}, "s"); len(got) != 2 {
		t.Fatalf("two spaces, a context with none: %+v", got)
	}
	evil := []SpaceOption{{ID: spaceA, Name: "Ho\x1b[2Jme"}}
	if got = uncovered(evil, nil, "s"); strings.ContainsAny(got[0].Name, "\x1b") {
		t.Fatalf("not sanitised: %q", got[0].Name)
	}
}

// ---- the form ------------------------------------------------------------------

// toForm picks the kind (0 local, 1 space, 2 existing) and, for an existing
// space, the space (index).
func toForm(t *testing.T, m Model, kind int, space int) Model {
	t.Helper()
	m = go5(m, "k", "k", "k")
	for i := 0; i < kind; i++ {
		m = go5(m, "j")
	}
	m = go5(m, "enter")
	if kind == 2 {
		if m.newctx.Stage() != screens.NewStageExisting {
			t.Fatalf("not the space list:\n%s", view(m))
		}
		for i := 0; i < space; i++ {
			m = go5(m, "j")
		}
		m = go5(m, "enter")
	}
	if m.newctx.Stage() != screens.NewStageForm {
		t.Fatalf("not the form:\n%s", view(m))
	}
	return m
}

func openNewModel(t *testing.T, fn *fakeNew, fc *fakeContexts, rows ...screens.ContextRow) Model {
	t.Helper()
	cc := fc.config("home", rows...)
	cc.New = fn.config()
	m := newAcct(t, 80, 24, cc, nil)
	return toNew(t, m, len(rows))
}

func TestFormFieldsPerKind(t *testing.T) {
	fn := &fakeNew{opts: twoSpaces(), zone: "Europe/London"}
	for kind, want := range map[int]string{
		0: "Context name,Your name,Time zone",
		1: "Space name,Your name,Time zone,Context name",
		2: "Context name",
	} {
		m := toForm(t, openNewModel(t, fn, &fakeContexts{}), kind, 0)
		if got := strings.Join(m.newctx.FieldLabels(), ","); got != want {
			t.Errorf("kind %d: fields %q, want %q", kind, got, want)
		}
	}
	// defaults: a new space's member is the running member, its zone the machine's
	m := toForm(t, openNewModel(t, fn, &fakeContexts{}), 1, 0)
	if m.newctx.Value(1) != "Alex" || m.newctx.Value(2) != "Europe/London" || m.newctx.Value(3) != "" {
		t.Fatalf("defaults: %q %q %q", m.newctx.Value(1), m.newctx.Value(2), m.newctx.Value(3))
	}
	// a local context's name starts as `local`, the optional fields are blank
	m = toForm(t, openNewModel(t, fn, &fakeContexts{}), 0, 0)
	if m.newctx.Value(0) != "local" || m.newctx.Value(1) != "" || m.newctx.Value(2) != "" ||
		!strings.Contains(view(m), "blank = Europe/London") {
		t.Fatalf("local defaults: %q\n%s", m.newctx.Value(0), view(m))
	}
	// an existing space shows its name and the context name defaults from it
	m = toForm(t, openNewModel(t, fn, &fakeContexts{}), 2, 1)
	if m.newctx.Value(0) != "work-trips" || !strings.Contains(view(m), "Work trips") {
		t.Fatalf("existing defaults: %q\n%s", m.newctx.Value(0), view(m))
	}
}

func TestContextNameDefaultsAndUniquing(t *testing.T) {
	taken := screens.ContextRow{Name: "my-home", Kind: "local"}
	taken2 := screens.ContextRow{Name: "my-home-2", Kind: "local"}
	fn := &fakeNew{opts: twoSpaces(), zone: "UTC"}
	m := toForm(t, openNewModel(t, fn, &fakeContexts{}, taken, taken2), 1, 0)
	if m.newctx.Focus() != 0 {
		t.Fatalf("focus %d", m.newctx.Focus())
	}
	if m2 := typ(m, "My Home!"); m2.newctx.Value(3) != "my-home-3" {
		t.Errorf("uniqued: %q, want my-home-3", m2.newctx.Value(3))
	}
	// it follows the space name as it is typed, and only until it is edited
	m = typ(m, "Our Place")
	if m.newctx.Value(3) != "our-place" {
		t.Fatalf("followed: %q", m.newctx.Value(3))
	}
	m = backspaces(m, 5) // "Our "
	if m.newctx.Value(3) != "our" {
		t.Fatalf("followed back: %q", m.newctx.Value(3))
	}
	m = pressK(m, "tab", "tab", "tab") // the context field
	m = typ(m, "x")                    // typing replaces the suggestion
	if m.newctx.Value(3) != "x" {
		t.Fatalf("edited: %q", m.newctx.Value(3))
	}
	m = typ(m, "y") // and later typing adds to what was typed
	if m.newctx.Value(3) != "xy" {
		t.Fatalf("edited on: %q", m.newctx.Value(3))
	}
	m = pressK(m, "shift+tab", "shift+tab", "shift+tab")
	m = typ(m, "ish")
	if m.newctx.Value(3) != "xy" {
		t.Fatalf("an edited name must not follow the space name: %q", m.newctx.Value(3))
	}
	// nothing to make a slug of
	m2 := toForm(t, openNewModel(t, fn, &fakeContexts{}), 1, 0)
	if m2 = typ(m2, "!!!"); m2.newctx.Value(3) != "space" {
		t.Fatalf("symbols only: %q", m2.newctx.Value(3))
	}
	// long names are cut so that -2 still fits
	m2 = toForm(t, openNewModel(t, fn, &fakeContexts{}), 1, 0)
	m2 = typ(m2, strings.Repeat("a", 40))
	if got := m2.newctx.Value(3); len(got) != 28 {
		t.Fatalf("long: %q", got)
	}
	// a local context's default is uniqued as well
	m3 := toForm(t, openNewModel(t, fn, &fakeContexts{}, screens.ContextRow{Name: "local", Kind: "local"}), 0, 0)
	if m3.newctx.Value(0) != "local-2" {
		t.Fatalf("local: %q", m3.newctx.Value(0))
	}
	// backspace edits the suggestion instead of replacing it
	m3 = backspaces(m3, 2)
	if m3 = typ(m3, "ly"); m3.newctx.Value(0) != "locally" {
		t.Fatalf("edited suggestion: %q", m3.newctx.Value(0))
	}
}

func TestNameAndFieldValidation(t *testing.T) {
	fn := &fakeNew{opts: twoSpaces(), zone: "Europe/London"}
	work := screens.ContextRow{Name: "work", Kind: "local"}
	form := func(t *testing.T) Model {
		return toForm(t, openNewModel(t, fn, &fakeContexts{}, work), 1, 0)
	}
	fill := func(m Model, space, member, zone, ctxName string) Model {
		m = typ(m, space)
		m = pressK(m, "tab")
		m = backspaces(m, 20)
		m = typ(m, member)
		m = pressK(m, "tab")
		m = backspaces(m, 40)
		m = typ(m, zone)
		m = pressK(m, "tab")
		m = backspaces(m, 40)
		return typ(m, ctxName)
	}
	cases := []struct {
		name                      string
		space, member, zone, ctxN string
		want                      string
		focus                     int
		noCall                    bool
	}{
		{"empty space name", "", "Alex", "UTC", "ok", "the space name must be 1 to 64 printable characters", 0, true},
		{"blank space name", "   ", "Alex", "UTC", "ok", "the space name must be 1 to 64 printable characters", 0, true},
		{"empty member", "Home", "", "UTC", "ok", "your name must be 1 to 64 printable characters", 1, true},
		{"bad zone", "Home", "Alex", "Mars/Olympus", "ok", `"Mars/Olympus" is not a time zone`, 2, true},
		{"zone Local", "Home", "Alex", "Local", "ok", `"Local" is not a time zone`, 2, true},
		{"zone is a path", "Home", "Alex", "/etc/localtime", "ok", "is not a time zone", 2, true},
		{"bad context name", "Home", "Alex", "UTC", "Bad Name", `invalid context name "Bad Name"`, 3, true},
		{"empty context name", "Home", "Alex", "UTC", "", "invalid context name", 3, true},
		{"taken context name", "Home", "Alex", "UTC", "work", `context "work" already exists`, 3, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fn.log = nil
			m := fill(form(t), tc.space, tc.member, tc.zone, tc.ctxN)
			m = pressK(m, "enter")
			v := view(m)
			if m.newctx.Stage() != screens.NewStageForm || !strings.Contains(v, tc.want) {
				t.Fatalf("stage %v, lacks %q:\n%s", m.newctx.Stage(), tc.want, v)
			}
			if m.newctx.Focus() != tc.focus {
				t.Errorf("focus %d, want %d", m.newctx.Focus(), tc.focus)
			}
			if len(fn.log) != 0 {
				t.Errorf("calls before the form was valid: %v", fn.log)
			}
			// the form keeps what was typed, and typing clears the complaint
			if m.newctx.Value(1) != tc.member {
				t.Errorf("member %q was not kept", m.newctx.Value(1))
			}
			if m = typ(m, "z"); strings.Contains(view(m), tc.want) {
				t.Errorf("the complaint stayed after typing:\n%s", view(m))
			}
		})
	}
}

func TestZoneRules(t *testing.T) {
	fn := &fakeNew{zone: "Europe/London"}
	// local: blank stays blank, a valid zone is passed on
	for zone, want := range map[string]string{"": "", "Asia/Tokyo": "Asia/Tokyo", "  UTC  ": "UTC"} {
		fn.locals = nil
		m := toForm(t, openNewModel(t, fn, &fakeContexts{}), 0, 0)
		m = pressK(m, "tab", "tab")
		m = typ(m, zone)
		pressK(m, "enter")
		if len(fn.locals) != 1 || fn.locals[0][2] != want {
			t.Errorf("local zone %q: %v, want %q", zone, fn.locals, want)
		}
	}
	// a new space: blank means the machine's zone
	fn2 := &fakeNew{zone: "Europe/London"}
	m := toForm(t, openNewModel(t, fn2, &fakeContexts{}), 1, 0)
	m = typ(m, "Home")
	m = pressK(m, "tab", "tab")
	m = backspaces(m, 20)
	pressK(m, "enter")
	if len(fn2.created) != 1 || fn2.created[0].Timezone != "Europe/London" || fn2.created[0].MemberName != "Alex" || fn2.created[0].Name != "Home" {
		t.Fatalf("created %+v", fn2.created)
	}
}

// ---- making things ----------------------------------------------------------------

func TestLocalCreateWritesAndSwitches(t *testing.T) {
	fn := &fakeNew{zone: "Europe/London", opts: twoSpaces()}
	fc := &fakeContexts{}
	m := toForm(t, openNewModel(t, fn, fc), 0, 0)
	m = backspaces(m, 5)
	m = typ(m, "diary")
	m = pressK(m, "tab")
	m = typ(m, "  Sam ")
	m = pressK(m, "tab")
	m = typ(m, "Europe/Paris")
	m, cmd := do(m, "enter")
	if m.newctx.Stage() != screens.NewStageWorking || !strings.Contains(view(m), "saving…") {
		t.Fatalf("not working:\n%s", view(m))
	}
	// keys do nothing while it works
	if got, _ := do(m, "esc"); got.newctx.Stage() != screens.NewStageWorking {
		t.Fatal("esc during the call")
	}
	m = finishAll(m, cmd)
	if len(fn.locals) != 1 || fn.locals[0] != [3]string{"diary", "Sam", "Europe/Paris"} {
		t.Fatalf("AddLocal %v", fn.locals)
	}
	if len(fn.servers) != 0 || len(fn.created) != 0 {
		t.Fatalf("a local context touched the server: %v %v", fn.servers, fn.created)
	}
	if len(fc.switched) != 1 || fc.switched[0] != "diary" {
		t.Fatalf("switched %v", fc.switched)
	}
	if len(fc.used) != 0 {
		t.Fatalf("Use must not be a separate write: %v", fc.used)
	}
}

func TestLocalCreateErrorKeepsTheForm(t *testing.T) {
	fn := &fakeNew{localErr: errors.New("context \"local\" already exists \x1b]52;c;x\x07")}
	fc := &fakeContexts{}
	m := toForm(t, openNewModel(t, fn, fc), 0, 0)
	m = typ(m, "x")
	m = pressK(m, "tab")
	m = typ(m, "Sam")
	m = pressK(m, "enter")
	v := view(m)
	if m.newctx.Stage() != screens.NewStageForm || !strings.Contains(v, "already exists") || strings.Contains(m.View(), "\x1b]52") {
		t.Fatalf("stage %v:\n%s", m.newctx.Stage(), v)
	}
	if m.newctx.Value(0) != "x" || m.newctx.Value(1) != "Sam" || len(fc.switched) != 0 {
		t.Fatalf("form %q %q switched %v", m.newctx.Value(0), m.newctx.Value(1), fc.switched)
	}
}

func TestNewSpaceCallsCreateSpaceThenWritesTheContext(t *testing.T) {
	fn := &fakeNew{zone: "Europe/London", opts: twoSpaces()}
	fc := &fakeContexts{}
	m := toForm(t, openNewModel(t, fn, fc), 1, 0)
	m = typ(m, "Our House")
	m = pressK(m, "tab")
	m = backspaces(m, 10)
	m = typ(m, "Alexander")
	m, cmd := do(m, "enter")
	if !strings.Contains(view(m), "creating the space…") {
		t.Fatalf("not creating:\n%s", view(m))
	}
	m = finishAll(m, cmd)
	if !sameStrings(fn.log, []string{"create", "addserver"}) {
		t.Fatalf("order %v", fn.log)
	}
	want := pbapi.NewSpace{Name: "Our House", Timezone: "Europe/London", MemberName: "Alexander"}
	if len(fn.created) != 1 || fn.created[0] != want || fn.createdOn[0] != "https://pb.example.com" {
		t.Fatalf("created %+v on %v", fn.created, fn.createdOn)
	}
	if len(fn.servers) != 1 || fn.servers[0] != [3]string{"our-house", "https://pb.example.com", newSpace} {
		t.Fatalf("AddServer %v", fn.servers)
	}
	if len(fc.switched) != 1 || fc.switched[0] != "our-house" {
		t.Fatalf("switched %v", fc.switched)
	}
}

func TestCreateSpaceFailureWritesNothing(t *testing.T) {
	fn := &fakeNew{zone: "UTC", createErr: errors.New("the server refused it: too many spaces \x1b[2J")}
	fc := &fakeContexts{}
	m := toForm(t, openNewModel(t, fn, fc), 1, 0)
	m = typ(m, "Home")
	m = pressK(m, "enter")
	v := view(m)
	if m.newctx.Stage() != screens.NewStageForm || !strings.Contains(v, "the server refused it: too many spaces") || strings.Contains(m.View(), "\x1b[2J") {
		t.Fatalf("stage %v:\n%s", m.newctx.Stage(), v)
	}
	if len(fn.servers) != 0 || len(fn.locals) != 0 || len(fc.switched) != 0 || len(fc.used) != 0 {
		t.Fatalf("something was written: %v %v", fn.servers, fn.locals)
	}
	if m.newctx.Value(0) != "Home" || m.newctx.Value(3) != "home" || m.newctx.Value(1) != "Alex" {
		t.Fatalf("form not kept: %q %q %q", m.newctx.Value(0), m.newctx.Value(1), m.newctx.Value(3))
	}
	// esc now still writes nothing
	m = pressK(m, "esc", "esc")
	if len(fn.log) != 1 || fn.log[0] != "create" {
		t.Fatalf("log %v", fn.log)
	}
}

func TestAnUnusableSpaceIdFromTheServerIsRefused(t *testing.T) {
	fn := &fakeNew{zone: "UTC"}
	cc := (&fakeContexts{}).config("home", twoRows...)
	nc := fn.config()
	nc.CreateSpace = func(context.Context, string, pbapi.NewSpace) (SpaceOption, error) {
		return SpaceOption{ID: "x/../y", Name: "Home"}, nil
	}
	cc.New = nc
	m := toNew(t, newAcct(t, 80, 24, cc, nil), len(twoRows))
	m = toForm(t, m, 1, 0)
	m = typ(m, "Home")
	m = pressK(m, "enter")
	if !strings.Contains(view(m), "unusable space id") || len(fn.servers) != 0 {
		t.Fatalf("%v\n%s", fn.servers, view(m))
	}
}

func TestSpaceMadeButContextNotSavedIsRetriedWithoutMakingItAgain(t *testing.T) {
	fn := &fakeNew{zone: "UTC", serverErr: errors.New(`context "home" already exists`)}
	fc := &fakeContexts{}
	m := toForm(t, openNewModel(t, fn, fc), 1, 0)
	m = typ(m, "Home")
	m = pressK(m, "enter")
	v := view(m)
	if !strings.Contains(v, `space "Home" was created but its context was not saved`) || !strings.Contains(v, "enter tries again") {
		t.Fatalf("message:\n%s", v)
	}
	if m.newctx.Focus() != 3 || len(fn.created) != 1 {
		t.Fatalf("focus %d created %d", m.newctx.Focus(), len(fn.created))
	}
	// another try, with a different context name: the space is not made twice
	fn.serverErr = nil
	m = backspaces(m, 10)
	m = typ(m, "house")
	m = pressK(m, "enter")
	if len(fn.created) != 1 || len(fn.servers) != 1 || fn.servers[0] != [3]string{"house", "https://pb.example.com", newSpace} {
		t.Fatalf("created %v servers %v", fn.created, fn.servers)
	}
	if len(fc.switched) != 1 || fc.switched[0] != "house" {
		t.Fatalf("switched %v", fc.switched)
	}
}

func TestExistingSpaceFlow(t *testing.T) {
	fn := &fakeNew{opts: twoSpaces()}
	fc := &fakeContexts{}
	rows := rowsWithSpaces("https://pb.example.com", spaceA)
	m := openNewModel(t, fn, fc, rows...)
	if got := rowTexts(m); !sameStrings(got, []string{"local", "space", "existing"}) {
		t.Fatalf("kinds %v", got)
	}
	m = go5(m, "j", "j", "enter")
	v := view(m)
	if !strings.Contains(v, "EXISTING SPACE") || !strings.Contains(v, "Work trips") || strings.Contains(v, "Home") {
		t.Fatalf("the list must hold only the space with no context:\n%s", v)
	}
	m = go5(m, "enter")
	if m.newctx.Value(0) != "work-trips" {
		t.Fatalf("default %q", m.newctx.Value(0))
	}
	m, cmd := do(m, "enter")
	m = finishAll(m, cmd)
	if len(fn.created) != 0 || len(fn.servers) != 1 || fn.servers[0] != [3]string{"work-trips", "https://pb.example.com", spaceB} {
		t.Fatalf("created %v servers %v", fn.created, fn.servers)
	}
	if len(fc.switched) != 1 || fc.switched[0] != "work-trips" {
		t.Fatalf("switched %v", fc.switched)
	}
}

func TestExistingSpaceNameTakenIsAnInlineError(t *testing.T) {
	fn := &fakeNew{opts: twoSpaces()}
	m := openNewModel(t, fn, &fakeContexts{}, screens.ContextRow{Name: "work-trips", Kind: "local"})
	if got := toForm(t, m, 2, 0); got.newctx.Value(0) != "home" {
		t.Fatalf("%q", got.newctx.Value(0))
	}
	m = toForm(t, openNewModel(t, fn, &fakeContexts{}, screens.ContextRow{Name: "work-trips", Kind: "local"}), 2, 1)
	if m.newctx.Value(0) != "work-trips-2" {
		t.Fatalf("not uniqued: %q", m.newctx.Value(0))
	}
	m = backspaces(m, 2)
	m = pressK(m, "enter")
	if !strings.Contains(view(m), `context "work-trips" already exists`) || len(fn.servers) != 0 {
		t.Fatalf("%v\n%s", fn.servers, view(m))
	}
}

// ---- esc, one level at a time ----------------------------------------------------

func TestEscGoesBackOneLevelAndWritesNothing(t *testing.T) {
	fn := &fakeNew{opts: twoSpaces(), zone: "UTC"}
	fc := &fakeContexts{}
	m := openNewModel(t, fn, fc)
	stage := func() screens.NewStage { return m.newctx.Stage() }

	// form of a new space -> kind -> picker -> account -> out
	m = toForm(t, m, 1, 0)
	m = typ(m, "Home")
	if m = pressK(m, "esc"); stage() != screens.NewStageKind || m.screen != ScreenNewContext || m.newctx.Cursor() != 1 {
		t.Fatalf("form esc: stage %v screen %v cursor %d", stage(), m.screen, m.newctx.Cursor())
	}
	if m = pressK(m, "esc"); m.screen != ScreenAccount || !m.acct.Picking() {
		t.Fatalf("kind esc: screen %v picking %v", m.screen, m.acct.Picking())
	}
	if m = pressK(m, "esc"); m.acct.Picking() || m.screen != ScreenAccount {
		t.Fatal("picker esc")
	}
	// the existing path: form -> space list -> kind
	m = go5(m, "s", "j", "j", "j", "enter")
	m = toForm(t, m, 2, 1)
	if m = pressK(m, "esc"); stage() != screens.NewStageExisting {
		t.Fatalf("existing form esc: %v", stage())
	}
	if m = pressK(m, "esc"); stage() != screens.NewStageKind || m.newctx.Cursor() != 2 {
		t.Fatalf("space list esc: %v cursor %d", stage(), m.newctx.Cursor())
	}
	// local
	m = toForm(t, m, 0, 0)
	if m = pressK(m, "esc"); stage() != screens.NewStageKind {
		t.Fatalf("local esc: %v", stage())
	}
	if len(fn.log) != 0 || len(fc.used) != 0 || len(fc.switched) != 0 {
		t.Fatalf("esc wrote something: %v %v %v", fn.log, fc.used, fc.switched)
	}
}

func TestReopenedFormIsFresh(t *testing.T) {
	fn := &fakeNew{opts: twoSpaces(), zone: "UTC"}
	m := toForm(t, openNewModel(t, fn, &fakeContexts{}), 1, 0)
	m = typ(m, "Leftover")
	m = pressK(m, "esc")
	m = toForm(t, m, 0, 0)
	m = pressK(m, "esc")
	m = toForm(t, m, 1, 0)
	if m.newctx.Value(0) != "" {
		t.Fatalf("old text came back: %q", m.newctx.Value(0))
	}
}

func TestKeysInTheFormAreText(t *testing.T) {
	fn := &fakeNew{zone: "UTC"}
	fc := &fakeContexts{}
	m := toForm(t, openNewModel(t, fn, fc), 1, 0)
	m = typ(m, "sq,o?j")
	if m.newctx.Value(0) != "sq,o?j" || m.screen != ScreenNewContext {
		t.Fatalf("typed %q on %v", m.newctx.Value(0), m.screen)
	}
	// ctrl+c still quits
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil || cmd() != tea.Quit() {
		t.Fatal("ctrl+c did not quit")
	}
}

func TestFocusKeys(t *testing.T) {
	m := toForm(t, openNewModel(t, &fakeNew{zone: "UTC"}, &fakeContexts{}), 1, 0)
	seq := func(k string) int { m = pressK(m, k); return m.newctx.Focus() }
	if got := []int{seq("tab"), seq("tab"), seq("tab"), seq("tab"), seq("shift+tab"), seq("shift+tab"), seq("shift+tab"), seq("shift+tab"), seq("shift+tab")}; fmt.Sprint(got) != "[1 2 3 0 3 2 1 0 3]" {
		t.Fatalf("tab order %v", got)
	}
	m = pressK(m, "up", "up", "up", "up", "up")
	if m.newctx.Focus() != 0 {
		t.Fatalf("up stops at the first: %d", m.newctx.Focus())
	}
	m = pressK(m, "down", "down", "down", "down", "down")
	if m.newctx.Focus() != 3 {
		t.Fatalf("down stops at the last: %d", m.newctx.Focus())
	}
}

// ---- sessions without a contexts file, ad hoc, local -------------------------------

func TestAdHocSessionUsesItsServerAndSavesANamedContext(t *testing.T) {
	fn := &fakeNew{zone: "UTC", opts: twoSpaces()}
	fc := &fakeContexts{}
	cc := fc.config("") // ad hoc: no context name, no contexts in the file
	cc.New = fn.config()
	m := newAcct(t, 80, 24, cc, nil)
	m = toNew(t, m, 0)
	if !strings.Contains(view(m), "Space on https://pb.example.com") || fn.listed[0] != "https://pb.example.com" {
		t.Fatalf("ad hoc kinds:\n%s", view(m))
	}
	m = toForm(t, m, 1, 0)
	m = typ(m, "Home")
	pressK(m, "enter")
	if len(fn.servers) != 1 || fn.servers[0] != [3]string{"home", "https://pb.example.com", newSpace} || fc.switched[0] != "home" {
		t.Fatalf("servers %v switched %v", fn.servers, fc.switched)
	}
}

func TestWithTheDerivedDefaultContextOnly(t *testing.T) {
	fn := &fakeNew{zone: "UTC"}
	fc := &fakeContexts{}
	m := newModelWithRows(t, fc, fn, screens.ContextRow{Name: "default", Kind: "server", Server: "https://pb.example.com"})
	m = toNew(t, m, 1)
	m = toForm(t, m, 1, 0)
	m = typ(m, "Home")
	m = pressK(m, "tab", "tab", "tab")
	m = backspaces(m, 10)
	m = typ(m, "default") // a clash with the derived context is a clash
	m = pressK(m, "enter")
	if !strings.Contains(view(m), `context "default" already exists`) || len(fn.log) != 0 {
		t.Fatalf("%v\n%s", fn.log, view(m))
	}
}

func newModelWithRows(t *testing.T, fc *fakeContexts, fn *fakeNew, rows ...screens.ContextRow) Model {
	t.Helper()
	cc := fc.config("default", rows...)
	cc.New = fn.config()
	return newAcct(t, 80, 24, cc, nil)
}

func TestALocalSessionOffersOnlyLocal(t *testing.T) {
	fn := &fakeNew{zone: "UTC", opts: twoSpaces()}
	fc := &fakeContexts{}
	cc := fc.config("solo", twoRows[2])
	cc.LocalFile = "/tmp/x/solo.json"
	cc.New = fn.config()
	cc.New.AddServer = nil // main: a local run has no signed-in client
	m := newAcct(t, 80, 24, cc, func(c *Config) { c.Account = Identity{} })
	m = toNew(t, m, 1)
	if got := rowTexts(m); !sameStrings(got, []string{"local"}) || len(fn.listed) != 0 {
		t.Fatalf("%v listed %v", got, fn.listed)
	}
}

// ---- layout ----------------------------------------------------------------------

func TestNewScreenLayout(t *testing.T) {
	fn := &fakeNew{opts: twoSpaces(), zone: "Europe/London", listErr: nil}
	steps := map[string]func(Model) Model{
		"kind":     func(m Model) Model { return m },
		"list":     func(m Model) Model { return go5(m, "j", "j", "enter") },
		"form":     func(m Model) Model { return go5(m, "j", "enter") },
		"local":    func(m Model) Model { return go5(m, "enter") },
		"existing": func(m Model) Model { return go5(m, "j", "j", "enter", "enter") },
		"error": func(m Model) Model {
			return pressK(go5(m, "j", "enter"), "enter") // a new space with no name
		},
		"working": func(m Model) Model { m, _ = do(go5(m, "enter"), "enter"); return m },
	}
	for _, size := range [][2]int{{20, 6}, {24, 8}, {30, 10}, {40, 12}, {43, 14}, {44, 14}, {60, 24}, {80, 24}, {160, 50}} {
		w, h := size[0], size[1]
		for name, step := range steps {
			m := newModelWith(t, w, h, &fakeContexts{}, fn, nil)
			m = toNew(t, m, 3)
			m = step(m)
			lines := strings.Split(view(m), "\n")
			if len(lines) != h {
				t.Fatalf("%s %dx%d: %d lines:\n%s", name, w, h, len(lines), view(m))
			}
			for i, l := range lines {
				if n := len([]rune(l)); n > w {
					t.Errorf("%s %dx%d line %d is %d wide: %q", name, w, h, i, n, l)
				}
			}
		}
	}
}

func TestNewScreenGoldens(t *testing.T) {
	fn := &fakeNew{opts: twoSpaces(), zone: "Europe/London"}
	for _, w := range []int{60, 80} {
		m := newModelWith(t, w, 24, &fakeContexts{}, fn, nil)
		golden(t, fmt.Sprintf("newcontext_picker_%dx24.golden", w), view(go5(m, ",", "s", "j", "j", "j")))
		m = toNew(t, m, 3)
		golden(t, fmt.Sprintf("newcontext_kind_%dx24.golden", w), view(m))
		m = go5(m, "j", "enter")
		m = typ(m, "Our House")
		golden(t, fmt.Sprintf("newcontext_form_%dx24.golden", w), view(m))
	}
}
