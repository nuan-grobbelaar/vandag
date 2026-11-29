package ui

// Step 10: the Connect screen (§5.1) and sign-in after the token is lost
// mid-session. Everything runs against fakes: no network, no browser.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/writequeue"
)

const (
	secretToken  = "TOKEN-SECRET-9f8e7d6c"
	secretDevice = "DEVICE-SECRET-4b3a2910"
	codeText     = "WDJB-MJHT"
	linkURL      = "https://vandag.example.com/link"
	linkComplete = linkURL + "?code=" + codeText
	srvURL       = "https://vandag.example.com"
)

// cfake is a Connector with every call recorded and answers under the test's
// control. A poll waits for gate (or its context).
type cfake struct {
	mu         sync.Mutex
	startErr   error
	bases      []string
	opened     []string
	openOK     bool
	gate       chan struct{}
	pollErr    error
	pollCalls  atomic.Int32
	pollCtx    context.Context
	finishFn   func(base string, cur Identity) (Session, error)
	finishCur  []Identity
	remembered []string

	stops    atomic.Int32 // Stop calls of the sessions it built
	rtStarts atomic.Int32
	rtCh     chan pbapi.Event
}

func newCfake() *cfake {
	return &cfake{gate: make(chan struct{}), rtCh: make(chan pbapi.Event, 16)}
}

func (f *cfake) conn(prefill, notice string) *Connector {
	return &Connector{
		Server: prefill, Notice: notice,
		Normalize: func(raw string) (string, error) {
			raw = strings.TrimSpace(raw)
			u, err := url.Parse(raw)
			if err != nil || u.Host == "" || (u.Scheme != "https" && u.Hostname() != "localhost") {
				return "", errors.New("server address must use https:// (plain http:// is only allowed for localhost)")
			}
			return strings.TrimRight(raw, "/"), nil
		},
		Start: func(ctx context.Context, base string) (*pbapi.DeviceStart, error) {
			f.mu.Lock()
			f.bases = append(f.bases, base)
			err := f.startErr
			f.mu.Unlock()
			if err != nil {
				return nil, err
			}
			return &pbapi.DeviceStart{DeviceCode: secretDevice, UserCode: codeText, VerificationURI: linkURL,
				VerificationURIComplete: linkComplete, ExpiresIn: 600, Interval: 5}, nil
		},
		Poll: func(ctx context.Context, base string, s *pbapi.DeviceStart) (*pbapi.AuthResult, error) {
			f.pollCalls.Add(1)
			f.mu.Lock()
			f.pollCtx = ctx
			f.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-f.gate:
			}
			if f.pollErr != nil {
				return nil, f.pollErr
			}
			return &pbapi.AuthResult{Token: secretToken, Record: json.RawMessage(`{"id":"u1","email":"alex@example.com"}`)}, nil
		},
		Open: func(u string) (bool, error) {
			f.mu.Lock()
			f.opened = append(f.opened, u)
			f.mu.Unlock()
			return f.openOK, nil
		},
		Finish: func(ctx context.Context, base string, res *pbapi.AuthResult, cur Identity) (Session, error) {
			f.mu.Lock()
			f.finishCur = append(f.finishCur, cur)
			fn := f.finishFn
			f.mu.Unlock()
			if fn != nil {
				return fn(base, cur)
			}
			return f.session("u1", nil, nil), nil
		},
		Remember: func(base string) {
			f.mu.Lock()
			f.remembered = append(f.remembered, base)
			f.mu.Unlock()
		},
	}
}

// session builds a Session for user whose stream, when started, counts and
// hands out f.rtCh.
func (f *cfake) session(user string, q *writequeue.Queue, w Writer) Session {
	return Session{
		Identity: Identity{Server: srvURL, User: user}, Me: "m1",
		Load:     func(context.Context) (Data, error) { return fixture(), nil },
		Write:    w,
		Queue:    q,
		Realtime: func() <-chan pbapi.Event { f.rtStarts.Add(1); return f.rtCh },
		Stop:     func() { f.stops.Add(1) },
	}
}

// cpump runs commands like the runtime does, without ever waiting for a
// timer: a command runs in its own goroutine and its answer is read back by
// settle. (Timer commands, the spinner's and the countdown's, answer too
// late for settle's window, which is the point.)
type cpump struct{ out chan tea.Msg }

func newPump() *cpump { return &cpump{out: make(chan tea.Msg, 256)} }

func (p *cpump) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				p.run(c)
			}
			return
		}
		if msg != nil {
			p.out <- msg
		}
	}()
}

func (p *cpump) send(m Model, msg tea.Msg) Model {
	next, cmd := m.Update(msg)
	p.run(cmd)
	return next.(Model)
}

// settle feeds every answer that arrives until things go quiet.
func (p *cpump) settle(m Model) Model {
	for {
		select {
		case msg := <-p.out:
			m = p.send(m, msg)
		case <-time.After(40 * time.Millisecond):
			return m
		}
	}
}

func (p *cpump) key(m Model, k tea.KeyMsg) Model { return p.settle(p.send(m, k)) }

