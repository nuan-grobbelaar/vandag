package ui

// The Connect screen's side of the root model (§5.1, §9): the sign-in that
// starts the app when there is no usable token, and the sign-in that comes
// back when a running session loses its token.
//
// The network calls live behind Connector (built in main), so tests drive the
// whole flow with fakes. The device code and the token only ever travel inside
// the messages below and the closures of Connector; nothing here prints them.
//
// Mid-session expiry (signOut): the Connect screen is pushed over the screen
// the person was on, so what is under it survives.
//
//   - Same account signs back in: Connect pops, sync is unblocked, the queue
//     is drained, the stream is restarted if it had stopped, and the person is
//     where they were (Today unless they were in a task, Edit or quick add).
//     Unsaved text in an open Edit or quick-add panel is KEPT: nothing was
//     lost by the sign-out, so nothing is thrown away.
//   - A different user signs in on the same server (or another server): the
//     old account's state is not theirs. The model is rebuilt from the new
//     account's own queue, cache and seen stores, on Today; an open Edit or
//     quick-add panel is DISCARDED with the rest, and the status line says so.
//     The old account's queue file is left on disk for when it signs in again.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/contexts"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/writequeue"
)

// Identity names an account: one user on one server, in the space the
// context chose (§11.9; "" for a context that has not, which keeps the files
// of before several spaces). The offline queue, the read cache and the
// seen stamp are all kept per Identity.
type Identity struct{ Server, User, Space string }

// Session is everything a signed-in account needs, built by Connector.Finish
// (and by main at start). Queue, Cache and Seen are nil when Finish was told
// the account is the one already running: the model keeps its own.
type Session struct {
	Identity
	Me       domain.MemberID
	Load     Loader
	Write    Writer
	Queue    *writequeue.Queue
	Cache    Cache
	Seen     SeenStore
	Realtime func() <-chan pbapi.Event
	Refresh  func(ctx context.Context) error
	TokenOK  func() bool
	Renew    func(ctx context.Context) error
	Notice   string // e.g. that the queue file was corrupt
	Email    string // who signed in, for the Account screen
	// Context is the context the session is on ("" for an ad-hoc one): a
	// sign-in on Connect may have made or moved it (§11.12.6).
	Context string
	// Stop ends the session's background work (its stream). May be nil.
	Stop func()
}

// Connector is what the Connect screen needs from the outside. Every func is
// injectable; main wires the real ones.
type Connector struct {
	// Server is the URL the field starts with; Notice is shown under it.
	Server, Notice string
	// Normalize checks the typed URL and returns the server's origin.
	Normalize func(raw string) (string, error)
	// Start asks base for a device code.
	Start func(ctx context.Context, base string) (*pbapi.DeviceStart, error)
	// Poll waits for the code to be approved and returns the new token.
	Poll func(ctx context.Context, base string, s *pbapi.DeviceStart) (*pbapi.AuthResult, error)
	// Open tries to open url in a browser; opened is false when it chose not to.
	Open func(url string) (opened bool, err error)
	// Finish saves the token, resolves who signed in and builds the session.
	// cur is the account that is running now (zero at first start).
	Finish func(ctx context.Context, base string, res *pbapi.AuthResult, cur Identity) (Session, error)
	// Remember records base as the last server used.
	Remember func(base string)
	// Restore retries the stored sign-in of RestoreBase (refresh the token and
	// resolve who it is), for a start that could not reach the server. nil, or
	// another server typed, means a device code. It returns ErrSignedOut when
	// there is no usable token (then a device code follows).
	Restore     func(ctx context.Context, base string, cur Identity) (Session, error)
	RestoreBase string
	// Choice, when set, opens the screen on the space picker: the stored
	// sign-in works but the account is in several spaces (§11.9).
	Choice *ChoiceError
	// Target tells main which context the next sign-in is for (§11.12.6): name
	// is the Connect screen's context-name field. A name makes (or, for an
	// existing server context, updates) that context after a sign-in that
	// worked, and makes it current; "" restores the run's own context. Called
	// on every enter on the server or name field. nil = the field is ignored.
	Target func(name string)
	// Begin is called when a sign-in attempt starts, after Target: it returns ctx
	// carrying what Target said, as it was then, so the attempt's own calls (Finish,
	// Restore, Pick) are never affected by a later Target. nil = they read the
	// live state.
	Begin func(ctx context.Context) context.Context
	// AutoStart asks for the sign-in code as soon as the screen opens (the
	// next run after a server context was picked on Connect, §11.12.6).
	AutoStart bool
}

