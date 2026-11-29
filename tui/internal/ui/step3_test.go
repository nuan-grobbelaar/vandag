package ui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/ui/style"
)

// evening17Z is 18:30 in Amsterdam: the Tomorrow drawer shows its content.
var evening = time.Date(2025, 11, 26, 17, 30, 0, 0, time.UTC)

// fakeWriter records every call and can be made to fail. A successful call
// returns the fixture-side record with the patch applied and Updated set to
// "server", so tests can tell the server's record from the optimistic one.
type fakeWriter struct {
	mu    sync.Mutex
	calls []writeCall
	err   error // UpdateTask fails with this
	// getErr makes GetTask fail; gets counts GetTask calls.
	getErr error
	gets   int
	// tasks is the server's state; it is never aliased with the model's.
	tasks []domain.Task
	// quick add (see CreateTask in quickadd_test.go)
	createErr error
	// storeBeforeErr: a create that fails with createErr was stored first (the
	// answer was lost, not the write: a timeout after the server committed).
	storeBeforeErr bool
	creates        []map[string]any
	// delete (step 5)
	delErr  error
	deletes []string
}

type writeCall struct {
	id    string
	patch map[string]any
}

func (f *fakeWriter) GetTask(_ context.Context, id string) (domain.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	if f.getErr != nil {
		return domain.Task{}, f.getErr
	}
	for _, t := range f.tasks {
		if t.ID == id {
			return t, nil
		}
	}
	return domain.Task{}, errors.New("unknown task " + id)
}

func (f *fakeWriter) UpdateTask(_ context.Context, id string, patch map[string]any) (domain.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, writeCall{id, patch})
	if f.err != nil {
		return domain.Task{}, f.err
	}
	for i, t := range f.tasks {
		if t.ID == id {
			out := domain.ApplyPatch(t, patch)
			out.Updated = "server"
			f.tasks[i] = out
			return out, nil
		}
	}
	return domain.Task{}, errors.New("unknown task " + id)
}

func (f *fakeWriter) n() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// seqIDs hands out "tmp-1", "tmp-2", ...: readable ids for tests that do not
// care about the real id format (see TestNewTaskIDFormat for that).
func seqIDs() func() string {
	n := 0
	return func() string { n++; return fmt.Sprintf("tmp-%d", n) }
}

// newWModel is newModel with a Writer and optional edits to the fixture.
func newWModel(t *testing.T, now time.Time, w, h int, fw *fakeWriter, edit func(*Data)) Model {
	t.Helper()
	d := fixture()
	if edit != nil {
		edit(&d)
	}
	if fw != nil {
		fw.tasks = append([]domain.Task(nil), d.Tasks...)
	}
	cfg := Config{Me: "m1", Now: func() time.Time { return now }, Theme: style.Dark(), NewID: seqIDs(),
		Load: func(context.Context) (Data, error) { return d, nil }}
	if fw != nil {
		cfg.Write = fw
	}
	var cur tea.Model = New(cfg)
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: w, Height: h})
	cur, _ = cur.Update(tasksLoadedMsg(d))
	// The Today cursor opens on the next-up task; most tests were written for
	// a cursor on Standup, the first timed row of today (below the three late
	// rows), so start there (app_test.go covers the opening).
	for _, k := range []string{"g", "j", "j", "j"} {
		cur, _ = cur.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	}
	return cur.(Model)
}

