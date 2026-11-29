package ui

// Step 9: realtime (§7). The model's side of the stream: reconciling events,
// layering them under unsettled writes, the reload on reconnect and the
// OFFLINE marker. The stream itself is tested in pbapi.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui/style"
)

func rtTaskEv(action string, t domain.Task) realtimeEventMsg {
	b, _ := json.Marshal(t)
	return realtimeEventMsg{collection: pbapi.CollectionTasks, action: action, record: b}
}

func rtMemberEv(action string, mb domain.Member) realtimeEventMsg {
	b, _ := json.Marshal(mb)
	return realtimeEventMsg{collection: pbapi.CollectionMembers, action: action, record: b}
}

// feed applies one message without running what it returns.
func feed(m Model, msg tea.Msg) Model {
	next, _ := m.Update(msg)
	return next.(Model)
}

func header(m Model) string { return strings.Split(view(m), "\n")[0] }

// byKimberly is a task Kimberly just made for Alex: the Updates screen's kind.
func byKimberly(id, title string) domain.Task {
	return domain.Task{ID: id, Title: title, Assignee: []string{"m1"}, CreatedBy: "m2", Status: domain.StatusOpen,
		Due: "2025-11-26 00:00:00.000Z", AllDay: true, Created: "2025-11-26 09:00:00.000Z"}
}

func TestRealtimeCreateByAnotherMemberAppearsAndLightsNew(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	if strings.Contains(header(m), "NEW") {
		t.Fatalf("no NEW expected yet: %q", header(m))
	}
	m = feed(m, rtTaskEv("create", byKimberly("n1", "Water the ferns")))
	if !hasTask(m.tasks, "n1") || !strings.Contains(view(m), "Water the ferns") {
		t.Fatalf("created task not shown:\n%s", view(m))
	}
	if !strings.Contains(header(m), "● 1 NEW") {
		t.Fatalf("header = %q", header(m))
	}
	m = feed(m, rtTaskEv("create", byKimberly("n2", "Mow the lawn")))
	if !strings.Contains(header(m), "● 2 NEW") {
		t.Fatalf("header = %q", header(m))
	}
	// Created by me: not new.
	mine := byKimberly("n3", "My own")
	mine.CreatedBy = "m1"
	m = feed(m, rtTaskEv("create", mine))
	if !strings.Contains(header(m), "● 2 NEW") || !hasTask(m.tasks, "n3") {
		t.Fatalf("header = %q", header(m))
	}
}

func TestRealtimeCreateOfAKnownIDIsIgnoredLikeTheWeb(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	dup := byKimberly("t0", "Different title")
	m = feed(m, rtTaskEv("create", dup))
	if countIn(m, "t0") != 1 || taskByID(m, "t0").Title != "Standup" {
		t.Fatalf("t0 = %+v", taskByID(m, "t0"))
	}
	// An update of an unknown id adds nothing either.
	m = feed(m, rtTaskEv("update", byKimberly("zz", "Ghost")))
	if hasTask(m.tasks, "zz") {
		t.Fatal("update of an unknown id created a task")
	}
	m = feed(m, realtimeEventMsg{collection: "vandag_tasks", action: "mystery", record: json.RawMessage(`{"id":"t0"}`)})
	m = feed(m, realtimeEventMsg{collection: "vandag_tasks", action: "update", record: json.RawMessage(`not json`)})
	m = feed(m, realtimeEventMsg{collection: "other", action: "update", record: json.RawMessage(`{"id":"t0"}`)})
	if taskByID(m, "t0").Title != "Standup" || len(m.tasks) != len(fixture().Tasks) {
		t.Fatal("a junk event changed the list")
	}
}

func TestRealtimeUpdateChangesTheRow(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	t0 := taskByID(m, "t0")
	t0.Title = "Standup moved"
	t0.Status = domain.StatusDone
	t0.DoneAt = "2025-11-26 09:40:00.000Z"
	m = feed(m, rtTaskEv("update", t0))
	if got := line(m, "Standup moved"); got == "" || !strings.Contains(got, "[x]") {
		t.Fatalf("row:\n%s", view(m))
	}
	if strings.Contains(view(m), "Standup ") && !strings.Contains(view(m), "Standup moved") {
		t.Fatal("old title still shown")
	}
}

