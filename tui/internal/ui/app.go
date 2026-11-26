// Package ui is the root bubbletea model of vandag-tui: the screen stack,
// shared state, loading and the clock. Rendering of each screen lives in
// ui/screens; palette in ui/style; bindings in ui/keymap.
package ui

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/ui/widgets"
)

// Screen identifies the active screen (§3). Only Today exists so far.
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
)

// Data is one successful load.
type Data struct {
	Members   []domain.Member
	Tasks     []domain.Task
	Household domain.Household
}

// Loader fetches Data. It is injected so tests never touch the network.
type Loader func(ctx context.Context) (Data, error)

// APILoader loads members, tasks and the household through pbapi.
func APILoader(c *pbapi.Client, household domain.HouseholdID) Loader {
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

// Writer saves a task change. It is injected so tests never touch the network
// and --demo can keep its data in memory.
type Writer interface {
	// GetTask fetches the server's current copy of a task.
	GetTask(ctx context.Context, id string) (domain.Task, error)
	// UpdateTask applies a PATCH body (see domain.ToggleDoneForPatch,
	// domain.ClaimPatch) to a task and returns the saved record.
	UpdateTask(ctx context.Context, id string, patch map[string]any) (domain.Task, error)
	// CreateTask POSTs a body from domain.QuickAddPayload / NewTaskPayload and
	// returns the saved record. The client never sends household or
	// created_by; the server stamps them.
	CreateTask(ctx context.Context, payload map[string]any) (domain.Task, error)
}

// APIWriter is the Writer that talks to PocketBase through pbapi.
type APIWriter struct{ C *pbapi.Client }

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

// writeTimeout bounds one write. Until the offline queue exists (step 8) a
// timeout is reported like any other network failure.
const writeTimeout = 20 * time.Second

// Config is everything New needs. Now, Load and Write are injected for tests.
type Config struct {
	Me    domain.MemberID
	Load  Loader
	Write Writer           // nil = read-only: changes are refused with a message
	Now   func() time.Time // default time.Now
	Theme *style.Theme     // default style.Dark()
}

// Messages (§3).
type (
	tasksLoadedMsg Data
	apiErrorMsg    struct{ err error }
	tickMsg        time.Time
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
		tmpID domain.TaskID
		err   error
	}
	// writeFailedMsg says a write failed; before is the task to restore.
	writeFailedMsg struct {
		before domain.Task
		patch  map[string]any // the optimistic patch; only its keys are restored
		err    error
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
	me        domain.MemberID
	viewing   domain.MemberID // "" = inbox tab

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
	tmpSeq   int

	keys   keymap.Map
	help   help.Model
	now    time.Time
	width  int
	height int

	today screens.Today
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
	return Model{
		cfg:      cfg,
		screen:   ScreenToday,
		me:       cfg.Me,
		viewing:  cfg.Me,
		keys:     keymap.Default(3),
		inflight: map[domain.TaskID]map[string]any{},
		creating: map[domain.TaskID]bool{},
		help:     h,
		now:      cfg.Now(),
	}
}

// Init starts the load and the minute clock.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.loadCmd(), tickCmd())
}

func (m Model) loadCmd() tea.Cmd {
	load := m.cfg.Load
	return func() tea.Msg {
		if load == nil {
			return apiErrorMsg{err: context.Canceled}
		}
		d, err := load(context.Background())
		if err != nil {
			return apiErrorMsg{err: err}
		}
		return tasksLoadedMsg(d)
	}
}

func tickCmd() tea.Cmd {
	return tea.Tick(time.Minute, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.help.Width = msg.Width
		return m.sync(), nil

	case tasksLoadedMsg:
		old := m.tasks
		m.members, m.household = msg.Members, msg.Household
		m.tasks = append([]domain.Task(nil), msg.Tasks...)
		for _, t := range old { // a create that has not settled stays visible, once
			if m.creating[t.ID] && !hasTask(m.tasks, t.ID) {
				m.tasks = append(m.tasks, t)
			}
		}
		for id, patch := range m.inflight { // keep unsettled writes visible
			for i := range m.tasks {
				if m.tasks[i].ID == id {
					m.tasks[i] = domain.ApplyPatch(m.tasks[i], patch)
				}
			}
		}
		m.loaded, m.err = true, nil
		m.now = m.cfg.Now()
		m.keys = keymap.Default(len(m.members) + 1)
		return m.sync(), nil

	case apiErrorMsg:
		m.err = msg.err
		return m.sync(), nil

	case tickMsg:
		m.now = m.cfg.Now()
		return m.sync(), tickCmd()

	case taskSavedMsg:
		m = m.setInflight(msg.task.ID, nil)
		// The server's record replaces the optimistic one.
		m = m.replaceTask(msg.task)
		return m.sync(), nil

	case taskCreatedMsg:
		onIt := m.today.CursorID() == msg.tmpID
		m = m.setInflight(msg.tmpID, nil).setCreating(msg.tmpID, false)
		m = m.swapCreated(msg.tmpID, msg.task)
		m = m.sync()
		if onIt { // the cursor follows the task from its temporary id to the real one
			m.today, _ = m.today.Reveal(msg.task.ID)
		}
		return m, nil

	case createFailedMsg:
		m = m.setInflight(msg.tmpID, nil).setCreating(msg.tmpID, false)
		m.tasks = withoutTask(m.tasks, msg.tmpID)
		m.writeErr = writeErrorText(msg.err)
		return m.sync(), nil

	case writeFailedMsg:
		m = m.setInflight(msg.before.ID, nil)
		// Undo only what the patch touched: a reload may have changed other
		// fields of the task in the meantime.
		for _, cur := range m.tasks {
			if cur.ID == msg.before.ID {
				m = m.replaceTask(domain.ApplyPatch(cur, domain.RestorePatch(msg.before, msg.patch)))
				break
			}
		}
		m.writeErr = writeErrorText(msg.err)
		return m.sync(), nil

	case tea.KeyMsg:
		return m.updateKey(msg)
	}
	return m, nil
}

