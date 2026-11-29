package ui

// The Connect screen's contexts mode (§11.12.6): the list of contexts, opening
// one, "+ New local context", and the context-name field of a typed server.
// Fakes only: no file, no network, no browser.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/ui/style"
)

// recCtx is a ContextConfig for Connect tests: what was used and switched, and
// the Target calls of the connector.
type recCtx struct {
	fakeContexts
	mu      sync.Mutex
	signIn  []string
	targets []string
}

func (r *recCtx) config(name string, fn *fakeNew, rows ...screens.ContextRow) *ContextConfig {
	cc := r.fakeContexts.config(name, rows...)
	cc.SwitchSignIn = func(n string) { r.signIn = append(r.signIn, n) }
	if fn != nil {
		cc.New = fn.config()
	}
	return cc
}

var connectRows = []screens.ContextRow{
	{Name: "home", Kind: "server", Server: "https://vandag.example.com"},
	{Name: "solo", Kind: "local"},
}

// newRichConnect is the start-up Connect screen with contexts.
func newRichConnect(f *cfake, r *recCtx, fn *fakeNew, prefill string, w, h int, rows ...screens.ContextRow) Model {
	conn := f.conn(prefill, "")
	conn.Target = func(n string) { r.targets = append(r.targets, n) }
	cfg := Config{ConnectFirst: true, Connect: conn, Contexts: r.config("home", fn, rows...), Now: newClock(noon).now, Theme: style.Dark()}
	next, _ := New(cfg).Update(tea.WindowSizeMsg{Width: w, Height: h})
	return next.(Model)
}

func tabs(m Model, ks ...string) Model {
	for _, k := range ks {
		next, _ := m.Update(k5(k))
		m = next.(Model)
	}
	return m
}

func TestConnectListsTheContexts(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	m := newRichConnect(f, r, &fakeNew{}, srvURL, 80, 24, connectRows...)
	v := view(m)
	for _, want := range []string{"SERVER", srvURL, "context name", "CONTEXTS", "home  server  " + srvURL, "solo  local",
		"+ New local context", "enter continue  tab contexts  ctrl+c quit"} {
		if !strings.Contains(v, want) {
			t.Errorf("lacks %q:\n%s", want, v)
		}
	}
	if m.connect.Focus() != 0 {
		t.Fatalf("focus %d: the server field starts focused", m.connect.Focus())
	}
	// the first run: no contexts yet, still the way to a local one
	m = newRichConnect(f, r, &fakeNew{}, "", 80, 24)
	if v = view(m); !strings.Contains(v, "+ New local context") || strings.Contains(v, "home") {
		t.Fatalf("no contexts:\n%s", v)
	}
	// without New wired there is no such row
	m = newRichConnect(f, r, nil, srvURL, 80, 24, connectRows...)
	if v = view(m); strings.Contains(v, "+ New local context") || !strings.Contains(v, "solo  local") {
		t.Fatalf("no New:\n%s", v)
	}
}

func TestConnectFocusKeys(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	m := newRichConnect(f, r, &fakeNew{}, srvURL, 80, 24, connectRows...)
	seq := func(k string) int { m = tabs(m, k); return m.connect.Focus() }
	// server, name, home, solo, + New local context, and round again
	got := []int{seq("tab"), seq("tab"), seq("tab"), seq("tab"), seq("tab"), seq("shift+tab"), seq("shift+tab"), seq("shift+tab"), seq("shift+tab"), seq("shift+tab"), seq("shift+tab")}
	if fmt.Sprint(got) != "[1 2 3 4 0 4 3 2 1 0 4]" {
		t.Fatalf("tab order %v", got)
	}
	m = tabs(m, "up", "up", "up", "up", "up", "up", "up")
	if m.connect.Focus() != 0 {
		t.Fatalf("up stops at the server field: %d", m.connect.Focus())
	}
	m = tabs(m, "down", "down", "down", "down", "down", "down", "down")
	if m.connect.Focus() != 4 {
		t.Fatalf("down stops at the last row: %d", m.connect.Focus())
	}
	if v := view(m); !strings.Contains(v, "enter open  tab next  ctrl+c quit") {
		t.Fatalf("footer on the list:\n%s", v)
	}
	// letters on a row do nothing; on the fields they type
	m = tabs(m, "up")
	before := m.connect.Value()
	m = typ(m, "xyz")
	if m.connect.Value() != before || m.connect.NameValue() != m.connect.NameValue() {
		t.Fatal("letters on a context row went into a field")
	}
	m = tabs(m, "up", "up", "up")
	m = typ(m, "q")
	if m.connect.Value() != srvURL+"q" || m.screen != ScreenConnect {
		t.Fatalf("typed into the server field: %q", m.connect.Value())
	}
	m = tabs(m, "tab")
	m = typ(m, "ab")
	if !strings.HasSuffix(m.connect.NameValue(), "ab") || m.connect.Focus() != 1 {
		t.Fatalf("typed into the name field: %q", m.connect.NameValue())
	}
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd == nil || cmd() != tea.Quit() {
		t.Fatal("ctrl+c quits")
	}
}

