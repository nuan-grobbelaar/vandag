// Package ui is the root bubbletea model of vandag-tui: the screen stack,
// shared state, loading and the clock. Rendering of each screen lives in
// ui/screens; palette in ui/style; bindings in ui/keymap.
package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/backend"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/taskops"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/ui/widgets"
	"vandag/tui/internal/writequeue"
)

// Screen identifies the active screen (§3). ScreenAllTasks is a mode of a
// member's tab (A toggles it), not a pushed screen: Help, Updates, Task and
// Edit are pushed on top of Today or All tasks and esc pops back.
type Screen int

const (
	ScreenConnect Screen = iota
	ScreenToday
	ScreenAllTasks
	ScreenInbox
	ScreenUpdates
	ScreenTask
	ScreenEdit
	ScreenHelp
	ScreenAccount
	ScreenNewContext
)

// Data is one successful load.
type Data struct {
	Members   []domain.Member
	Tasks     []domain.Task
	Household domain.Household
	// Started and Gen are set by loadCmd: when the request began and which
	// load it was (1, 2, ...). Zero in data that did not come from loadCmd.
	Started time.Time
	Gen     int64
}

// Loader fetches Data. It is injected so tests never touch the network.
type Loader func(ctx context.Context) (Data, error)

// APILoader loads members, tasks and the space through the backend seam:
// a server client or the local file store.
func APILoader(c backend.Tasks, household domain.HouseholdID) Loader {
	return func(ctx context.Context) (Data, error) {
		var d Data
		var err error
		if d.Members, err = c.ListMembers(ctx); err != nil {
			return Data{}, err
		}
		if d.Tasks, err = c.ListTasks(ctx); err != nil {
			return Data{}, err
		}
		if d.Household, err = c.GetHousehold(ctx, household); err != nil {
			return Data{}, err
		}
		return d, nil
	}
}

// Writer saves a task change; it lives in taskops so the MCP server shares it.
type Writer = taskops.Writer

// APIWriter is the Writer that talks to the backend seam (PocketBase, or the
// local file store).
type APIWriter struct{ C backend.Tasks }

// GetTask implements Writer.
func (w APIWriter) GetTask(ctx context.Context, id string) (domain.Task, error) {
	return w.C.GetTask(ctx, id)
}

// UpdateTask implements Writer.
func (w APIWriter) UpdateTask(ctx context.Context, id string, patch map[string]any) (domain.Task, error) {
	return w.C.UpdateTask(ctx, id, patch)
}

// CreateTask implements Writer.
func (w APIWriter) CreateTask(ctx context.Context, payload map[string]any) (domain.Task, error) {
	return w.C.CreateTask(ctx, payload)
}

// DeleteTask implements Writer.
func (w APIWriter) DeleteTask(ctx context.Context, id string) error {
	return w.C.DeleteTask(ctx, id)
}

// writeTimeout bounds one write. A timeout is a network failure like any
// other: the write is queued (a create that did reach the server before the
// timeout would then be made twice, as on the web).
const writeTimeout = taskops.WriteTimeout

// SeenStore remembers when the Updates screen was last left (UpdatesContext's
// localStorage key). Times are milliseconds since the epoch; 0 = never.
type SeenStore interface {
	LastSeen() (int64, error)
	SetLastSeen(ms int64) error
}

// Config is everything New needs. Now, Load and Write are injected for tests.
type Config struct {
	Me    domain.MemberID
	Load  Loader
	Write Writer           // nil = read-only: changes are refused with a message
	Now   func() time.Time // default time.Now
	// Zone is the machine's IANA zone, used when the space has none set.
	// "" means domain.LocalZone().
	Zone  string
	Theme *style.Theme // default style.Dark()
	// Seen persists lastSeen across runs. nil keeps it in memory only (the
	// --demo mode, and tests that do not care).
	Seen SeenStore
	// Queue is the offline write queue (§7). nil keeps it in memory only (the
	// --demo mode, and tests that do not care): it still queues, but not
	// across a restart.
	Queue *writequeue.Queue
	// Cache is the read cache. nil = none: a cold start with no server then
	// shows "Offline — no data to show yet".
	Cache Cache
	// Notice is shown once on the error line at start (e.g. that the queue
	// file was corrupt and has been set aside).
	Notice string
	// Keys is the user's key bindings, already checked (keymap.Resolve); the
	// zero value is the default keys.
	Keys keymap.Config
	// TickEvery is the clock's period; default one minute.
	TickEvery time.Duration
	// NewID makes the id of a task created here (see NewTaskID); tests inject
	// their own.
	NewID func() string
	// Realtime starts the live-update stream and returns its events. It is
	// called once, in a command, after the first load has answered (or the
	// cache stood in for it), and the stream's lifetime belongs to whoever
	// built the function (main ties it to the program's context). nil = no
	// live updates (tests, and --demo unless it brings its own source).
	Realtime func() <-chan pbapi.Event
	// Refresh renews the sign-in token when it is close to expiring; it is
	// called on every tick and must be cheap when there is nothing to do. An
	// error that is pbapi.ErrUnauthorized means the sign-in really expired. nil
	// = never refresh.
	Refresh func(ctx context.Context) error
	// TokenOK says whether the sign-in token is good for at least another
	// minute (judged by its expiry), and Renew refreshes it now. The offline
	// drain uses them: PocketBase treats an expired token as anonymous, so a
	// replay with one answers 404 / 403 where the truth is "signed out". nil =
	// no check (tests, --demo).
	TokenOK func() bool
	Renew   func(ctx context.Context) error
	// Connect makes the Connect screen possible (§5.1): the first sign-in, and
	// the sign-in that comes back when a session loses its token. nil = no
	// Connect screen (tests, --demo): an expired sign-in then only shows a hint
	// on the status line.
	Connect *Connector
	// ConnectFirst starts on the Connect screen instead of Today (no token, a
	// rejected one, or nothing to show offline).
	ConnectFirst bool
	// Account is who is signed in (empty while ConnectFirst); a later sign-in
	// as the same Account carries on, any other one switches stores.
	Account Identity
	// Stop ends the first session's background work (its stream) when another
	// account takes over. May be nil.
	Stop func()
	// Email is who is signed in, for the Account screen ("" when unknown, as
	// after an offline start: it shows the member's name instead).
	Email string
	// Changed says that the data behind Load changed since the last load, for a
	// backend with no live stream (a local file another process may write,
	// §11.8). It is asked on every tick and right after a write was saved; true
	// starts a reload. It must be cheap. nil = never.
	Changed func() bool
	// Contexts is what the Account screen (§11.4) knows about contexts and
	// signing out. nil = none (tests, --demo): the screen opens, with `s` and
	// `o` off.
	Contexts *ContextConfig
}