func keyMsg(k string) tea.KeyMsg {
	switch k {
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

// tap presses one key and returns the model and the command it produced.
func tap(m Model, k string) (Model, tea.Cmd) {
	next, cmd := m.Update(keyMsg(k))
	return next.(Model), cmd
}

// keys presses keys, running any write command to completion after each.
func keys(m Model, ks ...string) Model {
	for _, k := range ks {
		var cmd tea.Cmd
		m, cmd = tap(m, k)
		m = settle(m, cmd)
	}
	return m
}

// settle runs a write command and feeds its result back, like the runtime.
func settle(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	if msg := cmd(); msg != nil {
		next, _ := m.Update(msg)
		return next.(Model)
	}
	return m
}

// line returns the first rendered line containing sub.
func line(m Model, sub string) string {
	for _, l := range strings.Split(view(m), "\n") {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}

func taskByID(m Model, id string) domain.Task {
	for _, t := range m.tasks {
		if t.ID == id {
			return t
		}
	}
	return domain.Task{}
}

func lastLine(m Model) string {
	ls := strings.Split(view(m), "\n")
	return ls[len(ls)-1]
}

func statusLine(m Model) string { // the line above the footer
	ls := strings.Split(view(m), "\n")
	return ls[len(ls)-2]
}

// ---- space: toggling ------------------------------------------------------

func TestSpaceOnListRowIsOptimisticThenReplacedByServerRecord(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, nil)
	if got := line(m, "Standup"); !strings.HasSuffix(strings.TrimRight(got, " │"), "[ ]") {
		t.Fatalf("Standup should start open: %q", got)
	}

	m, cmd := tap(m, "space")
	if cmd == nil {
		t.Fatal("space on a list row must start a write")
	}
	// Optimistic: shown as done and the model task changed, before any write ran.
	if fw.n() != 0 {
		t.Fatal("the write must run as a command, not inline")
	}
	if got := line(m, "Standup"); !strings.Contains(got, "[x]") {
		t.Fatalf("row should show [x] before the write completes: %q", got)
	}
	if tk := taskByID(m, "t0"); tk.Status != domain.StatusDone || tk.DoneAt == "" || tk.Updated == "server" {
		t.Fatalf("optimistic task: %+v", tk)
	}

	m = settle(m, cmd)
	if fw.n() != 1 || fw.calls[0].id != "t0" {
		t.Fatalf("calls = %+v", fw.calls)
	}
	p := fw.calls[0].patch
	if p["status"] != "done" || p["done_at"] == nil {
		t.Fatalf("patch = %+v", p)
	}
	if want := domain.ToggleDoneForPatch(fixture().Tasks[1], "m1", true, noon); !reflect.DeepEqual(p, want) {
		t.Fatalf("patch %v, want ToggleDoneForPatch %v", p, want)
	}
	if tk := taskByID(m, "t0"); tk.Updated != "server" || tk.Status != domain.StatusDone {
		t.Fatalf("server record should replace the optimistic task: %+v", tk)
	}
	if _, busy := m.inflight["t0"]; busy || fw.gets != 0 {
		t.Fatalf("in-flight patch must clear; a single-assignee toggle needs no GET (gets=%d)", fw.gets)
	}
	// cursor stays on the same task, which is still in the list
	if rows := m.today.Rows(); m.today.Cursor() < 0 || rows[m.today.Cursor()].ID != "t0" {
		t.Fatalf("cursor left the toggled task: %d", m.today.Cursor())
	}

	// space again undoes it
	m = keys(m, "space")
	if tk := taskByID(m, "t0"); tk.Status != domain.StatusOpen || tk.DoneAt != "" {
		t.Fatalf("undo: %+v", tk)
	}
	if fw.calls[1].patch["status"] != "open" || fw.calls[1].patch["done_at"] != nil {
		t.Fatalf("undo patch = %+v", fw.calls[1].patch)
	}
}

func TestSpaceOnNextUpRowToggles(t *testing.T) {
	fw := &fakeWriter{}
	m := cursorTo(t, newWModel(t, noon, 80, 24, fw, nil), "t1") // the next-up task
	m, cmd := tap(m, "space")
	if cmd == nil {
		t.Fatal("space on the next-up row must write")
	}
	// Optimistic: the task is done, so next up gives way to the next undone
	// task below the line (none left) and the row shows [x].
	if m.today.NextUp() != nil {
		t.Fatalf("no next-up task should be left after finishing the only one: %+v", m.today.NextUp())
	}
	if got := line(m, "23:19   Test"); !strings.Contains(got, "[x]") {
		t.Fatalf("toggled task should show [x]: %q", got)
	}
	// the cursor stayed on the task
	if tk := m.today.Rows()[m.today.Cursor()]; tk.ID != "t1" {
		t.Fatalf("cursor on %q, want t1", tk.ID)
	}
	m = settle(m, cmd)
	if fw.n() != 1 || fw.calls[0].id != "t1" {
		t.Fatalf("calls = %+v", fw.calls)
	}
}

func TestSpaceOnTomorrowDrawerRow(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, evening, 80, 24, fw, nil)
	m = keys(m, "t")
	if m.today.Focus() != screens.FocusTomorrow {
		t.Fatal("t should focus the Tomorrow drawer")
	}
	m, cmd := tap(m, "space")
	if cmd == nil {
		t.Fatal("space on a drawer row must write")
	}
	if got := line(m, "Book car service"); !strings.Contains(got, "[x]") {
		t.Fatalf("drawer row should show [x] at once: %q", got)
	}
	m = settle(m, cmd)
	if fw.n() != 1 || fw.calls[0].id != "tm1" || fw.calls[0].patch["status"] != "done" {
		t.Fatalf("calls = %+v", fw.calls)
	}
	if m.today.Focus() != screens.FocusTomorrow || m.today.Tomorrow()[m.today.TomorrowCursor()].ID != "tm1" {
		t.Fatal("cursor should stay on the toggled drawer row")
	}
}

func TestSharedTaskTogglesOnlyMyPart(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, nil)
	// s1 "Pack bags": m1+m2, Kimberly already did her part (1/2).
	if got := line(m, "Pack bags"); !strings.Contains(got, "1/2") || !strings.Contains(got, "[ ]") {
		t.Fatalf("before: %q", got)
	}
	m = keys(m, "G") // s1 is the last row
	if rows := m.today.Rows(); rows[m.today.Cursor()].ID != "s1" {
		t.Fatalf("setup: cursor on %q", rows[m.today.Cursor()].ID)
	}
	m, cmd := tap(m, "space")
	if got := line(m, "Pack bags"); !strings.Contains(got, "2/2") || !strings.Contains(got, "[x]") {
		t.Fatalf("after: %q", got)
	}
	m = settle(m, cmd)
	p := fw.calls[0].patch
	cb, _ := p["completed_by"].([]domain.Completion)
	if len(cb) != 2 || cb[0].Member != "m2" || cb[0].DoneAt != "2025-11-26 08:00:00.000Z" || cb[1].Member != "m1" {
		t.Fatalf("m2's completion must be kept, m1's added: %+v", cb)
	}
	if p["status"] != "done" { // everyone has now finished
		t.Fatalf("patch = %+v", p)
	}

	// Three assignees: finishing my part leaves the task open at 2/3.
	fw3 := &fakeWriter{}
	m3 := newWModel(t, noon, 80, 24, fw3, func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "s1" {
				d.Tasks[i].Assignee = []string{"m1", "m2", "m9"}
				d.Tasks[i].CompletedBy = []domain.Completion{{Member: "m2", DoneAt: "2025-11-26 08:00:00.000Z"}}
			}
		}
	})
	m3 = keys(m3, "G", "space")
	if got := line(m3, "Pack bags"); !strings.Contains(got, "2/3") || !strings.Contains(got, "[x]") {
		t.Fatalf("3-way: %q", got)
	}
	if tk := taskByID(m3, "s1"); tk.Status != domain.StatusOpen || tk.DoneAt != "" {
		t.Fatalf("task must stay open until everyone is done: %+v", tk)
	}
	if fw3.calls[0].patch["status"] != "open" {
		t.Fatalf("patch = %+v", fw3.calls[0].patch)
	}
}

