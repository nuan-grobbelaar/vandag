package ui

// The offline write queue and read cache wired into the model (§7). This is
// the TUI's port of the web's M5: WriteQueueContext.tsx (pending ids, drain),
// useTasks.ts (queued writes laid over the last-synced tasks) and
// DataContext.tsx (the read cache, cold start offline).
//
// How a write goes:
//
//  1. It is applied to the model at once (optimistic) and sent as a command.
//  2. A network failure (not a 4xx/5xx) queues it instead of reverting it:
//     the optimistic change stays, the task is "pending" (SYNC badge), and the
//     error line stays quiet, as on the web.
//  3. Any other failure reverts, as before the queue existed.
//  4. A task that already has a queued write is not sent directly: the new
//     write is queued behind the old one, so replay keeps the user's order.
//     (The web sends it straight to the server and a later drain of the older
//     entry can then overwrite it; see the report.)
//
// Creates are idempotent. The client picks the record's id when the task is
// made (NewTaskID: 15 chars of [a-z0-9], what the vandag_tasks id field
// requires) and sends it in the POST, live and queued. A create whose answer
// was lost (timeout, crash, a queue file that could not be saved) is then
// recognised at replay by PocketBase's 400 "id already exists" and adopted,
// instead of being made twice. The task keeps that id from the first moment,
// so nothing is remapped.
//
// A replay that fails is judged like this (the web drops every refusal; this
// is deliberately kinder): a network failure, 408, 429 and any 5xx stop the
// drain and keep the entry; so does 401, and it also blocks further drains for
// the session and says to sign in again (spec §5.1 sends a 401 back to Connect,
// which does not exist before step 10); the other 4xx (400, 403, 404, ...) are
// refusals: the entry is dropped and its optimistic change reverted. 403 cannot
// be told apart from a rule refusal, so it is a refusal.
//
// The queue is drained on tickMsg (once a minute) and after every successful
// load, one drain at a time. A replay that reaches the server removes its
// entry and adopts the server's record; one that cannot reach the server stops
// the drain and stays queued; one the server refuses is dropped, its
// optimistic change is reverted, and the error line says so.
//
// Shared-task toggles. A toggle on a task with several assignees PATCHes the
// whole completed_by list, which the live path builds from a fresh GET so it
// cannot wipe somebody else's completion. A queued toggle is stored as an
// intent (Entry.Intent: member, done, time) and the patch is rebuilt from a
// fresh GET at replay time too. The patch stored beside it is used only to
// draw the optimistic state, and the overlay recomputes even that from the
// task as it is now, so a reload that brought another member's completion
// shows it with this member's toggle on top.

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/cache"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/writequeue"
)

// Cache is the read cache the model writes after every load and reads on a
// cold start that finds no server. *cache.Store implements it.
type Cache interface {
	Save(cache.Snapshot) error
	Load() (cache.Snapshot, error)
}

type (
	// cachedLoadMsg is a cold start with no server: the cached data.
	cachedLoadMsg Data
	// drainDoneMsg is the outcome of one queue drain.
	drainDoneMsg struct {
		// q is the queue the drain ran on; a result for a queue that is not
		// the model's now (another account signed in) is dropped. nil = the
		// model's (tests). cancelled: the drain was told to stop.
		q         *writequeue.Queue
		cancelled bool
		// authDead: the token was too old to replay with and its refresh was
		// refused (401): the sign-in is gone and the queue is untouched.
		// preErr is any other failure of that refresh (the server is not
		// reachable): nothing was sent.
		authDead bool
		preErr   error
		results  []writequeue.Result
		saved    map[string]domain.Task // entry id -> the server's record
		err      error                  // the queue itself failed (disk)
	}
)

// refreshQueue re-reads the queue into the model: the entries and the set of
// pending task ids that drives the SYNC badge.
func (m Model) refreshQueue() Model {
	m.qEntries = m.queue.List()
	pend := make(map[domain.TaskID]bool, len(m.qEntries))
	for _, e := range m.qEntries {
		if id := e.Target(); id != "" {
			pend[id] = true
		}
	}
	m.pendingWrites = pend
	if err := m.queue.TakeError(); err != nil && m.writeErr == "" {
		m.writeErr = "offline queue: " + domain.SanitizeText(err.Error())
	}
	return m
}