func TestRealtimeDeleteRemovesTheRowAndLeavesTheTaskScreen(t *testing.T) {
	fw := &fakeWriter{}
	m := newW5(t, 80, 24, fw, nil)
	m = feed(m, rtTaskEv("delete", domain.Task{ID: "a2"}))
	if countIn(m, "a2") != 0 || strings.Contains(view(m), "Take Out Paper Bin") {
		t.Fatalf("row not removed:\n%s", view(m))
	}
	m = openTaskScreen(t, m, "a1")
	m = feed(m, rtTaskEv("delete", domain.Task{ID: "a1"}))
	if m.screen != ScreenToday || strings.Contains(view(m), "Fix light switch") {
		t.Fatalf("Task screen stayed on a deleted task (screen %v):\n%s", m.screen, view(m))
	}
}

func TestRealtimeDeleteLeavesTheEditScreen(t *testing.T) {
	fw := &fakeWriter{}
	m := newW5(t, 80, 24, fw, nil)
	m = cursorTo(t, m, "a1")
	m = go5(m, "e")
	if m.screen != ScreenEdit {
		t.Fatalf("no Edit screen: %v", m.screen)
	}
	m = feed(m, rtTaskEv("delete", domain.Task{ID: "a1"}))
	if m.screen != ScreenToday {
		t.Fatalf("Edit stayed on a deleted task (screen %v)", m.screen)
	}
}

func TestRealtimeUpdateKeepsAnInflightOptimisticChange(t *testing.T) {
	fw := &fakeWriter{}
	m := newW5(t, 80, 24, fw, nil)
	m, cmd := tap(m, "space") // Standup done, write not settled
	if _, busy := m.inflight["t0"]; !busy {
		t.Fatal("expected an in-flight write")
	}
	// Someone edits the title; the server's record is not done yet.
	srv := taskByID(m, "t0")
	srv.Status, srv.DoneAt, srv.Title = domain.StatusOpen, "", "Standup (room 2)"
	m = feed(m, rtTaskEv("update", srv))
	got := taskByID(m, "t0")
	if got.Status != domain.StatusDone || got.DoneAt == "" || got.Title != "Standup (room 2)" {
		t.Fatalf("a realtime update clobbered the optimistic change: %+v", got)
	}
	m = settle(m, cmd)
	if taskByID(m, "t0").Status != domain.StatusDone || len(m.inflight) != 0 {
		t.Fatalf("after the write settled: %+v", taskByID(m, "t0"))
	}
	// A later update (the server's echo of our own write) just applies.
	echo := taskByID(m, "t0")
	echo.Title = "Standup (room 3)"
	m = feed(m, rtTaskEv("update", echo))
	if taskByID(m, "t0").Title != "Standup (room 3)" {
		t.Fatal("update after settling was ignored")
	}
}

func TestRealtimeUpdateKeepsTheQueuedOverlay(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space") // Standup done, queued
	if !m.pendingWrites["t0"] {
		t.Fatal("not queued")
	}
	srv := fixture().Tasks[1] // t0 as the server has it: open
	srv.Title = "Standup (room 2)"
	m = feed(m, rtTaskEv("update", srv))
	got := taskByID(m, "t0")
	if got.Status != domain.StatusDone || got.Title != "Standup (room 2)" || !hasSync(m, "Standup (room 2)") {
		t.Fatalf("overlay lost: %+v / %q", got, line(m, "Standup"))
	}
	if o.queue.Len() != 1 {
		t.Fatal("the queue entry must stay")
	}
}

func TestRealtimeDeleteOfATaskWithAQueuedUpdateActsLikeAReload(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.err = errNet
	m = keys(m, "space") // queued update on t0
	m = feed(m, rtTaskEv("delete", domain.Task{ID: "t0"}))
	if countIn(m, "t0") != 0 {
		t.Fatal("task not removed")
	}
	if o.queue.Len() != 1 {
		t.Fatal("the queued entry stays until it is settled")
	}
	// The reload path agrees: the server lacks it, the overlay shows nothing.
	m = send(m, tasksLoadedMsg(func() Data { d := fixture(); d.Tasks = append(d.Tasks[:1:1], d.Tasks[2:]...); return d }()))
	if countIn(m, "t0") != 0 {
		t.Fatal("overlay resurrected the task")
	}
	// At drain the server says 404: the entry is dropped with a message.
	o.fw.err = &pbapi.APIError{Status: 404}
	m = tick(m)
	if o.queue.Len() != 0 || countIn(m, "t0") != 0 || !strings.Contains(statusLine(m), "deleted on the server") {
		t.Fatalf("queue %d status %q", o.queue.Len(), statusLine(m))
	}
}

func TestRealtimeUpdateOfAQueuedDeleteStaysHidden(t *testing.T) {
	o, m := newOff8(t, nil)
	o.fw.delErr = errNet
	m = go5(openTaskScreen(t, m, "a1"), "d", "y")
	a1 := fixture().Tasks[2]
	a1.Title = "changed elsewhere"
	m = feed(m, rtTaskEv("update", a1))
	m = feed(m, rtTaskEv("create", a1))
	if countIn(m, "a1") != 0 {
		t.Fatal("a queued delete was undone by an event")
	}
}