// ErrSignedOut is Restore's answer when the stored sign-in is gone or was
// rejected: only a new device code helps.
var ErrSignedOut = errors.New("signed out")

// UserError is an error whose message was written for the person (it holds
// no server text and no secret), so the Connect screen may show it as is. Err,
// if any, is the cause: it is never shown.
type UserError struct {
	Msg string
	Err error
}

func (e *UserError) Error() string { return e.Msg }
func (e *UserError) Unwrap() error { return e.Err }

// NoMemberError is Finish's answer when the login is not linked to a
// space member (§5.1: the screen shows it and stops).
type NoMemberError struct{ Email string }

func (e *NoMemberError) Error() string {
	return fmt.Sprintf("this login (%s) is not linked to a space member; ask an admin to link it", e.Email)
}

// SpaceOption is one space an account can work on: its id and name
// (server text: shown sanitised) and the account's member in it.
type SpaceOption struct {
	ID, Name string
	Member   domain.Member
}

// ChoiceError is the answer of a sign-in that cannot say which space to
// open (§11.9.6): the account is in several and the context names none. The
// Connect screen shows the options; Pick builds the session on the chosen one
// (and remembers the choice). CLI and MCP just report it.
type ChoiceError struct {
	Options []SpaceOption
	Email   string
	Pick    func(ctx context.Context, opt SpaceOption, cur Identity) (Session, error)
}

func (e *ChoiceError) Error() string {
	parts := make([]string, len(e.Options))
	for i, o := range e.Options {
		parts[i] = fmt.Sprintf("%s (%s)", domain.SanitizeText(o.Name), domain.SanitizeText(o.ID))
	}
	return "this account is in several spaces: " + strings.Join(parts, ", ")
}

// WithSession returns c with the account-specific fields of s.
func (c Config) WithSession(s Session) Config {
	c.Me, c.Load, c.Write = s.Me, s.Load, s.Write
	c.Queue, c.Cache, c.Seen = s.Queue, s.Cache, s.Seen
	c.Realtime, c.Refresh, c.Notice, c.Stop = s.Realtime, s.Refresh, s.Notice, s.Stop
	c.TokenOK, c.Renew = s.TokenOK, s.Renew
	c.Account = s.Identity
	c.Email = s.Email
	return c
}

// Messages of a sign-in attempt. gen says which attempt: an answer for an
// older one (cancelled, or replaced by a retry) is ignored.
type (
	connectStartedMsg struct {
		gen    int64
		base   string
		start  *pbapi.DeviceStart
		opened bool
		err    error
	}
	connectPolledMsg struct {
		gen  int64
		base string
		res  *pbapi.AuthResult
		err  error
	}
	connectDoneMsg struct {
		gen     int64
		sess    Session
		err     error
		restore bool // the answer of Restore, not of a device sign-in
	}
	// connectTickMsg moves the countdown on.
	connectTickMsg struct{ gen int64 }
)

func connectTick(gen int64) tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return connectTickMsg{gen} })
}

// hostOf is base without its scheme, for display.
func hostOf(base string) string {
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		return u.Host
	}
	return base
}

// connectErrText is the message for a failed attempt. It is built from the
// kind of error, never from its text, except a UserError's, which was written
// for this: server-supplied text (which could carry a token, a device code or
// terminal escapes) never reaches the screen.
func connectErrText(err error, host string) string {
	var nm *NoMemberError
	var ue *UserError
	var ae *pbapi.APIError
	switch {
	case errors.Is(err, pbapi.ErrDenied):
		return "Sign-in was denied in the browser."
	case errors.Is(err, pbapi.ErrExpired):
		return "The code expired before it was approved."
	case errors.Is(err, pbapi.ErrInvalidGrant):
		return "The server did not recognise the code (it may have been used already)."
	case errors.As(err, &nm):
		return domain.SanitizeText(nm.Error()) + "."
	case pbapi.IsNetworkFailure(err):
		return "Could not reach " + host + ". Check the connection and try again."
	case errors.Is(err, pbapi.ErrUnauthorized):
		return "The server rejected the sign-in."
	case errors.As(err, &ue):
		return "Sign-in failed: " + domain.SanitizeText(ue.Msg) + "."
	case errors.As(err, &ae):
		return fmt.Sprintf("Sign-in failed: the server answered with an error (HTTP %d).", ae.Status)
	}
	return fmt.Sprintf("Sign-in failed: unexpected error (%T).", err)
}