// queuedCreate reports whether id is the temporary id of a queued create.
func (m Model) queuedCreate(id domain.TaskID) bool {
	for _, e := range m.qEntries {
		if e.Action == writequeue.Create && e.TempID == id {
			return true
		}
	}
	return false
}

// idAlphabet and idLength are the vandag_tasks id field: ^[a-z0-9]+$, 15
// characters (vandag-pb-schema.json: min 15, max 15, the same as PocketBase's
// own autogeneratePattern [a-z0-9]{15}).
const (
	idAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	idLength   = 15
)

// NewTaskID is a fresh record id a client may send in a create.
func NewTaskID() string {
	out := make([]byte, 0, idLength)
	var buf [32]byte
	for len(out) < idLength {
		_, _ = rand.Read(buf[:])
		for _, b := range buf {
			if b >= 252 { // 252 = 7*36: reject the tail so every letter is equally likely
				continue
			}
			out = append(out, idAlphabet[int(b)%len(idAlphabet)])
			if len(out) == idLength {
				break
			}
		}
	}
	return string(out)
}

// claimedError says a claim lost the race: the task has an assignee now.
type claimedError struct{ by []domain.MemberID }

func (claimedError) Error() string { return "already claimed" }

// memberNames is "Alex and Kimberly" for ids (unknown ids read "someone").
func (m Model) memberNames(ids []domain.MemberID) string {
	var names []string
	for _, id := range ids {
		n := "someone"
		for _, mb := range m.members {
			if mb.ID == id {
				n = mb.Name
			}
		}
		names = append(names, n)
	}
	if len(names) == 0 {
		return "someone"
	}
	return strings.Join(names, " and ")
}

// errText is the one-line text of a failed write.
func (m Model) errText(err error) string {
	var ce claimedError
	if errors.As(err, &ce) {
		return "already claimed by " + m.memberNames(ce.by)
	}
	return writeErrorText(err)
}

const authExpiredText = "sign-in expired — run vandag-tui login, queued changes are kept"

// tempTask is the task shown for a queued create. The payload may have come
// back from the queue file, where its typed values are plain strings.
func (m Model) tempTask(id domain.TaskID, payload map[string]any) domain.Task {
	t := domain.NewTaskFromPayload(id, m.household.ID, m.me, payload)
	if s, ok := payload["type"].(string); ok {
		t.Type = domain.TaskType(s)
	}
	if s, ok := payload["source"].(string); ok {
		t.Source = domain.TaskSource(s)
	}
	return t
}

// overlayQueue lays the queued writes over tasks (useTasks.ts): queued
// creates keep a temporary task (old has the one the user already sees),
// queued deletes hide the record, queued updates stay applied, oldest first
// so a later edit wins on the same field. It never modifies tasks.
func (m Model) overlayQueue(tasks, old []domain.Task) []domain.Task {
	if len(m.qEntries) == 0 {
		return tasks
	}
	out := append([]domain.Task(nil), tasks...)
	for _, e := range m.qEntries {
		if e.Action != writequeue.Create || hasTask(out, e.TempID) {
			continue
		}
		if i := indexOfTask(old, e.TempID); i >= 0 {
			out = append(out, old[i])
		} else {
			out = append(out, m.tempTask(e.TempID, e.Data))
		}
	}
	hidden := map[domain.TaskID]bool{}
	for _, e := range m.qEntries {
		switch e.Action {
		case writequeue.Delete:
			hidden[e.RecordID] = true
		case writequeue.Update:
			i := indexOfTask(out, e.RecordID)
			if i < 0 {
				continue
			}
			out[i] = domain.ApplyPatch(out[i], entryPatch(out[i], e))
		}
	}
	if len(hidden) > 0 {
		kept := out[:0:0]
		for _, t := range out {
			if !hidden[t.ID] {
				kept = append(kept, t)
			}
		}
		out = kept
	}
	return out
}

// entryPatch is the patch an update entry shows on t. A toggle intent is
// rebuilt from t as it is now.
func entryPatch(t domain.Task, e writequeue.Entry) map[string]any {
	if in := e.Intent; in != nil && in.Kind == writequeue.IntentToggle {
		return domain.ToggleDoneForPatch(t, in.Member, in.Done, intentTime(in))
	}
	return e.Data
}