func TestRealtimeEventForATaskBeingDeletedIsIgnored(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	m = m.setDeleting("a1", true)
	m.tasks = withoutTask(m.tasks, "a1")
	a1 := fixture().Tasks[2]
	m = feed(m, rtTaskEv("create", a1))
	m = feed(m, rtTaskEv("update", a1))
	if countIn(m, "a1") != 0 {
		t.Fatal("event resurrected a task whose delete is in flight")
	}
}

func TestRealtimeMemberUpdateResortsTheTabs(t *testing.T) {
	m := newModel(t, noon, 100, 24)
	tabs := func() (int, int) {
		h := strings.Split(view(m), "\n")[1]
		return strings.Index(h, "ALEX"), strings.Index(h, "KIMBERLY")
	}
	if n, k := tabs(); n < 0 || k < 0 || n > k {
		t.Fatalf("expected Alex before Kimberly:\n%s", view(m))
	}
	alex := m.members[0]
	alex.Sort = 9
	m = feed(m, rtMemberEv("update", alex))
	if m.members[0].ID != "m2" || m.members[1].ID != "m1" {
		t.Fatalf("members = %+v", m.members)
	}
	if n, k := tabs(); n < 0 || k < 0 || k > n {
		t.Fatalf("tabs not re-sorted:\n%s", view(m))
	}
	// Equal sort keeps the existing order (stable), like Array.sort.
	kim := m.members[0]
	kim.Sort = 9
	m = feed(m, rtMemberEv("update", kim))
	if m.members[0].ID != "m2" {
		t.Fatalf("not stable: %+v", m.members)
	}
}

func TestRealtimeMemberCreateDeleteAndViewedTab(t *testing.T) {
	m := newModel(t, noon, 100, 24)
	m = feed(m, rtMemberEv("create", domain.Member{ID: "m3", Household: "h1", Name: "Oma", Sort: 3}))
	if len(m.members) != 3 || m.members[2].ID != "m3" {
		t.Fatalf("members = %+v", m.members)
	}
	m = feed(m, rtMemberEv("create", domain.Member{ID: "m3", Name: "Dup", Sort: 4}))
	if len(m.members) != 3 || m.members[2].Name != "Oma" {
		t.Fatal("create of a known member must be ignored")
	}
	m = press(m, "3") // Oma's tab
	if m.viewing != "m3" {
		t.Fatalf("viewing %q", m.viewing)
	}
	m = feed(m, rtMemberEv("delete", domain.Member{ID: "m3"}))
	if len(m.members) != 2 || m.viewing != "m1" {
		t.Fatalf("members %+v viewing %q", m.members, m.viewing)
	}
}

func TestRealtimeReconnectReloadsEverything(t *testing.T) {
	o, m := newOff8(t, nil)
	// While the stream was down the server got a new task.
	o.fw.mu.Lock()
	o.fw.tasks = append(o.fw.tasks, byKimberly("n9", "Missed while away"))
	o.fw.mu.Unlock()
	before := o.loads.Load()
	m = send(m, realtimeConnectedMsg{})
	if o.loads.Load() != before+1 || !hasTask(m.tasks, "n9") {
		t.Fatalf("no reload on reconnect: loads %d->%d", before, o.loads.Load())
	}
	if !strings.Contains(header(m), "● 1 NEW") {
		t.Fatalf("header %q", header(m))
	}
}

func TestRealtimeLostStreamPlusFailedLoadMeansOffline_ReconnectClearsIt(t *testing.T) {
	o, m := newOff8(t, nil)
	o.setLoadErr(errNet)
	m = send(m, realtimeDisconnectedMsg{err: fmt.Errorf("eof")})
	if !m.offline || !strings.Contains(header(m), "OFFLINE") {
		t.Fatalf("not offline:\n%s", view(m))
	}
	if len(m.tasks) == 0 {
		t.Fatal("the data must stay on screen")
	}
	o.setLoadErr(nil)
	m = send(m, realtimeConnectedMsg{})
	if m.offline || strings.Contains(header(m), "OFFLINE") {
		t.Fatalf("still offline after a reconnect and a good load:\n%s", view(m))
	}
}

func TestRealtimeLostStreamAloneDoesNotShowOffline(t *testing.T) {
	o, m := newOff8(t, nil) // the server still answers
	m = send(m, realtimeDisconnectedMsg{err: fmt.Errorf("eof")})
	if m.offline || o.loads.Load() != 1 {
		t.Fatalf("offline=%v loads=%d", m.offline, o.loads.Load())
	}
}