// ContextConfig is the Account screen's side effects and the contexts it
// lists, injected by main so tests can fake them (like Cache and Seen).
type ContextConfig struct {
	// Name is the running context ("" for an ad-hoc --server session); All is
	// the file's contexts, in name order. The header shows Name when there is
	// more than one.
	Name string
	// LocalFile is the tasks file of a local context ("" for a server one); the
	// Account screen then shows the file and no sign-in rows (§11.8).
	LocalFile string
	All       []screens.ContextRow
	// Rows, when set, is the file's contexts as they are now (the picker reads
	// it each time it opens; All is the snapshot from start-up).
	Rows func() []screens.ContextRow
	// Shared lists the other contexts on server: they share its sign-in.
	Shared func(server string) []string
	// Use makes name the current context (writes the contexts file).
	Use func(name string) error
	// SignOut is what `logout --force` does for server: its saved sign-in, and
	// this account's cache, seen stamp and write queue, go.
	SignOut func(server string) error
	// Switch ends the program so that main starts over: on the named context,
	// or on the same one when name is "" (after a sign-out, which then lands on
	// Connect with the server filled in).
	Switch func(name string)
	// SwitchSignIn is Switch for a context picked on the Connect screen: the
	// next run, if it lands on Connect, also asks for the sign-in code at once
	// (§11.12.6). nil = Switch.
	SwitchSignIn func(name string)
	// New is what the picker's "New…" row and Connect's "New local context"
	// do (§11.12). nil = neither is offered.
	New *NewContextConfig
}

// Messages (§3).
type (
	tasksLoadedMsg Data
	// apiErrorMsg is a failed load or request. gen, when set, is the load
	// generation (see loadCmd): a failure older than a newer success or than a
	// live event says nothing about the server now.
	apiErrorMsg struct {
		err error
		gen int64
	}
	// tokenRefreshedMsg is the outcome of cfg.Refresh.
	tokenRefreshedMsg struct{ err error }
	tickMsg           time.Time
	// taskSavedMsg carries the server's record for a finished write.
	taskSavedMsg struct{ task domain.Task }
	// taskCreatedMsg is the server's record for a quick-add create; tmpID is
	// the temporary id the optimistic copy has until now.
	taskCreatedMsg struct {
		tmpID domain.TaskID
		task  domain.Task
	}
	// createFailedMsg says a create failed; the temporary task is removed.
	createFailedMsg struct {
		tmpID   domain.TaskID
		payload map[string]any // the POST body, to queue if offline
		err     error
	}
	// taskDeletedMsg says the server deleted the task.
	taskDeletedMsg struct{ id domain.TaskID }
	// deleteFailedMsg says a delete failed; task goes back at index.
	deleteFailedMsg struct {
		task  domain.Task
		index int
		err   error
	}
	// editorFinishedMsg is what tea.ExecProcess returns once $EDITOR has
	// exited: path is the temp file holding the notes (§3).
	editorFinishedMsg struct {
		path string
		err  error
	}
	// writeFailedMsg says a write failed; before is the task to restore.
	writeFailedMsg struct {
		before domain.Task
		patch  map[string]any // the optimistic patch; only its keys are restored
		err    error
		intent *writequeue.Intent // a shared-task toggle: what to queue if offline
	}
)

// Model is the root tea.Model.
type Model struct {
	cfg     Config
	screen  Screen
	history []Screen

	members   []domain.Member
	tasks     []domain.Task
	household domain.Household
	// zoneFallback is true when the space record had no usable time zone and
	// the machine's (Config.Zone) stands in for it.
	zoneFallback bool
	// zoneInvalid: the space's time zone was set but not a valid name.
	zoneInvalid bool
	me          domain.MemberID
	viewing     domain.MemberID // "" = inbox tab

	loaded bool
	err    error // a failed load/refresh (shown as "could not refresh")

	// inflight holds, per task id, the optimistic patch of a write that has
	// not settled. A second change to the same task waits for it, and a
	// reload re-applies it so the row does not flicker back. The map is
	// copied on every change, never mutated in place.
	inflight map[domain.TaskID]map[string]any
	writeErr string // one-line message for the last failed write

	// Quick add (§5.7): a panel over Today/Inbox, not a screen.
	quickAddOpen bool
	qa           screens.QuickAdd
	// creating is the set of temporary task ids whose create has not
	// settled. Each also has an inflight entry (its POST body), which is
	// what keeps toggle and claim away from it; this set is what lets a
	// reload keep the temporary task instead of dropping it. Copied on
	// change, like inflight.
	creating map[domain.TaskID]bool

	// deleting is the set of task ids whose DELETE has not settled. Each also
	// has an inflight entry. A reload leaves them out (the server still has
	// them), and a failure puts the task back. Copied on change.
	deleting map[domain.TaskID]bool

	// The offline queue (§7). queue is shared by every copy of the model;
	// qEntries is its contents as last read, pendingWrites the ids they
	// touch (the SYNC badge). offline: the last load or send found no server.
	// draining: a replay of the queue is running, so no second one starts.
	queue         *writequeue.Queue
	qEntries      []writequeue.Entry
	pendingWrites map[domain.TaskID]bool
	offline       bool
	draining      bool
	drainCancel   context.CancelFunc // stops the running drain between entries
	syncBlocked   bool               // the sign-in was refused: no more drains this session

	// Realtime (§7): rtStarted says the stream was asked for (once per run),
	// rtCh is its channel while it is open, rtAuth that the server refused the
	// subscription. gone holds the ids of tasks known to be deleted, so that a
	// load that began before the delete cannot bring them back.
	rtStarted  bool
	rtCh       <-chan pbapi.Event
	rtAuth     bool
	refreshing bool // a token refresh is running
	// rtEpoch is shared by every copy of the model; waits on a stream that was
	// replaced (a different account signed in) see it has moved and report
	// the channel closed instead of delivering events.
	rtEpoch   *atomic.Int64
	rtMine    int64
	gone      map[domain.TaskID]bool
	goneOrder []domain.TaskID

	// Ordering of copies from different sources (load, event, write response):
	// the one with the newer `updated` wins (see wins). loadGen is shared by
	// all copies of the model and counts the loads issued; okGen is the newest
	// generation that succeeded, evGen the loadGen when the last event was
	// applied.
	loadGen        *atomic.Int64
	okGen, evGen   int64
	tStamp, mStamp map[string]stamp

	// The Task and Edit screens (§5.6) show taskID; history says where esc
	// goes back to.
	taskID domain.TaskID
	task   screens.TaskScreen
	edit   screens.EditScreen

	// Updates (§5.5): newSince is UpdatesContext.newTasks, recomputed by every
	// sync (so on every load and every write result); lastSeen is only
	// stamped when the Updates screen is left with esc.
	newSince []domain.Task
	lastSeen int64 // ms since the epoch
	updates  screens.Updates

	keys   keymap.Map
	help   help.Model
	now    time.Time
	width  int
	height int

	today screens.Today

	// The Connect screen (connect.go): connGen numbers the sign-in attempts,
	// connCtx / connCancel belong to the running one. account is who is
	// signed in; stop ends that session's stream. minGen is the oldest load
	// generation this model takes an answer from (a switch of account
	// leaves the old account's loads behind).
	connect    screens.Connect
	choice     *ChoiceError // the space picker's options, while it is up (§11.9)
	connGen    int64
	connCtx    context.Context
	connCancel context.CancelFunc
	connBase   string
	noStored   bool // Restore said there is no usable stored sign-in
	restoring  bool // the running attempt is a Restore
	account    Identity
	stop       func()
	minGen     int64

	// The Account screen (account.go): acct is its state; syncedAt is the
	// time of the last load that worked, rtDown says the live stream is
	// lost and retrying, email is who is signed in (Config.Email).
	acct screens.Account
	// The New screen (newcontext.go): newctx is its state, newGen numbers its
	// calls (an answer for an older one is dropped), newNames are the contexts
	// as the file had them when it opened, connNew says it is open over the
	// Connect screen.
	newctx   screens.NewContext
	newGen   int64
	newNames []string
	connNew  bool
	newMade  *madeSpace // see madeSpace
	syncedAt time.Time
	rtDown   bool
	email    string
}