func (m Model) updateKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.quickAddOpen { // the panel owns every key, q included; only ctrl+c still quits
		return m.updateQuickAdd(msg)
	}
	if key.Matches(msg, m.keys.Quit) {
		return m, tea.Quit
	}
	if !m.loaded {
		return m, nil
	}
	m.writeErr = "" // any key acknowledges the last write error
	switch {
	case key.Matches(msg, m.keys.Help):
		m.help.ShowAll = !m.help.ShowAll
		return m.sync(), nil
	case key.Matches(msg, m.keys.Person):
		idx := int(msg.String()[0] - '1') // keys are "1".."9"
		switch {
		case idx < len(m.members):
			m.viewing = m.members[idx].ID
		case idx == len(m.members):
			m.viewing = "" // INBOX tab
		}
		return m.sync(), nil
	}
	if m.screen == ScreenToday && key.Matches(msg, m.keys.Add) {
		m.help.ShowAll = false
		m.qa = screens.NewQuickAdd(screens.QuickAddProps{
			Theme: m.cfg.Theme, Members: m.members, Viewing: m.viewing,
			Timezone: m.household.Timezone, Now: m.cfg.Now(),
		})
		m.quickAddOpen = true
		return m.sync(), nil
	}
	if m.screen == ScreenToday {
		var in screens.Intent
		m.today, in = m.today.Update(msg, m.keysNow())
		switch {
		case in.Toggle != nil:
			// Done is from the viewed member's side, as in DayView.tsx, so a
			// shared task toggles only that member's part.
			done := !domain.IsTaskDoneFor(*in.Toggle, m.viewing)
			now, who := m.cfg.Now(), m.viewing
			return m.write(*in.Toggle, func(t domain.Task) map[string]any {
				return domain.ToggleDoneForPatch(t, who, done, now)
			})
		case in.Claim != nil:
			return m.write(*in.Claim, func(domain.Task) map[string]any { return domain.ClaimPatch(m.me) })
		}
	}
	return m.sync(), nil
}

// keysNow is the keymap for the context the cursor is in (or the panel's).
func (m Model) keysNow() keymap.Map {
	if m.quickAddOpen {
		return m.keys.For(keymap.CtxQuickAdd)
	}
	return m.keys.For(m.today.Context())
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
	m.tmpSeq++
	id := fmt.Sprintf("tmp-%d", m.tmpSeq)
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
			return createFailedMsg{tmpID: id, err: err}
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
	known := hasTask(m.tasks, saved.ID)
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

// write is the optimistic path: the patch (built from the local copy) is
// applied to the model's task at once, the write runs as a command, and
// writeFailedMsg undoes it. A task with a write already in flight is left
// alone until that settles.
//
// A multi-assign toggle sends the whole completed_by list, so building it
// from a stale local copy would wipe other people's completions. For those
// tasks the command first GETs the server's record and builds the real patch
// from that, in the same command as the PATCH.
func (m Model) write(task domain.Task, build func(domain.Task) map[string]any) (tea.Model, tea.Cmd) {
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
	m = m.setInflight(task.ID, patch)
	cmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		defer cancel()
		send := patch
		if len(before.Assignee) > 1 {
			fresh, err := w.GetTask(ctx, before.ID)
			if err != nil {
				return writeFailedMsg{before: before, patch: patch, err: err}
			}
			send = build(fresh)
		}
		saved, err := w.UpdateTask(ctx, before.ID, send)
		if err != nil {
			return writeFailedMsg{before: before, patch: patch, err: err}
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

// writeErrorText is the one-line error for a failed write. Until the offline
// queue exists (step 8), a network failure is simply not saved.
func writeErrorText(err error) string {
	if pbapi.IsNetworkFailure(err) {
		return "offline — not saved"
	}
	return "could not save: " + err.Error()
}

// sync pushes shared state into the active screen.
func (m Model) sync() Model {
	var qa *screens.QuickAdd
	if m.quickAddOpen {
		q := m.qa.SetWidth(m.width)
		qa = &q
	}
	m.today = m.today.SetProps(screens.Props{
		Theme:    m.cfg.Theme,
		Members:  m.members,
		Tasks:    m.tasks,
		Timezone: m.household.Timezone,
		Me:       m.me,
		Viewing:  m.viewing,
		Now:      m.now,
		Width:    m.width,
		Height:   m.height,
		Footer:   m.today.Footer(),
		Status:   m.status(),
		QuickAdd: qa,
	})
	// The footer depends on the cursor's context, which SetProps may have
	// just changed (a drawer that emptied gives the cursor back).
	m.today = m.today.SetFooter(m.footer())
	return m
}

// footer renders the help line(s) for the current context. The short form
// drops the least important items until it fits the width.
func (m Model) footer() string {
	km := m.keysNow()
	if m.help.ShowAll && !m.quickAddOpen {
		return m.help.FullHelpView(km.FullHelp())
	}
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
	if m.loaded && m.err != nil {
		return "could not refresh: " + m.err.Error()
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
	switch {
	case m.err != nil && !m.loaded:
		box := widgets.Box{
			Label: "COULD NOT LOAD", Hint: "q quit", HintBottom: true, Focused: true,
			Width: m.width, Body: "  " + lipgloss.NewStyle().Foreground(th.Late).Render(m.err.Error()),
		}
		return box.Render(th)
	case !m.loaded:
		return th.Muted.Render("Loading…")
	}
	switch m.screen {
	default:
		return m.today.View()
	}
}