func TestRealtimeEventClearsOffline(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	m.offline = true
	m = feed(m, rtTaskEv("update", taskByID(m, "t0")))
	if m.offline {
		t.Fatal("an event proves the server is there (setOffline(false))")
	}
}

func TestRealtimeRecordsAreSanitised(t *testing.T) {
	m := newModel(t, noon, 100, 24)
	evil := byKimberly("e1", "Evil\x1b]0;pwned\x07 task\x1b[2J")
	evil.Notes = "n\x1b[31mred\u009b"
	m = feed(m, rtTaskEv("create", evil))
	up := taskByID(m, "t0")
	up.Title = "Stand\x1b]52;c;AAAA\x07up"
	m = feed(m, rtTaskEv("update", up))
	mb := m.members[1]
	mb.Name = "Kim\x1b[2Jberly"
	m = feed(m, rtMemberEv("update", mb))
	for _, f := range []func(Model) Model{func(m Model) Model { return m }, func(m Model) Model { return press(m, "u") }} {
		v := f(m).View()
		for _, bad := range []string{"\x1b]", "\x07", "\x1b[2J", "\u009b"} {
			if strings.Contains(v, bad) {
				t.Fatalf("view carries %q:\n%q", bad, v)
			}
		}
	}
	if taskByID(m, "e1").Title != "Evil]0;pwned task[2J" {
		t.Fatalf("title = %q", taskByID(m, "e1").Title)
	}
	if strings.ContainsAny(taskByID(m, "e1").Notes, "\x1b\u009b") {
		t.Fatal("notes not sanitised")
	}
}

func TestRealtimeRefreshesAnOpenUpdatesScreen(t *testing.T) {
	m := newModel(t, noon, 100, 24)
	m = press(m, "u")
	if m.screen != ScreenUpdates {
		t.Fatalf("screen %v", m.screen)
	}
	m = feed(m, rtTaskEv("create", byKimberly("n1", "Water the ferns")))
	if v := view(m); !strings.Contains(v, "Water the ferns") || !strings.Contains(v, "by Kimberly") {
		t.Fatalf("Updates did not refresh:\n%s", v)
	}
	m = feed(m, rtTaskEv("delete", domain.Task{ID: "n1"}))
	if strings.Contains(view(m), "Water the ferns") {
		t.Fatalf("Updates still lists a deleted task:\n%s", view(m))
	}
}

// ---- stale reloads ---------------------------------------------------------

func TestStaleReloadCannotBringBackARealtimeDeletedTask(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	m = feed(m, rtTaskEv("delete", domain.Task{ID: "a2"}))
	m = feed(m, tasksLoadedMsg(fixture())) // a load that began before the delete
	if countIn(m, "a2") != 0 {
		t.Fatal("a stale reload resurrected a deleted task")
	}
	m = feed(m, cachedLoadMsg(fixture()))
	if countIn(m, "a2") != 0 {
		t.Fatal("a stale cache load resurrected a deleted task")
	}
	// The server making it again (create event) lifts the mark.
	m = feed(m, rtTaskEv("create", fixture().Tasks[3]))
	if countIn(m, "a2") != 1 {
		t.Fatal("a re-created id must show")
	}
	m = feed(m, tasksLoadedMsg(fixture()))
	if countIn(m, "a2") != 1 {
		t.Fatal("and a load keeps it")
	}
}

func TestStaleReloadCannotBringBackALocallyDeletedTask(t *testing.T) {
	fw := &fakeWriter{}
	m := newW5(t, 80, 24, fw, nil)
	m = go5(openTaskScreen(t, m, "a1"), "d", "y") // DELETE settled
	if countIn(m, "a1") != 0 {
		t.Fatal("not deleted")
	}
	m = feed(m, tasksLoadedMsg(fixture())) // a reload that began before the DELETE finished
	if countIn(m, "a1") != 0 {
		t.Fatal("a stale reload resurrected a deleted task")
	}
}

func TestDeletedMarksAreBounded(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	for i := 0; i < goneLimit+50; i++ {
		m = m.markGone(fmt.Sprintf("x%d", i))
	}
	if len(m.gone) != goneLimit || len(m.goneOrder) != goneLimit || m.gone["x0"] || !m.gone["x"+fmt.Sprint(goneLimit+49)] {
		t.Fatalf("gone %d order %d", len(m.gone), len(m.goneOrder))
	}
}

// ---- the stream's life -----------------------------------------------------