func TestSpaceOnObserverRowDoesNothing(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m = keys(m, "w")
	if m.today.Focus() != screens.FocusWatching {
		t.Fatal("w should focus Watching")
	}
	before := view(m)
	m, cmd := tap(m, "space")
	if cmd != nil || fw.n() != 0 {
		t.Fatal("space on an observer row must not write")
	}
	if view(m) != before {
		t.Fatalf("view changed:\n%s", view(m))
	}
	if tk := taskByID(m, "w1"); tk.Status != domain.StatusOpen {
		t.Fatalf("observer task changed: %+v", tk)
	}
}

func TestSpaceCursorClampsWhenTaskLeavesTheList(t *testing.T) {
	// "Later" is due tomorrow but was finished early today, so it sits in
	// today's list as done. Undoing it sends it back to tomorrow: it leaves
	// the list and the cursor (on the last row) must clamp.
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, func(d *Data) {
		d.Tasks = append(d.Tasks, domain.Task{ID: "x1", Title: "Later", Assignee: []string{"m1"}, CreatedBy: "m1",
			Due: "2025-11-27 00:00:00.000Z", AllDay: true, Status: domain.StatusDone, DoneAt: "2025-11-26 08:00:00.000Z"})
	})
	m = keys(m, "G")
	n := len(m.today.Rows())
	if m.today.Rows()[n-1].ID != "x1" {
		t.Fatalf("setup: last row %q", m.today.Rows()[n-1].ID)
	}
	m = keys(m, "space")
	if got := len(m.today.Rows()); got != n-1 {
		t.Fatalf("rows = %d, want %d", got, n-1)
	}
	if m.today.Cursor() != n-2 {
		t.Fatalf("cursor = %d, want clamped to %d", m.today.Cursor(), n-2)
	}
	for _, r := range m.today.Rows() {
		if r.ID == "x1" {
			t.Fatal("task should have left the list")
		}
	}
}

// ---- failures -------------------------------------------------------------

func TestFailedWriteRevertsAndShowsError(t *testing.T) {
	fw := &fakeWriter{err: errors.New("HTTP 500: boom")}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m, cmd := tap(m, "space")
	if got := line(m, "Standup"); !strings.Contains(got, "[x]") {
		t.Fatalf("optimistic first: %q", got)
	}
	m = settle(m, cmd)
	if got := line(m, "Standup"); strings.Contains(got, "[x]") {
		t.Fatalf("must revert: %q", got)
	}
	if tk := taskByID(m, "t0"); tk.Status != domain.StatusOpen || tk.DoneAt != "" {
		t.Fatalf("model task not reverted: %+v", tk)
	}
	if got := statusLine(m); !strings.Contains(got, "could not save: HTTP 500: boom") {
		t.Fatalf("error line = %q", got)
	}
	if !strings.Contains(lastLine(m), "q quit") || len(strings.Split(view(m), "\n")) != 24 {
		t.Fatal("layout must stay exact with the error line")
	}
	if _, busy := m.inflight["t0"]; busy {
		t.Fatal("in-flight patch must clear on failure")
	}
	// the next key press acknowledges the error
	m = keys(m, "j")
	if strings.Contains(view(m), "could not save") {
		t.Fatal("error should clear on the next key")
	}
	// ...and the task can be toggled again
	fw.err = nil
	m = keys(m, "k", "space") // back to row 0 (k from row 1)
	if taskByID(m, "t0").Status != domain.StatusDone {
		t.Fatal("retry should toggle Standup (t0)")
	}
	if taskByID(m, "t1").Status != domain.StatusOpen {
		t.Fatal("retry must not touch the next-up task")
	}
	if fw.n() != 2 || fw.calls[1].id != "t0" {
		t.Fatalf("calls = %+v", fw.calls)
	}
}

// Step 8: a network failure no longer reverts; the write is queued (see
// offline8_test.go for the full queue behaviour). A server rejection still
// reverts and still shows the error.
func TestNetworkFailureQueuesInsteadOfReverting(t *testing.T) {
	netErr := &url.Error{Op: "Patch", URL: "http://pb.invalid/x", Err: &net.DNSError{Err: "no such host", Name: "pb.invalid"}}
	if !pbapi.IsNetworkFailure(netErr) {
		t.Fatal("setup: not a network failure")
	}
	fw := &fakeWriter{err: netErr}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m = keys(m, "space")
	if got := statusLine(m); strings.Contains(got, "offline") || strings.Contains(got, "could not") {
		t.Fatalf("a queued write keeps the error line quiet, got %q", got)
	}
	if tk := taskByID(m, "t0"); tk.Status != domain.StatusDone || !m.pendingWrites["t0"] {
		t.Fatalf("network failure must keep the change and queue it: %+v pending=%v", tk, m.pendingWrites)
	}
	if got := line(m, "Standup"); !strings.Contains(got, "SYNC") || !strings.Contains(got, "[x]") {
		t.Fatalf("row should show SYNC and stay done: %q", got)
	}
	// a server-side rejection is not "offline": it reverts and says so
	fw.err = &pbapi.APIError{Status: 400}
	m = keys(m, "j", "space")
	if got := statusLine(m); !strings.Contains(got, "could not save: pocketbase: HTTP 400") || strings.Contains(got, "offline") {
		t.Fatalf("status = %q", got)
	}
}

func TestNoWriterIsReadOnly(t *testing.T) {
	m := newWModel(t, noon, 80, 24, nil, nil)
	m, cmd := tap(m, "space")
	if cmd != nil {
		t.Fatal("no writer, no command")
	}
	if tk := taskByID(m, "t0"); tk.Status != domain.StatusOpen {
		t.Fatalf("task changed without a writer: %+v", tk)
	}
	if !strings.Contains(statusLine(m), "read-only") {
		t.Fatalf("status = %q", statusLine(m))
	}
}

func TestSecondToggleWaitsForTheFirst(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m, cmd1 := tap(m, "space")
	m, cmd2 := tap(m, "space")
	if cmd1 == nil || cmd2 != nil {
		t.Fatalf("second toggle on a task with a write in flight must be ignored (cmd1=%v cmd2=%v)", cmd1 != nil, cmd2 != nil)
	}
	m = settle(m, cmd1)
	if fw.n() != 1 || taskByID(m, "t0").Status != domain.StatusDone {
		t.Fatalf("calls=%d status=%s", fw.n(), taskByID(m, "t0").Status)
	}
}

