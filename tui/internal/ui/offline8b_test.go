package ui

// Step 8, review round: idempotent creates, refusal handling, claims, queue
// corruption, Updates SYNC, cancelled creates.

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/writequeue"
)

var errTimeout = &url.Error{Op: "Post", URL: "http://pb.invalid/x", Err: context.DeadlineExceeded}

func titleCount(fw *fakeWriter, title string) int {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	n := 0
	for _, t := range fw.tasks {
		if t.Title == title {
			n++
		}
	}
	return n
}

// quick adds title with the create failing with err.
func addOffline(t *testing.T, o *off8, m Model, title string, err error) Model {
	t.Helper()
	o.fw.createErr = err
	m, _ = qtap(m, "a")
	m = typ(m, title)
	m, cmd := qtap(m, "enter")
	return settle(m, cmd)
}

// ---- item 1: idempotent creates ----------------------------------------------

func TestNewTaskIDFormat(t *testing.T) {
	re := regexp.MustCompile(`^[a-z0-9]{15}$`) // vandag-pb-schema.json: id pattern ^[a-z0-9]+$, min 15, max 15
	seen := map[string]bool{}
	letters := map[rune]bool{}
	for i := 0; i < 2000; i++ {
		id := NewTaskID()
		if !re.MatchString(id) || !validClientID(id) {
			t.Fatalf("bad id %q", id)
		}
		if seen[id] {
			t.Fatalf("repeated id %q", id)
		}
		seen[id] = true
		for _, c := range id {
			letters[c] = true
		}
	}
	if len(letters) != 36 {
		t.Fatalf("only %d of 36 characters ever used", len(letters))
	}
}

func TestCreatesCarryAValidClientID(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m.cfg.NewID = NewTaskID
	m, _ = qtap(m, "a")
	m = typ(m, "Buy milk")
	m, cmd := qtap(m, "enter")
	if len(m.tasks) == 0 || !validClientID(m.today.CursorID()) {
		t.Fatalf("the temporary task must have the real id from the start: %q", m.today.CursorID())
	}
	id := m.today.CursorID()
	m = settle(m, cmd)
	if len(fw.creates) != 1 || fw.creates[0]["id"] != id {
		t.Fatalf("the POST must send the id: %v", fw.creates)
	}
	if countIn(m, id) != 1 || taskByID(m, id).Updated != "server" {
		t.Fatalf("one copy, adopted from the server: %+v", m.tasks)
	}
}

func TestTimeoutAfterTheServerStoredItGivesExactlyOneRecord(t *testing.T) {
	o, m := newOff8(t, nil)
	o.validIDs = true
	o.fw.storeBeforeErr = true
	m = addOffline(t, o, m, "Buy milk", errTimeout)
	if titleCount(o.fw, "Buy milk") != 1 {
		t.Fatal("setup: the server should have stored it already")
	}
	if es := o.queue.List(); len(es) != 1 || !es[0].MaybeSent {
		t.Fatalf("a timed-out create must be marked as maybe sent: %+v", es)
	}
	o.fw.createErr = nil
	m = tick(m)
	if got := titleCount(o.fw, "Buy milk"); got != 1 {
		t.Fatalf("the replay made %d records, want exactly 1", got)
	}
	if o.queue.Len() != 0 || len(m.pendingWrites) != 0 || countTitle(m, "Buy milk") != 1 {
		t.Fatalf("queue %d pending %v shown %d", o.queue.Len(), m.pendingWrites, countTitle(m, "Buy milk"))
	}
	if got := taskByID(m, o.fw.tasks[len(o.fw.tasks)-1].ID); got.Updated != "server" {
		t.Fatalf("the server's record should have been adopted: %+v", got)
	}
}

