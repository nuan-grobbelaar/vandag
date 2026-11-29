package ui

// Realtime (§7, step 9): the TUI's port of DataContext's subscriptions. The
// stream (pbapi.Realtime) runs in its own goroutine and its events reach the
// model through a command that waits on the channel and hands one over at a
// time (so the model never shares state with the goroutine, and tests can feed
// the messages in directly).
//
// What it does, against the web:
//
//   - A create/update/delete of a task or a member is reconciled into the lists
//     exactly as DataContext's reconcile does: a create of a known id is
//     ignored, an update of an unknown id is ignored, a delete removes. Members
//     are re-sorted by their sort field (stable, a missing sort is 0). Any
//     event also clears the OFFLINE marker (setOffline(false)).
//   - What the web does not need, the TUI must: an update does not clobber a
//     change that is still queued or in flight (the same layering applyData
//     uses for a load), and a delete of a task that has queued or in-flight
//     changes just removes it: the queue entry stays and is settled at drain
//     (a 404 is "was deleted on the server"), like the reload path.
//   - A (re)connect reloads everything. The web does not (its stream is a
//     browser EventSource and it only resyncs on `online` and tab visibility),
//     but events can be lost while the stream is down or before it is up, and
//     the TUI has no visibility event, so this is its resync.
//   - A lost stream also reloads, as a probe: a failure of that load is what
//     turns on the OFFLINE marker, and the reload after the reconnect turns it
//     off. The stream's own loss never shows OFFLINE by itself.
//   - Ordering: the stream is started after the first load answered (like
//     start() in DataContext, which subscribes after the first resync even if
//     it failed), so it never races the first fetch for the model.

import (
	"encoding/json"
	"sort"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/writequeue"
)

// Realtime messages.
type (
	// realtimeStartedMsg carries the channel of a stream that was just opened.
	realtimeStartedMsg struct {
		ch <-chan pbapi.Event
		// epoch is the stream epoch when it was asked for; a stream of an
		// account that has since been replaced is ignored.
		epoch int64
	}
	// realtimeEventMsg is one create/update/delete of a record.
	realtimeEventMsg struct {
		collection, action string
		record             json.RawMessage
	}
	// realtimeConnectedMsg: the stream is up (again): reload.
	realtimeConnectedMsg struct{}
	// realtimeDisconnectedMsg: the stream was lost; it keeps retrying itself.
	realtimeDisconnectedMsg struct{ err error }
	// realtimeAuthMsg: the server refused the subscription; the stream is done.
	realtimeAuthMsg struct{ err error }
	// realtimeClosedMsg: the channel closed (the program is ending, or the
	// stream was replaced). ch is the channel that closed; nil = the current one.
	realtimeClosedMsg struct{ ch <-chan pbapi.Event }
)

const realtimeAuthText = "live updates off: sign-in refused — run vandag-tui login"

// goneLimit bounds the remembered deleted ids.
const goneLimit = 512

// batch is tea.Batch that stays nil when there is nothing to run.
func batch(cmds ...tea.Cmd) tea.Cmd {
	var out []tea.Cmd
	for _, c := range cmds {
		if c != nil {
			out = append(out, c)
		}
	}
	switch len(out) {
	case 0:
		return nil
	case 1:
		return out[0]
	}
	return tea.Batch(out...)
}

// startRealtime asks for the stream, once per run, if one is configured.
func (m Model) startRealtime() (Model, tea.Cmd) {
	if m.cfg.Realtime == nil || m.rtStarted {
		return m, nil
	}
	m.rtStarted = true
	start := m.cfg.Realtime
	var ep int64
	if m.rtEpoch != nil {
		ep = m.rtEpoch.Load()
	}
	m.rtMine = ep
	return m, func() tea.Msg { return realtimeStartedMsg{ch: start(), epoch: ep} }
}

// waitRealtime blocks for the next event of ch and turns it into a message.
func waitRealtime(ch <-chan pbapi.Event) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return realtimeClosedMsg{ch: ch}
		}
		switch ev.Kind {
		case pbapi.EventConnected:
			return realtimeConnectedMsg{}
		case pbapi.EventDisconnected:
			return realtimeDisconnectedMsg{err: ev.Err}
		case pbapi.EventAuthError:
			return realtimeAuthMsg{err: ev.Err}
		default:
			return realtimeEventMsg{collection: ev.Collection, action: ev.Action, record: ev.Record}
		}
	}
}

// waitRT is waitRealtime on the current stream, ended early when the stream
// has been replaced since the wait began (rtEpoch moved).
func (m Model) waitRT() tea.Cmd {
	ch := m.rtCh
	if ch == nil {
		return nil
	}
	epoch, mine := m.rtEpoch, m.rtMine
	return func() tea.Msg {
		msg := waitRealtime(ch)()
		if epoch != nil && epoch.Load() != mine {
			return realtimeClosedMsg{ch: ch}
		}
		return msg
	}
}