func TestRealtimeStartsOnceAfterTheFirstLoadAndRunsTheChain(t *testing.T) {
	ch := make(chan pbapi.Event, 8)
	var starts atomic.Int32
	m := New(Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(),
		Realtime: func() <-chan pbapi.Event { starts.Add(1); return ch }})
	m = feed(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	if starts.Load() != 0 {
		t.Fatal("started before any load")
	}
	next, cmd := m.Update(tasksLoadedMsg(fixture()))
	m = next.(Model)
	if cmd == nil {
		t.Fatal("no command to start the stream")
	}
	started, ok := cmd().(realtimeStartedMsg)
	if !ok || starts.Load() != 1 {
		t.Fatalf("started msg %T, starts %d", started, starts.Load())
	}
	// A second load does not start another.
	if _, cmd2 := m.Update(tasksLoadedMsg(fixture())); cmd2 != nil {
		t.Fatal("a second load must not start the stream again")
	}
	next, wait := m.Update(started)
	m = next.(Model)
	ch <- pbapi.Event{Kind: pbapi.EventRecord, Collection: pbapi.CollectionTasks, Action: "create",
		Record: mustJSON(byKimberly("n1", "Water the ferns"))}
	msg := wait()
	ev, ok := msg.(realtimeEventMsg)
	if !ok {
		t.Fatalf("got %T", msg)
	}
	next, wait = m.Update(ev)
	m = next.(Model)
	if !hasTask(m.tasks, "n1") || wait == nil {
		t.Fatal("event not applied or the wait not re-armed")
	}
	ch <- pbapi.Event{Kind: pbapi.EventAuthError, Err: &pbapi.APIError{Status: 401}}
	next, wait = m.Update(wait())
	m = next.(Model)
	if wait != nil || !strings.Contains(statusLine(m), "live updates off") {
		t.Fatalf("auth error: wait=%v status %q", wait != nil, statusLine(m))
	}
	// Closing the channel ends the wait chain.
	m.rtCh = ch
	close(ch)
	if _, ok := waitRealtime(ch)().(realtimeClosedMsg); !ok {
		t.Fatal("closed channel must give realtimeClosedMsg")
	}
	next, wait = m.Update(realtimeClosedMsg{})
	if wait != nil || next.(Model).rtCh != nil {
		t.Fatal("closed: no more waiting")
	}
}

func mustJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func TestRealtimeStartsAfterAColdStartFromTheCache(t *testing.T) {
	var starts atomic.Int32
	m := New(Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(),
		Realtime: func() <-chan pbapi.Event { starts.Add(1); return nil }})
	next, cmd := m.Update(cachedLoadMsg(fixture()))
	if cmd == nil || !next.(Model).offline {
		t.Fatal("the stream should be started (it retries on its own) while offline")
	}
	cmd()
	if starts.Load() != 1 {
		t.Fatal("not started")
	}
}

func TestNoRealtimeWhenNotConfigured(t *testing.T) {
	m := New(Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark()})
	if _, cmd := m.Update(tasksLoadedMsg(fixture())); cmd != nil {
		t.Fatal("a command appeared with no stream configured")
	}
}