func (p *cpump) typeText(m Model, s string) Model {
	for _, r := range s {
		m = p.send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return m
}

var (
	kEnter = tea.KeyMsg{Type: tea.KeyEnter}
	kEsc   = tea.KeyMsg{Type: tea.KeyEsc}
)

// clock is a settable time source.
type clock struct{ ms atomic.Int64 }

func newClock(t time.Time) *clock { c := &clock{}; c.ms.Store(t.UnixMilli()); return c }
func (c *clock) now() time.Time   { return time.UnixMilli(c.ms.Load()).UTC() }
func (c *clock) add(d time.Duration) {
	c.ms.Add(d.Milliseconds())
}

// newConnectModel is the first-run start: Connect, no session.
func newConnectModel(f *cfake, clk *clock, prefill, notice string, w, h int) Model {
	m := New(Config{ConnectFirst: true, Connect: f.conn(prefill, notice), Now: clk.now, Theme: style.Dark()})
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return next.(Model)
}

// toCode drives Connect from the URL step to the code box.
func toCode(t *testing.T, f *cfake, p *cpump, m Model) Model {
	t.Helper()
	m = p.key(m, kEnter)
	if m.connect.Stage() != screens.StageWaiting {
		t.Fatalf("stage %v, want waiting:\n%s", m.connect.Stage(), view(m))
	}
	return m
}

// directCode is the code box reached by feeding the messages by hand (no
// goroutines, no timers): the spinner stays on its first frame, so the view
// is the same every run.
func directCode(f *cfake, clk *clock, server string, opened bool, w, h int) Model {
	m := newConnectModel(f, clk, server, "", w, h)
	next, _ := m.Update(kEnter)
	m = next.(Model)
	return feed(m, connectStartedMsg{gen: m.connGen, base: server, opened: opened, start: &pbapi.DeviceStart{
		DeviceCode: secretDevice, UserCode: codeText, VerificationURI: linkURL, VerificationURIComplete: linkComplete,
		ExpiresIn: 600, Interval: 5}})
}

func TestConnectStartsOnTheServerField(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	m := newConnectModel(f, clk, srvURL, "", 80, 24)
	v := view(m)
	for _, want := range []string{"VANDAG / SIGN IN", "SERVER", srvURL, "enter continue", "ctrl+c quit"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "esc") {
		t.Errorf("esc has no meaning on the first step:\n%s", v)
	}
	if m.screen != ScreenConnect || m.Init() == nil {
		t.Fatal("first run is on Connect and still ticks the clock")
	}
	// nothing is loaded and nothing asks the server before sign-in
	if m.loaded || m.err != nil {
		t.Fatal("Connect must not look like a failed load")
	}
	frameOK(t, "connect url", v, 80, 24)
	golden(t, "connect_url_80x24.golden", v)
}

func TestConnectNoticeAndEmptyFieldPlaceholder(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	m := newConnectModel(f, clk, "", "offline — cannot reach https://x; check the connection", 80, 24)
	v := view(m)
	if !strings.Contains(v, "https://vandag.example.com") || !strings.Contains(v, "offline — cannot reach") {
		t.Fatalf("placeholder or notice missing:\n%s", v)
	}
}

func TestConnectInvalidURLIsAnInlineError(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	p := newPump()
	m := newConnectModel(f, clk, "http://pb.example.com", "", 80, 24)
	m = p.key(m, kEnter)
	if m.connect.Stage() != screens.StageURL || !strings.Contains(view(m), "plain http:// is only allowed for localhost") {
		t.Fatalf("no inline error:\n%s", view(m))
	}
	if len(f.bases) != 0 {
		t.Fatal("an invalid URL must not reach the server")
	}
	// an empty field is not a URL either; typing clears the complaint
	m = newConnectModel(f, clk, "", "", 80, 24)
	m = p.key(m, kEnter)
	if m.connect.Stage() != screens.StageURL || len(f.bases) != 0 {
		t.Fatal("empty URL went on")
	}
	m = p.send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("h")})
	if strings.Contains(view(m), "server address must") {
		t.Fatal("the error should clear once the person types")
	}
}