// New builds the model; it starts on Today in the loading state.
func New(cfg Config) Model {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Theme == nil {
		cfg.Theme = style.Dark()
	}
	th := cfg.Theme
	h := help.New()
	h.ShortSeparator = "  "
	h.Styles.ShortKey = th.Key
	h.Styles.ShortDesc = th.Muted
	h.Styles.ShortSeparator = th.Muted
	h.Styles.Ellipsis = th.Muted
	h.Styles.FullKey = th.Key
	h.Styles.FullDesc = th.Muted
	h.Styles.FullSeparator = th.Muted
	var lastSeen int64
	if cfg.Seen != nil {
		if ms, err := cfg.Seen.LastSeen(); err == nil { // a corrupt file reads as "never looked"
			lastSeen = ms
		}
	}
	if cfg.Queue == nil {
		cfg.Queue = writequeue.NewMemory()
	}
	if cfg.TickEvery <= 0 {
		cfg.TickEvery = time.Minute
	}
	m := Model{
		lastSeen: lastSeen,
		cfg:      cfg,
		screen:   ScreenToday,
		me:       cfg.Me,
		viewing:  cfg.Me,
		keys:     cfg.Keys.Map(3),
		inflight: map[domain.TaskID]map[string]any{},
		creating: map[domain.TaskID]bool{},
		deleting: map[domain.TaskID]bool{},
		task:     screens.NewTaskScreen(),
		help:     h,
		now:      cfg.Now(),
		queue:    cfg.Queue,
		loadGen:  new(atomic.Int64),
		writeErr: cfg.Notice,
		rtEpoch:  new(atomic.Int64),
		account:  cfg.Account,
		stop:     cfg.Stop,
		email:    cfg.Email,
	}
	if cfg.ConnectFirst && cfg.Connect != nil {
		m.screen = ScreenConnect
		m.connect = screens.NewConnect(th, cfg.Connect.Server, cfg.Connect.Notice)
		if cc := cfg.Contexts; cc != nil { // the contexts mode of §11.12.6
			rows := cc.All
			if cc.Rows != nil {
				rows = cc.Rows()
			}
			m.connect = m.connect.WithContexts(rows, cc.New != nil && cc.New.AddLocal != nil)
		}
		if ce := cfg.Connect.Choice; ce != nil && len(ce.Options) > 0 {
			m.choice = ce
			m.connect = m.connect.ShowPick(pickRows(ce))
		}
	}
	if cfg.NewID == nil {
		m.cfg.NewID = NewTaskID
	}
	return m.refreshQueue()
}

// Init starts the load and the minute clock.
func (m Model) Init() tea.Cmd {
	if m.screen == ScreenConnect { // nothing to load until someone has signed in
		if c := m.cfg.Connect; c != nil && c.AutoStart && m.choice == nil {
			return tea.Batch(m.tickCmd(), func() tea.Msg { return connectAutoMsg{} })
		}
		return m.tickCmd()
	}
	return tea.Batch(m.loadCmd(), m.tickCmd())
}

// changedCmd reloads when the backend says its data changed (Config.Changed).
func (m Model) changedCmd() tea.Cmd {
	if m.cfg.Changed == nil || m.screen == ScreenConnect || !m.cfg.Changed() {
		return nil
	}
	return m.loadCmd()
}

func (m Model) tickCmd() tea.Cmd {
	return tea.Tick(m.cfg.TickEvery, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.help.Width = msg.Width
		return m.sync(), nil

	case tasksLoadedMsg:
		if msg.Gen != 0 && msg.Gen < m.minGen {
			return m, nil // asked for by an account that has since signed out
		}
		m = m.applyData(Data(msg))
		m.err, m.offline = nil, false
		m.syncedAt = m.cfg.Now()
		m.okGen = max(m.okGen, msg.Gen)
		m, drain := m.startDrain() // the server answers: send what is queued
		m, rt := m.startRealtime()
		return m.sync(), batch(drain, rt)

	case cachedLoadMsg: // cold start with no server: the last synced data
		m = m.applyData(Data(msg))
		m.err, m.offline = nil, true
		m, rt := m.startRealtime() // it retries by itself: the stream comes up when the server does
		return m.sync(), rt

	case realtimeStartedMsg, realtimeEventMsg, realtimeConnectedMsg, realtimeDisconnectedMsg,
		realtimeAuthMsg, realtimeClosedMsg:
		return m.onRealtime(msg)

	case drainDoneMsg:
		return m.onDrainDone(msg)

	case tokenRefreshedMsg:
		m.refreshing = false
		if errors.Is(msg.err, pbapi.ErrUnauthorized) { // the sign-in itself is dead, as a drain's 401 says
			if m.cfg.Connect != nil {
				m = m.signOut()
			} else {
				m.syncBlocked, m.writeErr = true, authExpiredText
			}
		}
		return m.sync(), nil

	case spinner.TickMsg:
		return m.spinnerTick(msg)

	case connectStartedMsg, connectPolledMsg, connectDoneMsg, connectTickMsg:
		return m.onConnect(msg)

	case switchContextMsg, signedOutMsg:
		return m.onAccount(msg)

	case newSpacesMsg, newDoneMsg:
		return m.onNewContext(msg)

	case connectAutoMsg:
		if m.screen == ScreenConnect && m.connect.Stage() == screens.StageURL && !m.connNew {
			return m.submitConnect(m.connect.Value(), "")
		}
		return m, nil

	case apiErrorMsg:
		if msg.gen > 0 && msg.gen < m.minGen {
			return m, nil // a load of an account that has since signed out
		}
		if msg.gen > 0 && (msg.gen < m.okGen || msg.gen <= m.evGen) {
			return m, nil // an older load than one that worked, or than a live event: stale news
		}
		if pbapi.IsNetworkFailure(msg.err) {
			m.offline = true
			if m.loaded { // the data on screen stays; the marker says why
				return m.sync(), nil
			}
		}
		m.err = msg.err
		return m.sync(), nil

	case tickMsg:
		m.now = m.cfg.Now()
		m = m.refreshQueue() // also picks up what another process queued, and a queue file that went bad
		m, drain := m.startDrain()
		cmds := []tea.Cmd{m.tickCmd(), drain}
		if m.screen != ScreenConnect && drain == nil && !m.draining && (m.offline || (!m.loaded && m.err != nil)) {
			cmds = append(cmds, m.loadCmd()) // see whether the server is back
		}
		if c := m.changedCmd(); c != nil && drain == nil {
			cmds = append(cmds, c)
		}
		if r := m.cfg.Refresh; r != nil && !m.refreshing && m.screen != ScreenConnect { // nothing to refresh while signed out
			m.refreshing = true
			cmds = append(cmds, func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				return tokenRefreshedMsg{err: r(ctx)}
			})
		}
		return m.sync(), tea.Batch(cmds...)

	case taskSavedMsg:
		saved := domain.SanitizeTask(msg.task)
		m.offline = false
		m = m.setInflight(saved.ID, nil)
		// The server's record replaces the optimistic one, unless a newer
		// copy (a live event) is already here.
		if m.wins(saved.ID, saved.Updated, srcWrite) {
			m = m.replaceTask(saved).stampTask(saved, srcWrite)
		}
		return m.sync(), m.changedCmd() // a local save may have made the next occurrence of a repeating task

	case taskCreatedMsg:
		onIt := m.today.CursorID() == msg.tmpID
		m.offline = false
		m = m.setInflight(msg.tmpID, nil).setCreating(msg.tmpID, false)
		m = m.adoptCreated(msg.tmpID, domain.SanitizeTask(msg.task))
		m = m.sync()
		if onIt { // the cursor follows the task from its temporary id to the real one
			m.today, _ = m.today.Reveal(msg.task.ID)
		}
		return m, nil

	case createFailedMsg:
		m = m.setInflight(msg.tmpID, nil).setCreating(msg.tmpID, false)
		if pbapi.IsNetworkFailure(msg.err) { // keep the temporary task and queue the create
			m.offline = true
			var ok bool
			if m, ok = m.enqueue(writequeue.Entry{Action: writequeue.Create, TempID: msg.tmpID, Data: msg.payload,
				MaybeSent: !pbapi.RequestNotSent(msg.err)}); ok {
				return m.sync(), nil
			}
		}
		m.tasks = withoutTask(m.tasks, msg.tmpID)
		m.writeErr = writeErrorText(msg.err)
		return m.sync(), nil

	case writeFailedMsg:
		m = m.setInflight(msg.before.ID, nil)
		if pbapi.IsNetworkFailure(msg.err) { // keep the change, queue it, stay quiet (SYNC shows)
			m.offline = true
			var ok bool
			if m, ok = m.queueUpdate(msg.before, msg.patch, msg.intent); ok {
				return m.sync(), nil
			}
		}
		// Undo only what the patch touched: a reload may have changed other
		// fields of the task in the meantime.
		for _, cur := range m.tasks {
			if cur.ID == msg.before.ID {
				m = m.replaceTask(domain.ApplyPatch(cur, domain.RestorePatch(msg.before, msg.patch)))
				break
			}
		}
		m.writeErr = m.errText(msg.err)
		return m.sync(), nil

	case taskDeletedMsg:
		m.offline = false
		m = m.setInflight(msg.id, nil).setDeleting(msg.id, false).markGone(msg.id)
		return m.sync(), nil

	case deleteFailedMsg:
		m = m.setInflight(msg.task.ID, nil).setDeleting(msg.task.ID, false)
		if pbapi.IsNetworkFailure(msg.err) { // stays deleted here; queue the DELETE
			m.offline = true
			var ok bool
			if m, ok = m.enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: msg.task.ID, Prior: &msg.task}); ok {
				return m.sync(), nil
			}
		}
		if !hasTask(m.tasks, msg.task.ID) { // back where it was, once
			i := min(max(msg.index, 0), len(m.tasks))
			tasks := make([]domain.Task, 0, len(m.tasks)+1)
			tasks = append(append(append(tasks, m.tasks[:i]...), msg.task), m.tasks[i:]...)
			m.tasks = tasks
		}
		m = m.unmarkGone(msg.task.ID) // it was not deleted after all
		m.writeErr = deleteErrorText(msg.err)
		return m.sync(), nil

	case editorFinishedMsg:
		data, rerr := os.ReadFile(msg.path)
		_ = os.Remove(msg.path) // the temp file never outlives the editor
		if m.screen != ScreenEdit {
			return m, nil
		}
		switch {
		case msg.err != nil:
			m.edit = m.edit.SetMessage("editor failed: " + msg.err.Error())
		case rerr != nil:
			m.edit = m.edit.SetMessage("could not read notes: " + rerr.Error())
		default:
			m.edit = m.edit.SetNotes(editorNotes(string(data)))
		}
		return m.sync(), nil

	case tea.KeyMsg:
		return m.updateKey(msg)
	}
	return m, nil
}