// onRealtime handles every realtime message and re-arms the wait.
func (m Model) onRealtime(msg tea.Msg) (tea.Model, tea.Cmd) {
	var extra tea.Cmd
	switch msg := msg.(type) {
	case realtimeStartedMsg:
		if m.rtEpoch != nil && msg.epoch != m.rtEpoch.Load() {
			return m, nil // started for an account that has been replaced
		}
		m.rtCh = msg.ch
	case realtimeConnectedMsg:
		m.rtAuth, m.rtDown = false, false
		// Events may have been missed (while down, or between the first GET
		// and the subscribe): take the server's state, always. Ordering by
		// `updated` makes the overlap with a load or live event harmless.
		if m.cfg.Load != nil {
			extra = m.loadCmd()
		}
	case realtimeDisconnectedMsg:
		m.rtDown = true
		if m.loaded && m.cfg.Load != nil {
			extra = m.loadCmd() // a probe: if it fails the marker comes on
		}
	case realtimeAuthMsg:
		m.rtAuth = true
		m.rtCh = nil              // the stream has stopped
		if m.cfg.Connect != nil { // its own refresh did not help: the sign-in is gone
			m = m.signOut()
		}
	case realtimeClosedMsg:
		if msg.ch != nil && msg.ch != m.rtCh {
			return m, nil // a replaced stream: the current one has its own wait
		}
		m.rtCh = nil
	case realtimeEventMsg:
		if m.loaded { // before the first load there is nothing to reconcile with; the load brings it all
			m = m.applyRealtime(msg)
			m.offline, m.rtDown = false, false
			m.evGen = m.loadGen.Load() // loads asked for before now cannot tell us the server is down
		}
	}
	return m.sync(), batch(extra, m.waitRT())
}

// applyRealtime reconciles one record event into tasks or members.
func (m Model) applyRealtime(ev realtimeEventMsg) Model {
	switch ev.collection {
	case pbapi.CollectionTasks:
		var t domain.Task
		if json.Unmarshal(ev.record, &t) != nil || t.ID == "" {
			return m
		}
		return m.reconcileTask(ev.action, domain.SanitizeTask(t))
	case pbapi.CollectionMembers:
		var mb domain.Member
		if json.Unmarshal(ev.record, &mb) != nil || mb.ID == "" {
			return m
		}
		return m.reconcileMember(ev.action, domain.SanitizeMembers([]domain.Member{mb})[0])
	}
	return m
}

// layer puts the changes that are not on the server yet over a record that
// just came from it: queued updates (oldest first), then the in-flight patch,
// the order applyData uses. ok is false when a queued delete hides it.
func (m Model) layer(t domain.Task) (domain.Task, bool) {
	for _, e := range m.qEntries {
		switch {
		case e.Action == writequeue.Delete && e.RecordID == t.ID:
			return t, false
		case e.Action == writequeue.Update && e.RecordID == t.ID:
			t = domain.ApplyPatch(t, entryPatch(t, e))
		}
	}
	if p, ok := m.inflight[t.ID]; ok {
		t = domain.ApplyPatch(t, p)
	}
	return t, true
}

// reconcileTask is DataContext's reconcile for tasks, plus the layering.
func (m Model) reconcileTask(action string, t domain.Task) Model {
	switch action {
	case "create":
		m = m.unmarkGone(t.ID) // an id may come back; never happens with random ids, but the server is the authority
		if hasTask(m.tasks, t.ID) || m.deleting[t.ID] {
			return m
		}
		m = m.stampTask(t, srcEvent)
		if t, ok := m.layer(t); ok {
			m.tasks = append(append([]domain.Task(nil), m.tasks...), t)
		}
	case "update":
		if !hasTask(m.tasks, t.ID) || m.deleting[t.ID] || !m.wins(t.ID, t.Updated, srcEvent) {
			return m // unknown, being deleted here, or older than the copy we hold
		}
		m = m.stampTask(t, srcEvent)
		if t, ok := m.layer(t); ok {
			m = m.replaceTask(t)
		}
	case "delete":
		if m.creating[t.ID] { // our own unsettled create: its answer decides
			return m
		}
		m.tasks = withoutTask(m.tasks, t.ID)
		if !m.deleting[t.ID] { // our own DELETE may still fail (403): taskDeletedMsg marks it when it works
			m = m.markGone(t.ID)
		}
	}
	return m
}

// reconcileMember is DataContext's reconcile for members, then the sort.
func (m Model) reconcileMember(action string, mb domain.Member) Model {
	members := append([]domain.Member(nil), m.members...)
	has := false
	for _, x := range members {
		has = has || x.ID == mb.ID
	}
	switch action {
	case "create":
		if !has {
			members = append(members, mb)
			m = m.stampMember(mb)
		}
	case "update":
		if !m.winsMember(mb.ID, mb.Updated, srcEvent) {
			return m
		}
		m = m.stampMember(mb)
		for i := range members {
			if members[i].ID == mb.ID {
				members[i] = mb
			}
		}
	case "delete":
		kept := members[:0]
		for _, x := range members {
			if x.ID != mb.ID {
				kept = append(kept, x)
			}
		}
		members = kept
	default:
		return m
	}
	sort.SliceStable(members, func(i, j int) bool { return members[i].Sort < members[j].Sort })
	m.members = members
	m.keys = keymap.Default(len(members) + 1)
	if m.viewing != "" { // the tab being shown was deleted: back to my own
		found := false
		for _, x := range members {
			found = found || x.ID == m.viewing
		}
		if !found {
			m.viewing = m.me
		}
	}
	return m
}