// The whole path against a real pbapi stream on an httptest server: a create
// pushed by the server shows up in the model, and cancelling stops the stream.
func TestRealtimeEndToEndAgainstAnSSEServer(t *testing.T) {
	sent := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/realtime", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "id: cid\nevent: PB_CONNECT\ndata: {\"clientId\":\"cid\"}\n\n")
		w.(http.Flusher).Flush()
		<-sent
		rec, _ := json.Marshal(map[string]any{"action": "create", "record": byKimberly("n1", "Water the ferns")})
		fmt.Fprintf(w, "event: vandag_tasks/*\ndata: %s\n\n", rec)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	var mu sync.Mutex
	var subBody map[string]any
	var subAuth string
	mux.HandleFunc("POST /api/realtime", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		subAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&subBody)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := pbapi.New(srv.URL)
	c.Token = "tok"
	var loads atomic.Int32
	m := New(Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(),
		Load:     func(context.Context) (Data, error) { loads.Add(1); return fixture(), nil },
		Realtime: func() <-chan pbapi.Event { return c.NewDataRealtime().Run(ctx) }})
	m = feed(m, tea.WindowSizeMsg{Width: 80, Height: 24})

	// A tiny runtime: run each command in a goroutine and feed the results back.
	msgs := make(chan tea.Msg, 16)
	var run func(c tea.Cmd)
	run = func(c tea.Cmd) {
		if c == nil {
			return
		}
		go func() {
			msg := c()
			if b, ok := msg.(tea.BatchMsg); ok {
				for _, x := range b {
					run(x)
				}
				return
			}
			msgs <- msg
		}()
	}
	next, cmd := m.Update(tasksLoadedMsg(fixture()))
	m = next.(Model)
	run(cmd)
	deadline := time.After(5 * time.Second)
	connected := false
	for !hasTask(m.tasks, "n1") {
		select {
		case msg := <-msgs:
			if _, ok := msg.(realtimeConnectedMsg); ok && !connected {
				connected = true
				close(sent)
			}
			next, cmd := m.Update(msg)
			m = next.(Model)
			run(cmd)
		case <-deadline:
			t.Fatalf("timed out: connected=%v", connected)
		}
	}
	for i := 0; i < 200 && loads.Load() < 1; i++ { // the reload runs in a command
		time.Sleep(10 * time.Millisecond)
	}
	if loads.Load() != 1 { // the first connect reloads too
		t.Fatalf("loads = %d", loads.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	subs, _ := subBody["subscriptions"].([]any)
	if subAuth != "tok" || subBody["clientId"] != "cid" || len(subs) != 2 || subs[0] != "vandag_members/*" || subs[1] != "vandag_tasks/*" {
		t.Fatalf("subscribe: auth %q body %v", subAuth, subBody)
	}
	cancel()
}

// ---- review fixes ------------------------------------------------------------

func TestRealtimeDeleteDuringOurFailedDeleteLeavesNoTombstone(t *testing.T) {
	fw := &fakeWriter{}
	m := newW5(t, 80, 24, fw, nil)
	m, cmd := do(openTaskScreen(t, m, "a1"), "d", "y") // our DELETE is in flight
	if !m.deleting["a1"] {
		t.Fatal("no delete in flight")
	}
	m = feed(m, rtTaskEv("delete", domain.Task{ID: "a1"})) // the stream says it is gone
	if m.gone["a1"] {
		t.Fatal("marked gone while our own DELETE is unsettled")
	}
	fw.delErr = &pbapi.APIError{Status: 403} // ...but our DELETE is refused
	m = settle(m, cmd)
	if countIn(m, "a1") != 1 || m.gone["a1"] {
		t.Fatalf("task back: %d, gone %v", countIn(m, "a1"), m.gone["a1"])
	}
	m = feed(m, tasksLoadedMsg(fixture()))
	if countIn(m, "a1") != 1 {
		t.Fatal("the next load hid the task")
	}
}

func atTime(t domain.Task, updated string) domain.Task { t.Updated = updated; return t }

func withUpdated(m Model, id, updated string) Model {
	d := fixture()
	for i := range d.Tasks {
		if d.Tasks[i].ID == id {
			d.Tasks[i].Updated = updated
		}
	}
	return feed(m, tasksLoadedMsg(d))
}

func TestOldLoadCannotOverwriteALiveUpdate(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	m = withUpdated(m, "t0", "2025-11-26 09:00:00.000Z")
	// A reload is asked for, then an event lands, then the older snapshot returns.
	ev := atTime(taskByID(m, "t0"), "2025-11-26 09:05:00.000Z")
	ev.Title = "Live title"
	m = feed(m, rtTaskEv("update", ev))
	d := fixture()
	d.Tasks[1].Updated, d.Tasks[1].Title = "2025-11-26 09:00:00.000Z", "Old title"
	m = feed(m, tasksLoadedMsg(d))
	if got := taskByID(m, "t0").Title; got != "Live title" {
		t.Fatalf("a stale load reverted the event: %q", got)
	}
	// A newer snapshot wins, and an equal one goes to the incoming copy.
	d.Tasks[1].Updated, d.Tasks[1].Title = "2025-11-26 09:05:00.000Z", "Equal"
	m = feed(m, tasksLoadedMsg(d))
	if got := taskByID(m, "t0").Title; got != "Equal" {
		t.Fatalf("equal-time load: %q", got)
	}
	d.Tasks[1].Updated, d.Tasks[1].Title = "2025-11-26 09:10:00.000Z", "Newer"
	m = feed(m, tasksLoadedMsg(d))
	if got := taskByID(m, "t0").Title; got != "Newer" {
		t.Fatalf("newer load: %q", got)
	}
	// An older event does not overwrite a newer load either.
	ev.Title, ev.Updated = "Late event", "2025-11-26 09:06:00.000Z"
	m = feed(m, rtTaskEv("update", ev))
	if got := taskByID(m, "t0").Title; got != "Newer" {
		t.Fatalf("older event: %q", got)
	}
}

// stampWriter answers a write with a parseable `updated`.
type stampWriter struct {
	*fakeWriter
	at string
}

func (w stampWriter) UpdateTask(ctx context.Context, id string, p map[string]any) (domain.Task, error) {
	t, err := w.fakeWriter.UpdateTask(ctx, id, p)
	t.Updated = w.at
	return t, err
}

func TestWriteResponseBeatsAnOlderOrEqualEvent(t *testing.T) {
	fw := &fakeWriter{}
	w := stampWriter{fw, "2025-11-26 09:10:00.000Z"}
	d := fixture()
	d.Tasks[1].Updated = "2025-11-26 09:00:00.000Z"
	fw.tasks = append([]domain.Task(nil), d.Tasks...)
	var cur tea.Model = New(Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(), Write: w,
		Load: func(context.Context) (Data, error) { return d, nil }})
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	cur, _ = cur.Update(tasksLoadedMsg(d))
	m := keys(cur.(Model), "g", "j", "j", "j", "space") // Standup done; the response is stamped 09:10
	if taskByID(m, "t0").Status != domain.StatusDone {
		t.Fatal("not done")
	}
	old := atTime(taskByID(m, "t0"), "2025-11-26 09:05:00.000Z")
	old.Status, old.Title = domain.StatusOpen, "Older event"
	m = feed(m, rtTaskEv("update", old))
	if got := taskByID(m, "t0"); got.Status != domain.StatusDone || got.Title == "Older event" {
		t.Fatalf("an older event beat the saved record: %+v", got)
	}
	eq := atTime(old, "2025-11-26 09:10:00.000Z")
	m = feed(m, rtTaskEv("update", eq))
	if got := taskByID(m, "t0"); got.Status != domain.StatusDone || got.Title == "Older event" {
		t.Fatalf("an equal-time event beat the write response: %+v", got)
	}
	newer := atTime(old, "2025-11-26 09:11:00.000Z")
	newer.Title = "Newer event"
	m = feed(m, rtTaskEv("update", newer))
	if taskByID(m, "t0").Title != "Newer event" {
		t.Fatal("a newer event must apply")
	}
}