// ---- drawers --------------------------------------------------------------

// moreDrawerRows adds watching and tomorrow tasks so the drawers scroll.
func moreDrawerRows(d *Data) {
	d.Tasks = append(d.Tasks,
		domain.Task{ID: "w2", Title: "Water filter", Assignee: []string{"m2"}, CreatedBy: "m1", Due: "2025-11-26 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen},
		domain.Task{ID: "w3", Title: "Post parcel", Assignee: []string{}, CreatedBy: "m1", Due: "2025-11-26 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen},
		domain.Task{ID: "tm2", Title: "Bins out", Assignee: []string{"m1"}, CreatedBy: "m1", Due: "2025-11-27 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen},
		domain.Task{ID: "tm3", Title: "Library books", Assignee: []string{"m1"}, CreatedBy: "m2", Due: "2025-11-27 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen},
	)
}

func rawLine(m Model, sub string) string {
	for _, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}

const accentFG = "38;2;243;220;127" // style.Dark accent as a truecolor foreground

// drawerIsAccent reports whether the drawer titled label is drawn with the
// accent colour: the last colour escape before its title is the accent.
func drawerIsAccent(m Model, label string) bool {
	raw := rawLine(m, label)
	i := strings.Index(raw, label)
	if i < 0 {
		return false
	}
	j := strings.LastIndex(raw[:i], "\x1b[")
	return j >= 0 && strings.Contains(raw[j:i], accentFG)
}

func TestWatchingFocusMoveAndLeave(t *testing.T) {
	m := newWModel(t, noon, 80, 24, nil, moreDrawerRows)
	if m.today.Focus() != screens.FocusList {
		t.Fatal("starts on the list")
	}
	if drawerIsAccent(m, "WATCHING") || drawerIsAccent(m, "TOMORROW") {
		t.Fatal("an unfocused drawer must not be accent")
	}
	m = keys(m, "j", "j") // list cursor to row 2; must survive a trip to a drawer
	listCur := m.today.Cursor()

	m = keys(m, "w")
	if m.today.Focus() != screens.FocusWatching {
		t.Fatal("w should focus Watching")
	}
	if !drawerIsAccent(m, "WATCHING") {
		t.Fatalf("focused drawer should have the accent border/title:\n%s", rawLine(m, "WATCHING"))
	}
	if !strings.Contains(rawLine(m, "WATCHING"), "\x1b[38;2;243;220;127m┌") {
		t.Fatal("focused drawer should have an accent border")
	}
	if drawerIsAccent(m, "TOMORROW") {
		t.Fatal("only the focused drawer is accent")
	}
	if strings.Count(view(m), "┃") != 1 || !strings.Contains(line(m, "Fix bike tyre"), "┃") {
		t.Fatalf("exactly one cursor, on the first watching row:\n%s", view(m))
	}
	if !strings.Contains(lastLine(m), "j/k move") || !strings.Contains(lastLine(m), "w/esc back") ||
		strings.Contains(lastLine(m), "space") {
		t.Fatalf("watching footer = %q", lastLine(m))
	}

	// j/k inside the drawer; it has 3 rows but shows 2, so it scrolls.
	if len(m.today.Watching()) != 3 {
		t.Fatalf("watching = %d", len(m.today.Watching()))
	}
	m = keys(m, "j")
	if m.today.WatchingCursor() != 1 || !strings.Contains(line(m, "Water filter"), "┃") {
		t.Fatalf("j: cursor %d\n%s", m.today.WatchingCursor(), view(m))
	}
	m = keys(m, "j", "j", "j") // clamps at the last row
	if m.today.WatchingCursor() != 2 {
		t.Fatalf("clamp: %d", m.today.WatchingCursor())
	}
	if got := view(m); !strings.Contains(got, "Post parcel") || !strings.Contains(got, "↑ 1 more") || strings.Contains(got, "Fix bike tyre") {
		t.Fatalf("drawer should have scrolled with the cursor:\n%s", got)
	}
	m = keys(m, "k")
	if m.today.WatchingCursor() != 1 {
		t.Fatalf("k: %d", m.today.WatchingCursor())
	}
	m = keys(m, "g")
	if m.today.WatchingCursor() != 0 {
		t.Fatalf("g: %d", m.today.WatchingCursor())
	}
	m = keys(m, "G")
	if m.today.WatchingCursor() != 2 {
		t.Fatalf("G: %d", m.today.WatchingCursor())
	}
	if m.today.Cursor() != listCur {
		t.Fatalf("the list cursor must not move while a drawer has focus: %d -> %d", listCur, m.today.Cursor())
	}

	// w again goes back to the list, at the row it left
	m = keys(m, "w")
	if m.today.Focus() != screens.FocusList || m.today.Cursor() != listCur {
		t.Fatalf("w again: focus=%v cursor=%d", m.today.Focus(), m.today.Cursor())
	}
	if drawerIsAccent(m, "WATCHING") || strings.Count(view(m), "┃") != 1 {
		t.Fatal("focus should be back on the list")
	}
	if !strings.Contains(lastLine(m), "space done") || !strings.Contains(lastLine(m), "w/t drawers") {
		t.Fatalf("list footer = %q", lastLine(m))
	}

	// esc also goes back
	m = keys(m, "w", "esc")
	if m.today.Focus() != screens.FocusList {
		t.Fatal("esc should leave the drawer")
	}
	// esc on the list does nothing
	before := view(m)
	m = keys(m, "esc")
	if view(m) != before {
		t.Fatal("esc on the list must not change anything")
	}
}

func TestTomorrowFocusOnlyAfterSix(t *testing.T) {
	before := time.Date(2025, 11, 26, 16, 59, 0, 0, time.UTC) // 17:59 local
	m := newWModel(t, before, 80, 24, nil, nil)
	m = keys(m, "t")
	if m.today.Focus() != screens.FocusList {
		t.Fatal("t must do nothing before 18:00")
	}
	if drawerIsAccent(m, "TOMORROW") {
		t.Fatal("drawer must not look focused")
	}
	// from 18:00 it works, and j/k/space/back apply
	m = newWModel(t, evening, 80, 24, nil, moreDrawerRows)
	m = keys(m, "t")
	if m.today.Focus() != screens.FocusTomorrow || !drawerIsAccent(m, "TOMORROW") {
		t.Fatal("t should focus Tomorrow after 18:00")
	}
	if !strings.Contains(lastLine(m), "space done") || !strings.Contains(lastLine(m), "t/esc back") {
		t.Fatalf("tomorrow footer = %q", lastLine(m))
	}
	m = keys(m, "j")
	if m.today.TomorrowCursor() != 1 {
		t.Fatalf("j: %d", m.today.TomorrowCursor())
	}
	// from Tomorrow, w moves straight to Watching, t from there moves back
	m = keys(m, "w")
	if m.today.Focus() != screens.FocusWatching {
		t.Fatal("w from Tomorrow should switch drawers")
	}
	m = keys(m, "t", "t")
	if m.today.Focus() != screens.FocusList {
		t.Fatal("t then t again returns to the list")
	}
	// the time passing 18:00 on the minute tick makes it focusable
	m = newWModel(t, before, 80, 24, nil, nil)
	clock := evening
	m.cfg.Now = func() time.Time { return clock }
	next, _ := m.Update(tickMsg(clock))
	m = keys(next.(Model), "t")
	if m.today.Focus() != screens.FocusTomorrow {
		t.Fatal("after the tick passes 18:00, t should work")
	}
}

func TestDrawerKeysDoNothingWhenEmptyOrHidden(t *testing.T) {
	// Kimberly has created nothing for anyone else: empty Watching drawer.
	m := newWModel(t, evening, 80, 24, nil, func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "i1" {
				d.Tasks[i].CreatedBy = "m1" // so Kimberly created nothing for others
			}
		}
	})
	m = keys(m, "2")
	if len(m.today.Watching()) != 0 {
		t.Fatalf("setup: %+v", m.today.Watching())
	}
	m = keys(m, "w")
	if m.today.Focus() != screens.FocusList {
		t.Fatal("w with an empty Watching drawer must do nothing")
	}
	// Tomorrow shown but empty for her
	m = keys(m, "t")
	if m.today.Focus() != screens.FocusList {
		t.Fatal("t with an empty Tomorrow drawer must do nothing")
	}
	// A short terminal drops the drawers: nothing to focus.
	s := newWModel(t, evening, 80, 14, nil, nil)
	if strings.Contains(view(s), "WATCHING") {
		t.Fatal("setup: drawers should be hidden at 80x14")
	}
	s = keys(s, "w", "t")
	if s.today.Focus() != screens.FocusList {
		t.Fatal("drawers that are not drawn cannot take focus")
	}
	// Inbox tab: no drawers at all
	i := keys(newWModel(t, evening, 80, 24, nil, nil), "3", "w", "t")
	if i.today.Focus() != screens.FocusList {
		t.Fatal("no drawers on the inbox tab")
	}
}

func TestFocusIsDroppedWhenTheDrawerStopsExisting(t *testing.T) {
	m := newWModel(t, noon, 80, 24, nil, nil)
	m = keys(m, "w")
	if m.today.Focus() != screens.FocusWatching {
		t.Fatal("setup")
	}
	// the watched task disappears in a refresh
	d := fixture()
	d.Tasks = d.Tasks[:len(d.Tasks)-0]
	var kept []domain.Task
	for _, tk := range d.Tasks {
		if tk.ID != "w1" {
			kept = append(kept, tk)
		}
	}
	d.Tasks = kept
	next, _ := m.Update(tasksLoadedMsg(d))
	m = next.(Model)
	if m.today.Focus() != screens.FocusList {
		t.Fatal("an emptied drawer must give the cursor back")
	}
	if !strings.Contains(lastLine(m), "space done") {
		t.Fatalf("footer should follow: %q", lastLine(m))
	}
	// switching person while in a drawer also leaves it
	m = newWModel(t, noon, 80, 24, nil, nil)
	m = keys(m, "w", "2")
	if m.today.Focus() != screens.FocusList {
		t.Fatal("person switch should reset focus")
	}
}

// ---- inbox ----------------------------------------------------------------

func TestInboxListMatchesWebFilterAndOrder(t *testing.T) {
	m := newWModel(t, noon, 80, 24, nil, func(d *Data) {
		d.Tasks = append(d.Tasks,
			// open but assigned: not in the inbox
			domain.Task{ID: "z1", Title: "Assigned thing", Assignee: []string{"m2"}, Status: domain.StatusOpen},
			// timed, unassigned: shows date and time
			domain.Task{ID: "z2", Title: "Timed inbox", CreatedBy: "m1", Due: "2025-12-02 12:00:00.000Z", Status: domain.StatusOpen},
		)
	})
	m = keys(m, "3")
	v := view(m)
	if !strings.Contains(v, "UNCLAIMED · ANYONE CAN TAKE") || !strings.HasPrefix(v, "INBOX") {
		t.Fatalf("inbox chrome:\n%s", v)
	}
	if strings.Contains(strings.Split(v, "\n")[0], "ALL TASKS") {
		t.Fatalf("the Inbox header has the date only (wireframe): %q", strings.Split(v, "\n")[0])
	}
	var titles []string
	for _, tk := range m.today.Inbox() {
		titles = append(titles, tk.Title)
	}
	// input order, open + unassigned only; the done one and the assigned one are out
	if want := []string{"Buy lightbulbs", "Call plumber", "Timed inbox"}; !reflect.DeepEqual(titles, want) {
		t.Fatalf("inbox = %v, want %v", titles, want)
	}
	if want := domain.InboxTasks(m.tasks); len(want) != len(titles) {
		t.Fatal("must equal domain.InboxTasks")
	}
	// order on screen
	i1, i2, i3 := strings.Index(v, "Buy lightbulbs"), strings.Index(v, "Call plumber"), strings.Index(v, "Timed inbox")
	if !(i1 > 0 && i1 < i2 && i2 < i3) || strings.Contains(v, "Assigned thing") || strings.Contains(v, "Old inbox thing") {
		t.Fatalf("order/filter on screen:\n%s", v)
	}
	// dates come from FormatTaskDueDateTime; no date, none shown
	if got := line(m, "Buy lightbulbs"); !strings.Contains(got, "26 Nov") {
		t.Fatalf("all-day date: %q", got)
	}
	if got := line(m, "Timed inbox"); !strings.Contains(got, "2 Dec, 13:00") {
		t.Fatalf("timed date: %q", got)
	}
	if got := line(m, "Call plumber"); strings.Contains(got, "Nov") || strings.Contains(got, "SYNC") {
		t.Fatalf("no due, no date, and SYNC only exists with the queue: %q", got)
	}
	if tabs := strings.Split(v, "\n")[1]; !strings.Contains(tabs, "3 INBOX·3") {
		t.Fatalf("tab count: %q", tabs)
	}
	// the cursor row, and only it, carries the chip
	if got := line(m, "Buy lightbulbs"); !strings.Contains(got, "c CLAIM") || !strings.Contains(got, "┃") {
		t.Fatalf("cursor row: %q", got)
	}
	if strings.Count(v, "c CLAIM") != 1 {
		t.Fatalf("one chip expected:\n%s", v)
	}
	m = keys(m, "j")
	if got := line(m, "Call plumber"); !strings.Contains(got, "c CLAIM") || strings.Contains(line(m, "Buy lightbulbs"), "c CLAIM") {
		t.Fatalf("chip should follow the cursor:\n%s", view(m))
	}
	m = keys(m, "G")
	if m.today.InboxCursor() != 2 {
		t.Fatalf("G: %d", m.today.InboxCursor())
	}
	m = keys(m, "j", "j")
	if m.today.InboxCursor() != 2 {
		t.Fatal("clamp at the bottom")
	}
	m = keys(m, "g")
	if m.today.InboxCursor() != 0 {
		t.Fatal("g")
	}
}

func TestInboxClaim(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m = keys(m, "3")
	if !strings.Contains(strings.Split(view(m), "\n")[1], "3 INBOX·2") {
		t.Fatal("setup: two in the inbox")
	}
	m, cmd := tap(m, "c")
	if cmd == nil {
		t.Fatal("c must start a write")
	}
	// optimistic: gone from the inbox, count dropped, before the write ran
	if fw.n() != 0 {
		t.Fatal("write must run as a command")
	}
	v := view(m)
	if strings.Contains(v, "Buy lightbulbs") || !strings.Contains(strings.Split(v, "\n")[1], "3 INBOX·1") {
		t.Fatalf("row should be gone and the count 1:\n%s", v)
	}
	// the cursor stays at the same place: now on the next task
	if got := line(m, "Call plumber"); !strings.Contains(got, "c CLAIM") {
		t.Fatalf("cursor should land on the next task: %q", got)
	}
	m = settle(m, cmd)
	if fw.n() != 1 || fw.calls[0].id != "i1" || !reflect.DeepEqual(fw.calls[0].patch, domain.ClaimPatch("m1")) {
		t.Fatalf("calls = %+v", fw.calls)
	}
	if tk := taskByID(m, "i1"); !reflect.DeepEqual(tk.Assignee, []string{"m1"}) || tk.Updated != "server" {
		t.Fatalf("task = %+v", tk)
	}
	if strings.Contains(view(m), "Buy lightbulbs") || !strings.Contains(strings.Split(view(m), "\n")[1], "INBOX·1") {
		t.Fatal("claimed task must stay out of the inbox")
	}
	// it now shows on my day (due today, all-day)
	m = keys(m, "1")
	if !strings.Contains(view(m), "Buy lightbulbs") {
		t.Fatalf("claimed task should appear on Alex's day:\n%s", view(m))
	}
	// claim the last one: empty inbox message
	m = keys(m, "3", "c")
	if !strings.Contains(view(m), "Inbox is empty.") || !strings.Contains(strings.Split(view(m), "\n")[1], "INBOX·0") {
		t.Fatalf("empty inbox:\n%s", view(m))
	}
	if _, cmd := tap(m, "c"); cmd != nil {
		t.Fatal("nothing to claim in an empty inbox")
	}
}

func TestInboxClaimFailureRestoresRow(t *testing.T) {
	fw := &fakeWriter{err: errors.New("HTTP 403")}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m = keys(m, "3", "c")
	v := view(m)
	if !strings.Contains(v, "Buy lightbulbs") || !strings.Contains(strings.Split(v, "\n")[1], "3 INBOX·2") {
		t.Fatalf("row and count must come back:\n%s", v)
	}
	if !strings.Contains(statusLine(m), "could not save: HTTP 403") {
		t.Fatalf("status = %q", statusLine(m))
	}
	if len(taskByID(m, "i1").Assignee) != 0 {
		t.Fatal("assignee must be restored")
	}
}

func TestSpaceInInboxDoesNothing(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m = keys(m, "3")
	before := view(m)
	m, cmd := tap(m, "space")
	if cmd != nil || fw.n() != 0 || view(m) != before {
		t.Fatal("space on an inbox row must do nothing; claim first")
	}
}

func TestClaimKeyOnlyWorksInInbox(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, nil)
	if _, cmd := tap(m, "c"); cmd != nil {
		t.Fatal("c on Today must not claim")
	}
}

// ---- footer per context ---------------------------------------------------

func TestFooterPerContext(t *testing.T) {
	m := newWModel(t, evening, 80, 24, nil, nil)
	today := lastLine(m)
	for _, want := range []string{"j/k move", "space done", "1-3 person", "w/t drawers", "? help", "q quit"} {
		if !strings.Contains(today, want) {
			t.Errorf("today footer %q lacks %q", today, want)
		}
	}
	if strings.Contains(today, "claim") || strings.Contains(today, "back") {
		t.Errorf("today footer shows keys that do not apply: %q", today)
	}
	w := lastLine(keys(m, "w"))
	for _, want := range []string{"j/k move", "w/esc back", "? help", "q quit"} {
		if !strings.Contains(w, want) {
			t.Errorf("watching footer %q lacks %q", w, want)
		}
	}
	if strings.Contains(w, "space") || strings.Contains(w, "drawers") || strings.Contains(w, "claim") {
		t.Errorf("watching footer shows keys that do not apply: %q", w)
	}
	tm := lastLine(keys(m, "t"))
	for _, want := range []string{"j/k move", "space done", "t/esc back"} {
		if !strings.Contains(tm, want) {
			t.Errorf("tomorrow footer %q lacks %q", tm, want)
		}
	}
	if strings.Contains(tm, "drawers") {
		t.Errorf("tomorrow footer: %q", tm)
	}
	in := lastLine(keys(m, "3"))
	for _, want := range []string{"j/k move", "c claim", "1-3 person", "? help", "q quit"} {
		if !strings.Contains(in, want) {
			t.Errorf("inbox footer %q lacks %q", in, want)
		}
	}
	if strings.Contains(in, "space") || strings.Contains(in, "drawers") || strings.Contains(in, "back") {
		t.Errorf("inbox footer shows keys that do not apply: %q", in)
	}
	// back on the list: the Today footer returns
	if back := lastLine(keys(m, "w", "esc")); back != today {
		t.Errorf("footer after leaving the drawer: %q, want %q", back, today)
	}
	// the expanded help lists everything, whatever the context
	full := view(keys(keys(m, "3"), "?"))
	for _, want := range []string{"space", "claim", "watching drawer", "tomorrow drawer", "back"} {
		if !strings.Contains(full, want) {
			t.Errorf("full help lacks %q:\n%s", want, full)
		}
	}
	if n := len(strings.Split(full, "\n")); n != 24 {
		t.Errorf("full help broke the height: %d", n)
	}
}

func TestNarrowFooterKeepsQuitAndMove(t *testing.T) {
	for _, w := range []int{20, 30, 40, 60} {
		m := newWModel(t, noon, w, 24, nil, nil)
		l := lastLine(m)
		if !strings.Contains(l, "q quit") || !strings.Contains(l, "j/k") {
			t.Errorf("%d cols: footer %q", w, l)
		}
		if len([]rune(strings.TrimRight(l, " "))) > w {
			t.Errorf("%d cols: footer too wide: %q", w, l)
		}
	}
}

// ---- goldens --------------------------------------------------------------

func TestGoldenStep3(t *testing.T) {
	m := newWModel(t, evening, 80, 24, nil, nil)
	golden(t, "today_80x24_watching.golden", view(keys(m, "w")))
	golden(t, "today_80x24_tomorrow.golden", view(keys(m, "t")))
	golden(t, "inbox_80x24.golden", view(keys(newWModel(t, noon, 80, 24, nil, nil), "3")))
	fw := &fakeWriter{}
	golden(t, "today_80x24_toggled.golden", view(keys(newWModel(t, noon, 80, 24, fw, nil), "space")))
}

func TestLayoutExactAfterStep3Keys(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {60, 24}, {40, 14}, {20, 8}, {120, 40}} {
		for _, seq := range [][]string{{"w"}, {"t"}, {"w", "j", "G"}, {"3", "c"}, {"space"}, {"k", "space"}} {
			m := newWModel(t, evening, sz[0], sz[1], &fakeWriter{}, moreDrawerRows)
			m = keys(m, seq...)
			ls := strings.Split(view(m), "\n")
			if len(ls) != sz[1] {
				t.Errorf("%dx%d after %v: %d lines", sz[0], sz[1], seq, len(ls))
			}
			for _, l := range ls {
				if n := lipgloss.Width(l); n > sz[0] {
					t.Errorf("%dx%d after %v: line %d cells wide: %q", sz[0], sz[1], seq, n, l)
				}
			}
		}
	}
}