func TestConnectQAndLettersAreTypedAndCtrlCQuits(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	m := newConnectModel(f, clk, "", "", 80, 24)
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	m = next.(Model)
	if cmd != nil && cmd() == tea.Quit() {
		t.Fatal("q must be typed into the field, not quit")
	}
	if m.connect.Value() != "q" {
		t.Fatalf("field = %q", m.connect.Value())
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil || cmd() != tea.Quit() {
		t.Fatal("ctrl+c must quit")
	}
}

func TestConnectEnterShowsTheCodeAndOpensTheBrowser(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	f.openOK = true
	p := newPump()
	m := newConnectModel(f, clk, srvURL+"/", "", 80, 24)
	m = toCode(t, f, p, m)
	v := view(m)
	for _, want := range []string{"SIGN IN", codeText, linkURL, "waiting for approval in your browser…", "expires in 10:00",
		"Opened in your browser", "esc cancel", "ctrl+c quit"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "enter") {
		t.Errorf("enter does nothing while waiting:\n%s", v)
	}
	if strings.Contains(v, secretDevice) {
		t.Fatal("the device code is on screen")
	}
	if len(f.bases) != 1 || f.bases[0] != srvURL {
		t.Fatalf("started against %v, want the normalized %s", f.bases, srvURL)
	}
	if len(f.opened) != 1 || f.opened[0] != linkComplete {
		t.Fatalf("opened %v, want %s", f.opened, linkComplete)
	}
	if len(f.remembered) != 1 || f.remembered[0] != srvURL {
		t.Fatalf("last server %v", f.remembered)
	}
	frameOK(t, "connect code", v, 80, 24)
}

func TestConnectShowsTheFullLinkWhenNoBrowserOpened(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	f.openOK = false // SSH session, or no display: browser.Open says so
	p := newPump()
	m := toCode(t, f, p, newConnectModel(f, clk, srvURL, "", 80, 24))
	v := view(m)
	defer func() { golden(t, "connect_code_80x24.golden", view(directCode(f, clk, srvURL, false, 80, 24))) }()
	if !strings.Contains(v, linkComplete) || !strings.Contains(v, linkURL) || strings.Contains(v, "Opened in your browser") {
		t.Fatalf("link not shown:\n%s", v)
	}
	if len(f.opened) != 1 || f.opened[0] != linkComplete {
		t.Fatalf("the opener should still be asked once: %v", f.opened)
	}
}

func TestConnectCodeBoxGoldenWhenOpened(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	golden(t, "connect_code_opened_80x24.golden", view(directCode(f, clk, srvURL, true, 80, 24)))
}

func TestConnectCountdown(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	p := newPump()
	m := toCode(t, f, p, newConnectModel(f, clk, srvURL, "", 80, 24))
	if !strings.Contains(view(m), "expires in 10:00") {
		t.Fatalf("start:\n%s", view(m))
	}
	clk.add(75 * time.Second)
	next, cmd := m.Update(connectTickMsg{gen: m.connGen})
	m = next.(Model)
	if cmd == nil || !strings.Contains(view(m), "expires in 8:45") {
		t.Fatalf("after 75 s (re-armed=%v):\n%s", cmd != nil, view(m))
	}
	clk.add(time.Hour)
	m = feed(m, connectTickMsg{gen: m.connGen})
	if !strings.Contains(view(m), "expires in 0:00") {
		t.Fatalf("past expiry:\n%s", view(m))
	}
	// a tick of an old attempt, or after the box is gone, is dropped
	if _, cmd := m.Update(connectTickMsg{gen: m.connGen - 1}); cmd != nil {
		t.Fatal("a stale tick re-armed")
	}
}

func TestConnectPollSuccessSavesAndOpensToday(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	var gotRes *pbapi.AuthResult
	f.finishFn = func(base string, cur Identity) (Session, error) {
		return f.session("u1", nil, &fakeWriter{}), nil
	}
	conn := f.conn(srvURL, "")
	fin := conn.Finish
	conn.Finish = func(ctx context.Context, base string, res *pbapi.AuthResult, cur Identity) (Session, error) {
		gotRes = res
		return fin(ctx, base, res, cur)
	}
	m := New(Config{ConnectFirst: true, Connect: conn, Now: clk.now, Theme: style.Dark()})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	p := newPump()
	m = toCode(t, f, p, m)
	if f.pollCalls.Load() != 1 {
		t.Fatalf("polls = %d", f.pollCalls.Load())
	}
	close(f.gate) // approved
	m = p.settle(m)
	if gotRes == nil || gotRes.Token != secretToken {
		t.Fatal("Finish did not get the token")
	}
	if m.screen != ScreenToday || !m.loaded || m.me != "m1" {
		t.Fatalf("screen %v loaded %v me %q\n%s", m.screen, m.loaded, m.me, view(m))
	}
	if v := view(m); !strings.Contains(v, "ALEX'S DAY") {
		t.Fatalf("not Today:\n%s", v)
	}
	if m.account != (Identity{Server: srvURL, User: "u1"}) {
		t.Fatalf("account %+v", m.account)
	}
	if len(f.finishCur) != 1 || f.finishCur[0] != (Identity{}) {
		t.Fatalf("first sign-in must say there is no current account: %+v", f.finishCur)
	}
	if f.rtStarts.Load() != 1 {
		t.Fatalf("the stream starts after the first load; starts = %d", f.rtStarts.Load())
	}
	if strings.Contains(view(m), secretToken) {
		t.Fatal("token on screen")
	}
}

func TestConnectFailuresGiveAMessageAndRetryWorks(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"denied", pbapi.ErrDenied, "Sign-in was denied in the browser."},
		{"expired", pbapi.ErrExpired, "The code expired before it was approved."},
		{"invalid_grant", pbapi.ErrInvalidGrant, "did not recognise the code"},
		{"network", errNet, "Could not reach vandag.example.com"},
		{"other", errors.New("boom"), "Sign-in failed: unexpected error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, clk := newCfake(), newClock(noon)
			f.pollErr = tc.err
			close(f.gate)
			p := newPump()
			m := newConnectModel(f, clk, srvURL, "", 80, 24)
			m = p.key(m, kEnter)
			v := view(m)
			if m.connect.Stage() != screens.StageFailed || !strings.Contains(v, tc.want) || !strings.Contains(v, "SIGN-IN FAILED") {
				t.Fatalf("stage %v:\n%s", m.connect.Stage(), v)
			}
			if !strings.Contains(v, "enter new code") || !strings.Contains(v, "esc back") {
				t.Fatalf("retry hint missing:\n%s", v)
			}
			if strings.Contains(v, secretDevice) {
				t.Fatal("device code leaked into the message")
			}
			// enter starts a new code, against the same server
			f.pollErr = nil
			m = p.key(m, kEnter)
			if len(f.bases) != 2 || f.bases[1] != srvURL || f.pollCalls.Load() != 2 {
				t.Fatalf("retry: bases %v polls %d", f.bases, f.pollCalls.Load())
			}
			if m.screen != ScreenToday {
				t.Fatalf("a retry that works must sign in:\n%s", view(m))
			}
		})
	}
}

func TestConnectStartFailureIsAMessageWithRetry(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	f.startErr = errNet
	p := newPump()
	m := p.key(newConnectModel(f, clk, srvURL, "", 80, 24), kEnter)
	if m.connect.Stage() != screens.StageFailed || !strings.Contains(view(m), "Could not reach vandag.example.com") {
		t.Fatalf("\n%s", view(m))
	}
	if f.pollCalls.Load() != 0 || len(f.remembered) != 0 {
		t.Fatal("no poll and no remembered server when the server never answered")
	}
	f.startErr = nil
	m = p.key(m, kEnter)
	if m.connect.Stage() != screens.StageWaiting {
		t.Fatalf("retry did not show a code:\n%s", view(m))
	}
	// esc on a failure goes back to the field
	f.startErr = errors.New("x")
	m = p.key(p.key(m, kEsc), kEnter)
	m = p.key(m, kEsc)
	if m.connect.Stage() != screens.StageURL || m.connect.Value() != srvURL {
		t.Fatalf("esc did not return to the field: %v %q", m.connect.Stage(), m.connect.Value())
	}
}

func TestConnectEscCancelsPollingAndNothingPollsAgain(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	p := newPump()
	m := toCode(t, f, p, newConnectModel(f, clk, srvURL, "", 80, 24))
	f.mu.Lock()
	ctx := f.pollCtx
	f.mu.Unlock()
	m = p.key(m, kEsc)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("the poll's context was not cancelled")
	}
	if m.connect.Stage() != screens.StageURL || strings.Contains(view(m), codeText) {
		t.Fatalf("esc should return to the field:\n%s", view(m))
	}
	// the cancelled poll answers late: ignored. Even an approval is ignored.
	close(f.gate)
	m = p.settle(p.send(m, connectPolledMsg{gen: m.connGen - 1, base: srvURL, res: &pbapi.AuthResult{Token: secretToken}}))
	if m.screen != ScreenConnect || m.connect.Stage() != screens.StageURL {
		t.Fatalf("a cancelled attempt must not sign in:\n%s", view(m))
	}
	time.Sleep(30 * time.Millisecond)
	if n := f.pollCalls.Load(); n != 1 {
		t.Fatalf("polls = %d, want 1", n)
	}
	if len(f.finishCur) != 0 {
		t.Fatal("Finish ran for a cancelled attempt")
	}
	// ctrl+c cancels too
	f2 := newCfake()
	m = toCode(t, f2, newPump(), newConnectModel(f2, clk, srvURL, "", 80, 24))
	m, _ = func() (Model, tea.Cmd) { n, c := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); return n.(Model), c }()
	if m.connCancel != nil {
		t.Fatal("ctrl+c left the attempt running")
	}
}