func TestConnectOpensALocalContextWithNoSignIn(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	m := newRichConnect(f, r, &fakeNew{}, srvURL, 80, 24, connectRows...)
	m = tabs(m, "tab", "tab", "tab") // solo
	m, cmd := do(m, "enter")
	m = finishAll(m, cmd)
	if len(r.used) != 1 || r.used[0] != "solo" || len(r.switched) != 1 || r.switched[0] != "solo" || len(r.signIn) != 0 {
		t.Fatalf("used %v switched %v signIn %v", r.used, r.switched, r.signIn)
	}
	if len(f.bases) != 0 || f.pollCalls.Load() != 0 {
		t.Fatalf("a local context asked for a sign-in: %v", f.bases)
	}
}

func TestConnectStartsTheSignInOfAServerContext(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	m := newRichConnect(f, r, &fakeNew{}, "", 80, 24, connectRows...)
	m = tabs(m, "tab", "tab") // home
	m, cmd := do(m, "enter")
	m = finishAll(m, cmd)
	if len(r.used) != 1 || r.used[0] != "home" || len(r.signIn) != 1 || r.signIn[0] != "home" || len(r.switched) != 0 {
		t.Fatalf("used %v switched %v signIn %v", r.used, r.switched, r.signIn)
	}
	// An unusable address is shown and nothing is written.
	r2 := &recCtx{}
	bad := screens.ContextRow{Name: "bad", Kind: "server", Server: "http://pb.example.com"}
	m = newRichConnect(f, r2, &fakeNew{}, "", 80, 24, bad)
	m = tabs(m, "tab", "tab", "enter")
	if len(r2.used)+len(r2.signIn) != 0 || !strings.Contains(view(m), "context bad: server address must use https://") {
		t.Fatalf("bad address: %v\n%s", r2.used, view(m))
	}
	// A failed write of `current` is shown too.
	r3 := &recCtx{}
	r3.useErr = fmt.Errorf("disk full \x1b[2J")
	m = newRichConnect(f, r3, &fakeNew{}, "", 80, 24, connectRows...)
	m, cmd = do(tabs(m, "tab", "tab"), "enter")
	m = finishAll(m, cmd)
	if v := view(m); !strings.Contains(v, "could not open home: disk full") || strings.Contains(m.View(), "\x1b[2J") || len(r3.signIn) != 0 {
		t.Fatalf("use error:\n%s", v)
	}
}

func TestSwitchSignInAndPlainSwitchAreTold(t *testing.T) {
	r := &recCtx{}
	cc := r.config("home", nil, connectRows...)
	m := New(Config{Contexts: cc})
	if _, cmd := m.Update(switchContextMsg{name: "x", signIn: true}); cmd == nil || cmd() != tea.Quit() || len(r.signIn) != 1 || len(r.switched) != 0 {
		t.Fatalf("signIn: %v %v", r.signIn, r.switched)
	}
	if _, cmd := m.Update(switchContextMsg{name: "y"}); cmd == nil || cmd() != tea.Quit() || len(r.switched) != 1 || r.switched[0] != "y" {
		t.Fatalf("plain: %v", r.switched)
	}
}