// ---- review fixes ---------------------------------------------------------

func completionMembers(cs []domain.Completion) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Member)
	}
	return out
}

func TestSharedToggleBuildsThePatchFromTheServersRecord(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "s1" {
				d.Tasks[i].CompletedBy = nil // this copy is stale: m2 has not been seen finishing
			}
		}
	})
	for i := range fw.tasks { // ...but the server has m2's completion
		if fw.tasks[i].ID == "s1" {
			fw.tasks[i].CompletedBy = []domain.Completion{{Member: "m2", DoneAt: "2025-11-26 08:00:00.000Z"}}
		}
	}
	if got := line(m, "Pack bags"); !strings.Contains(got, "0/2") {
		t.Fatalf("setup: local copy should show 0/2: %q", got)
	}
	m = keys(m, "G")
	m, cmd := tap(m, "space")
	if got := line(m, "Pack bags"); !strings.Contains(got, "1/2") || !strings.Contains(got, "[x]") {
		t.Fatalf("optimistic display uses the local copy: %q", got)
	}
	if fw.gets != 0 {
		t.Fatal("the GET belongs in the command, not in Update")
	}
	m = settle(m, cmd)
	if fw.gets != 1 || fw.n() != 1 {
		t.Fatalf("gets=%d patches=%d", fw.gets, fw.n())
	}
	p := fw.calls[0].patch
	cb, _ := p["completed_by"].([]domain.Completion)
	if got := completionMembers(cb); !reflect.DeepEqual(got, []string{"m2", "m1"}) {
		t.Fatalf("PATCH must carry both completions, got %v", got)
	}
	if p["status"] != "done" {
		t.Fatalf("with m2 done, m1's toggle finishes the task: %+v", p)
	}
	tk := taskByID(m, "s1")
	if tk.Updated != "server" || !reflect.DeepEqual(completionMembers(tk.CompletedBy), []string{"m2", "m1"}) {
		t.Fatalf("server record should win: %+v", tk)
	}
	if got := line(m, "Pack bags"); !strings.Contains(got, "2/2") {
		t.Fatalf("after: %q", got)
	}
}

