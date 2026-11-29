package ui

// Step 8: the offline write queue and the read cache (§7), mirroring the
// web's M5 (writeQueue.ts, WriteQueueContext.tsx, useTasks.ts, DataContext.tsx).

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/cache"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/writequeue"
)

var errNet = &url.Error{Op: "Patch", URL: "http://pb.invalid/x", Err: &net.DNSError{Err: "no such host", Name: "pb.invalid"}}

// pump runs a command and everything it leads to, feeding each message back
// like the runtime (the clock's own tick is skipped: it would only re-arm).
func pump(m Model, cmd tea.Cmd) Model {
	work := []tea.Cmd{cmd}
	for steps := 0; len(work) > 0 && steps < 50; steps++ {
		c := work[0]
		work = work[1:]
		if c == nil {
			continue
		}
		msg := c()
		switch v := msg.(type) {
		case nil, tickMsg:
			continue
		case tea.BatchMsg:
			work = append(work, v...)
			continue
		}
		next, nc := m.Update(msg)
		m = next.(Model)
		work = append(work, nc)
	}
	return m
}

// send feeds one message and runs what it leads to.
func send(m Model, msg tea.Msg) Model {
	next, cmd := m.Update(msg)
	return pump(next.(Model), cmd)
}

func tick(m Model) Model {
	next, cmd := m.Update(tickMsg(time.Now()))
	return pump(next.(Model), cmd)
}

// off8 is an offline-test harness: the fake server is fw, and Load answers
// from fw's tasks unless loadErr is set.
type off8 struct {
	fw      *fakeWriter
	loadErr atomic.Value // error
	cache   *cache.Store
	queue   *writequeue.Queue
	loads   atomic.Int32
	idSeq   atomic.Int32
	// validIDs makes new tasks get ids in PocketBase's format.
	validIDs bool
}

func (o *off8) ids() string {
	if o.validIDs { // the real format, so the fake server keeps the client's id
		return fmt.Sprintf("tid%012d", o.idSeq.Add(1))
	}
	return fmt.Sprintf("tmp-%d", o.idSeq.Add(1))
}

func (o *off8) setLoadErr(err error) { o.loadErr.Store(&errBox{err}) }

type errBox struct{ err error }

func (o *off8) load(context.Context) (Data, error) {
	o.loads.Add(1)
	if b, _ := o.loadErr.Load().(*errBox); b != nil && b.err != nil {
		return Data{}, b.err
	}
	d := fixture()
	o.fw.mu.Lock()
	d.Tasks = append([]domain.Task(nil), o.fw.tasks...)
	o.fw.mu.Unlock()
	return d, nil
}

func (o *off8) config() Config {
	return Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(), NewID: o.ids,
		Load: o.load, Write: o.fw, Queue: o.queue, Cache: o.cacheIface(), TickEvery: time.Millisecond}
}

func (o *off8) cacheIface() Cache {
	if o.cache == nil {
		return nil
	}
	return o.cache
}

// start builds a loaded model on the fake server's current data.
func newOff8(t *testing.T, edit func(*Data)) (*off8, Model) {
	t.Helper()
	d := fixture()
	if edit != nil {
		edit(&d)
	}
	o := &off8{fw: &fakeWriter{tasks: append([]domain.Task(nil), d.Tasks...)}, queue: writequeue.NewMemory()}
	var cur tea.Model = New(o.config())
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	cur, _ = cur.Update(tasksLoadedMsg(d))
	// The Today cursor opens on the next-up task; most tests were written for
	// a cursor on Standup, the first timed row of today (below the three late
	// rows), so start there (app_test.go covers the opening).
	for _, k := range []string{"g", "j", "j", "j"} {
		cur, _ = cur.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	}
	return o, cur.(Model)
}

func hasSync(m Model, title string) bool { return strings.Contains(line(m, title), "SYNC") }

// ---- queueing --------------------------------------------------------------