func intentTime(in *writequeue.Intent) time.Time {
	if at, err := time.Parse(time.RFC3339Nano, in.At); err == nil {
		return at
	}
	return time.Now()
}

func indexOfTask(ts []domain.Task, id domain.TaskID) int {
	for i, t := range ts {
		if t.ID == id {
			return i
		}
	}
	return -1
}

// applyData installs one load (or the cache) and lays everything that is not
// on the server yet over it: unsettled creates, deletes, queued writes and
// writes in flight.
func (m Model) applyData(d Data) Model {
	// Server text is untrusted: strip terminal control sequences once, here,
	// so no screen ever draws one. The cache is no exception.
	old := m.tasks
	members := domain.SanitizeMembers(d.Members)
	for i := range members { // a copy older than the one we hold (a live event) does not replace it
		for _, cur := range m.members {
			if cur.ID == members[i].ID && !m.winsMember(members[i].ID, members[i].Updated, srcLoad) {
				members[i] = cur
			}
		}
	}
	m.members, m.household = members, domain.SanitizeHousehold(d.Household)
	incoming := domain.SanitizeTasks(d.Tasks)
	kept := incoming[:0:0]
	for _, t := range incoming {
		if m.gone[t.ID] { // a load that began before a delete must not undo it
			continue
		}
		if j := indexOfTask(old, t.ID); j >= 0 && !m.wins(t.ID, t.Updated, srcLoad) {
			t = old[j] // the snapshot is older than what we hold
		}
		kept = append(kept, t)
	}
	if !d.Started.IsZero() { // missing from the snapshot, but changed after it was asked for: not a delete
		for _, t := range old {
			if hasTask(kept, t.ID) || m.gone[t.ID] || m.deleting[t.ID] {
				continue
			}
			if at, ok := domain.ParsePBTime(t.Updated); ok && at.After(d.Started) {
				kept = append(kept, t)
			}
		}
	}
	m.tasks = kept
	for _, t := range old { // a create that has not settled stays visible, once
		if m.creating[t.ID] && !hasTask(m.tasks, t.ID) {
			m.tasks = append(m.tasks, t)
		}
	}
	m.tasks = m.overlayQueue(m.tasks, old)
	if len(m.deleting) > 0 { // a delete that has not settled stays deleted
		kept := m.tasks[:0:0]
		for _, t := range m.tasks {
			if !m.deleting[t.ID] {
				kept = append(kept, t)
			}
		}
		m.tasks = kept
	}
	for id, patch := range m.inflight { // keep unsettled writes visible
		for i := range m.tasks {
			if m.tasks[i].ID == id {
				m.tasks[i] = domain.ApplyPatch(m.tasks[i], patch)
			}
		}
	}
	m.loaded = true
	m.now = m.cfg.Now()
	m.keys = keymap.Default(len(m.members) + 1)
	return m.restamp()
}

// ---- cache ----------------------------------------------------------------

func snapshotOf(d Data, me domain.MemberID) cache.Snapshot {
	return cache.Snapshot{Members: d.Members, Tasks: d.Tasks, Household: d.Household, Me: me}
}

// loadCmd is the load command. A successful load is written to the cache. A
// cold start (nothing loaded yet) that fails with a network failure falls
// back to the cache, if there is usable data in it.
func (m Model) loadCmd() tea.Cmd {
	load, c, loaded, me := m.cfg.Load, m.cfg.Cache, m.loaded, m.cfg.Me
	gen := m.loadGen.Add(1) // numbered when issued, so results can be put in order
	return func() tea.Msg {
		start := time.Now()
		if load == nil {
			return apiErrorMsg{err: context.Canceled}
		}
		d, err := load(context.Background())
		if err != nil {
			if !loaded && c != nil && pbapi.IsNetworkFailure(err) {
				if snap, cerr := c.Load(); cerr == nil && len(snap.Members) > 0 {
					return cachedLoadMsg(Data{Members: snap.Members, Tasks: snap.Tasks, Household: snap.Household})
				}
			}
			return apiErrorMsg{err: err, gen: gen}
		}
		d.Started, d.Gen = start, gen
		if c != nil {
			_ = c.Save(snapshotOf(d, me)) // best effort: a cache that cannot be written never stops the app
		}
		return tasksLoadedMsg(d)
	}
}