func TestOldFailedLoadDoesNotSetOffline(t *testing.T) {
	o, m := newOff8(t, nil)
	c1, c2 := m.loadCmd(), m.loadCmd() // generations 1 and 2
	_ = c1
	m = send(m, c2()) // the newer load succeeds
	if m.okGen != 2 {
		t.Fatalf("okGen %d", m.okGen)
	}
	m = feed(m, apiErrorMsg{err: errNet, gen: 1}) // the older one fails late
	if m.offline {
		t.Fatal("a late failure of an older load set OFFLINE")
	}
	// A failure of a load newer than the success still counts.
	c3 := m.loadCmd()
	_ = c3
	m = feed(m, apiErrorMsg{err: errNet, gen: 3})
	if !m.offline {
		t.Fatal("a failure of the newest load must set OFFLINE")
	}
	// ...unless an event proved the server is up after that load was asked for.
	m.offline = false
	c4 := m.loadCmd()
	_ = c4
	m = feed(m, rtTaskEv("update", taskByID(m, "t0")))
	m = feed(m, apiErrorMsg{err: errNet, gen: 4})
	if m.offline {
		t.Fatal("a load asked for before a live event set OFFLINE while the stream is up")
	}
	_ = o
}

func TestMemberUpdatesAreOrderedByUpdated(t *testing.T) {
	m := newModel(t, noon, 100, 24)
	d := fixture()
	d.Members[1].Updated = "2025-11-26 09:00:00.000Z"
	m = feed(m, tasksLoadedMsg(d))
	mb := m.members[1]
	mb.Name, mb.Updated = "Kim", "2025-11-26 09:05:00.000Z"
	m = feed(m, rtMemberEv("update", mb))
	d.Members[1].Name = "Old name" // a snapshot from before the event
	m = feed(m, tasksLoadedMsg(d))
	if m.members[1].Name != "Kim" {
		t.Fatalf("a stale load reverted a member: %q", m.members[1].Name)
	}
	mb.Name, mb.Updated = "Stale event", "2025-11-26 09:01:00.000Z"
	m = feed(m, rtMemberEv("update", mb))
	if m.members[1].Name != "Kim" {
		t.Fatalf("an older member event applied: %q", m.members[1].Name)
	}
}