func TestConnectNewLocalContext(t *testing.T) {
	f, r, fn := newCfake(), &recCtx{}, &fakeNew{zone: "Europe/London", opts: twoSpaces()}
	m := newRichConnect(f, r, fn, srvURL, 80, 24, connectRows...)
	m = tabs(m, "tab", "tab", "tab", "down", "down") // + New local context
	m = tabs(m, "enter")
	v := view(m)
	if !m.connNew || m.screen != ScreenConnect || !strings.Contains(v, "LOCAL CONTEXT") || m.newctx.Stage() != screens.NewStageForm {
		t.Fatalf("connNew %v:\n%s", m.connNew, v)
	}
	if got := strings.Join(m.newctx.FieldLabels(), ","); got != "Context name,Your name,Time zone" || m.newctx.Value(0) != "local" {
		t.Fatalf("form %q %q", got, m.newctx.Value(0))
	}
	if !strings.Contains(v, "tab next field  enter create  esc back") {
		t.Fatalf("footer:\n%s", v)
	}
	if len(fn.listed) != 0 {
		t.Fatal("the local form asked the server")
	}
	// esc goes back to Connect, focus where it was, nothing written
	m = tabs(m, "esc")
	if m.connNew || m.connect.Focus() != 4 || !strings.Contains(view(m), "CONTEXTS") || len(fn.log) != 0 {
		t.Fatalf("esc: connNew %v focus %d log %v\n%s", m.connNew, m.connect.Focus(), fn.log, view(m))
	}
	// make it: a name, a display name; it opens at once
	m = tabs(m, "enter")
	m = backspaces(m, 5)
	m = typ(m, "diary")
	m = tabs(m, "tab")
	m = typ(m, "Sam")
	m, cmd := do(m, "enter")
	m = finishAll(m, cmd)
	if len(fn.locals) != 1 || fn.locals[0] != [3]string{"diary", "Sam", ""} || len(r.switched) != 1 || r.switched[0] != "diary" || len(r.signIn) != 0 {
		t.Fatalf("locals %v switched %v", fn.locals, r.switched)
	}
	if len(f.bases) != 0 {
		t.Fatal("a local context asked for a sign-in")
	}
}

func TestConnectNewLocalErrorKeepsTheFormAndTakenNamesAreRefused(t *testing.T) {
	f, r, fn := newCfake(), &recCtx{}, &fakeNew{zone: "UTC"}
	m := newRichConnect(f, r, fn, srvURL, 80, 24, connectRows...)
	m = tabs(m, "tab", "tab", "tab", "down", "down", "enter")
	m = backspaces(m, 5)
	m = typ(m, "solo") // taken
	m = tabs(m, "enter")
	if !strings.Contains(view(m), `context "solo" already exists`) || len(fn.log) != 0 {
		t.Fatalf("taken:\n%s", view(m))
	}
	m = backspaces(m, 4)
	m = typ(m, "ok")
	fn.localErr = fmt.Errorf("could not write the file")
	m = finishAll(do2(m, "enter"))
	if !m.connNew || !strings.Contains(view(m), "could not write the file") || m.newctx.Value(0) != "ok" || len(r.switched) != 0 {
		t.Fatalf("error:\n%s", view(m))
	}
}

func do2(m Model, k string) (Model, tea.Cmd) { return do(m, k) }

// ---- the context name of a typed server --------------------------------------

func TestConnectNameFieldDefaultsFromTheTypedHost(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	taken := screens.ContextRow{Name: "pb-example-com", Kind: "local"}
	m := newRichConnect(f, r, &fakeNew{}, "", 80, 24, taken)
	m = typ(m, "https://pb.example.com")
	if m.connect.NameValue() != "pb-example-com-2" {
		t.Fatalf("uniqued default: %q", m.connect.NameValue())
	}
	m = newRichConnect(f, r, &fakeNew{}, "", 80, 24)
	if m = typ(m, "https://pb.example.com"); m.connect.NameValue() != "pb-example-com" {
		t.Fatalf("default: %q", m.connect.NameValue())
	}
	// a scheme-less address and a port still give a short valid name
	m = newRichConnect(f, r, &fakeNew{}, "", 80, 24)
	if m = typ(m, "localhost:8090"); m.connect.NameValue() != "localhost-8090" {
		t.Fatalf("port: %q", m.connect.NameValue())
	}
	m = newRichConnect(f, r, &fakeNew{}, "", 80, 24)
	m = typ(m, "https://"+strings.Repeat("a", 60)+".example.com")
	if n := m.connect.NameValue(); len(n) != 28 || strings.HasSuffix(n, "-") {
		t.Fatalf("long host: %q", n)
	}
	// the server the field started with makes no name (signing back in)
	m = newRichConnect(f, r, &fakeNew{}, srvURL, 80, 24, connectRows...)
	if m.connect.NameValue() != "" {
		t.Fatalf("the prefilled server has a name: %q", m.connect.NameValue())
	}
	m = backspaces(m, 4)
	if m.connect.NameValue() != "vandag-example" {
		t.Fatalf("another server should get a name, got %q", m.connect.NameValue())
	}
	m = typ(m, ".com")
	if m.connect.NameValue() != "" {
		t.Fatalf("back to the started-with server: %q", m.connect.NameValue())
	}
	// once edited by hand it stops following
	m = newRichConnect(f, r, &fakeNew{}, "", 80, 24)
	m = typ(m, "https://pb")
	m = tabs(m, "tab")
	m = backspaces(m, 5)
	m = typ(m, "mine")
	m = tabs(m, "shift+tab")
	m = typ(m, ".example.com")
	if m.connect.NameValue() != "mine" {
		t.Fatalf("an edited name followed the server: %q", m.connect.NameValue())
	}
	// typing into an untouched suggestion replaces it rather than adding to it
	m = newRichConnect(f, r, &fakeNew{}, "", 80, 24)
	m = typ(m, "https://pb.example.com")
	m = tabs(m, "tab")
	if m = typ(m, "home"); m.connect.NameValue() != "home" {
		t.Fatalf("typing should replace the suggestion: %q", m.connect.NameValue())
	}
}