func TestConnectNoLinkedMemberShowsTheErrorAndStays(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	f.finishFn = func(string, Identity) (Session, error) { return Session{}, &NoMemberError{Email: "pat@example.com"} }
	close(f.gate)
	p := newPump()
	m := p.key(newConnectModel(f, clk, srvURL, "", 80, 24), kEnter)
	v := view(m)
	if m.screen != ScreenConnect || m.connect.Stage() != screens.StageFailed ||
		!strings.Contains(v, "pat@example.com") || !strings.Contains(v, "not linked to a household member") {
		t.Fatalf("\n%s", v)
	}
	if m.loaded || f.rtStarts.Load() != 0 {
		t.Fatal("nothing may start for an unlinked login")
	}
}

func TestConnectFinishErrorsNeverContainTheToken(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	f.finishFn = func(string, Identity) (Session, error) {
		return Session{}, &UserError{Msg: "could not load household members", Err: errors.New("HTTP 500 " + secretToken)}
	}
	close(f.gate)
	m := newPump().key(newConnectModel(f, clk, srvURL, "", 80, 24), kEnter)
	if v := view(m); !strings.Contains(v, "Sign-in failed: could not load household members") || strings.Contains(v, secretToken) {
		t.Fatalf("\n%s", v)
	}
	// an error nobody wrote a message for: its class, never its text
	f2 := newCfake()
	f2.finishFn = func(string, Identity) (Session, error) {
		return Session{}, errors.New("boom " + secretToken + secretDevice)
	}
	close(f2.gate)
	m = newPump().key(newConnectModel(f2, clk, srvURL, "", 80, 24), kEnter)
	if v := view(m); !strings.Contains(v, "unexpected error") || strings.Contains(v, secretToken) || strings.Contains(v, secretDevice) || strings.Contains(v, "boom") {
		t.Fatalf("\n%s", v)
	}
}

// ---- layout ------------------------------------------------------------------

func connectViews(t *testing.T, w, h int) map[string]string {
	t.Helper()
	f, clk := newCfake(), newClock(noon)
	out := map[string]string{}
	long := "https://a-very-long-server-name.family-planner.example.com:8443/some/prefix"
	m := newConnectModel(f, clk, long, "signed out — sign in again; 12 queued changes are kept", w, h)
	out["url"] = m.View()
	out["urlerr"] = feed(newConnectModel(f, clk, "http://nope.example.com", "", w, h), kEnter).View()
	for _, opened := range []bool{true, false} {
		out[fmt.Sprintf("code-%v", opened)] = directCode(f, clk, long, opened, w, h).View()
	}
	c := directCode(f, clk, long, false, w, h)
	out["failed"] = feed(c, connectPolledMsg{gen: c.connGen, base: long,
		err: errors.New("a very long failure message that has to wrap over several lines of this narrow box to be seen")}).View()
	out["finishing"] = feed(c, connectPolledMsg{gen: c.connGen, base: long, res: &pbapi.AuthResult{Token: secretToken}}).View()
	return out
}

func TestConnectLayoutSweep(t *testing.T) {
	sizes := [][2]int{{20, 6}, {20, 7}, {21, 6}, {24, 8}, {30, 9}, {40, 12}, {60, 16}, {80, 24}, {120, 40}, {200, 50}}
	if !testing.Short() {
		for w := 20; w <= 100; w += 7 {
			for h := 6; h <= 30; h += 4 {
				sizes = append(sizes, [2]int{w, h})
			}
		}
	}
	for _, sz := range sizes {
		w, h := sz[0], sz[1]
		for name, v := range connectViews(t, w, h) {
			frameOK(t, fmt.Sprintf("%s %dx%d", name, w, h), plain(v), w, h)
			if strings.Contains(v, secretDevice) || strings.Contains(v, secretToken) {
				t.Fatalf("%s %dx%d: a secret is on screen", name, w, h)
			}
			if strings.HasPrefix(name, "code") && !strings.Contains(plain(v), codeText) {
				t.Errorf("%s %dx%d: the code must always be visible:\n%s", name, w, h, plain(v))
			}
			if name == "code-false" { // no browser opened: the whole link wherever the height allows
				rows := h - 2
				if rows >= 7 {
					rows--
				}
				tw := w - 4
				if inner := rows - 2; inner >= 1+(len(linkComplete)+tw-1)/tw {
					sq := plain(v)
					for _, r := range []string{"│", " ", "\n"} {
						sq = strings.ReplaceAll(sq, r, "")
					}
					if !strings.Contains(sq, linkComplete) {
						t.Errorf("%dx%d: the link is cut:\n%s", w, h, plain(v))
					}
				}
			}
			if name == "url" && !strings.Contains(plain(v), "SERVER") {
				t.Errorf("url %dx%d: no field box:\n%s", w, h, plain(v))
			}
		}
	}
}

// ---- mid-session expiry --------------------------------------------------------

// expiry is a signed-in model with one queued change and a live stream.
type expiry struct {
	f  *cfake
	o  *off8
	q  *writequeue.Queue
	qp string
	m  Model
	p  *cpump
}

func newExpiry(t *testing.T) *expiry {
	t.Helper()
	f := newCfake()
	qp := filepath.Join(t.TempDir(), "u1-queue.json")
	q, err := writequeue.Open(qp)
	if err != nil {
		t.Fatal(err)
	}
	d := fixture()
	o := &off8{fw: &fakeWriter{tasks: append([]domain.Task(nil), d.Tasks...)}, queue: q}
	cfg := o.config()
	cfg.TickEvery = time.Hour // the model's own clock must not keep settle busy
	cfg.Connect = f.conn(srvURL, "")
	cfg.Account = Identity{Server: srvURL, User: "u1"}
	cfg.Stop = func() { f.stops.Add(1) }
	cfg.Realtime = func() <-chan pbapi.Event { f.rtStarts.Add(1); return f.rtCh }
	e := &expiry{f: f, o: o, q: q, qp: qp, p: newPump()}
	var cur tea.Model = New(cfg)
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	next, cmd := cur.Update(tasksLoadedMsg(d))
	e.m = next.(Model)
	e.p.run(cmd)
	e.m = e.p.settle(e.m) // the stream is up
	if f.rtStarts.Load() != 1 || e.m.rtCh == nil {
		t.Fatalf("stream starts %d", f.rtStarts.Load())
	}
	// one change made offline
	o.fw.err = errNet
	e.m = keys(e.m, "space")
	if q.Len() != 1 {
		t.Fatalf("queue %d", q.Len())
	}
	o.fw.err = nil
	return e
}