func TestSnapshotMissingATaskChangedAfterTheRequestKeepsIt(t *testing.T) {
	m := newModel(t, noon, 80, 24)
	m = withUpdated(m, "a2", "2025-11-26 09:05:00.000Z")
	started := func(h, min int) Data {
		d := fixture()
		d.Tasks = append(d.Tasks[:3:3], d.Tasks[4:]...) // a2 is not in the snapshot
		d.Started = time.Date(2025, 11, 26, h, min, 0, 0, time.UTC)
		return d
	}
	m = feed(m, tasksLoadedMsg(started(9, 0))) // asked for before a2's last change: it is not a delete
	if countIn(m, "a2") != 1 {
		t.Fatal("dropped a task changed after the request began")
	}
	m = feed(m, tasksLoadedMsg(started(9, 10))) // asked for after: it is gone
	if countIn(m, "a2") != 0 {
		t.Fatal("kept a task the later snapshot lacks")
	}
	// Without a request time (and for tasks with no `updated`) a missing task is dropped, as before.
	m = newModel(t, noon, 80, 24)
	d := fixture()
	d.Tasks = d.Tasks[:3]
	if m = feed(m, tasksLoadedMsg(d)); countIn(m, "a3") != 0 {
		t.Fatal("plain delete-by-snapshot changed")
	}
}

func TestEveryConnectReloadsIncludingTheFirst(t *testing.T) {
	o, m := newOff8(t, nil)
	before := o.loads.Load()
	m = send(m, realtimeConnectedMsg{}) // the first connect, right after the load
	if o.loads.Load() != before+1 {
		t.Fatal("the first connect must reload")
	}
	send(m, realtimeConnectedMsg{})
	if o.loads.Load() != before+2 {
		t.Fatal("a reconnect must reload")
	}
}

func TestOurDeleteGettingA404AfterARealtimeDeleteStaysGone(t *testing.T) {
	fw := &fakeWriter{}
	m := newW5(t, 80, 24, fw, nil)
	m, cmd := do(openTaskScreen(t, m, "a1"), "d", "y")
	m = feed(m, rtTaskEv("delete", domain.Task{ID: "a1"})) // someone else deleted it first
	fw.delErr = &pbapi.APIError{Status: 404}
	m = settle(m, cmd)
	if countIn(m, "a1") != 0 || !m.gone["a1"] || m.deleting["a1"] {
		t.Fatalf("count %d gone %v deleting %v", countIn(m, "a1"), m.gone["a1"], m.deleting["a1"])
	}
	if m.writeErr != "" || strings.Contains(statusLine(m), "could not") {
		t.Fatalf("error line: %q / %q", m.writeErr, statusLine(m))
	}
	if m = feed(m, tasksLoadedMsg(fixture())); countIn(m, "a1") != 0 {
		t.Fatal("a stale load brought it back")
	}
}

func TestTickRefreshesTheTokenAndAnExpiredSignInShowsTheHint(t *testing.T) {
	var calls atomic.Int32
	var rerr atomic.Value
	m := New(Config{Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(),
		Refresh: func(context.Context) error {
			calls.Add(1)
			if e, _ := rerr.Load().(error); e != nil {
				return e
			}
			return nil
		}})
	m = feed(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = feed(m, tasksLoadedMsg(fixture()))
	next, cmd := m.Update(tickMsg(time.Now()))
	m = next.(Model)
	var refresh tea.Cmd
	msgs := runAll(cmd)
	for _, msg := range msgs {
		if _, ok := msg.(tokenRefreshedMsg); ok {
			refresh = func() tea.Msg { return msg }
		}
	}
	if refresh == nil || calls.Load() != 1 || !m.refreshing {
		t.Fatalf("refresh not run on the tick: calls %d refreshing %v", calls.Load(), m.refreshing)
	}
	// While one is pending, another tick starts none.
	if _, c2 := m.Update(tickMsg(time.Now())); anyMsg(runAll(c2), func(x tea.Msg) bool { _, ok := x.(tokenRefreshedMsg); return ok }) {
		t.Fatal("a second refresh started while one was pending")
	}
	m = feed(m, refresh())
	if m.refreshing || m.syncBlocked {
		t.Fatal("a good refresh must just finish")
	}
	rerr.Store(pbapi.ErrUnauthorized)
	m = feed(m, tokenRefreshedMsg{err: pbapi.ErrUnauthorized})
	if !m.syncBlocked || !strings.Contains(statusLine(m), "sign-in expired") {
		t.Fatalf("no login hint: %q", statusLine(m))
	}
}

// runAll runs a command and the commands of a batch, skipping the clock's tick
// (which would wait a whole period).
func runAll(c tea.Cmd) []tea.Msg {
	if c == nil {
		return nil
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- c() }()
	select {
	case msg := <-done:
		if b, ok := msg.(tea.BatchMsg); ok {
			var out []tea.Msg
			for _, x := range b {
				out = append(out, runAll(x)...)
			}
			return out
		}
		return []tea.Msg{msg}
	case <-time.After(50 * time.Millisecond): // the tea.Tick
		return nil
	}
}

func anyMsg(ms []tea.Msg, f func(tea.Msg) bool) bool {
	for _, m := range ms {
		if f(m) {
			return true
		}
	}
	return false
}