// signIn types server and name and presses enter on the field.
func signIn(t *testing.T, f *cfake, r *recCtx, rows []screens.ContextRow, prefill, typed, name string) Model {
	t.Helper()
	p := newPump()
	m := newRichConnect(f, r, &fakeNew{}, prefill, 80, 24, rows...)
	if typed != "" {
		m = tabs(m, "ctrl+u")
		for i := 0; i < 60; i++ {
			m = tabs(m, "backspace")
		}
		m = typ(m, typed)
	}
	if name != "" {
		m = tabs(m, "tab")
		for i := 0; i < 40; i++ {
			m = tabs(m, "backspace")
		}
		m = typ(m, name)
	}
	return p.key(m, kEnter)
}

func TestConnectNameGoesToTheConnectorBeforeTheSignIn(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	m := signIn(t, f, r, nil, "", "https://pb.example.com", "")
	if len(r.targets) != 1 || r.targets[0] != "pb-example-com" || len(f.bases) != 1 || f.bases[0] != "https://pb.example.com" {
		t.Fatalf("targets %v bases %v\n%s", r.targets, f.bases, view(m))
	}
	// a typed name wins over the default
	f, r = newCfake(), &recCtx{}
	signIn(t, f, r, nil, "", "https://pb.example.com", "family")
	if len(r.targets) != 1 || r.targets[0] != "family" {
		t.Fatalf("targets %v", r.targets)
	}
	// an empty name tells the connector to go back to the run's own context
	f, r = newCfake(), &recCtx{}
	signIn(t, f, r, connectRows, srvURL, "", "")
	if len(r.targets) != 1 || r.targets[0] != "" || len(f.bases) != 1 {
		t.Fatalf("targets %q bases %v", r.targets, f.bases)
	}
	// the name of an existing server context is allowed on its own server...
	f, r = newCfake(), &recCtx{}
	signIn(t, f, r, connectRows, "https://other.example.com", srvURL, "home")
	if len(r.targets) != 1 || r.targets[0] != "home" || len(f.bases) != 1 {
		t.Fatalf("targets %v bases %v", r.targets, f.bases)
	}
	// ...and refused on another: a sign-in does not move it behind the person's back
	f, r = newCfake(), &recCtx{}
	m = signIn(t, f, r, connectRows, srvURL, "https://other.example.com", "home")
	if v := view(m); !strings.Contains(v, `context "home" points at `+srvURL+": choose another name") ||
		len(r.targets) != 0 || len(f.bases) != 0 || m.connect.Stage() != screens.StageURL {
		t.Fatalf("targets %v bases %v:\n%s", r.targets, f.bases, view(m))
	}
}