// cancelConnect stops whatever attempt is running; its answers are ignored.
func (m Model) cancelConnect() Model {
	if m.connCancel != nil {
		m.connCancel()
		m.connCancel = nil
	}
	m.connGen++
	return m
}

// signOut is the sign-in having been refused mid-session (a drain's 401, a
// refresh's 401, the stream's auth error): sync stops and the Connect screen
// goes over whatever is open, with the number of queued changes that are kept.
// Without a Connector (tests, --demo) it does nothing and the caller falls
// back to the status-line hint.
func (m Model) signOut() Model {
	c := m.cfg.Connect
	if c == nil || m.screen == ScreenConnect {
		return m
	}
	m.syncBlocked = true
	m = m.stopDrain()
	notice := "signed out — sign in again"
	switch n := m.queue.Len(); n {
	case 0:
	case 1:
		notice += "; 1 queued change is kept"
	default:
		notice += fmt.Sprintf("; %d queued changes are kept", n)
	}
	m = m.cancelConnect().push(ScreenConnect, "")
	server := m.account.Server
	if server == "" {
		server = c.Server
	}
	m.connect = screens.NewConnect(m.cfg.Theme, server, notice)
	return m
}

// stopDrain tells a running drain to stop before its next entry. Its answer,
// when it comes, is judged by onDrainDone (a different account's is dropped).
func (m Model) stopDrain() Model {
	if m.drainCancel != nil {
		m.drainCancel()
		m.drainCancel = nil
	}
	m.draining = false
	return m
}

// updateConnect handles a key on the Connect screen.
func (m Model) updateConnect(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m.cancelConnect(), tea.Quit
	}
	if m.connNew { // the New screen is open over Connect (local form only)
		return m.updateNewContext(msg)
	}
	var in screens.ConnectIntent
	var cmd tea.Cmd
	m.connect, cmd, in = m.connect.SetKeys(m.keys).Update(msg)
	c := m.cfg.Connect
	switch {
	case in.Submit:
		return m.submitConnect(in.Server, in.Name)
	case in.Open != "":
		return m.openContext(in.Open)
	case in.NewLocal:
		return m.openNewLocal()
	case in.Retry:
		if c.Restore != nil && m.connBase == c.RestoreBase && !m.noStored && m.restoring {
			return m.startRestore(m.connBase)
		}
		return m.startConnect(m.connBase)
	case in.Picked:
		return m.startPick(in.Pick)
	case in.Cancel:
		m = m.cancelConnect()
		m.choice = nil
		if c.Target != nil { // nothing named for the next attempt
			c.Target("")
		}
		m.connect = m.connect.BackToURL("")
	}
	return m.sync(), cmd
}

// submitConnect is enter on the server or name field: the typed server's
// sign-in, with the context the name field asks for (§11.12.6).
func (m Model) submitConnect(server, name string) (tea.Model, tea.Cmd) {
	c := m.cfg.Connect
	base, err := c.Normalize(server)
	if err != nil {
		m.connect = m.connect.BackToURL(domain.SanitizeText(err.Error()))
		return m.sync(), nil
	}
	if name != "" {
		if err := m.checkContextName(name, base); err != nil {
			m.connect = m.connect.BackToURL(domain.SanitizeText(err.Error()))
			return m.sync(), nil
		}
	}
	if c.Target != nil { // every submit says it, empty when the field is not there: no stale name
		c.Target(name)
	}
	if c.Restore != nil && base == c.RestoreBase && !m.noStored {
		return m.startRestore(base)
	}
	return m.startConnect(base)
}