func (m Model) updateKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.screen == ScreenConnect { // the sign-in owns every key, an open quick-add panel's included
		return m.updateConnect(msg)
	}
	if m.quickAddOpen { // the panel owns every key, q included; only ctrl+c still quits
		return m.updateQuickAdd(msg)
	}
	if m.screen == ScreenAllTasks && m.today.Typing() { // so does the All tasks filter
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		return m.updateList(msg)
	}
	listScreen := m.screen == ScreenToday || m.screen == ScreenAllTasks
	if key.Matches(msg, m.keys.Quit) && (listScreen || msg.String() == "ctrl+c") {
		return m, tea.Quit // q quits from a list screen only; on a pushed screen it is not bound
	}
	if !m.loaded {
		return m, nil
	}
	switch m.screen {
	case ScreenTask:
		return m.updateTask(msg)
	case ScreenEdit:
		return m.updateEdit(msg)
	case ScreenUpdates:
		return m.updateUpdates(msg)
	case ScreenHelp:
		return m.updateHelp(msg)
	case ScreenAccount:
		return m.updateAccount(msg)
	case ScreenNewContext:
		return m.updateNewContext(msg)
	}
	m.writeErr = "" // any key acknowledges the last write error
	idx, isPerson := m.keys.PersonIndex(msg)
	switch {
	case key.Matches(msg, m.keys.Help):
		m = m.push(ScreenHelp, "")
		return m.sync(), nil
	case key.Matches(msg, m.keys.Updates):
		m = m.push(ScreenUpdates, "")
		m.updates = screens.NewUpdates()
		return m.sync(), nil
	case key.Matches(msg, m.keys.Account) && listScreen:
		m = m.push(ScreenAccount, "")
		m.acct = screens.NewAccount()
		return m.sync(), nil
	case key.Matches(msg, m.keys.All):
		if m.viewing != "" { // the INBOX tab has no All tasks
			if m.screen == ScreenAllTasks {
				m.screen = ScreenToday
			} else {
				m.screen = ScreenAllTasks
			}
		}
		return m.sync(), nil
	case isPerson:
		switch {
		case idx < len(m.members):
			m.viewing = m.members[idx].ID
		case idx == len(m.members):
			m.viewing = "" // INBOX tab
		}
		m.screen = ScreenToday // the web's tabs link to /day/:id: back to the day, not All tasks
		return m.sync(), nil
	}
	return m.updateList(msg)
}

// updateList feeds a key to the list underneath (Today, Inbox or All tasks)
// and acts on what it asks for.
func (m Model) updateList(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if key.Matches(msg, m.keys.Add) && !m.today.Typing() {
		m.qa = screens.NewQuickAdd(screens.QuickAddProps{
			Keys: m.keys, Theme: m.cfg.Theme, Members: m.members, Viewing: m.viewing,
			Timezone: m.household.Timezone, Now: m.cfg.Now(),
		})
		m.quickAddOpen = true
		return m.sync(), nil
	}
	var in screens.Intent
	m.today, in = m.today.Update(msg, m.keysNow())
	switch {
	case in.Toggle != nil:
		// Done is from the viewed member's side, as in DayView.tsx, so a
		// shared task toggles only that member's part.
		return m.toggle(*in.Toggle, m.viewing)
	case in.Claim != nil:
		return m.claim(*in.Claim)
	case in.Open != nil:
		return m.openTask(*in.Open, ScreenTask)
	case in.Edit != nil:
		return m.openTask(*in.Edit, ScreenEdit)
	}
	return m.sync(), nil
}