func (e *expiry) expireByDrain(t *testing.T) {
	t.Helper()
	e.o.fw.err = &pbapi.APIError{Status: 401}
	next, cmd := e.m.Update(tickMsg(time.Now()))
	e.m = next.(Model)
	e.p.run(cmd)
	e.m = e.p.settle(e.m)
}

func TestDrain401GoesToConnectWithTheQueuedCount(t *testing.T) {
	e := newExpiry(t)
	e.expireByDrain(t)
	m := e.m
	v := view(m)
	if m.screen != ScreenConnect {
		t.Fatalf("screen %v:\n%s", m.screen, v)
	}
	for _, want := range []string{"SIGN IN", srvURL, "signed out — sign in again; 1 queued change is kept"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	if e.q.Len() != 1 || !m.syncBlocked {
		t.Fatalf("the change must stay queued (len %d) and sync stay blocked", e.q.Len())
	}
	if strings.Contains(v, "run vandag-tui login") {
		t.Fatal("the stand-in hint should be gone")
	}
	// ticks while signed out neither drain nor refresh nor load
	calls := e.o.fw.n()
	loads := e.o.loads.Load()
	next, cmd := m.Update(tickMsg(time.Now()))
	e.p.run(cmd)
	e.p.settle(next.(Model))
	if e.o.fw.n() != calls || e.o.loads.Load() != loads {
		t.Fatal("work went on while signed out")
	}
	// two changes: plural
	e2 := newExpiry(t)
	e2.o.fw.err = errNet
	e2.m = keys(e2.m, "j", "space")
	e2.expireByDrain(t)
	if !strings.Contains(view(e2.m), "2 queued changes are kept") {
		t.Fatalf("\n%s", view(e2.m))
	}
}

func TestRefresh401AndRealtimeAuthErrorGoToConnect(t *testing.T) {
	e := newExpiry(t)
	m := feed(e.m, tokenRefreshedMsg{err: pbapi.ErrUnauthorized})
	if m.screen != ScreenConnect || !strings.Contains(view(m), "signed out — sign in again; 1 queued change is kept") {
		t.Fatalf("refresh 401:\n%s", view(m))
	}
	// a refresh that failed for another reason is not a sign-out
	if feed(e.m, tokenRefreshedMsg{err: errNet}).screen == ScreenConnect {
		t.Fatal("a network failure is not a sign-out")
	}
	// the stream's auth error (it already tried its own refresh)
	e.f.rtCh <- pbapi.Event{Kind: pbapi.EventAuthError, Err: &pbapi.APIError{Status: 401}}
	m = e.p.settle(e.m)
	if m.screen != ScreenConnect || !strings.Contains(view(m), "signed out") || m.rtCh != nil {
		t.Fatalf("realtime auth error:\n%s", view(m))
	}
	// a second cause while already on Connect changes nothing
	m2 := feed(m, tokenRefreshedMsg{err: pbapi.ErrUnauthorized})
	if len(m2.history) != len(m.history) {
		t.Fatal("Connect was pushed twice")
	}
	// no Connector: the old status-line hint remains
	o, plainM := newOff8(t, nil)
	_ = o
	plainM = feed(plainM, tokenRefreshedMsg{err: pbapi.ErrUnauthorized})
	if plainM.screen == ScreenConnect || !strings.Contains(statusLine(plainM), "sign-in expired") {
		t.Fatal("without a Connector the hint stays")
	}
}

func TestSameUserSignsBackInAndTheQueueDrainsAndTheStreamRestarts(t *testing.T) {
	e := newExpiry(t)
	// the stream died of its auth error, then the drain found the token dead
	e.f.rtCh <- pbapi.Event{Kind: pbapi.EventAuthError, Err: &pbapi.APIError{Status: 401}}
	m := e.p.settle(e.m)
	if m.screen != ScreenConnect || m.rtCh != nil {
		t.Fatalf("setup: %v", m.screen)
	}
	e.m = m
	e.f.finishFn = func(base string, cur Identity) (Session, error) {
		if cur != (Identity{Server: srvURL, User: "u1"}) {
			t.Errorf("Finish told the current account is %+v", cur)
		}
		return e.f.session("u1", nil, e.o.fw), nil // same account: no stores of its own
	}
	e.o.fw.err = nil
	calls := e.o.fw.n()
	close(e.f.gate)
	m = e.p.key(e.m, kEnter) // the field is prefilled with the server
	if m.screen != ScreenToday || m.syncBlocked || m.rtAuth {
		t.Fatalf("screen %v blocked %v\n%s", m.screen, m.syncBlocked, view(m))
	}
	if e.q.Len() != 0 || e.o.fw.n() != calls+1 {
		t.Fatalf("the queue should have drained: len %d, calls %d -> %d", e.q.Len(), calls, e.o.fw.n())
	}
	if e.f.rtStarts.Load() != 2 || m.rtCh == nil {
		t.Fatalf("the stream should restart: starts %d", e.f.rtStarts.Load())
	}
	if e.f.stops.Load() != 1 { // the dead stream's stop; the new session's is kept
		t.Fatalf("stops = %d", e.f.stops.Load())
	}
	if m.queue != e.q {
		t.Fatal("the same account keeps its own queue")
	}
	if strings.Contains(statusLine(m), "sign-in") {
		t.Fatalf("stale hint: %q", statusLine(m))
	}
}

func TestSameUserWithALiveStreamKeepsIt(t *testing.T) {
	e := newExpiry(t)
	e.expireByDrain(t) // only the drain found out; the stream is still up
	if e.m.screen != ScreenConnect || e.m.rtCh == nil {
		t.Fatal("setup")
	}
	e.f.finishFn = func(string, Identity) (Session, error) { return e.f.session("u1", nil, e.o.fw), nil }
	e.o.fw.err = nil
	close(e.f.gate)
	m := e.p.key(e.m, kEnter)
	if m.screen != ScreenToday || e.f.rtStarts.Load() != 1 {
		t.Fatalf("a running stream must not be restarted: starts %d", e.f.rtStarts.Load())
	}
	if e.f.stops.Load() != 1 { // the unused new session was stopped; the running one is not
		t.Fatalf("stops = %d", e.f.stops.Load())
	}
}

func TestUnsavedQuickAddAndEditSurviveASignOutAndBackIn(t *testing.T) {
	e := newExpiry(t)
	m := keys(e.m, "a")
	m = e.p.send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Buy milk")})
	if !m.quickAddOpen {
		t.Fatal("setup: panel not open")
	}
	m = feed(m, tokenRefreshedMsg{err: pbapi.ErrUnauthorized})
	if m.screen != ScreenConnect || !strings.Contains(view(m), "SIGN IN") || strings.Contains(view(m), "Buy milk") {
		t.Fatalf("Connect must own the screen:\n%s", view(m))
	}
	// keys go to Connect, not to the panel hidden under it
	m = e.p.send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("zz")})
	e.f.finishFn = func(string, Identity) (Session, error) { return e.f.session("u1", nil, e.o.fw), nil }
	close(e.f.gate)
	m = e.p.key(m, kEnter)
	if m.screen != ScreenToday || !m.quickAddOpen || !strings.Contains(view(m), "Buy milk") {
		t.Fatalf("the unsaved quick-add text should still be there:\n%s", view(m))
	}
}