func TestSharedToggleGetFailureQueuesWithoutPatching(t *testing.T) {
	netErr := &url.Error{Op: "Get", URL: "http://pb.invalid/x", Err: &net.DNSError{Err: "no such host", Name: "pb.invalid"}}
	fw := &fakeWriter{getErr: netErr}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m = keys(m, "G", "space")
	if fw.gets != 1 || fw.n() != 0 {
		t.Fatalf("gets=%d patches=%d: a failed GET must not send a PATCH", fw.gets, fw.n())
	}
	if got := line(m, "Pack bags"); !strings.Contains(got, "2/2") || !strings.Contains(got, "SYNC") {
		t.Fatalf("a network failure keeps the change and queues it: %q", got)
	}
	if es := m.queue.List(); len(es) != 1 || es[0].Intent == nil {
		t.Fatalf("the toggle must be queued as an intent: %+v", es)
	}
	// the queued row is toggled again: it queues behind the first, no network
	m = keys(m, "space")
	if fw.gets != 1 || m.queue.Len() != 2 {
		t.Fatalf("gets=%d queue=%d", fw.gets, m.queue.Len())
	}
	// a refusal (not a network failure) still reverts. Use a fresh row.
	fw2 := &fakeWriter{getErr: errors.New("HTTP 404")}
	m = newWModel(t, noon, 80, 24, fw2, nil)
	m = keys(m, "G", "space")
	if !strings.Contains(statusLine(m), "could not save: HTTP 404") {
		t.Fatalf("status = %q", statusLine(m))
	}
}