// checkContextName is the rule for a name typed on Connect: the naming rule;
// not a local context's; and, for a server context, only one that is on the
// server being signed in to (§11.12.6: a sign-in does not move a context to
// another server behind the person's back; the old rule for the run's own
// context is separate).
func (m Model) checkContextName(name, base string) error {
	if err := contexts.ValidName(name); err != nil {
		return err
	}
	for _, r := range m.contextRowsNow() {
		switch {
		case r.Name != name:
		case r.Kind == contexts.KindLocal:
			return fmt.Errorf("context %q is local: choose another name", name)
		case r.Server != base:
			return fmt.Errorf("context %q points at %s: choose another name, or leave the name empty", name, r.Server)
		}
	}
	return nil
}

// openContext is enter on a context row of the Connect screen: it becomes
// current and the program starts over on it. A server context goes through
// start-up, which uses its server's stored sign-in if there is one and else
// asks for a code at once (SwitchSignIn).
func (m Model) openContext(name string) (tea.Model, tea.Cmd) {
	c := m.cfg.Contexts
	if c == nil || c.Use == nil {
		return m.sync(), nil
	}
	signIn := false
	for _, r := range m.contextRowsNow() {
		if r.Name != name {
			continue
		}
		if r.Kind == contexts.KindServer {
			signIn = true
			if _, err := m.cfg.Connect.Normalize(r.Server); err != nil {
				m.connect = m.connect.BackToURL(domain.SanitizeText(fmt.Sprintf("context %s: %v", name, err)))
				return m.sync(), nil
			}
		}
	}
	if err := c.Use(name); err != nil {
		m.connect = m.connect.BackToURL("could not open " + domain.SanitizeText(name) + ": " + domain.SanitizeText(err.Error()))
		return m.sync(), nil
	}
	return m.sync(), func() tea.Msg { return switchContextMsg{name: name, signIn: signIn} }
}

// adoptContext makes the context a sign-in on Connect made or moved the one the
// Account screen and the header show.
func (m Model) adoptContext(s Session) Model {
	c := m.cfg.Contexts
	if c == nil || s.Context == "" || s.Context == c.Name {
		return m
	}
	cc := *c
	cc.Name = s.Context
	if c.Rows != nil {
		cc.All = c.Rows()
	}
	m.cfg.Contexts = &cc
	return m
}

// pickRows are the picker's rows.
func pickRows(ce *ChoiceError) []screens.PickRow {
	rows := make([]screens.PickRow, len(ce.Options))
	for i, o := range ce.Options {
		rows[i] = screens.PickRow{Name: o.Name, ID: o.ID}
	}
	return rows
}

// startPick builds the session on space number i of the choice.
func (m Model) startPick(i int) (tea.Model, tea.Cmd) {
	ce := m.choice
	if ce == nil || ce.Pick == nil || i < 0 || i >= len(ce.Options) {
		return m, nil
	}
	parent := context.Background() // the choice belongs to the attempt that signed in
	if m.connCtx != nil {
		parent = context.WithoutCancel(m.connCtx)
	}
	m = m.cancelConnect()
	ctx, cancel := context.WithCancel(parent)
	m.connCtx, m.connCancel = ctx, cancel
	gen, cur, opt := m.connGen, m.account, ce.Options[i]
	var tick tea.Cmd
	m.connect, tick = m.connect.BeginFinishing()
	pick := func() tea.Msg {
		sess, err := ce.Pick(ctx, opt, cur)
		return connectDoneMsg{gen: gen, sess: sess, err: err}
	}
	return m.sync(), tea.Batch(pick, tick)
}

// startRestore retries the stored sign-in of base (see Connector.Restore).
func (m Model) startRestore(base string) (tea.Model, tea.Cmd) {
	m = m.cancelConnect()
	ctx, cancel := context.WithCancel(context.Background())
	if b := m.cfg.Connect.Begin; b != nil {
		ctx = b(ctx)
	}
	m.connCtx, m.connCancel, m.connBase, m.restoring = ctx, cancel, base, true
	gen, c, cur := m.connGen, m.cfg.Connect, m.account
	var tick tea.Cmd
	m.connect, tick = m.connect.BeginStarting(hostOf(base))
	restore := func() tea.Msg {
		sess, err := c.Restore(ctx, base, cur)
		return connectDoneMsg{gen: gen, sess: sess, err: err, restore: true}
	}
	return m.sync(), tea.Batch(restore, tick)
}