func TestCrashAfterSendThenReopenAndReplayGivesOneRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	q1, _ := writequeue.Open(path)
	o, m := newOff8(t, nil)
	o.validIDs = true
	o.queue = q1
	m.cfg.Queue, m.queue = q1, q1
	m = addOffline(t, o, m, "Buy milk", errNet)
	o.fw.createErr = nil
	// the process dies after the POST succeeded and before the entry was removed
	var saves int
	q1.SaveHook = func() error {
		saves++
		if saves > 1 { // the first save is the "about to send" mark; the removal never lands
			return errors.New("killed")
		}
		return nil
	}
	_ = tick(m)
	if titleCount(o.fw, "Buy milk") != 1 {
		t.Fatal("setup: the create should have reached the server")
	}
	// restart
	q2, err := writequeue.Open(path)
	if err != nil || q2.Len() != 1 {
		t.Fatalf("reopen: %v len %d", err, q2.Len())
	}
	o2 := &off8{fw: o.fw, queue: q2, validIDs: true}
	var cur tea.Model = New(o2.config())
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m2 := send(cur.(Model), tasksLoadedMsg(fixture()))
	m2 = tick(m2)
	if got := titleCount(o.fw, "Buy milk"); got != 1 {
		t.Fatalf("%d records after the replay, want 1", got)
	}
	if q2.Len() != 0 || countTitle(m2, "Buy milk") != 1 {
		t.Fatalf("queue %d shown %d", q2.Len(), countTitle(m2, "Buy milk"))
	}
}

func TestFailedQueueSaveAfterASuccessfulSendDoesNotResendForever(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	q, _ := writequeue.Open(path)
	o, m := newOff8(t, nil)
	o.validIDs = true
	o.queue = q
	m.cfg.Queue, m.queue = q, q
	m = addOffline(t, o, m, "Buy milk", errNet)
	o.fw.createErr = nil
	saves := 0
	q.SaveHook = func() error { // the "about to send" mark lands; the removal never does
		if saves++; saves > 1 {
			return errors.New("disk full")
		}
		return nil
	}
	for i := 0; i < 3; i++ {
		m = tick(m)
		if got := titleCount(o.fw, "Buy milk"); got != 1 {
			t.Fatalf("tick %d: %d records", i, got)
		}
		if !strings.Contains(statusLine(m), "sync stopped") {
			t.Fatalf("tick %d: status %q", i, statusLine(m))
		}
		m, _ = tap(m, "j") // acknowledge
	}
	if countTitle(m, "Buy milk") != 1 {
		t.Fatalf("shown %d times", countTitle(m, "Buy milk"))
	}
	q.SaveHook = nil
	m = tick(m)
	if q.Len() != 0 || titleCount(o.fw, "Buy milk") != 1 {
		t.Fatalf("queue %d records %d", q.Len(), titleCount(o.fw, "Buy milk"))
	}
}

func TestOfflineCreateThenDeleteThenDrainRemovesTheRightRecord(t *testing.T) {
	t.Run("never sent: cancelled, nothing is sent", func(t *testing.T) {
		o, m := newOff8(t, nil)
		o.validIDs = true
		m = addOffline(t, o, m, "Buy milk", errNet) // DNS failure: provably not sent
		id := m.today.CursorID()
		if es := o.queue.List(); len(es) != 1 || es[0].MaybeSent {
			t.Fatalf("queue: %+v", es)
		}
		m = keys(m, "space") // an update queued behind the create
		m = go5(openTaskScreen(t, m, id), "d", "y")
		if o.queue.Len() != 0 || countIn(m, id) != 0 {
			t.Fatalf("create and its update must be forgotten: queue %d", o.queue.Len())
		}
		creates, calls, dels := len(o.fw.creates), o.fw.n(), len(o.fw.deletes)
		o.fw.createErr = nil
		m = tick(m)
		if len(o.fw.creates) != creates || o.fw.n() != calls || len(o.fw.deletes) != dels || titleCount(o.fw, "Buy milk") != 0 {
			t.Fatalf("something was sent: creates %d calls %d deletes %d", len(o.fw.creates), o.fw.n(), len(o.fw.deletes))
		}
	})
	t.Run("maybe sent: the delete follows the create", func(t *testing.T) {
		o, m := newOff8(t, nil)
		o.validIDs = true
		o.fw.storeBeforeErr = true
		m = addOffline(t, o, m, "Buy milk", errTimeout) // stored, answer lost
		id := m.today.CursorID()
		m = go5(openTaskScreen(t, m, id), "d", "y")
		es := o.queue.List()
		if len(es) != 2 || es[0].Action != writequeue.Create || es[1].Action != writequeue.Delete || es[1].RecordID != id {
			t.Fatalf("a create that may be on the server cannot be cancelled: %+v", es)
		}
		if countIn(m, id) != 0 {
			t.Fatal("hidden meanwhile")
		}
		o.fw.createErr = nil
		m = tick(m)
		if titleCount(o.fw, "Buy milk") != 0 {
			t.Fatalf("the ghost record is still on the server: %d", titleCount(o.fw, "Buy milk"))
		}
		if o.queue.Len() != 0 || countIn(m, id) != 0 {
			t.Fatalf("queue %d", o.queue.Len())
		}
	})
	t.Run("other tasks are untouched", func(t *testing.T) {
		o, m := newOff8(t, nil)
		o.validIDs = true
		o.fw.err = errNet
		m = keys(m, "space") // an unrelated queued update (Standup)
		m = addOffline(t, o, m, "Buy milk", errNet)
		id := m.today.CursorID()
		m = go5(openTaskScreen(t, m, id), "d", "y")
		es := o.queue.List()
		if len(es) != 1 || es[0].RecordID != "t0" {
			t.Fatalf("only the unrelated entry should be left: %+v", es)
		}
	})
}