// updateUpdates handles a key on the Updates screen. esc marks everything
// seen and goes back; opening a task does not (App.tsx: only leaving the
// updates screen itself counts), so coming back finds the list intact.
func (m Model) updateUpdates(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}
	m.writeErr = ""
	var in screens.UpdatesIntent
	m.updates, in = m.updates.Update(msg, m.keys.For(keymap.CtxUpdates))
	switch {
	case in.Back:
		m = m.markSeen().pop()
	case in.Open != nil:
		return m.openTask(*in.Open, ScreenTask)
	case in.Claim != nil:
		return m.claim(*in.Claim)
	}
	return m.sync(), nil
}

// claim assigns the task to me. A task with a queued write cannot be claimed
// until it has synced (§5.4). A claim of a task nobody has yet carries an
// intent, so that the server's copy is checked first, live and when replayed:
// someone else's claim is not overwritten.
func (m Model) claim(tk domain.Task) (tea.Model, tea.Cmd) {
	if m.pendingWrites[tk.ID] {
		m.writeErr = "still syncing — try again in a moment"
		return m.sync(), nil
	}
	var in *writequeue.Intent
	if cur, ok := m.taskByID(tk.ID); ok && len(cur.Assignee) == 0 {
		in = &writequeue.Intent{Kind: writequeue.IntentClaim, Member: m.me}
	}
	return m.writePatch(tk, func(domain.Task) map[string]any { return domain.ClaimPatch(m.me) }, true, in)
}

// markSeen stamps lastSeen, in memory and, when there is a store, on disk. A
// store that cannot be written is reported; the stamp still holds for this
// run.
//
// The stamp is the newest `created` among the loaded tasks (the server's
// clock, the one the filter compares against), and only falls back to the
// local clock when no task has a parseable `created`. This deliberately
// improves on the web's Date.now(): with the two clocks minutes apart, a
// local-clock stamp loses tasks created just after it (server behind) or
// brings back ones already seen (server ahead). It never moves backwards.
func (m Model) markSeen() Model {
	stamp := m.lastSeen
	newest := int64(0)
	for _, t := range m.tasks {
		if at, ok := domain.ParsePBTime(t.Created); ok && at.UnixMilli() > newest {
			newest = at.UnixMilli()
		}
	}
	if newest == 0 {
		newest = m.cfg.Now().UnixMilli()
	}
	m.lastSeen = max(stamp, newest)
	if m.cfg.Seen != nil {
		if err := m.cfg.Seen.SetLastSeen(m.lastSeen); err != nil {
			m.writeErr = "could not remember what you have seen: " + domain.SanitizeText(err.Error())
		}
	}
	return m
}

// updateHelp handles a key on the Help screen: ? or esc close it, j/k scroll
// when the text is taller than the box.
func (m Model) updateHelp(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}
	km := m.keys.For(keymap.CtxHelp)
	switch {
	case key.Matches(msg, km.Help), key.Matches(msg, km.HelpEsc):
		m = m.pop()
	case key.Matches(msg, km.Up):
		m.today = m.today.ScrollHelp(-1)
	case key.Matches(msg, km.Down):
		m.today = m.today.ScrollHelp(1)
	case key.Matches(msg, km.Top):
		m.today = m.today.ScrollHelp(-1 << 20)
	case key.Matches(msg, km.Bot):
		m.today = m.today.ScrollHelp(1 << 20)
	}
	return m.sync(), nil
}

// keysNow is the keymap for the context the cursor is in (or the panel's).
func (m Model) keysNow() keymap.Map {
	switch {
	case m.quickAddOpen:
		return m.keys.For(keymap.CtxQuickAdd).WithRepeat(m.qa.Repeating())
	case m.screen == ScreenEdit:
		return m.keys.For(keymap.CtxEdit).WithEditNotes(m.edit.Field() == screens.QAFieldNotes)
	case m.screen == ScreenUpdates:
		return m.keys.For(keymap.CtxUpdates)
	case m.screen == ScreenHelp:
		return m.keys.For(keymap.CtxHelp).WithScroll(m.today.HelpOverflows())
	case m.screen == ScreenAccount:
		return m.accountKeys()
	case m.screen == ScreenNewContext:
		return m.newKeys()
	case m.screen == ScreenTask:
		ctx := keymap.CtxTask
		if m.task.Confirming() {
			ctx = keymap.CtxConfirm
		}
		km := m.keys.For(ctx)
		if tk, ok := m.taskByID(m.taskID); ok && ctx == keymap.CtxTask {
			km = km.WithClaim(screens.Claimable(tk)).WithToggle(screens.CanToggle(tk, m.me))
		}
		return km
	}
	return m.listKeys()
}

// listKeys is the keymap of the list underneath, whatever screen is on top.
func (m Model) listKeys() keymap.Map {
	if m.quickAddOpen {
		return m.keys.For(keymap.CtxQuickAdd).WithRepeat(m.qa.Repeating())
	}
	return m.keys.For(m.today.Context()).WithFilterOff(m.today.FilterApplied())
}

// listScreen is the list (Today or All tasks) the current screen sits on.
func (m Model) listScreen() Screen {
	if m.screen == ScreenToday || m.screen == ScreenAllTasks {
		return m.screen
	}
	for i := len(m.history) - 1; i >= 0; i-- {
		if h := m.history[i]; h == ScreenToday || h == ScreenAllTasks {
			return h
		}
	}
	return ScreenToday
}
func (m Model) taskByID(id domain.TaskID) (domain.Task, bool) {
	for _, t := range m.tasks {
		if t.ID == id {
			return t, true
		}
	}
	return domain.Task{}, false
}

// updateQuickAdd feeds a key to the open panel and acts on what it asks for.
func (m Model) updateQuickAdd(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}
	m.writeErr = ""
	var in screens.QAIntent
	m.qa, in = m.qa.Update(msg, m.keys.For(keymap.CtxQuickAdd))
	switch {
	case in.Cancel:
		m.quickAddOpen = false
	case in.Submit != nil:
		return m.create(*in.Submit)
	}
	return m.sync(), nil
}

// create is quick add's optimistic path. The panel closes at once and a
// temporary task (temp id, created_by me, so it buckets like the real one
// will) is shown; the POST runs as a command. taskCreatedMsg swaps in the
// server's record, createFailedMsg removes the temporary one. Until then the
// temporary task has an inflight entry, so toggle and claim leave it alone,
// and a reload keeps it (see tasksLoadedMsg) rather than dropping it.
func (m Model) create(in domain.QuickAddInput) (tea.Model, tea.Cmd) {
	w := m.cfg.Write
	if w == nil {
		m.qa = m.qa.SetMessage("read-only: not saved")
		return m.sync(), nil
	}
	payload, err := domain.QuickAddPayload(in, m.household.Timezone, m.cfg.Now())
	if err != nil { // the panel checks first; this is a safety net
		m.qa = m.qa.SetMessage(err.Error())
		return m.sync(), nil
	}
	id := m.cfg.NewID() // the record's id, from the start: the POST sends it too
	payload["id"] = id
	tmp := domain.NewTaskFromPayload(id, m.household.ID, m.me, payload)
	m.tasks = append(append([]domain.Task(nil), m.tasks...), tmp)
	m = m.setInflight(id, payload).setCreating(id, true)
	m.quickAddOpen = false
	m = m.sync()
	m.today, _ = m.today.Reveal(id) // the cursor goes to it, if this view shows it
	cmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		defer cancel()
		saved, err := w.CreateTask(ctx, payload)
		if err == nil && saved.ID == "" {
			err = errors.New("the server returned no record")
		}
		if err != nil {
			return createFailedMsg{tmpID: id, payload: payload, err: err}
		}
		return taskCreatedMsg{tmpID: id, task: saved}
	}
	return m, cmd
}