// startConnect asks base for a code (and, with the answer, opens the browser).
func (m Model) startConnect(base string) (tea.Model, tea.Cmd) {
	m = m.cancelConnect()
	ctx, cancel := context.WithCancel(context.Background())
	if b := m.cfg.Connect.Begin; b != nil {
		ctx = b(ctx)
	}
	m.connCtx, m.connCancel, m.connBase, m.restoring = ctx, cancel, base, false
	gen := m.connGen
	c := m.cfg.Connect
	var tick tea.Cmd
	m.connect, tick = m.connect.BeginStarting(hostOf(base))
	start := func() tea.Msg {
		s, err := c.Start(ctx, base)
		if err != nil {
			return connectStartedMsg{gen: gen, base: base, err: err}
		}
		opened := false
		if c.Open != nil { // best effort: the URL is on screen either way
			if ok, oerr := c.Open(s.VerificationURIComplete); oerr == nil && ok {
				opened = true
			}
		}
		return connectStartedMsg{gen: gen, base: base, start: s, opened: opened}
	}
	return m.sync(), tea.Batch(start, tick)
}

// onConnect handles the answers of a sign-in attempt.
func (m Model) onConnect(msg tea.Msg) (tea.Model, tea.Cmd) {
	c := m.cfg.Connect
	if c == nil {
		return m, nil
	}
	switch msg := msg.(type) {
	case connectStartedMsg:
		if msg.gen != m.connGen {
			return m, nil
		}
		if msg.err != nil {
			m.connect = m.connect.Fail(connectErrText(msg.err, hostOf(msg.base)))
			return m.sync(), nil
		}
		if c.Remember != nil {
			c.Remember(msg.base) // the server answered with a code: it is the one to prefill next time
		}
		now := m.cfg.Now()
		s := msg.start
		m.connect = m.connect.SetNow(now).ShowCode(s.UserCode, s.VerificationURI, s.VerificationURIComplete,
			msg.opened, now.Add(time.Duration(s.ExpiresIn)*time.Second))
		ctx, gen, base := m.connCtx, msg.gen, msg.base
		poll := func() tea.Msg {
			res, err := c.Poll(ctx, base, s)
			return connectPolledMsg{gen: gen, base: base, res: res, err: err}
		}
		return m.sync(), tea.Batch(poll, connectTick(gen))

	case connectTickMsg:
		if msg.gen != m.connGen || m.connect.Stage() != screens.StageWaiting {
			return m, nil
		}
		m.connect = m.connect.SetNow(m.cfg.Now())
		return m.sync(), connectTick(msg.gen)

	case connectPolledMsg:
		if msg.gen != m.connGen {
			return m, nil
		}
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) { // only a cancel we did not see the key for
				m = m.cancelConnect()
				m.connect = m.connect.BackToURL("")
				return m.sync(), nil
			}
			m.connect = m.connect.Fail(connectErrText(msg.err, hostOf(msg.base)))
			return m.sync(), nil
		}
		m.connect = m.connect.Finishing()
		ctx, gen, base, res, cur := m.connCtx, msg.gen, msg.base, msg.res, m.account
		finish := func() tea.Msg {
			sess, err := c.Finish(ctx, base, res, cur)
			return connectDoneMsg{gen: gen, sess: sess, err: err}
		}
		return m.sync(), finish

	case connectDoneMsg:
		if msg.gen != m.connGen {
			if msg.err == nil && msg.sess.Stop != nil {
				msg.sess.Stop() // cancelled while it finished: nothing will use this session
			}
			return m, nil
		}
		if msg.err != nil {
			var ce *ChoiceError
			if errors.As(msg.err, &ce) { // signed in; several spaces and none chosen
				m.choice = ce
				m.connect = m.connect.ShowPick(pickRows(ce))
				return m.sync(), nil
			}
			if msg.restore && errors.Is(msg.err, ErrSignedOut) {
				m.noStored = true // the stored sign-in is no good: a new code
				return m.startConnect(m.connBase)
			}
			m.connect = m.connect.Fail(connectErrText(msg.err, hostOf(m.connBase)))
			return m.sync(), nil
		}
		m.choice = nil
		return m.adoptSession(msg.sess)
	}
	return m, nil
}