func reload(m Model, edit func(*Data)) Model {
	d := fixture()
	if edit != nil {
		edit(&d)
	}
	next, _ := m.Update(tasksLoadedMsg(d))
	return next.(Model)
}

func TestRevertKeepsWhatAReloadChanged(t *testing.T) {
	fw := &fakeWriter{err: errors.New("HTTP 500")}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m, cmd := tap(m, "space")
	m = reload(m, func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "t0" {
				d.Tasks[i].Notes = "reloaded"
			}
		}
	})
	m = settle(m, cmd)
	tk := taskByID(m, "t0")
	if tk.Notes != "reloaded" {
		t.Fatalf("revert clobbered the reload: %+v", tk)
	}
	if tk.Status != domain.StatusOpen || tk.DoneAt != "" {
		t.Fatalf("status must revert: %+v", tk)
	}
}

func TestReloadWhileWriteInFlightKeepsTheOptimisticRow(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m, cmd := tap(m, "space")
	m = reload(m, nil) // the fixture still has Standup open
	if got := line(m, "Standup"); !strings.Contains(got, "[x]") {
		t.Fatalf("reload dropped the optimistic state: %q", got)
	}
	// a second toggle is still held back while it is in flight
	if _, c2 := tap(m, "space"); c2 != nil {
		t.Fatal("still in flight")
	}
	m = settle(m, cmd)
	if _, busy := m.inflight["t0"]; busy || taskByID(m, "t0").Updated != "server" {
		t.Fatal("success must clear the in-flight patch and take the server record")
	}
	// after settling, a reload shows what the server says (here: open again)
	m = reload(m, nil)
	if got := line(m, "Standup"); strings.Contains(got, "[x]") {
		t.Fatalf("nothing in flight, nothing re-applied: %q", got)
	}
}