// ---- enqueue --------------------------------------------------------------

// enqueue puts e in the queue and refreshes the model. If the queue cannot be
// written (disk), ok is false and the caller reverts.
func (m Model) enqueue(e writequeue.Entry) (Model, bool) {
	_, err := m.queue.Enqueue(e)
	if err != nil && !errors.Is(err, writequeue.ErrCorrupt) {
		m.writeErr = "offline and could not queue the change: " + domain.SanitizeText(err.Error())
		return m.refreshQueue(), false
	}
	return m.refreshQueue(), true
}

// queueUpdate queues an update whose send failed with a network failure (or
// that must wait behind an older queued write).
func (m Model) queueUpdate(before domain.Task, patch map[string]any, in *writequeue.Intent) (Model, bool) {
	return m.enqueue(writequeue.Entry{
		Action: writequeue.Update, RecordID: before.ID, Data: patch, Intent: in,
		Undo: domain.RestorePatch(before, patch), Title: before.Title,
	})
}

// ---- drain ----------------------------------------------------------------

// startDrain returns the command that replays the queue, unless one is
// already running (never two at once), there is nothing queued, or the model
// has no writer.
func (m Model) startDrain() (Model, tea.Cmd) {
	w := m.cfg.Write
	if m.draining || m.syncBlocked || w == nil || m.queue.Len() == 0 {
		return m, nil
	}
	m.draining = true
	q := m.queue
	ctx, cancel := context.WithCancel(context.Background())
	m.drainCancel = cancel // signOut and a change of account stop it between entries
	valid, renew := m.cfg.TokenOK, m.cfg.Renew
	return m, func() tea.Msg {
		defer cancel()
		// Never replay with a token that is known to be (nearly) expired: the
		// server would take it for anonymous and answer 404 / 403, which look
		// like "deleted" and "refused" and would lose the queue.
		if valid != nil && renew != nil && !valid() {
			if err := renew(ctx); err != nil {
				if errors.Is(err, pbapi.ErrUnauthorized) {
					return drainDoneMsg{q: q, authDead: true}
				}
				return drainDoneMsg{q: q, preErr: err}
			}
		}
		saved := map[string]domain.Task{}
		results, err := q.Replay(ctx, replayFunc(w, saved, sessionCheck(valid, renew)))
		if errors.Is(err, writequeue.ErrBusy) { // another drain owns the queue
			return drainDoneMsg{q: q}
		}
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return drainDoneMsg{q: q, results: results, saved: saved, cancelled: true}
		}
		return drainDoneMsg{q: q, results: results, saved: saved, err: err}
	}
}

// verdictOf judges a failed replay (see the comment at the top of the file).
func verdictOf(err error) writequeue.Verdict {
	if pbapi.IsRetryable(err) {
		return writequeue.Retry
	}
	var ae *pbapi.APIError
	if errors.As(err, &ae) {
		switch s := ae.Status; {
		case s == http.StatusUnauthorized, s == http.StatusRequestTimeout, s == http.StatusTooManyRequests, s >= 500:
			return writequeue.Retry
		case s >= 400:
			return writequeue.Drop
		}
	}
	return writequeue.Retry // not a refusal we recognise: keep the write
}