// adoptSession makes the freshly signed-in account the running one.
func (m Model) adoptSession(s Session) (Model, tea.Cmd) {
	m = m.adoptContext(s)
	same := m.account.User != "" && m.account == s.Identity
	m = m.cancelConnect()
	if !same {
		return m.switchSession(s)
	}
	// The same account again: keep the model (its queue, its tasks, an open
	// Edit or quick-add panel) and take the new token's closures.
	m.cfg.Load, m.cfg.Write, m.cfg.Realtime, m.cfg.Refresh = s.Load, s.Write, s.Realtime, s.Refresh
	m.cfg.TokenOK, m.cfg.Renew = s.TokenOK, s.Renew
	if s.Email != "" {
		m.email = s.Email
	}
	if m.rtCh != nil { // the old stream is still up (it shares the client, so the new token): keep it
		if s.Stop != nil {
			s.Stop()
		}
	} else { // it stopped (auth error): a new one
		if m.stop != nil {
			m.stop()
		}
		m.stop, m.rtStarted = s.Stop, false
	}
	m.syncBlocked, m.rtAuth = false, false
	if m.writeErr == authExpiredText || m.writeErr == realtimeAuthText {
		m.writeErr = ""
	}
	m.connect = screens.Connect{}
	if n := len(m.history); n > 0 && m.screen == ScreenConnect {
		m = m.pop()
	} else {
		m.screen = ScreenToday
	}
	m, drain := m.startDrain()
	m, rt := m.startRealtime()
	return m.sync(), batch(m.loadCmd(), drain, rt)
}

// switchSession replaces the running account (or the empty start) by s: a new
// model on s's own queue, cache and seen stores, on Today. Whatever was open
// for the old account, an Edit or quick-add panel included, is dropped.
func (m Model) switchSession(s Session) (Model, tea.Cmd) {
	changed := m.account.User != ""
	m = m.stopDrain() // no further entry of the old queue goes out
	if m.rtEpoch != nil {
		m.rtEpoch.Add(1) // a wait on the old stream, or its start, must not feed the new model
	}
	if m.stop != nil {
		m.stop()
	}
	cfg := m.cfg.WithSession(s)
	cfg.ConnectFirst = false
	fresh := New(cfg)
	fresh.width, fresh.height, fresh.now = m.width, m.height, m.now
	fresh.help.Width = m.width
	fresh.rtEpoch = m.rtEpoch // one counter across accounts, so an old epoch is never current again
	fresh.loadGen = m.loadGen // keep counting: answers of loads the old account asked for are stale
	fresh.minGen = m.loadGen.Load() + 1
	if changed {
		fresh.writeErr = "different user signed in — the old account's queue is kept on disk"
	}
	return fresh.sync(), fresh.loadCmd()
}

// connectKeys is the Connect footer's keymap.
func (m Model) connectKeys() keymap.Map {
	if m.connNew {
		return m.newKeys()
	}
	enter, esc := "continue", ""
	switch m.connect.Stage() {
	case screens.StageStarting, screens.StageWaiting, screens.StageFinishing:
		enter, esc = "", "cancel"
	case screens.StageFailed:
		enter, esc = "new code", "back"
	case screens.StagePick:
		enter, esc = "choose", "back"
	}
	ctx := keymap.CtxConnect
	if m.connect.Stage() == screens.StagePick {
		ctx = keymap.CtxConnectPick
	}
	km := m.keys.For(ctx).WithConnect(enter, esc)
	switch {
	case m.connect.OnList():
		enter = "open"
		km = km.WithConnect(enter, esc).WithConnectMove("next")
	case m.connect.RichActive():
		km = km.WithConnectMove("contexts")
	default:
		km = km.WithConnectMove("")
	}
	return km
}

// spinnerTick feeds the spinner while the Connect screen is up.
func (m Model) spinnerTick(msg spinner.TickMsg) (tea.Model, tea.Cmd) {
	if m.screen != ScreenConnect {
		return m, nil
	}
	var cmd tea.Cmd
	m.connect, cmd, _ = m.connect.Update(msg)
	return m, cmd
}