func TestDifferentUserGetsTheirOwnStoresAndTheOldQueueIsNotReplayed(t *testing.T) {
	e := newExpiry(t)
	e.expireByDrain(t)
	if e.m.screen != ScreenConnect {
		t.Fatal("setup")
	}
	oldBytes, err := os.ReadFile(e.qp)
	if err != nil || e.q.Len() != 1 {
		t.Fatalf("old queue file: %v len %d", err, e.q.Len())
	}
	q2path := filepath.Join(filepath.Dir(e.qp), "u2-queue.json")
	q2, err := writequeue.Open(q2path)
	if err != nil {
		t.Fatal(err)
	}
	fw2 := &fakeWriter{tasks: fixture().Tasks}
	e.f.finishFn = func(base string, cur Identity) (Session, error) {
		return e.f.session("u2", q2, fw2), nil
	}
	e.o.fw.err = nil // the old user's writer would now accept the replay: it must not get one
	callsBefore := e.o.fw.n()
	close(e.f.gate)
	m := e.p.key(e.m, kEnter)
	if m.screen != ScreenToday || !m.loaded {
		t.Fatalf("screen %v loaded %v\n%s", m.screen, m.loaded, view(m))
	}
	if m.queue != q2 || m.account != (Identity{Server: srvURL, User: "u2"}) {
		t.Fatalf("not on the new user's stores: %+v", m.account)
	}
	if e.o.fw.n() != callsBefore || fw2.n() != 0 {
		t.Fatalf("the old queue was replayed: old calls %d -> %d, new %d", callsBefore, e.o.fw.n(), fw2.n())
	}
	if now, err := os.ReadFile(e.qp); err != nil || string(now) != string(oldBytes) {
		t.Fatalf("the old queue file must stay as it was: %v", err)
	}
	if got := statusLine(m); !strings.Contains(got, "different user") || !strings.Contains(got, "kept on disk") {
		t.Fatalf("one line saying so, got %q", got)
	}
	if e.f.stops.Load() != 1 {
		t.Fatalf("the old stream must be stopped: %d", e.f.stops.Load())
	}
	if e.f.rtStarts.Load() != 2 {
		t.Fatalf("the new account gets its own stream: %d", e.f.rtStarts.Load())
	}
	if strings.Contains(view(m), "SYNC") {
		t.Fatal("the old user's pending change shows on the new user's screen")
	}
}

func TestDifferentServerIsADifferentAccountToo(t *testing.T) {
	e := newExpiry(t)
	e.expireByDrain(t)
	q2 := writequeue.NewMemory()
	e.f.finishFn = func(string, Identity) (Session, error) {
		s := e.f.session("u1", q2, &fakeWriter{})
		s.Server = "https://other.example.com"
		return s, nil
	}
	close(e.f.gate)
	m := e.p.key(e.m, kEnter)
	if m.queue != q2 || m.screen != ScreenToday {
		t.Fatal("another server is another account")
	}
}

func TestAnOldAccountsLoadAnswerIsIgnoredAfterASwitch(t *testing.T) {
	e := newExpiry(t)
	_, _ = e.m.loadCmd(), e.m.loadCmd() // two loads asked for by the old account (generations 1 and 2)
	e.expireByDrain(t)
	e.f.finishFn = func(string, Identity) (Session, error) {
		return e.f.session("u2", writequeue.NewMemory(), &fakeWriter{}), nil
	}
	close(e.f.gate)
	m := e.p.key(e.m, kEnter)
	stale := Data(tasksLoadedMsg{Tasks: []domain.Task{{ID: "old-user-task", Title: "Secret of the old account", Status: domain.StatusOpen}},
		Members: fixture().Members, Household: fixture().Household, Gen: 2})
	m = feed(m, tasksLoadedMsg(stale))
	if hasTask(m.tasks, "old-user-task") {
		t.Fatal("a load the old account asked for was applied")
	}
}

// ---- secrets ----------------------------------------------------------------