func statusOf(err error) int {
	var ae *pbapi.APIError
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

// sessionCheck is the question "is the sign-in good?" asked when a replay
// gets 404 or 403. An expired token is no; otherwise one refresh is tried per
// drain (a refresh 401 is no). nil when there is nothing to ask.
func sessionCheck(valid func() bool, renew func(context.Context) error) func(context.Context) error {
	if valid == nil || renew == nil {
		return nil
	}
	var done bool
	var res error
	return func(ctx context.Context) error {
		if !valid() {
			return pbapi.ErrUnauthorized
		}
		if !done {
			done, res = true, renew(ctx)
		}
		return res
	}
}

// notSure runs the session check for a 404 that would be taken as success: bad
// is true, with the outcome that keeps the entry, when the session is not known
// to be good.
func notSure(ctx context.Context, check func(context.Context) error) (writequeue.Outcome, bool) {
	if check == nil {
		return writequeue.Outcome{}, false
	}
	if err := check(ctx); err != nil {
		if errors.Is(err, pbapi.ErrUnauthorized) {
			err = &pbapi.APIError{Status: http.StatusUnauthorized}
		}
		return writequeue.Outcome{Verdict: writequeue.Retry, Err: err}, true
	}
	return writequeue.Outcome{}, false
}

func isUnauthorized(err error) bool {
	var ae *pbapi.APIError
	return errors.As(err, &ae) && ae.Status == http.StatusUnauthorized
}

func isNotFound(err error) bool {
	var ae *pbapi.APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// replayFunc sends one queued entry to the server and says what became of it.
func replayFunc(w Writer, saved map[string]domain.Task, check func(context.Context) error) writequeue.ReplayFunc {
	return func(ctx context.Context, e writequeue.Entry) writequeue.Outcome {
		ctx, cancel := context.WithTimeout(ctx, writeTimeout)
		defer cancel()
		fail := func(err error) writequeue.Outcome {
			// 404 and 403 are what an expired token looks like (it is anonymous
			// to PocketBase): drop the entry only if the session is known good.
			if status := statusOf(err); (status == http.StatusNotFound || status == http.StatusForbidden) && check != nil {
				if cerr := check(ctx); cerr != nil {
					if errors.Is(cerr, pbapi.ErrUnauthorized) {
						cerr = &pbapi.APIError{Status: http.StatusUnauthorized}
					}
					return writequeue.Outcome{Verdict: writequeue.Retry, Err: cerr}
				}
			}
			return writequeue.Outcome{Verdict: verdictOf(err), Err: err}
		}
		switch e.Action {
		case writequeue.Create:
			rec, err := w.CreateTask(ctx, e.Data)
			var ae *pbapi.APIError
			if errors.As(err, &ae) && ae.IDExists() && e.TempID != "" {
				// An earlier send of this very create got through (its answer
				// was lost): the record is on the server. Adopt it.
				rec, err = w.GetTask(ctx, e.TempID)
			}
			if err != nil {
				return fail(err)
			}
			if rec.ID == "" {
				return writequeue.Outcome{Verdict: writequeue.Drop, Err: errors.New("the server returned no record")}
			}
			saved[e.ID] = rec
			return writequeue.Outcome{Verdict: writequeue.Done, NewID: rec.ID}
		case writequeue.Delete:
			err := w.DeleteTask(ctx, e.RecordID)
			if isNotFound(err) {
				if out, bad := notSure(ctx, check); bad {
					return out // the 404 may be the expired token's, not "already gone"
				}
				err = nil // already gone: what the user wanted
			}
			if err != nil {
				return fail(err)
			}
			return writequeue.Outcome{Verdict: writequeue.Done}
		default:
			patch := e.Data
			if in := e.Intent; in != nil {
				// A toggle rebuilds its patch from the server's copy as it is
				// now, so another member's completion is kept. A claim checks
				// that nobody claimed the task meanwhile.
				server, err := w.GetTask(ctx, e.RecordID)
				if err != nil {
					return fail(err)
				}
				server = domain.SanitizeTask(server)
				switch in.Kind {
				case writequeue.IntentToggle:
					patch = domain.ToggleDoneForPatch(server, in.Member, in.Done, intentTime(in))
				case writequeue.IntentClaim:
					if len(server.Assignee) == 1 && server.Assignee[0] == in.Member {
						saved[e.ID] = server // already mine
						return writequeue.Outcome{Verdict: writequeue.Done}
					}
					if len(server.Assignee) > 0 {
						return writequeue.Outcome{Verdict: writequeue.Drop, Err: claimedError{by: server.Assignee}}
					}
				}
			}
			rec, err := w.UpdateTask(ctx, e.RecordID, patch)
			if err != nil {
				return fail(err)
			}
			if rec.ID != "" {
				saved[e.ID] = rec
			}
			return writequeue.Outcome{Verdict: writequeue.Done}
		}
	}
}

// onDrainDone applies a drain's results to the model.
func (m Model) onDrainDone(msg drainDoneMsg) (Model, tea.Cmd) {
	if msg.q != nil && msg.q != m.queue {
		return m, nil // the old account's drain: nothing of it belongs to this one
	}
	m.draining = false
	m = m.refreshQueue()
	if msg.authDead { // the token could not be renewed: the sign-in is gone, the queue is kept
		if m.cfg.Connect != nil {
			m = m.signOut()
		} else {
			m.syncBlocked, m.writeErr = true, authExpiredText
		}
		return m.sync(), nil
	}
	if msg.preErr != nil {
		if pbapi.IsNetworkFailure(msg.preErr) {
			m.offline = true
		}
		return m.sync(), nil
	}
	progress := false
	for _, r := range msg.results {
		e := r.Entry
		if msg.cancelled && r.Outcome.Verdict == writequeue.Retry {
			continue // stopped by us, not refused: says nothing about the server
		}
		switch r.Outcome.Verdict {
		case writequeue.Retry:
			switch {
			case isUnauthorized(r.Outcome.Err):
				// The web would drop the write; here it stays queued and
				// nothing more is sent until the user has signed in again.
				if m.cfg.Connect != nil {
					m = m.signOut()
				} else {
					m.syncBlocked, m.writeErr = true, authExpiredText
				}
			case pbapi.IsNetworkFailure(r.Outcome.Err):
				m.offline = true
			}
		case writequeue.Done:
			progress, m.offline = true, false
			rec, haveRec := msg.saved[e.ID]
			rec = domain.SanitizeTask(rec)
			switch e.Action {
			case writequeue.Create:
				if haveRec {
					m = m.adoptCreated(e.TempID, rec)
				}
			case writequeue.Update:
				if haveRec && hasTask(m.tasks, rec.ID) && m.wins(rec.ID, rec.Updated, srcWrite) {
					m = m.replaceTask(rec).stampTask(rec, srcWrite)
				}
			case writequeue.Delete:
				m.tasks = withoutTask(m.tasks, e.RecordID)
				m = m.markGone(e.RecordID)
			}
		case writequeue.Drop:
			progress = true
			m = m.revertDropped(r)
		}
	}
	if msg.err != nil {
		// The queue could not be saved: the entry is still in it, so this is
		// not progress (a reload now would only start the same drain again).
		m.writeErr = "sync stopped, will try again: " + domain.SanitizeText(msg.err.Error())
		progress = false
	}
	m.tasks = m.overlayQueue(m.tasks, nil)
	m = m.sync()
	if progress { // reconcile with the server, which has the last word
		return m, m.loadCmd()
	}
	return m, nil
}

// revertDropped undoes the optimistic state of an entry the server refused
// for good, and says why on the error line.
func (m Model) revertDropped(r writequeue.Result) Model {
	e := r.Entry
	title := ""
	switch e.Action {
	case writequeue.Create:
		title = taskTitle(m.tasks, e.TempID)
		m.tasks = withoutTask(m.tasks, e.TempID)
		for _, d := range r.Dependents {
			m.tasks = withoutTask(m.tasks, d.RecordID)
		}
	case writequeue.Update:
		title = e.Title
		if cur := taskTitle(m.tasks, e.RecordID); title == "" {
			title = cur
		}
		if isNotFound(r.Outcome.Err) { // someone deleted it: it is gone here too
			m.tasks = withoutTask(m.tasks, e.RecordID)
			m.writeErr = "“" + title + "” was deleted on the server"
			return m
		}
		if i := indexOfTask(m.tasks, e.RecordID); i >= 0 {
			m = m.replaceTask(domain.ApplyPatch(m.tasks[i], e.Undo))
		}
	case writequeue.Delete:
		if e.Prior != nil {
			title = e.Prior.Title
			if !hasTask(m.tasks, e.Prior.ID) {
				m.tasks = append(append([]domain.Task(nil), m.tasks...), domain.SanitizeTask(*e.Prior))
			}
		}
	}
	var ce claimedError
	if errors.As(r.Outcome.Err, &ce) {
		m.writeErr = "already claimed by " + m.memberNames(ce.by)
		return m
	}
	what := "could not sync"
	if title != "" {
		what += " “" + title + "”"
	}
	m.writeErr = what + ": " + domain.SanitizeText(r.Outcome.Err.Error())
	return m
}

func taskTitle(ts []domain.Task, id domain.TaskID) string {
	if i := indexOfTask(ts, id); i >= 0 {
		return ts[i].Title
	}
	return ""
}

// offlineText is the load-failure text of a start with no server and no cache.
const offlineText = "Offline — no data to show yet"