// setCreating returns m with id added to (or removed from) the set of
// unsettled creates, copying the map.
func (m Model) setCreating(id domain.TaskID, on bool) Model {
	next := make(map[domain.TaskID]bool, len(m.creating)+1)
	for k, v := range m.creating {
		if k != id {
			next[k] = v
		}
	}
	if on {
		next[id] = true
	}
	m.creating = next
	return m
}

// swapCreated replaces the temporary task with the server's record, in the
// same place. If a reload already delivered that record, the temporary one
// is simply dropped and the loaded one updated, so there is never a copy too
// many.
func (m Model) swapCreated(tmpID domain.TaskID, saved domain.Task) Model {
	known := hasTask(m.tasks, saved.ID) && saved.ID != tmpID
	out := make([]domain.Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		switch {
		case t.ID == tmpID && !known:
			out = append(out, saved)
		case t.ID == tmpID:
			// dropped: the loaded copy takes the saved fields below
		case t.ID == saved.ID:
			out = append(out, saved)
		default:
			out = append(out, t)
		}
	}
	m.tasks = out
	return m
}

func hasTask(ts []domain.Task, id domain.TaskID) bool {
	for _, t := range ts {
		if t.ID == id {
			return true
		}
	}
	return false
}

func withoutTask(ts []domain.Task, id domain.TaskID) []domain.Task {
	out := make([]domain.Task, 0, len(ts))
	for _, t := range ts {
		if t.ID != id {
			out = append(out, t)
		}
	}
	return out
}

// writePatch is the optimistic path: the patch (built from the local copy) is
// applied to the model's task at once, the write runs as a command, and
// writeFailedMsg undoes it. A task with a write already in flight is left
// alone until that settles.
//
// A multi-assign toggle sends the whole completed_by list, so building it
// from a stale local copy would wipe other people's completions. With fresh
// set, the command first GETs the server's record and builds the real patch
// from that, in the same command as the PATCH. An edit's patch carries no
// list built from local state, so it passes fresh=false and skips that GET.
func (m Model) writePatch(task domain.Task, build func(domain.Task) map[string]any, fresh bool, intent *writequeue.Intent) (tea.Model, tea.Cmd) {
	if _, busy := m.inflight[task.ID]; busy {
		return m.sync(), nil
	}
	w := m.cfg.Write
	if w == nil {
		m.writeErr = "read-only: not saved"
		return m.sync(), nil
	}
	// Use the model's own copy as "before": the cursor's copy may be stale.
	before := task
	for _, t := range m.tasks {
		if t.ID == task.ID {
			before = t
			break
		}
	}
	patch := build(before)
	m = m.replaceTask(domain.ApplyPatch(before, patch))
	if m.pendingWrites[task.ID] {
		// An older write to this task is still queued: queue this one behind
		// it, so the server sees them in the order they were made.
		var ok bool
		if m, ok = m.queueUpdate(before, patch, intent); !ok {
			m = m.replaceTask(before)
			return m.sync(), nil
		}
		m, drain := m.startDrainIfOnline()
		return m.sync(), drain
	}
	m = m.setInflight(task.ID, patch)
	cmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		defer cancel()
		send := patch
		if intent != nil && intent.Kind == writequeue.IntentClaim {
			server, err := w.GetTask(ctx, before.ID)
			if err != nil {
				return writeFailedMsg{before: before, patch: patch, err: err, intent: intent}
			}
			server = domain.SanitizeTask(server)
			if len(server.Assignee) == 1 && server.Assignee[0] == intent.Member {
				return taskSavedMsg{task: server} // already mine
			}
			if len(server.Assignee) > 0 {
				return writeFailedMsg{before: before, patch: patch, err: claimedError{By: server.Assignee}}
			}
		}
		if fresh && intent != nil && intent.Kind == writequeue.IntentToggle {
			server, err := w.GetTask(ctx, before.ID)
			if err != nil {
				return writeFailedMsg{before: before, patch: patch, err: err, intent: intent}
			}
			send = build(domain.SanitizeTask(server))
		}
		saved, err := w.UpdateTask(ctx, before.ID, send)
		if err != nil {
			return writeFailedMsg{before: before, patch: patch, err: err, intent: intent}
		}
		if saved.ID == "" {
			saved = domain.ApplyPatch(before, send)
		}
		return taskSavedMsg{task: saved}
	}
	return m.sync(), cmd
}

// setInflight returns m with id's in-flight patch set (nil removes it),
// copying the map.
func (m Model) setInflight(id domain.TaskID, patch map[string]any) Model {
	next := make(map[domain.TaskID]map[string]any, len(m.inflight)+1)
	for k, v := range m.inflight {
		if k != id {
			next[k] = v
		}
	}
	if patch != nil {
		next[id] = patch
	}
	m.inflight = next
	return m
}

// replaceTask swaps the task with the same id for t, copying the slice so
// earlier copies of the model never see the change.
func (m Model) replaceTask(t domain.Task) Model {
	tasks := append([]domain.Task(nil), m.tasks...)
	for i := range tasks {
		if tasks[i].ID == t.ID {
			tasks[i] = t
			break
		}
	}
	m.tasks = tasks
	return m
}

// loadErrorText is why nothing could be shown: no server and nothing cached.
func loadErrorText(err error) string {
	if pbapi.IsNetworkFailure(err) {
		return offlineText
	}
	return domain.SanitizeText(err.Error())
}

// startDrainIfOnline starts a drain right away unless the server is known to
// be unreachable (then the next tick tries).
func (m Model) startDrainIfOnline() (Model, tea.Cmd) {
	if m.offline {
		return m, nil
	}
	return m.startDrain()
}

// writeErrorText is the one-line error for a failed write. A network failure
// only gets here when the queue itself could not be written.
func writeErrorText(err error) string {
	if pbapi.IsNetworkFailure(err) {
		return "offline — not saved"
	}
	return "could not save: " + domain.SanitizeText(err.Error())
}

// deleteErrorText is the one-line error for a failed delete.
func deleteErrorText(err error) string {
	if pbapi.IsNetworkFailure(err) {
		return "offline — not deleted"
	}
	return "could not delete: " + domain.SanitizeText(err.Error())
}

// setDeleting returns m with id added to (or removed from) the set of
// unsettled deletes, copying the map.
func (m Model) setDeleting(id domain.TaskID, on bool) Model {
	next := make(map[domain.TaskID]bool, len(m.deleting)+1)
	for k, v := range m.deleting {
		if k != id {
			next[k] = v
		}
	}
	if on {
		next[id] = true
	}
	m.deleting = next
	return m
}