// Every View of a whole sign-in, from first run to Today and through a
// failure, is searched for the token and the device code, and so is every
// error the flow shows.
func TestNoTokenOrDeviceCodeInAnyViewOrError(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	f.openOK = true
	var views []string
	snap := func(m Model) { views = append(views, m.View(), m.connect.View()) }
	p := newPump()
	m := newConnectModel(f, clk, srvURL, "", 80, 24)
	snap(m)
	m = p.key(m, kEnter)
	snap(m)
	for _, sz := range [][2]int{{20, 6}, {40, 10}, {120, 40}} {
		snap(feed(m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]}))
	}
	m = feed(m, connectTickMsg{gen: m.connGen})
	snap(m)
	// every other stage, with secret-carrying errors where an error shows
	for _, sz := range [][2]int{{80, 24}, {20, 6}} {
		base := feed(newConnectModel(f, clk, srvURL, "", sz[0], sz[1]), kEnter) // starting
		snap(base)
		snap(feed(base, connectStartedMsg{gen: base.connGen, base: srvURL, err: errors.New("x " + secretToken + secretDevice)}))
		code := feed(base, connectStartedMsg{gen: base.connGen, base: srvURL, start: &pbapi.DeviceStart{DeviceCode: secretDevice, UserCode: codeText,
			VerificationURI: linkURL, VerificationURIComplete: linkComplete, ExpiresIn: 600}})
		snap(code)
		snap(feed(code, connectPolledMsg{gen: code.connGen, base: srvURL, res: &pbapi.AuthResult{Token: secretToken}})) // finishing
		snap(feed(code, connectPolledMsg{gen: code.connGen, base: srvURL, err: errors.New("poll " + secretToken + secretDevice)}))
		snap(feed(code, connectDoneMsg{gen: code.connGen, err: errors.New("finish " + secretToken)}))
		snap(feed(code, connectDoneMsg{gen: code.connGen, err: &NoMemberError{Email: "a@b.c"}}))
	}
	// a failure that carries the device code in its (hostile) text still must
	// not be shown beyond what connectErrText builds from known errors
	for _, err := range []error{pbapi.ErrDenied, pbapi.ErrExpired, pbapi.ErrInvalidGrant, pbapi.ErrUnauthorized,
		&NoMemberError{Email: "a@b.c"}, &url.Error{Op: "Post", URL: srvURL + "/api/vandag/device/token", Err: errors.New("refused")}} {
		if s := connectErrText(err, "vandag.example.com"); strings.Contains(s, secretToken) || strings.Contains(s, secretDevice) {
			t.Errorf("%v -> %q", err, s)
		}
	}
	close(f.gate)
	m = p.settle(m)
	snap(m)
	if m.screen != ScreenToday {
		t.Fatalf("setup:\n%s", view(m))
	}
	snap(m)
	for i, v := range views {
		if strings.Contains(v, secretToken) || strings.Contains(v, secretDevice) {
			t.Fatalf("view %d contains a secret:\n%s", i, plain(v))
		}
	}
	// and a model printed with %v/%+v (a debug log) does not carry them either
	if s := fmt.Sprintf("%+v", m.connect); strings.Contains(s, secretToken) || strings.Contains(s, secretDevice) {
		t.Fatal("the Connect screen's state holds a secret")
	}
}

func TestConnectTypedURLIsUsed(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	p := newPump()
	m := newConnectModel(f, clk, "", "", 80, 24)
	m = p.typeText(m, " https://typed.example.com/ ")
	m = p.key(m, kEnter)
	if len(f.bases) != 1 || f.bases[0] != "https://typed.example.com" || m.connect.Stage() != screens.StageWaiting {
		t.Fatalf("bases %v stage %v", f.bases, m.connect.Stage())
	}
}

// ---- review fixes ----------------------------------------------------------------

func TestHostileDeviceStringsAreSanitisedBeforeTheyReachTheScreen(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	m := newConnectModel(f, clk, srvURL, "", 80, 24)
	next, _ := m.Update(kEnter)
	m = next.(Model)
	m = feed(m, connectStartedMsg{gen: m.connGen, base: srvURL, start: &pbapi.DeviceStart{DeviceCode: secretDevice,
		UserCode: "AB\x1b]52;c;x\x07CD", VerificationURI: "https://h/\x1b[2Jlink", VerificationURIComplete: "https://h/l?c=\x1b]0;t\x07", ExpiresIn: 60}})
	if v := plain(m.View()); strings.Contains(v, "\x1b") || strings.Contains(v, "\x07") {
		t.Fatalf("an escape reached the view: %q", v)
	}
}

func TestOldAccountsFailedLoadIsIgnoredAfterASwitch(t *testing.T) {
	e := newExpiry(t)
	_, _ = e.m.loadCmd(), e.m.loadCmd()
	e.expireByDrain(t)
	e.f.finishFn = func(string, Identity) (Session, error) {
		return e.f.session("u2", writequeue.NewMemory(), &fakeWriter{}), nil
	}
	close(e.f.gate)
	m := e.p.key(e.m, kEnter)
	m = feed(m, apiErrorMsg{err: errors.New("old account's load failed"), gen: 2})
	if m.err != nil {
		t.Fatalf("the new account shows the old one's error: %v", m.err)
	}
}

// gatedWriter holds each UpdateTask until released and records the token the
// shared client holds at the moment of the call.
type gatedWriter struct {
	*fakeWriter
	gate    chan struct{}
	token   *atomic.Value
	started chan struct{}
	tokens  []string
}

func (g *gatedWriter) UpdateTask(ctx context.Context, id string, patch map[string]any) (domain.Task, error) {
	g.mu.Lock()
	g.tokens = append(g.tokens, g.token.Load().(string))
	g.mu.Unlock()
	select {
	case g.started <- struct{}{}:
	default:
	}
	<-g.gate
	return g.fakeWriter.UpdateTask(ctx, id, patch)
}