// markGone remembers that id is deleted on the server (copying the map).
func (m Model) markGone(id domain.TaskID) Model {
	if m.gone[id] {
		return m
	}
	gone := make(map[domain.TaskID]bool, len(m.gone)+1)
	order := append([]domain.TaskID(nil), m.goneOrder...)
	for k := range m.gone {
		gone[k] = true
	}
	gone[id] = true
	order = append(order, id)
	for len(order) > goneLimit {
		delete(gone, order[0])
		order = order[1:]
	}
	m.gone, m.goneOrder = gone, order
	return m
}

// unmarkGone forgets a deleted id (it was created again).
func (m Model) unmarkGone(id domain.TaskID) Model {
	if !m.gone[id] {
		return m
	}
	gone := make(map[domain.TaskID]bool, len(m.gone))
	for k := range m.gone {
		if k != id {
			gone[k] = true
		}
	}
	order := make([]domain.TaskID, 0, len(m.goneOrder))
	for _, k := range m.goneOrder {
		if k != id {
			order = append(order, k)
		}
	}
	m.gone, m.goneOrder = gone, order
	return m
}

// ---- ordering by `updated` ---------------------------------------------------

// source says where a copy of a record came from.
type source int

const (
	srcLoad  source = iota // a full list
	srcEvent               // a realtime event
	srcWrite               // the response (or GET) of a write
)

// stamp is the `updated` of the copy we hold. write: it came from a write
// response, which an equal-time event must not replace.
type stamp struct {
	at    time.Time
	write bool
}

// beats says whether a copy updated at `updated` should replace the one with
// stamp st. Newer wins; older loses; equal goes to the incoming copy, except
// that an event never beats an equal-time write response. A copy whose time
// cannot be read, or no known stamp, always wins (nothing to compare).
func beats(st stamp, has bool, updated string, src source) bool {
	at, ok := domain.ParsePBTime(updated)
	if !ok || !has {
		return true
	}
	switch {
	case at.After(st.at):
		return true
	case at.Before(st.at):
		return false
	}
	return !(src == srcEvent && st.write)
}

func (m Model) wins(id domain.TaskID, updated string, src source) bool {
	st, has := m.tStamp[id]
	return beats(st, has, updated, src)
}

func (m Model) winsMember(id domain.MemberID, updated string, src source) bool {
	st, has := m.mStamp[id]
	return beats(st, has, updated, src)
}

func withStamp(in map[string]stamp, id string, st stamp) map[string]stamp {
	out := make(map[string]stamp, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	out[id] = st
	return out
}

// stampTask records t's `updated` as the one we hold (when it can be read).
func (m Model) stampTask(t domain.Task, src source) Model {
	if at, ok := domain.ParsePBTime(t.Updated); ok {
		m.tStamp = withStamp(m.tStamp, t.ID, stamp{at: at, write: src == srcWrite})
	}
	return m
}

func (m Model) stampMember(mb domain.Member) Model {
	if at, ok := domain.ParsePBTime(mb.Updated); ok {
		m.mStamp = withStamp(m.mStamp, mb.ID, stamp{at: at})
	}
	return m
}

// restamp rebuilds the stamps from what is in the model, after a load. A
// write mark survives while its time is still the one held.
func (m Model) restamp() Model {
	ts := make(map[string]stamp, len(m.tasks))
	for _, t := range m.tasks {
		if at, ok := domain.ParsePBTime(t.Updated); ok {
			prev := m.tStamp[t.ID]
			ts[t.ID] = stamp{at: at, write: prev.write && prev.at.Equal(at)}
		}
	}
	ms := make(map[string]stamp, len(m.members))
	for _, mb := range m.members {
		if at, ok := domain.ParsePBTime(mb.Updated); ok {
			ms[mb.ID] = stamp{at: at}
		}
	}
	m.tStamp, m.mStamp = ts, ms
	return m
}

// adoptCreated puts the server's record of a create in place of the temporary
// task, unless a newer copy of that record (an event) is already here.
func (m Model) adoptCreated(tmpID domain.TaskID, saved domain.Task) Model {
	if m.wins(saved.ID, saved.Updated, srcWrite) {
		return m.swapCreated(tmpID, saved).stampTask(saved, srcWrite)
	}
	if tmpID != saved.ID {
		m.tasks = withoutTask(m.tasks, tmpID)
	}
	return m
}