// sync pushes shared state into the active screen. A Task or Edit screen
// whose task is gone (deleted here, or removed by a reload) is left first.
func (m Model) sync() Model {
	m = m.leaveIfGone()
	// UpdatesContext.newTasks: recomputed whenever the data or lastSeen moved.
	m.newSince = domain.NewTasksFor(m.tasks, m.me, m.lastSeen)
	if m.screen == ScreenConnect {
		m.connect = m.connect.SetKeys(m.keys)
		m.connect = m.connect.SetLayout(m.width, m.height, "") // the size first: the keys depend on what fits
		m.connect = m.connect.SetLayout(m.width, m.height, m.footerFor(m.connectKeys()))
		if m.connNew {
			m.newctx = m.newctx.SetProps(m.newProps())
		}
	}
	var qa *screens.QuickAdd
	if m.quickAddOpen {
		q := m.qa.SetWidth(m.width).SetNow(m.now)
		qa = &q
	}
	m.today = m.today.SetProps(screens.Props{
		Keys:        m.keys,
		Theme:       m.cfg.Theme,
		Members:     m.members,
		Tasks:       m.tasks,
		Timezone:    m.household.Timezone,
		ZoneInvalid: m.zoneInvalid,
		Me:          m.me,
		Viewing:     m.viewing,
		Now:         m.now,
		Width:       m.width,
		Height:      m.height,
		Footer:      m.today.Footer(),
		Status:      m.status(),
		QuickAdd:    qa,
		All:         m.listScreen() == ScreenAllTasks && m.viewing != "",
		NewCount:    len(m.newSince),
		HelpOpen:    m.screen == ScreenHelp,
		HelpCols:    screens.HelpColumnsFrom(m.keys),
		Pending:     m.pendingWrites,
		Offline:     m.offline,
		Context:     m.headerContext(),
	})
	// The footer depends on the cursor's context, which SetProps may have
	// just changed (a drawer that emptied gives the cursor back).
	foot := m.listKeys()
	if m.screen == ScreenHelp {
		foot = m.keysNow()
	}
	m.today = m.today.SetFooter(m.footerFor(foot))
	if m.screen == ScreenHelp { // the footer may need `j/k scroll` now that the box has its size
		m.today = m.today.SetFooter(m.footerFor(m.keysNow()))
	}
	switch m.screen {
	case ScreenUpdates:
		m.updates = m.updates.SetProps(screens.UpdatesProps{
			Keys: m.keys, Theme: m.cfg.Theme, Members: m.members, Tasks: m.newSince, Timezone: m.household.Timezone,
			Me: m.me, Now: m.now, Crumb: m.crumb(), Width: m.width, Height: m.height,
			Footer: m.footerFor(m.keysNow()), Status: m.status(), Pending: m.pendingWrites,
		})
	case ScreenTask:
		if tk, ok := m.taskByID(m.taskID); ok {
			m.task = m.task.SetProps(screens.TaskProps{
				Keys: m.keys, Theme: m.cfg.Theme, Members: m.members, Task: tk, Timezone: m.household.Timezone,
				Me: m.me, Viewing: m.viewing, Now: m.now, Width: m.width, Height: m.height,
				Footer: m.footerFor(m.keysNow()), Status: m.status(),
			})
		}
	case ScreenAccount:
		m.acct = m.acct.SetProps(m.accountProps())
	case ScreenNewContext:
		m.newctx = m.newctx.SetProps(m.newProps())
	case ScreenEdit:
		date := strings.ToUpper(m.now.In(m.location()).Format("Mon 2 Jan"))
		m.edit = m.edit.SetLayout(m.width, m.height, m.footerFor(m.keysNow()), m.status(), date)
	}
	return m
}

// location is the space's zone (UTC if it does not load).
func (m Model) location() *time.Location {
	loc, err := domain.LoadHouseholdLocation(m.household.Timezone)
	if err != nil || loc == nil {
		return time.UTC
	}
	return loc
}

// footerFor renders the help line for km. It drops the least important items
// until it fits the width. (The full key list is the Help screen's.)
func (m Model) footerFor(km keymap.Map) string {
	measure := m.help
	measure.Width = 0
	return m.help.ShortHelpView(km.Short(func(bs []key.Binding) bool {
		return m.width <= 0 || lipgloss.Width(measure.ShortHelpView(bs)) <= m.width
	}))
}

// status is the one-line error shown above the footer when a refresh fails
// after data was already loaded; the data stays on screen.
func (m Model) status() string {
	if m.writeErr != "" {
		return m.writeErr
	}
	if m.syncBlocked {
		return authExpiredText
	}
	if m.rtAuth {
		return realtimeAuthText
	}
	if m.loaded && m.err != nil {
		return "could not refresh: " + domain.SanitizeText(m.err.Error())
	}
	return ""
}

// View implements tea.Model.
func (m Model) View() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	th := m.cfg.Theme
	if m.width < screens.MinWidth || m.height < screens.MinHeight {
		return screens.TooSmallView(m.width, m.height)
	}
	if m.screen == ScreenConnect {
		if m.connNew {
			return m.newctx.View()
		}
		return m.connect.View()
	}
	switch {
	case m.err != nil && !m.loaded:
		box := widgets.Box{
			Label: "COULD NOT LOAD", Hint: m.keys.Label("quit") + " quit", HintBottom: true, Focused: true,
			Width: m.width, Body: "  " + lipgloss.NewStyle().Foreground(th.Late).Render(loadErrorText(m.err)),
		}
		return box.Render(th)
	case !m.loaded:
		return th.Muted.Render("Loading…")
	}
	switch m.screen {
	case ScreenTask:
		return m.task.View()
	case ScreenEdit:
		return m.edit.View()
	case ScreenUpdates:
		return m.updates.View()
	case ScreenAccount:
		return m.acct.View()
	case ScreenNewContext:
		return m.newctx.View()
	default:
		return m.today.View()
	}
}

// ---- Task and Edit screens (§5.6) ----------------------------------------

// push opens a screen on top of the current one; esc comes back. id is the
// task a Task or Edit screen shows.
func (m Model) push(s Screen, id domain.TaskID) Model {
	m.history = append(append([]Screen(nil), m.history...), m.screen)
	m.screen = s
	if s == ScreenTask || s == ScreenEdit {
		m.taskID = id
	}
	return m
}

// pop goes back to the screen that opened this one (navigate(-1)).
func (m Model) pop() Model {
	if n := len(m.history); n > 0 {
		m.screen = m.history[n-1]
		m.history = append([]Screen(nil), m.history[:n-1]...)
	} else {
		m.screen = ScreenToday
	}
	return m
}

// leaveIfGone pops Task / Edit screens whose task no longer exists.
func (m Model) leaveIfGone() Model {
	for (m.screen == ScreenTask || m.screen == ScreenEdit) && !hasTask(m.tasks, m.taskID) {
		m = m.pop()
	}
	return m
}

// crumb is the header breadcrumb's first part: "MY DAY /", "ALEX'S DAY /" or
// "INBOX /".
func (m Model) crumb() string {
	if m.viewing == "" {
		return "INBOX /"
	}
	if m.viewing == m.me {
		return screens.Whose("", true) + " DAY /"
	}
	for _, mb := range m.members {
		if mb.ID == m.viewing {
			return screens.Whose(mb.Name, false) + " DAY /"
		}
	}
	return "?'S DAY /"
}

// openTask opens the Task (to ScreenTask) or Edit (ScreenEdit) screen for a
// task. A task that is not saved yet cannot be opened.
func (m Model) openTask(t domain.Task, to Screen) (tea.Model, tea.Cmd) {
	tk, ok := m.taskByID(t.ID)
	if !ok || m.creating[tk.ID] {
		return m.sync(), nil
	}
	crumb := m.crumb()
	if m.screen == ScreenTask {
		crumb += " TASK /"
	}
	m = m.push(to, tk.ID)
	switch to {
	case ScreenTask:
		m.task = screens.NewTaskScreen()
	case ScreenEdit:
		m.edit = screens.NewEditScreen(screens.EditProps{
			Keys: m.keys, Theme: m.cfg.Theme, Members: m.members, Task: tk, Timezone: m.household.Timezone,
			Now: m.cfg.Now(), Crumb: crumb,
		})
	}
	return m.sync(), nil
}