// ---- item 2: which failures drop ------------------------------------------------

func TestReplayVerdictsByStatus(t *testing.T) {
	cases := []struct {
		status    int
		kept      bool
		blocked   bool
		wantInErr string
	}{
		{401, true, true, "sign-in expired — run vandag-tui login, queued changes are kept"},
		{403, false, false, "could not sync “Standup”: pocketbase: HTTP 403"},
		{429, true, false, ""},
		{500, true, false, ""},
		{503, true, false, ""},
		{400, false, false, "could not sync “Standup”: pocketbase: HTTP 400"},
		{404, false, false, "“Standup” was deleted on the server"},
	}
	for _, c := range cases {
		o, m := newOff8(t, nil)
		o.fw.err = errNet
		m = keys(m, "space")
		m, _ = tap(m, "j") // (clears nothing: the queue is quiet)
		o.fw.err = &pbapi.APIError{Status: c.status}
		m = tick(m)
		if (o.queue.Len() == 1) != c.kept {
			t.Errorf("%d: queue len %d, kept=%v", c.status, o.queue.Len(), c.kept)
		}
		if m.syncBlocked != c.blocked {
			t.Errorf("%d: blocked = %v", c.status, m.syncBlocked)
		}
		st := statusLine(m)
		if c.wantInErr == "" && (strings.Contains(st, "could not") || strings.Contains(st, "expired")) {
			t.Errorf("%d: a retry is not an error, status %q", c.status, st)
		}
		if c.wantInErr != "" && !strings.Contains(st, c.wantInErr) {
			t.Errorf("%d: status %q, want %q", c.status, st, c.wantInErr)
		}
		if c.kept {
			if tk := taskByID(m, "t0"); tk.Status != domain.StatusDone || !m.pendingWrites["t0"] {
				t.Errorf("%d: the change and SYNC must stay: %+v", c.status, tk)
			}
		}
		// what happens on the next tick
		n := o.fw.n()
		o.fw.err = nil
		m = tick(m)
		switch {
		case c.blocked:
			if o.fw.n() != n || o.queue.Len() != 1 {
				t.Errorf("%d: nothing may be sent after a 401 this session (sent %d)", c.status, o.fw.n()-n)
			}
		case c.kept:
			if o.queue.Len() != 0 {
				t.Errorf("%d: a kept write must go through once the server is well again", c.status)
			}
		}
	}
}

func TestExpiredSignInMessageStaysOnTheErrorLine(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space")
	o.fw.err = &pbapi.APIError{Status: 401}
	m = tick(m)
	m = keys(m, "j") // a key acknowledges the one-off error, the blocked state stays
	if !strings.Contains(statusLine(m), "sign-in expired") {
		t.Fatalf("status %q", statusLine(m))
	}
}