func TestDrainInFlightSendsNoMoreOldEntriesAfterADifferentUserSignsIn(t *testing.T) {
	f := newCfake()
	qp := filepath.Join(t.TempDir(), "u1.json")
	q, err := writequeue.Open(qp)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"t0", "t1", "a1"} {
		if _, err := q.Enqueue(writequeue.Entry{Action: writequeue.Update, RecordID: id, Data: map[string]any{"status": "done"}}); err != nil {
			t.Fatal(err)
		}
	}
	token := &atomic.Value{}
	token.Store("OLD")
	gw := &gatedWriter{fakeWriter: &fakeWriter{tasks: fixture().Tasks}, gate: make(chan struct{}), token: token, started: make(chan struct{}, 1)}
	cfg := Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(), Load: func(context.Context) (Data, error) { return fixture(), nil },
		Write: gw, Queue: q, Connect: f.conn(srvURL, ""), Account: Identity{Server: srvURL, User: "u1"}, TickEvery: time.Hour}
	var cur tea.Model = New(cfg)
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	cur, _ = cur.Update(cachedLoadMsg(fixture())) // loaded, no drain yet
	m := cur.(Model)
	next, cmd := m.Update(tickMsg(time.Now())) // starts the drain
	m = next.(Model)
	if !m.draining || cmd == nil {
		t.Fatal("setup: no drain")
	}
	p := newPump()
	p.run(cmd)
	<-gw.started                                               // entry 1 is out, with the old token
	m = feed(m, tokenRefreshedMsg{err: pbapi.ErrUnauthorized}) // signed out: the drain is told to stop
	if m.screen != ScreenConnect {
		t.Fatal("setup: not signed out")
	}
	token.Store("NEW") // the new account's token goes on the shared client
	q2 := writequeue.NewMemory()
	fw2 := &fakeWriter{tasks: fixture().Tasks}
	m = feed(m, connectDoneMsg{gen: m.connGen, sess: f.session("u2", q2, fw2)})
	if m.queue != q2 || m.screen != ScreenToday {
		t.Fatal("setup: not switched")
	}
	close(gw.gate) // entry 1 finishes
	m = p.settle(m)
	gw.mu.Lock()
	tokens := append([]string(nil), gw.tokens...)
	gw.mu.Unlock()
	if len(tokens) != 1 || tokens[0] != "OLD" {
		t.Fatalf("old writer calls with tokens %v: want exactly one, with the old token", tokens)
	}
	if fw2.n() != 0 {
		t.Fatal("the new account's writer was used for the old queue")
	}
	if m.queue != q2 || m.draining {
		t.Fatal("the old drain's answer disturbed the new account")
	}
	if q.Len() != 2 {
		t.Fatalf("old queue: %d entries left, want the 2 that were never sent", q.Len())
	}
}

func TestStaleRealtimeStartDoesNotReplaceTheNewChannel(t *testing.T) {
	old := make(chan pbapi.Event)
	m := New(Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(),
		Realtime: func() <-chan pbapi.Event { return old }})
	m.rtEpoch.Add(3)
	next, cmd := m.Update(tasksLoadedMsg(fixture()))
	m = next.(Model)
	if m.rtMine != 3 {
		t.Fatalf("rtMine = %d, want the epoch when the stream was asked for (3)", m.rtMine)
	}
	started := cmd().(realtimeStartedMsg)
	m.rtEpoch.Add(1) // another account signed in before the start was delivered
	if got := feed(m, started); got.rtCh != nil {
		t.Fatal("a start from the replaced account set the channel")
	}
	m.rtEpoch.Add(-1)
	if got := feed(m, started); got.rtCh == nil {
		t.Fatal("a current start must set the channel")
	}
	// and a wait on a replaced stream ends instead of delivering
	ch := make(chan pbapi.Event, 1)
	m.rtCh = ch
	ch <- pbapi.Event{Kind: pbapi.EventConnected}
	wait := m.waitRT()
	m.rtEpoch.Add(1)
	if msg, ok := wait().(realtimeClosedMsg); !ok || msg.ch != ch {
		t.Fatal("a wait on a replaced stream must report it closed")
	}
}

func TestOfflineNoticeEnterRetriesTheStoredSignInBeforeAnyCode(t *testing.T) {
	for _, tc := range []struct {
		name    string
		restore error
		wantDev bool
		wantVal string
	}{
		{"works", nil, false, "ALEX'S DAY"},
		{"signed out: a code follows", ErrSignedOut, true, codeText},
		{"still offline: a message, no code", errNet, false, "Could not reach vandag.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, clk := newCfake(), newClock(noon)
			var restores int
			conn := f.conn(srvURL, "offline — cannot reach "+srvURL)
			conn.RestoreBase = srvURL
			conn.Restore = func(ctx context.Context, base string, cur Identity) (Session, error) {
				restores++
				if tc.restore != nil {
					return Session{}, tc.restore
				}
				return f.session("u1", nil, &fakeWriter{}), nil
			}
			m := New(Config{ConnectFirst: true, Connect: conn, Now: clk.now, Theme: style.Dark()})
			next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			m = next.(Model)
			p := newPump()
			m = p.key(m, kEnter)
			if restores != 1 || (len(f.bases) > 0) != tc.wantDev {
				t.Fatalf("restores %d, device starts %d", restores, len(f.bases))
			}
			if v := view(m); !strings.Contains(v, tc.wantVal) {
				t.Fatalf("want %q:\n%s", tc.wantVal, v)
			}
			if tc.restore != nil && errors.Is(tc.restore, errNet) { // retry goes to Restore again, not to a code
				_ = p.key(m, kEnter)
				if restores != 2 || len(f.bases) != 0 {
					t.Fatalf("retry: restores %d, device starts %d", restores, len(f.bases))
				}
			}
		})
	}
}

func TestFullLinkIsVisibleWhenNoBrowserOpened(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	squash := func(v string) string {
		v = plain(v)
		for _, r := range []string{"│", " ", "\n"} {
			v = strings.ReplaceAll(v, r, "")
		}
		return v
	}
	sizes := [][2]int{{40, 10}, {40, 8}, {30, 12}, {50, 9}, {80, 10}, {80, 24}, {100, 7}}
	for _, sz := range sizes {
		v := directCode(f, clk, srvURL, false, sz[0], sz[1]).View()
		if !strings.Contains(squash(v), linkComplete) || !strings.Contains(plain(v), codeText) {
			t.Errorf("%dx%d: the whole link and the code must be there:\n%s", sz[0], sz[1], plain(v))
		}
	}
	// at the smallest size the link may be cut, but visibly
	v := plain(directCode(f, clk, srvURL, false, 20, 6).View())
	if !strings.Contains(v, "…") || !strings.Contains(v, codeText) {
		t.Errorf("20x6: a cut link needs an ellipsis, and the code stays:\n%s", v)
	}
}

func TestQueuedCountSurvivesOnTheSmallestScreen(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	m := newConnectModel(f, clk, srvURL, "signed out — sign in again; 3 queued changes are kept", 20, 6)
	if v := plain(m.View()); !strings.Contains(v, "3 queued") {
		t.Fatalf("\n%s", v)
	}
}