func (m Model) updateTask(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}
	m.writeErr = ""
	tk, ok := m.taskByID(m.taskID)
	if !ok {
		return m.sync(), nil
	}
	var in screens.TaskIntent
	m.task, in = m.task.Update(msg, m.keysNow())
	switch {
	case in.Back:
		m = m.pop()
	case in.Toggle: // same path as Today's space, from the viewer's side (TaskPage.tsx)
		return m.toggle(tk, m.me)
	case in.Claim:
		return m.claim(tk)
	case in.Edit:
		return m.openTask(tk, ScreenEdit)
	case in.Delete:
		return m.deleteTask(tk)
	}
	return m.sync(), nil
}

// toggle flips done for who (see Today's space).
func (m Model) toggle(tk domain.Task, who domain.MemberID) (tea.Model, tea.Cmd) {
	done := !domain.IsTaskDoneFor(tk, who)
	now := m.cfg.Now()
	var in *writequeue.Intent
	if len(tk.Assignee) > 1 { // the patch carries a list built from what we know: queue the intent
		in = &writequeue.Intent{Kind: writequeue.IntentToggle, Member: who, Done: done, At: domain.ISOUTC(now)}
	}
	return m.writePatch(tk, func(t domain.Task) map[string]any {
		return domain.ToggleDoneForPatch(t, who, done, now)
	}, true, in)
}

func (m Model) updateEdit(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}
	m.writeErr = ""
	var in screens.EditIntent
	m.edit, in = m.edit.Update(msg, m.keys.For(keymap.CtxEdit))
	switch {
	case in.Cancel:
		m = m.pop()
	case in.EditNotes:
		return m.openEditor()
	case in.Save:
		return m.saveEdit(in.Patch)
	}
	return m.sync(), nil
}

// saveEdit sends the changed fields through the optimistic write path and
// goes back to where Edit was opened from.
func (m Model) saveEdit(patch map[string]any) (tea.Model, tea.Cmd) {
	tk, ok := m.taskByID(m.taskID)
	switch {
	case !ok:
		return m.sync(), nil
	case len(patch) == 0: // nothing changed
		return m.pop().sync(), nil
	case m.cfg.Write == nil:
		m.edit = m.edit.SetMessage("read-only: not saved")
		return m.sync(), nil
	}
	if _, busy := m.inflight[tk.ID]; busy {
		m.edit = m.edit.SetMessage("still saving: try again")
		return m.sync(), nil
	}
	m = m.pop()
	return m.writePatch(tk, func(domain.Task) map[string]any { return patch }, false, nil)
}

// deleteTask is the optimistic delete: the task leaves the list at once, the
// DELETE runs as a command, and deleteFailedMsg puts it back. Until it
// settles the task has inflight and deleting entries, so a reload does not
// bring it back and nothing else writes to it.
func (m Model) deleteTask(tk domain.Task) (tea.Model, tea.Cmd) {
	w := m.cfg.Write
	if w == nil {
		m.writeErr = "read-only: not deleted"
		return m.sync(), nil
	}
	if _, busy := m.inflight[tk.ID]; busy {
		m.writeErr = "still saving: try again"
		return m.sync(), nil
	}
	idx := 0
	for i, t := range m.tasks {
		if t.ID == tk.ID {
			idx, tk = i, t
			break
		}
	}
	if m.queuedCreate(tk.ID) && !m.draining {
		// Its create never left this machine: forget it and everything queued
		// after it, and send nothing. (While a drain runs the create may be in
		// flight, so then the delete is queued behind it instead.)
		if _, err := m.queue.Cancel(tk.ID); err == nil {
			m.tasks = withoutTask(m.tasks, tk.ID)
			return m.refreshQueue().pop().sync(), nil
		}
	}
	if m.pendingWrites[tk.ID] { // behind an older queued write: queue the delete, in order
		var ok bool
		if m, ok = m.enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: tk.ID, Prior: &tk}); !ok {
			return m.sync(), nil
		}
		m.tasks = withoutTask(m.tasks, tk.ID)
		m, drain := m.startDrainIfOnline()
		return m.pop().sync(), drain
	}
	m.tasks = withoutTask(m.tasks, tk.ID)
	m = m.setInflight(tk.ID, map[string]any{"deleted": true}).setDeleting(tk.ID, true)
	m = m.pop().sync() // back to the list: leaveIfGone would do it too
	valid, renew := m.cfg.TokenOK, m.cfg.Renew
	cmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		defer cancel()
		// 404: someone else deleted it first, which is what was wanted (as in the
		// queue drain), unless the session is not known to be good: an expired
		// token is anonymous to PocketBase and answers 404 too.
		err := w.DeleteTask(ctx, tk.ID)
		if err != nil && isNotFound(err) {
			if out, bad := taskops.NotSure(ctx, taskops.SessionCheck(valid, renew)); bad {
				err = out.Err
			} else {
				err = nil
			}
		}
		if err != nil {
			return deleteFailedMsg{task: tk, index: idx, err: err}
		}
		return taskDeletedMsg{id: tk.ID}
	}
	return m, cmd
}

// ---- notes in $EDITOR ------------------------------------------------------

// notesEditorCmd prepares ctrl+e: a 0600 temp file in dir holding notes, and
// the command that opens it in $EDITOR (else $VISUAL, else vi). getenv is
// os.Getenv; an editor setting with arguments ("code -w") is split on
// spaces. The caller removes the file; on error nothing is left behind.
func notesEditorCmd(getenv func(string) string, dir, notes string) (*exec.Cmd, string, error) {
	editor := strings.TrimSpace(getenv("EDITOR"))
	if editor == "" {
		editor = strings.TrimSpace(getenv("VISUAL"))
	}
	if editor == "" {
		editor = "vi"
	}
	f, err := os.CreateTemp(dir, "vandag-notes-*.md") // created 0600
	if err != nil {
		return nil, "", err
	}
	path := f.Name()
	fail := func(err error) (*exec.Cmd, string, error) {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, "", err
	}
	if err := f.Chmod(0o600); err != nil {
		return fail(err)
	}
	if notes != "" {
		if _, err := f.WriteString(strings.TrimRight(notes, "\n") + "\n"); err != nil {
			return fail(err)
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return nil, "", err
	}
	parts, err := splitWords(editor)
	if err != nil || len(parts) == 0 {
		_ = os.Remove(path)
		return nil, "", fmt.Errorf("cannot parse $EDITOR %q", editor)
	}
	return exec.Command(parts[0], append(parts[1:], path)...), path, nil
}

// openEditor hands the notes to $EDITOR through tea.ExecProcess; the result
// comes back as editorFinishedMsg.
func (m Model) openEditor() (tea.Model, tea.Cmd) {
	cmd, path, err := notesEditorCmd(os.Getenv, "", m.edit.Notes())
	if err != nil {
		m.edit = m.edit.SetMessage("editor: " + err.Error())
		return m.sync(), nil
	}
	return m.sync(), tea.ExecProcess(cmd, func(err error) tea.Msg {
		return editorFinishedMsg{path: path, err: err}
	})
}

// machineZone is the zone that stands in for a space with none set.
func (c Config) machineZone() string {
	if c.Zone != "" {
		return c.Zone
	}
	return domain.LocalZone()
}