func TestConnectNameIsCheckedBeforeAnythingStarts(t *testing.T) {
	for name, tc := range map[string]struct {
		rows        []screens.ContextRow
		typed, want string
	}{
		"invalid":  {nil, "Bad Name", `invalid context name "Bad Name"`},
		"local":    {connectRows, "solo", `context "solo" is local`},
		"too long": {nil, strings.Repeat("a", 32) + "b", ""},
	} {
		t.Run(name, func(t *testing.T) {
			f, r := newCfake(), &recCtx{}
			m := signIn(t, f, r, tc.rows, "", "https://pb.example.com", tc.typed)
			if tc.want == "" { // the field's own limit made it valid
				return
			}
			if !strings.Contains(view(m), tc.want) || m.connect.Stage() != screens.StageURL || len(f.bases) != 0 || len(r.targets) != 0 {
				t.Fatalf("stage %v bases %v targets %v:\n%s", m.connect.Stage(), f.bases, r.targets, view(m))
			}
			if m.connect.Focus() != 0 {
				t.Errorf("focus %d: back on the server field", m.connect.Focus())
			}
		})
	}
	// a bad address is still the address's error, and no Target call is made
	f, r := newCfake(), &recCtx{}
	m := signIn(t, f, r, nil, "", "http://pb.example.com", "")
	if !strings.Contains(view(m), "plain http:// is only allowed for localhost") || len(r.targets) != 0 {
		t.Fatalf("address error:\n%s", view(m))
	}
}

func TestTheSessionCarriesTheContextItMadeToTheAccountScreen(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	f.finishFn = func(base string, cur Identity) (Session, error) {
		s := f.session("u1", nil, nil)
		s.Context = "pb-example-com"
		return s, nil
	}
	p := newPump()
	m := newRichConnect(f, r, &fakeNew{}, "", 80, 24)
	m = typ(m, "https://pb.example.com")
	m = p.key(m, kEnter)
	f.gate <- struct{}{}
	m = p.settle(m)
	if m.screen != ScreenToday {
		t.Fatalf("screen %v:\n%s", m.screen, view(m))
	}
	if got := m.cfg.Contexts.Name; got != "pb-example-com" {
		t.Fatalf("context name %q", got)
	}
	if v := view(go5(m, ",")); !strings.Contains(v, "pb-example-com  (server)") {
		t.Fatalf("account screen:\n%s", v)
	}
}

func TestConnectAutoStartAsksForTheCodeAtOnce(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	conn := f.conn(srvURL, "")
	conn.AutoStart = true
	cfg := Config{ConnectFirst: true, Connect: conn, Contexts: r.config("home", &fakeNew{}, connectRows...), Now: newClock(noon).now, Theme: style.Dark()}
	m := New(cfg)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	cmd := m.Init()
	if cmd == nil {
		t.Fatal("no Init command")
	}
	p := newPump()
	p.run(cmd) // the clock's tick is a timer: it answers too late for settle, as intended
	m = p.settle(m)
	if len(f.bases) != 1 || f.bases[0] != srvURL || m.connect.Stage() != screens.StageWaiting {
		t.Fatalf("bases %v stage %v:\n%s", f.bases, m.connect.Stage(), view(m))
	}
	// without AutoStart nothing starts by itself
	conn2 := newCfake()
	m2 := New(Config{ConnectFirst: true, Connect: conn2.conn(srvURL, ""), Theme: style.Dark()})
	p.run(m2.Init())
	m2 = p.settle(m2)
	if len(conn2.bases) != 0 {
		t.Fatal("started without being asked")
	}
}

func TestConnectIsThePlainScreenWhenSmallOrMidSession(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	for _, size := range [][2]int{{29, 24}, {80, 13}, {20, 6}} {
		m := newRichConnect(f, r, &fakeNew{}, srvURL, size[0], size[1], connectRows...)
		v := view(m)
		if strings.Contains(v, "CONTEXTS") || strings.Contains(v, "context name") {
			t.Errorf("%v: contexts mode on a small screen:\n%s", size, v)
		}
		if m.connect.RichActive() {
			t.Errorf("%v: RichActive", size)
		}
		// enter still starts the sign-in; with no name field the connector is told "no name"
		p := newPump()
		m = p.key(m, kEnter)
		if m.connect.Stage() != screens.StageWaiting || fmt.Sprint(r.targets) != "[]" && r.targets[len(r.targets)-1] != "" {
			t.Errorf("%v: stage %v targets %q", size, m.connect.Stage(), r.targets)
		}
	}
	// the sign-in pushed over a running session is the plain screen too
	cc := r.config("home", &fakeNew{}, connectRows...)
	cfg := Config{Me: "m1", Now: newClock(noon).now, Theme: style.Dark(), Connect: f.conn(srvURL, ""), Contexts: cc,
		Account: Identity{Server: srvURL, User: "u1"}}
	var cur tea.Model = New(cfg)
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	cur, _ = cur.Update(tasksLoadedMsg(fixture()))
	m := cur.(Model).signOut()
	if m.screen != ScreenConnect || strings.Contains(view(m), "CONTEXTS") {
		t.Fatalf("mid-session Connect:\n%s", view(m))
	}
}