func TestOfflineWriteIsQueuedKeepsTheChangeAndShowsSync(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space") // Standup (t0)
	if tk := taskByID(m, "t0"); tk.Status != domain.StatusDone || tk.DoneAt == "" {
		t.Fatalf("the optimistic change must stay: %+v", tk)
	}
	if got := line(m, "Standup"); !strings.Contains(got, "SYNC") || !strings.Contains(got, "[x]") {
		t.Fatalf("row: %q", got)
	}
	if got := statusLine(m); strings.Contains(got, "offline") || strings.Contains(got, "could not") {
		t.Fatalf("the error line stays quiet, got %q", got)
	}
	es := o.queue.List()
	if len(es) != 1 || es[0].Action != writequeue.Update || es[0].RecordID != "t0" || es[0].Data["status"] != "done" {
		t.Fatalf("queue: %+v", es)
	}
	if !m.pendingWrites["t0"] || len(m.inflight) != 0 {
		t.Fatalf("pending=%v inflight=%v", m.pendingWrites, m.inflight)
	}
	if !m.offline || !strings.Contains(strings.Split(view(m), "\n")[0], "OFFLINE") {
		t.Fatalf("header must show OFFLINE:\n%s", view(m))
	}
	frameOK(t, "offline", view(m), 80, 24)
}

func TestServerRefusalStillReverts(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = &pbapi.APIError{Status: 400}
	m = keys(m, "space")
	if tk := taskByID(m, "t0"); tk.Status != domain.StatusOpen {
		t.Fatalf("a 400 must revert: %+v", tk)
	}
	if o.queue.Len() != 0 || m.offline || hasSync(m, "Standup") {
		t.Fatal("a refusal is not queued and is not 'offline'")
	}
	if !strings.Contains(statusLine(m), "could not save: pocketbase: HTTP 400") {
		t.Fatalf("status = %q", statusLine(m))
	}
}

func TestQueuedUpdateStaysAppliedOverReloadsAndCacheLoads(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space")
	m = reload(m, nil) // the server (as the fixture) still has Standup open
	if tk := taskByID(m, "t0"); tk.Status != domain.StatusDone || !hasSync(m, "Standup") {
		t.Fatalf("a reload undid a queued write: %q", line(m, "Standup"))
	}
	next, _ := m.Update(cachedLoadMsg(fixture()))
	m = next.(Model)
	if tk := taskByID(m, "t0"); tk.Status != domain.StatusDone || !hasSync(m, "Standup") {
		t.Fatalf("a cache load undid a queued write: %q", line(m, "Standup"))
	}
}

// ---- draining ---------------------------------------------------------------

func TestDrainOnTickSendsAdoptsServerRecordAndClearsSync(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space")
	o.fw.err = nil
	m = tick(m)
	if o.fw.n() != 2 || lastCall(t, o.fw).id != "t0" || lastCall(t, o.fw).patch["status"] != "done" {
		t.Fatalf("calls: %+v", o.fw.calls)
	}
	if o.queue.Len() != 0 || len(m.pendingWrites) != 0 || hasSync(m, "Standup") {
		t.Fatalf("queue %d pending %v", o.queue.Len(), m.pendingWrites)
	}
	if tk := taskByID(m, "t0"); tk.Updated != "server" || tk.Status != domain.StatusDone {
		t.Fatalf("the server's record must replace the optimistic one: %+v", tk)
	}
	if m.offline || strings.Contains(view(m), "OFFLINE") {
		t.Fatal("a successful drain means we are online")
	}
}

func TestDrainStopsOnRetryableFailureAndKeepsEverything(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space", "j", "space") // two queued writes (t0, then the next row)
	if o.queue.Len() != 2 {
		t.Fatalf("queue = %d", o.queue.Len())
	}
	before := o.fw.n()
	m = tick(m) // still offline
	if o.fw.n() != before+1 {
		t.Fatalf("a retryable failure must stop the drain after one attempt: %d -> %d", before, o.fw.n())
	}
	if o.queue.Len() != 2 || !m.offline || len(m.pendingWrites) != 2 {
		t.Fatalf("queue %d offline %v pending %v", o.queue.Len(), m.offline, m.pendingWrites)
	}
	if strings.Contains(statusLine(m), "could not") {
		t.Fatalf("a retry is not an error: %q", statusLine(m))
	}
	// a deadline (the 20 s write timeout) is retryable too
	o.fw.err = context.DeadlineExceeded
	m = tick(m)
	if o.queue.Len() != 2 {
		t.Fatal("a deadline must keep the entry")
	}
	// back online: both go, in order
	o.fw.err = nil
	n := o.fw.n()
	m = tick(m)
	if o.queue.Len() != 0 || o.fw.n() != n+2 || o.fw.calls[n].id != "t0" {
		t.Fatalf("drain: queue %d calls %+v", o.queue.Len(), o.fw.calls[n:])
	}
}