func TestUnknownReplayFailureIsKeptNotDropped(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space")
	o.fw.err = errors.New("pocketbase: decode response: unexpected EOF")
	m = tick(m)
	if o.queue.Len() != 1 {
		t.Fatal("only a refusal may drop a write")
	}
}

// ---- item 4: claims ---------------------------------------------------------------

func TestQueuedClaimDoesNotOverwriteSomeoneElsesClaim(t *testing.T) {
	o, m := newOff8(t, nil)
	m = keys(m, "3") // INBOX
	o.fw.getErr = errNet
	m = keys(m, "c") // claims the first inbox row, offline
	var id string
	for k := range m.pendingWrites {
		id = k
	}
	es := o.queue.List()
	if len(es) != 1 || es[0].Intent == nil || es[0].Intent.Kind != writequeue.IntentClaim {
		t.Fatalf("a claim of an unassigned task is queued with its precondition: %+v", es)
	}
	if tk := taskByID(m, id); len(tk.Assignee) != 1 || tk.Assignee[0] != "m1" {
		t.Fatalf("optimistic claim: %+v", tk)
	}
	// meanwhile Kimberly took it
	o.fw.getErr = nil
	o.fw.mu.Lock()
	for i := range o.fw.tasks {
		if o.fw.tasks[i].ID == id {
			o.fw.tasks[i].Assignee = []string{"m2"}
		}
	}
	o.fw.mu.Unlock()
	n := o.fw.n()
	m = tick(m)
	if o.fw.n() != n {
		t.Fatalf("the PATCH must not be sent: %+v", o.fw.calls[n:])
	}
	if o.queue.Len() != 0 || !strings.Contains(statusLine(m), "already claimed by Kimberly") {
		t.Fatalf("queue %d status %q", o.queue.Len(), statusLine(m))
	}
	if tk := taskByID(m, id); len(tk.Assignee) != 1 || tk.Assignee[0] != "m2" {
		t.Fatalf("the task must show Kimberly's claim: %+v", tk)
	}
}

func TestQueuedClaimGoesThroughWhenNobodyElseClaimed(t *testing.T) {
	o, m := newOff8(t, nil)
	m = keys(m, "3")
	o.fw.getErr = errNet
	m = keys(m, "c")
	o.fw.getErr = nil
	m = tick(m)
	c := lastCall(t, o.fw)
	if o.queue.Len() != 0 || c.patch["assignee"] == nil {
		t.Fatalf("calls %+v queue %d", o.fw.calls, o.queue.Len())
	}
}

func TestLiveClaimChecksTheServerCopyFirst(t *testing.T) {
	o, m := newOff8(t, nil)
	m = keys(m, "3")
	id := m.today.CursorID()
	o.fw.mu.Lock()
	for i := range o.fw.tasks {
		if o.fw.tasks[i].ID == id {
			o.fw.tasks[i].Assignee = []string{"m2"} // taken since our last load
		}
	}
	o.fw.mu.Unlock()
	m = keys(m, "c")
	if o.fw.n() != 0 || !strings.Contains(statusLine(m), "already claimed by Kimberly") {
		t.Fatalf("calls %+v status %q", o.fw.calls, statusLine(m))
	}
	if tk := taskByID(m, id); len(tk.Assignee) != 0 {
		t.Fatalf("the optimistic claim must be reverted: %+v", tk)
	}
	// and an unclaimed one goes through as before
	o2, m2 := newOff8(t, nil)
	m2 = keys(m2, "3", "c")
	if o2.fw.n() != 1 || o2.fw.gets != 1 {
		t.Fatalf("patches %d gets %d", o2.fw.n(), o2.fw.gets)
	}
}

// ---- item 5: queue corruption mid-session ---------------------------------------