func TestConnectContextsWithTheAdHocServerAndNoFile(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	// no contexts at all and an ad-hoc server in the field (--server)
	cc := r.config("", &fakeNew{})
	cfg := Config{ConnectFirst: true, Connect: f.conn(srvURL, ""), Contexts: cc, Now: newClock(noon).now, Theme: style.Dark()}
	cfg.Connect.Target = func(n string) { r.targets = append(r.targets, n) }
	next, _ := New(cfg).Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m := next.(Model)
	if v := view(m); !strings.Contains(v, "+ New local context") || m.connect.NameValue() != "" {
		t.Fatalf("ad hoc:\n%s", v)
	}
	p := newPump()
	m = p.key(m, kEnter)
	if len(r.targets) != 1 || r.targets[0] != "" || len(f.bases) != 1 {
		t.Fatalf("targets %v bases %v", r.targets, f.bases)
	}
	// the derived `default` is just a row
	m = newRichConnect(f, r, &fakeNew{}, srvURL, 80, 24, screens.ContextRow{Name: "default", Kind: "server", Server: srvURL})
	if !strings.Contains(view(m), "default  server  "+srvURL) {
		t.Fatalf("derived default:\n%s", view(m))
	}
}

// ---- layout -----------------------------------------------------------------------

func TestConnectContextsLayout(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	many := append([]screens.ContextRow(nil), connectRows...)
	for i := 0; i < 12; i++ {
		many = append(many, screens.ContextRow{Name: fmt.Sprintf("extra-%d", i), Kind: "server", Server: "https://a-very-long-server-name.example.com/with/a/long/path"})
	}
	for _, size := range [][2]int{{20, 6}, {29, 14}, {30, 14}, {30, 10}, {40, 12}, {43, 14}, {60, 24}, {80, 24}, {160, 50}, {80, 14}, {80, 15}, {80, 16}} {
		w, h := size[0], size[1]
		for name, rows := range map[string][]screens.ContextRow{"none": nil, "few": connectRows, "many": many} {
			m := newRichConnect(f, r, &fakeNew{}, srvURL, w, h, rows...)
			for step, ks := range [][]string{nil, {"tab"}, {"tab", "tab", "tab"}, {"down", "down", "down", "down", "down", "down", "down", "down", "down", "down", "down", "down", "down", "down", "down"}} {
				m = tabs(m, ks...)
				frameOK(t, fmt.Sprintf("%s %dx%d step %d", name, w, h, step), view(m), w, h)
			}
			// an error line and a notice, too
			m = typ(tabs(m, "up", "up", "up", "up", "up", "up", "up", "up", "up", "up", "up", "up", "up", "up", "up", "up"), "x")
			m, _ = do(m, "enter")
			frameOK(t, fmt.Sprintf("%s %dx%d error", name, w, h), view(m), w, h)
		}
	}
	// the focused row stays on screen when the list is longer than the box
	m := newRichConnect(f, r, &fakeNew{}, srvURL, 80, 16, many...)
	m = tabs(m, "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab")
	if v := view(m); !strings.Contains(v, "▸ extra-") {
		t.Fatalf("the focused row scrolled out of sight:\n%s", v)
	}
}

func TestConnectContextsGoldens(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	for _, w := range []int{60, 80} {
		m := newRichConnect(f, r, &fakeNew{}, srvURL, w, 24, connectRows...)
		golden(t, fmt.Sprintf("connect_contexts_%dx24.golden", w), view(m))
		golden(t, fmt.Sprintf("connect_contexts_list_%dx24.golden", w), view(tabs(m, "tab", "tab", "down")))
	}
}