func TestPermanentFailureOnReplayDropsRevertsAndShowsError(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space")
	o.fw.err = &pbapi.APIError{Status: 400}
	m = tick(m)
	if o.queue.Len() != 0 {
		t.Fatal("a refused write must be dropped, not retried forever")
	}
	if tk := taskByID(m, "t0"); tk.Status != domain.StatusOpen || tk.DoneAt != "" {
		t.Fatalf("the optimistic change must be reverted: %+v", tk)
	}
	if hasSync(m, "Standup") {
		t.Fatal("SYNC must go")
	}
	if got := statusLine(m); !strings.Contains(got, "could not sync “Standup”: pocketbase: HTTP 400") {
		t.Fatalf("status = %q", got)
	}
	frameOK(t, "after drop", view(m), 80, 24)
}

func TestCreateOfflineThenUpdateThenDrainUsesTheRealID(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.createErr = errNet
	m, _ = qtap(m, "a")
	m = typ(m, "Buy milk")
	m, cmd := qtap(m, "enter")
	m = settle(m, cmd)
	if countTitle(m, "Buy milk") != 1 || !hasSync(m, "Buy milk") {
		t.Fatalf("the queued create keeps its temporary task, with SYNC:\n%s", view(m))
	}
	if es := o.queue.List(); len(es) != 1 || es[0].Action != writequeue.Create || es[0].TempID != "tmp-1" {
		t.Fatalf("queue: %+v", es)
	}
	if len(m.creating) != 0 || len(m.inflight) != 0 {
		t.Fatal("the create is queued, not in flight")
	}
	if m.today.CursorID() != "tmp-1" {
		t.Fatalf("cursor on %q", m.today.CursorID())
	}
	// toggling the unsaved task queues behind its create, with no network call
	m = keys(m, "space")
	if o.fw.n() != 0 {
		t.Fatalf("a task that is not on the server yet must not be sent: %+v", o.fw.calls)
	}
	es := o.queue.List()
	if len(es) != 2 || es[1].Action != writequeue.Update || es[1].RecordID != "tmp-1" {
		t.Fatalf("queue: %+v", es)
	}
	if !strings.Contains(line(m, "Buy milk"), "[x]") {
		t.Fatalf("optimistic toggle: %q", line(m, "Buy milk"))
	}
	// a task with a queued create cannot be opened (no id on the server)
	if _, cmd := m.openTask(taskByID(m, "tmp-1"), ScreenTask); cmd != nil || m.screen != ScreenToday {
		t.Fatal("must not open")
	}
	// online again
	o.fw.createErr = nil
	m = tick(m)
	if len(o.fw.creates) != 2 { // the failed attempt, then the replay
		t.Fatalf("creates: %d", len(o.fw.creates))
	}
	c := lastCall(t, o.fw)
	if c.id != "srv2" || c.patch["status"] != "done" {
		t.Fatalf("the update must go to the real id after the create: %+v", c)
	}
	if o.queue.Len() != 0 || len(m.pendingWrites) != 0 {
		t.Fatalf("queue %d pending %v", o.queue.Len(), m.pendingWrites)
	}
	if countTitle(m, "Buy milk") != 1 || taskByID(m, "tmp-1").ID != "" || taskByID(m, "srv2").Status != domain.StatusDone {
		t.Fatalf("temp task must be replaced by the server's, done:\n%+v", m.tasks)
	}
	if hasSync(m, "Buy milk") {
		t.Fatal("SYNC must go")
	}
}

func TestPermanentCreateFailureDropsItsDependentsAndTheTempTask(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.createErr = errNet
	m, _ = qtap(m, "a")
	m = typ(m, "Buy milk")
	m, cmd := qtap(m, "enter")
	m = settle(m, cmd)
	m = keys(m, "space")
	o.fw.createErr = &pbapi.APIError{Status: 400}
	n := o.fw.n()
	m = tick(m)
	if o.fw.n() != n {
		t.Fatalf("an update for a task that was never created must not be sent: %+v", o.fw.calls[n:])
	}
	if o.queue.Len() != 0 || countTitle(m, "Buy milk") != 0 {
		t.Fatalf("queue %d, tasks:\n%s", o.queue.Len(), view(m))
	}
	if got := statusLine(m); !strings.Contains(got, "could not sync “Buy milk”") {
		t.Fatalf("status = %q", got)
	}
}