func TestQueueFileCorruptedMidSessionKeepsEntriesAndSaysSoOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	q, _ := writequeue.Open(path)
	o, m := newOff8(t, nil)
	o.queue = q
	m.cfg.Queue, m.queue = q, q
	o.fw.err = errNet
	m = keys(m, "space")
	if q.Len() != 1 {
		t.Fatal("setup")
	}
	if err := writeFile(path, "{broken"); err != nil {
		t.Fatal(err)
	}
	m = tick(m)
	if q.Len() != 1 || !m.pendingWrites["t0"] || !hasSync(m, "Standup") {
		t.Fatalf("the corrupt file emptied the queue: len %d pending %v", q.Len(), m.pendingWrites)
	}
	if !strings.Contains(statusLine(m), "offline queue:") {
		t.Fatalf("status %q", statusLine(m))
	}
	m, _ = tap(m, "j")
	m = tick(m)
	if strings.Contains(statusLine(m), "offline queue:") {
		t.Fatal("must be told once")
	}
}

// ---- item 6: Updates ------------------------------------------------------------------

func TestUpdatesShowsSyncAndRefusesClaimWhilePending(t *testing.T) {
	o, m := newOff8(t, func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "i1" {
				d.Tasks[i].Created = "2025-11-26 09:00:00.000Z" // by Kimberly, unassigned, new
			}
		}
	})
	_ = o
	if _, err := o.queue.Enqueue(writequeue.Entry{Action: writequeue.Update, RecordID: "i1", Data: map[string]any{"notes": "x"}}); err != nil {
		t.Fatal(err)
	}
	m = m.refreshQueue().sync()
	m = keys(m, "u")
	if m.screen != ScreenUpdates {
		t.Fatalf("screen %v", m.screen)
	}
	if got := line(m, "Buy lightbulbs"); !strings.Contains(got, "SYNC") {
		t.Fatalf("Updates row has no SYNC: %q\n%s", got, view(m))
	}
	n := o.fw.n()
	m = keys(m, "c")
	if o.fw.n() != n || !strings.Contains(statusLine(m), "still syncing — try again in a moment") {
		t.Fatalf("status %q", statusLine(m))
	}
	frameOK(t, "updates", view(m), 80, 24)
	// the same on the Inbox
	m = keys(m, "esc", "3")
	m = cursorInbox(t, m, "i1")
	if got := line(m, "Buy lightbulbs"); !strings.Contains(got, "SYNC") || strings.Contains(got, "c CLAIM") {
		t.Fatalf("inbox row: %q", got)
	}
	m = keys(m, "c")
	if !strings.Contains(statusLine(m), "still syncing — try again in a moment") {
		t.Fatalf("inbox status %q", statusLine(m))
	}
}

func cursorInbox(t *testing.T, m Model, id string) Model {
	t.Helper()
	for i := 0; i < 10 && m.today.CursorID() != id; i++ {
		m = keys(m, "j")
	}
	if m.today.CursorID() != id {
		t.Fatalf("inbox cursor on %q", m.today.CursorID())
	}
	return m
}

// ---- item 10: 404 ---------------------------------------------------------------------

func TestReplayOf404UsesTheTitleBeforeTheEditAndDropsTheTask(t *testing.T) {
	o, m := newOff8(t, nil)
	if _, err := o.queue.Enqueue(writequeue.Entry{Action: writequeue.Update, RecordID: "t0",
		Data: map[string]any{"title": "Renamed"}, Title: "Standup", Undo: map[string]any{"title": "Standup"}}); err != nil {
		t.Fatal(err)
	}
	m = m.refreshQueue()
	m.tasks = m.overlayQueue(m.tasks, nil)
	if taskByID(m, "t0").Title != "Renamed" {
		t.Fatal("setup")
	}
	o.fw.err = &pbapi.APIError{Status: 404}
	o.fw.tasks = withoutTask(o.fw.tasks, "t0") // it really is gone on the server
	m = tick(m)
	if !strings.Contains(statusLine(m), "“Standup” was deleted on the server") || strings.Contains(statusLine(m), "Renamed") {
		t.Fatalf("status %q", statusLine(m))
	}
	if countIn(m, "t0") != 0 || o.queue.Len() != 0 {
		t.Fatal("the task must be gone locally")
	}
}

func writeFile(path, content string) error { return os.WriteFile(path, []byte(content), 0o600) }