func TestInflightMapIsNotSharedBetweenModelCopies(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m2, _ := tap(m, "space")
	if len(m.inflight) != 0 || len(m2.inflight) != 1 {
		t.Fatalf("earlier copy changed: %d, new: %d", len(m.inflight), len(m2.inflight))
	}
}

func TestWatchingRowOfASharedTaskHasNoLabelButProgress(t *testing.T) {
	m := newWModel(t, noon, 80, 24, nil, func(d *Data) {
		d.Tasks = append(d.Tasks, domain.Task{ID: "sh", Title: "Family dinner", Assignee: []string{"m2", "m9"}, CreatedBy: "m1",
			Due: "2025-11-26 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen})
	})
	got := line(m, "Family dinner")
	if !strings.Contains(got, "0/2") || strings.Contains(got, "SHARED") || strings.Contains(got, "[ ]") || strings.Contains(got, "[x]") {
		t.Fatalf("shared watching row: %q", got)
	}
	// still read-only
	fw := &fakeWriter{}
	m = newWModel(t, noon, 80, 24, fw, func(d *Data) {
		d.Tasks = append(d.Tasks, domain.Task{ID: "sh", Title: "Family dinner", Assignee: []string{"m2", "m9"}, CreatedBy: "m1",
			Due: "2025-11-26 00:00:00.000Z", AllDay: true, Status: domain.StatusOpen})
	})
	_ = keys(m, "w", "j", "space")
	if fw.n() != 0 {
		t.Fatal("observer rows are read-only")
	}
}

func TestHeaderShowsTheAllTasksHintOnAMembersTabOnly(t *testing.T) {
	m := newWModel(t, noon, 80, 24, nil, nil)
	first := strings.Split(view(m), "\n")[0]
	if !strings.Contains(first, "[A] ALL TASKS →") || !strings.Contains(first, "WED 26 NOV") {
		t.Fatalf("header = %q", first)
	}
	if inbox := strings.Split(view(keys(m, "3")), "\n")[0]; strings.Contains(inbox, "ALL TASKS") || !strings.Contains(inbox, "WED 26 NOV") {
		t.Fatalf("inbox header = %q", inbox)
	}
}