func TestDeleteOfflineHidesTheTaskAcrossReloadsThenReplays(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.delErr = errNet
	m = go5(openTaskScreen(t, m, "a1"), "d", "y")
	if countIn(m, "a1") != 0 || m.screen != ScreenToday || strings.Contains(statusLine(m), "could not") {
		t.Fatalf("a queued delete hides the task quietly:\n%s", view(m))
	}
	if es := o.queue.List(); len(es) != 1 || es[0].Action != writequeue.Delete || es[0].RecordID != "a1" || es[0].Prior == nil {
		t.Fatalf("queue: %+v", es)
	}
	m = send(m, tasksLoadedMsg(fixture())) // the server still has it
	if countIn(m, "a1") != 0 || strings.Contains(view(m), "Fix light switch") {
		t.Fatal("a reload resurrected a queued delete")
	}
	m = send(m, cachedLoadMsg(fixture()))
	if countIn(m, "a1") != 0 {
		t.Fatal("a cache load resurrected a queued delete")
	}
	o.fw.delErr = nil
	m = tick(m)
	if !reflect.DeepEqual(o.fw.deletes[len(o.fw.deletes)-1:], []string{"a1"}) || o.queue.Len() != 0 || countIn(m, "a1") != 0 {
		t.Fatalf("deletes %v queue %d", o.fw.deletes, o.queue.Len())
	}
}

func TestDeleteReplayThatFindsItGoneIsFine(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.delErr = errNet
	m = go5(openTaskScreen(t, m, "a1"), "d", "y")
	o.fw.delErr = &pbapi.APIError{Status: 404}
	o.fw.tasks = withoutTask(o.fw.tasks, "a1") // someone else deleted it meanwhile
	m = tick(m)
	if o.queue.Len() != 0 || strings.Contains(statusLine(m), "could not") {
		t.Fatalf("404 on a replayed delete is success: %q", statusLine(m))
	}
	if countIn(m, "a1") != 0 {
		t.Fatal("task back")
	}
}

func TestPermanentDeleteFailureBringsTheTaskBack(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.delErr = errNet
	m = go5(openTaskScreen(t, m, "a1"), "d", "y")
	o.fw.delErr = &pbapi.APIError{Status: 403}
	m = tick(m)
	if countIn(m, "a1") != 1 || o.queue.Len() != 0 || !strings.Contains(statusLine(m), "could not sync “Fix light switch”") {
		t.Fatalf("queue %d status %q", o.queue.Len(), statusLine(m))
	}
}

// ---- shared toggles ----------------------------------------------------------

func TestQueuedSharedToggleKeepsAnotherMembersCompletionOnReplay(t *testing.T) {
	o, m := newOff8(t, func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "s1" {
				d.Tasks[i].CompletedBy = nil // the client has not heard that Kimberly is done
			}
		}
	})
	o.fw.mu.Lock()
	for i := range o.fw.tasks {
		if o.fw.tasks[i].ID == "s1" { // the server has
			o.fw.tasks[i].CompletedBy = []domain.Completion{{Member: "m2", DoneAt: "2025-11-26 08:00:00.000Z"}}
		}
	}
	o.fw.mu.Unlock()
	o.fw.getErr = errNet // offline
	m = keys(m, "G", "space")
	es := o.queue.List()
	if len(es) != 1 || es[0].Intent == nil || es[0].Intent.Member != "m1" || !es[0].Intent.Done {
		t.Fatalf("the toggle must be queued as an intent: %+v", es)
	}
	if got := line(m, "Pack bags"); !strings.Contains(got, "SYNC") {
		t.Fatalf("row: %q", got)
	}
	// still offline for the PATCH too: nothing is sent
	o.fw.getErr = nil
	o.fw.err = errNet
	m = tick(m)
	if o.queue.Len() != 1 {
		t.Fatal("kept")
	}
	// online: the replay rebuilds from the server's copy
	o.fw.err = nil
	m = tick(m)
	c := lastCall(t, o.fw)
	cb, _ := c.patch["completed_by"].([]domain.Completion)
	if c.id != "s1" || !reflect.DeepEqual(completionMembers(cb), []string{"m2", "m1"}) || c.patch["status"] != "done" {
		t.Fatalf("replay patch wiped the other completion: %+v", c.patch)
	}
	if tk := taskByID(m, "s1"); !reflect.DeepEqual(completionMembers(tk.CompletedBy), []string{"m2", "m1"}) || tk.Updated != "server" {
		t.Fatalf("task: %+v", tk)
	}
}