func TestEscResetsTheNameAndASmallSubmitSaysNoName(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	p := newPump()
	m := newRichConnect(f, r, &fakeNew{}, "", 80, 24)
	m = typ(m, "https://pb.example.com")
	m = p.key(m, kEnter)
	if fmt.Sprint(r.targets) != "[pb-example-com]" || m.connect.Stage() != screens.StageWaiting {
		t.Fatalf("targets %q stage %v", r.targets, m.connect.Stage())
	}
	m = p.key(m, kEsc) // cancelled: nothing is named for the next attempt
	if got := fmt.Sprint(r.targets); got != "[pb-example-com ]" || m.connect.Stage() != screens.StageURL {
		t.Fatalf("after esc: targets %q", r.targets)
	}
	// the window shrinks: the name field is gone, and a submit must not reuse a hidden name
	next, _ := m.Update(tea.WindowSizeMsg{Width: 20, Height: 6})
	m = p.key(next.(Model), kEnter)
	if last := r.targets[len(r.targets)-1]; last != "" || len(r.targets) != 3 {
		t.Fatalf("a narrow submit: targets %q", r.targets)
	}
}

func TestEachAttemptTakesItsOwnSnapshot(t *testing.T) {
	f, r := newCfake(), &recCtx{}
	var begun int
	conn := f.conn("", "")
	conn.Target = func(n string) { r.targets = append(r.targets, n) }
	conn.Begin = func(ctx context.Context) context.Context { begun++; return ctx }
	cfg := Config{ConnectFirst: true, Connect: conn, Contexts: r.config("", &fakeNew{}), Now: newClock(noon).now, Theme: style.Dark()}
	next, _ := New(cfg).Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m := next.(Model)
	p := newPump()
	m = typ(m, "https://pb.example.com")
	m = p.key(m, kEnter)
	m = p.key(m, kEsc)
	m = p.key(m, kEnter)
	if begun != 2 {
		t.Fatalf("Begin ran %d times, once per attempt", begun)
	}
}

func TestANewSpaceNeedsATimeZoneWhenThereIsNoMachineZone(t *testing.T) {
	fn := &fakeNew{zone: ""}
	m := toForm(t, openNewModel(t, fn, &fakeContexts{}), 1, 0)
	m = typ(m, "Home")
	m = pressK(m, "tab", "tab")
	m = backspaces(m, 20)
	m = pressK(m, "enter")
	if !strings.Contains(view(m), "enter a time zone") || len(fn.log) != 0 || m.newctx.Focus() != 2 {
		t.Fatalf("focus %d log %v:\n%s", m.newctx.Focus(), fn.log, view(m))
	}
}

func TestASpaceMadeButNotSavedIsNotMadeAgainAfterEscAndAgain(t *testing.T) {
	fn := &fakeNew{zone: "UTC", opts: twoSpaces(), serverErr: errors.New("disk full")}
	fc := &fakeContexts{}
	m := toForm(t, openNewModel(t, fn, fc), 1, 0)
	m = typ(m, "Home")
	m = pressK(m, "enter")
	if len(fn.created) != 1 || !strings.Contains(view(m), "was created but its context was not saved") {
		t.Fatalf("setup:\n%s", view(m))
	}
	// leave the screen altogether, open it again, choose the same kind
	m = pressK(m, "esc", "esc", "esc")
	m = go5(m, "s", "j", "j", "j", "enter")
	m = toForm(t, m, 1, 0)
	if v := view(m); !strings.Contains(v, `space "Home" was already created: enter saves its context`) {
		t.Fatalf("not offered again:\n%s", v)
	}
	fn.serverErr = nil
	m, cmd := do(m, "enter")
	m = finishAll(m, cmd)
	if len(fn.created) != 1 || len(fn.servers) != 1 || fn.servers[0][2] != newSpace || len(fc.switched) != 1 {
		t.Fatalf("created %d servers %v switched %v", len(fn.created), fn.servers, fc.switched)
	}
	// another server is another intent: nothing carries over
	fn2 := &fakeNew{zone: "UTC", serverErr: errors.New("disk full")}
	m = toForm(t, openNewModel(t, fn2, &fakeContexts{}), 1, 0)
	m = typ(m, "Home")
	m = pressK(m, "enter", "esc", "esc", "esc")
	m.account.Server = "https://other.example.com"
	m = go5(m, "s", "j", "j", "j", "enter")
	m = toForm(t, m, 1, 0)
	if strings.Contains(view(m), "already created") {
		t.Fatalf("carried over to another server:\n%s", view(m))
	}
}