func TestQueuedSharedToggleOverlayKeepsCompletionsAReloadBrought(t *testing.T) {
	o, m := newOff8(t, func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "s1" {
				d.Tasks[i].CompletedBy = nil
			}
		}
	})
	o.fw.getErr = errNet
	m = keys(m, "G", "space")
	m = reload(m, nil) // the fixture's s1 has m2 done
	tk := taskByID(m, "s1")
	if !reflect.DeepEqual(completionMembers(tk.CompletedBy), []string{"m2", "m1"}) || !hasSync(m, "Pack bags") {
		t.Fatalf("the overlay must lay m1's toggle over what the reload brought: %+v", tk)
	}
}

// ---- no overlapping drains -----------------------------------------------------

type gateWriter struct {
	*fakeWriter
	gate    chan struct{}
	entered chan struct{}
	cur     atomic.Int32
	maxSeen atomic.Int32
	once    sync.Once
}

func (g *gateWriter) UpdateTask(ctx context.Context, id string, p map[string]any) (domain.Task, error) {
	n := g.cur.Add(1)
	defer g.cur.Add(-1)
	for {
		old := g.maxSeen.Load()
		if n <= old || g.maxSeen.CompareAndSwap(old, n) {
			break
		}
	}
	g.once.Do(func() { close(g.entered) })
	<-g.gate
	return g.fakeWriter.UpdateTask(ctx, id, p)
}

func TestTicksDuringADrainDoNotStartAnother(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space")
	o.fw.err = nil
	gw := &gateWriter{fakeWriter: o.fw, gate: make(chan struct{}), entered: make(chan struct{})}
	cfg := o.config()
	cfg.Write = gw
	m.cfg = cfg

	next, cmd := m.Update(tickMsg(time.Now())) // drain 1 starts
	m = next.(Model)
	if !m.draining {
		t.Fatal("the model must know a drain is running")
	}
	var wg sync.WaitGroup
	var done tea.Msg
	for _, c := range cmd().(tea.BatchMsg) {
		if c == nil {
			continue
		}
		wg.Add(1)
		go func(c tea.Cmd) {
			defer wg.Done()
			switch v := c().(type) {
			case drainDoneMsg:
				done = v
			}
		}(c)
	}
	<-gw.entered
	// two more ticks while it is in flight
	for i := 0; i < 2; i++ {
		next, cmd = m.Update(tickMsg(time.Now()))
		m = next.(Model)
		var msgs []tea.Msg
		switch v := cmd().(type) { // one command alone is not wrapped in a batch
		case tea.BatchMsg:
			for _, c := range v {
				if c != nil {
					msgs = append(msgs, c())
				}
			}
		default:
			msgs = append(msgs, v)
		}
		for _, msg := range msgs {
			if _, ok := msg.(drainDoneMsg); ok {
				t.Fatal("a second drain ran")
			}
			if _, ok := msg.(tasksLoadedMsg); ok {
				t.Fatal("a reload must not race the drain")
			}
		}
	}
	close(gw.gate)
	wg.Wait()
	if gw.maxSeen.Load() != 1 {
		t.Fatalf("%d concurrent sends", gw.maxSeen.Load())
	}
	dm, ok := done.(drainDoneMsg)
	if !ok || len(dm.results) != 1 {
		t.Fatalf("done = %#v", done)
	}
	next, _ = m.Update(dm)
	m = next.(Model)
	if m.draining || o.queue.Len() != 0 {
		t.Fatal("drain should be over")
	}
}

// ---- restart ---------------------------------------------------------------------

func TestPendingQueueSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	q1, _ := writequeue.Open(path)
	o, m := newOff8(t, nil)
	o.queue = q1
	m.cfg.Queue, m.queue = q1, q1
	o.fw.err, o.fw.createErr = errNet, errNet
	m = keys(m, "space") // Standup done, queued
	m, _ = qtap(m, "a")
	m = typ(m, "Buy milk")
	m, cmd := qtap(m, "enter")
	m = settle(m, cmd)
	if q1.Len() != 2 {
		t.Fatalf("queue = %d", q1.Len())
	}

	// a new process: same file, fresh model
	q2, err := writequeue.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	o2 := &off8{fw: &fakeWriter{tasks: append([]domain.Task(nil), fixture().Tasks...)}, queue: q2}
	o2.idSeq.Store(100) // a real id generator never repeats one that is still queued
	o2.fw.err, o2.fw.createErr = errNet, errNet
	var cur tea.Model = New(o2.config())
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m2 := send(cur.(Model), tasksLoadedMsg(fixture())) // the load also drains: offline, so it keeps everything
	if !m2.pendingWrites["t0"] || !m2.pendingWrites["tmp-1"] {
		t.Fatalf("pending after restart: %v", m2.pendingWrites)
	}
	if !hasSync(m2, "Standup") || !hasSync(m2, "Buy milk") || !strings.Contains(line(m2, "Standup"), "[x]") {
		t.Fatalf("SYNC and the queued change must show at once:\n%s", view(m2))
	}
	// a new id never collides with a queued one
	m2, _ = qtap(m2, "a")
	m2 = typ(m2, "Walk dog")
	m2, cmd = qtap(m2, "enter")
	m2 = settle(m2, cmd)
	if es := q2.List(); es[len(es)-1].TempID != "tmp-101" {
		t.Fatalf("temp ids: %+v", es)
	}
	// the load that opened the program also started a drain, which failed (offline)
	if q2.Len() != 3 {
		t.Fatalf("queue = %d", q2.Len())
	}
	// online: the new model replays what the old one queued
	o2.fw.err, o2.fw.createErr = nil, nil
	m2 = tick(m2)
	if q2.Len() != 0 || len(o2.fw.creates) < 2 {
		t.Fatalf("queue %d creates %d", q2.Len(), len(o2.fw.creates))
	}
	found := false
	for _, c := range o2.fw.calls {
		if c.id == "t0" && c.patch["status"] == "done" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Standup's queued write was not replayed: %+v", o2.fw.calls)
	}
	if hasSync(m2, "Standup") || hasSync(m2, "Buy milk") {
		t.Fatal("SYNC must clear")
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), `"entries": []`) {
		t.Fatalf("the file should be empty now: %s", b)
	}
}

func TestSuccessfulLoadStartsADrain(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space")
	o.fw.err = nil
	next, cmd := m.Update(tasksLoadedMsg(fixture()))
	m = next.(Model)
	if !m.draining || cmd == nil {
		t.Fatal("a successful load must drain the queue")
	}
	m = pump(m, cmd)
	if o.queue.Len() != 0 {
		t.Fatal("not drained")
	}
}

// ---- cache and cold start ------------------------------------------------------------

func newCold(t *testing.T, withCache bool) (*off8, Model) {
	t.Helper()
	o := &off8{fw: &fakeWriter{tasks: fixture().Tasks}, queue: writequeue.NewMemory()}
	if withCache {
		o.cache = cache.New(filepath.Join(t.TempDir(), "cache.json"))
	}
	return o, New(o.config())
}

func TestEverySuccessfulLoadIsCached(t *testing.T) {
	o, m := newCold(t, true)
	pm := pump(m, m.loadCmd())
	if !pm.loaded {
		t.Fatal("not loaded")
	}
	snap, err := o.cache.Load()
	if err != nil || len(snap.Tasks) != len(fixture().Tasks) || snap.Me != "m1" || snap.Household.Timezone != "Europe/Amsterdam" {
		t.Fatalf("cache: %v %+v", err, snap.Household)
	}
}

func TestColdStartOffline_ShowsCachedDataAndMarker(t *testing.T) {
	o, m := newCold(t, true)
	_ = pump(m, m.loadCmd()) // an earlier run cached it
	o.setLoadErr(errNet)
	m2 := New(o.config())
	var cur tea.Model = m2
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m2 = pump(cur.(Model), m2.loadCmd())
	if !m2.loaded || !m2.offline || m2.err != nil {
		t.Fatalf("loaded=%v offline=%v err=%v", m2.loaded, m2.offline, m2.err)
	}
	v := view(m2)
	if !strings.Contains(strings.Split(v, "\n")[0], "OFFLINE") || !strings.Contains(v, "Standup") || strings.Contains(v, "could not") {
		t.Fatalf("cold start offline:\n%s", v)
	}
}

func TestColdStartOfflineWithNothingCached(t *testing.T) {
	for _, withCache := range []bool{false, true} {
		o, m := newCold(t, withCache)
		o.setLoadErr(errNet)
		var cur tea.Model = m
		cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m = pump(cur.(Model), m.loadCmd())
		if m.loaded || !strings.Contains(view(m), "Offline — no data to show yet") {
			t.Fatalf("cache=%v:\n%s", withCache, view(m))
		}
	}
}

func TestColdStartIgnoresExpiredAndCorruptCaches(t *testing.T) {
	o, m := newCold(t, true)
	now := time.Now()
	o.cache.Now = func() time.Time { return now.Add(-2 * cache.MaxAge) }
	_ = pump(m, m.loadCmd()) // saved "long ago"
	o.cache.Now = func() time.Time { return now }
	o.setLoadErr(errNet)
	m2 := New(o.config())
	var cur tea.Model = m2
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m2 = pump(cur.(Model), m2.loadCmd())
	if m2.loaded || !strings.Contains(view(m2), "Offline — no data") {
		t.Fatalf("expired cache was used:\n%s", view(m2))
	}
	if err := os.WriteFile(o.cache.Path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	m3 := New(o.config())
	cur = m3
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m3 = pump(cur.(Model), m3.loadCmd())
	if m3.loaded {
		t.Fatal("corrupt cache was used")
	}
}

func TestOnlyANetworkFailureFallsBackToTheCache(t *testing.T) {
	o, m := newCold(t, true)
	_ = pump(m, m.loadCmd())
	o.setLoadErr(&pbapi.APIError{Status: 500})
	m2 := New(o.config())
	msg := m2.loadCmd()()
	if _, ok := msg.(apiErrorMsg); !ok {
		t.Fatalf("a 500 must not be papered over by the cache: %T", msg)
	}
}

func TestCachedDataIsSanitised(t *testing.T) {
	o, m := newCold(t, true)
	d := fixture()
	d.Tasks[0].Title = "Evil\x1b]0;pwned\x07 title"
	d.Members[0].Name = "Nu\x1b[31man"
	if err := o.cache.Save(snapshotOf(d, "m1")); err != nil {
		t.Fatal(err)
	}
	o.setLoadErr(errNet)
	var cur tea.Model = m
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = pump(cur.(Model), m.loadCmd())
	if !m.loaded {
		t.Fatal("not loaded")
	}
	if strings.Contains(m.View(), "\x1b]0") || strings.Contains(m.View(), "pwned\x07") || strings.Contains(m.tasks[0].Title, "\x1b") || strings.Contains(m.members[0].Name, "\x1b") {
		t.Fatalf("control sequences from the cache reached the screen: %q", m.tasks[0].Title)
	}
}

func TestGoingBackOnlineClearsTheMarker(t *testing.T) {
	o, m := newCold(t, true)
	_ = pump(m, m.loadCmd())
	o.setLoadErr(errNet)
	m2 := New(o.config())
	var cur tea.Model = m2
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m2 = pump(cur.(Model), m2.loadCmd())
	if !strings.Contains(view(m2), "OFFLINE") {
		t.Fatal("setup")
	}
	loads := o.loads.Load()
	m2 = tick(m2) // still down: tries again, marker stays
	if o.loads.Load() != loads+1 || !strings.Contains(view(m2), "OFFLINE") {
		t.Fatalf("loads %d->%d", loads, o.loads.Load())
	}
	o.setLoadErr(nil)
	o.loadErr.Store(&errBox{})
	m2 = tick(m2)
	if m2.offline || strings.Contains(view(m2), "OFFLINE") {
		t.Fatalf("marker must clear when the server answers:\n%s", view(m2))
	}
}

func TestOfflineStartWithNoCacheRecoversOnTick(t *testing.T) {
	o, m := newCold(t, false)
	o.setLoadErr(errNet)
	var cur tea.Model = m
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = pump(cur.(Model), m.loadCmd())
	o.loadErr.Store(&errBox{})
	m = tick(m)
	if !m.loaded || strings.Contains(view(m), "Offline") {
		t.Fatalf("should load once the server is back:\n%s", view(m))
	}
}

func TestFailedReloadWhileLoadedKeepsDataAndSetsMarker(t *testing.T) {
	_, m := newOff8(t, nil)
	next, _ := m.Update(apiErrorMsg{err: errNet})
	m = next.(Model)
	if !m.offline || m.err != nil || !strings.Contains(view(m), "OFFLINE") || !strings.Contains(view(m), "Standup") {
		t.Fatalf("\n%s", view(m))
	}
	// any other failure is still "could not refresh"
	_, m = newOff8(t, nil)
	next, _ = m.Update(apiErrorMsg{err: errors.New("boom")})
	if !strings.Contains(plain(next.(Model).View()), "could not refresh: boom") {
		t.Fatal("other errors unchanged")
	}
}

// ---- badges --------------------------------------------------------------------------

func TestInboxRowWithQueuedWriteShowsSyncAndCannotBeClaimed(t *testing.T) {
	o, m := newOff8(t, nil)
	m = keys(m, "3") // INBOX
	o.fw.createErr = errNet
	m, _ = qtap(m, "a")
	m = typ(m, "Fix gate")
	m, cmd := qtap(m, "enter") // an unassigned task made offline
	m = settle(m, cmd)
	row := line(m, "Fix gate")
	if !strings.Contains(row, "SYNC") || strings.Contains(row, "c CLAIM") {
		t.Fatalf("a queued inbox row shows SYNC instead of the claim chip: %q\n%s", row, view(m))
	}
	m = keys(m, "c")
	if o.fw.n() != 0 || o.queue.Len() != 1 {
		t.Fatalf("a queued row must not be claimed: calls %d queue %d", o.fw.n(), o.queue.Len())
	}
	// once it has synced the chip is back
	o.fw.createErr = nil
	m = tick(m)
	if hasSync(m, "Fix gate") {
		t.Fatal("SYNC must go after the sync")
	}
}

func TestSyncBadgeInAllTasksAndDrawers(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space") // Standup
	m = keys(m, "A")
	if !hasSync(m, "Standup") {
		t.Fatalf("All tasks row has no SYNC:\n%s", view(m))
	}
	m = keys(m, "A")
	// a row in the WATCHING drawer (someone else's task) with a queued write
	if _, err := o.queue.Enqueue(writequeue.Entry{Action: writequeue.Update, RecordID: "w1", Data: map[string]any{"notes": "x"}}); err != nil {
		t.Fatal(err)
	}
	m = m.refreshQueue().sync()
	if !hasSync(m, "Fix bike tyre") {
		t.Fatalf("drawer row has no SYNC:\n%s", view(m))
	}
}

func TestHelpLegendSyncIsTrueNow(t *testing.T) {
	_, m := newOff8(t, nil)
	m = keys(m, "?")
	if !strings.Contains(view(m), "SYNC") || !strings.Contains(view(m), "waiting to upload") {
		t.Fatalf("help:\n%s", view(m))
	}
}

func TestGoldenTodayOfflineWithSyncRow(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space") // Standup done, queued
	v := view(m)
	frameOK(t, "golden", v, 80, 24)
	golden(t, "today_80x24_offline_sync.golden", v)
}

func TestOfflineHeaderFitsAtEverySize(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space")
	for w := 20; w <= 100; w += 4 {
		for h := 6; h <= 30; h += 4 {
			next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
			v := next.(Model).View()
			frameOK(t, "offline", plain(v), w, h)
		}
	}
	// at 40 columns the marker is shed after the date's neighbours, never the title
	next, _ := m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	if first := strings.Split(view(next.(Model)), "\n")[0]; !strings.HasPrefix(first, "MY DAY") || !strings.Contains(first, "WED 26 NOV") {
		t.Fatalf("header: %q", first)
	}
}

func TestNextUpRowShowsSyncForAQueuedWrite(t *testing.T) {
	o, m := newOff8(t, nil)
	if _, err := o.queue.Enqueue(writequeue.Entry{Action: writequeue.Update, RecordID: "t1", Data: map[string]any{"notes": "x"}}); err != nil {
		t.Fatal(err)
	}
	m = m.refreshQueue().sync()
	if got := line(m, "Test"); !strings.Contains(got, "SYNC") {
		t.Fatalf("next-up row: %q", got)
	}
}
