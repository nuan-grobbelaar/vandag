package ui

// A local context in the root model (§11.8): the model runs on the tasks file
// through the same Loader and Writer seam as on a server, with no Connect, no
// stream and no queue; a change made by another process shows on the next
// tick; the Account screen shows the file. Everything is under a temp dir.

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/localstore"
	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/ui/style"
)

var bg = context.Background()

type localHarness struct {
	t     *testing.T
	store *localstore.Store
	path  string
	cfg   Config
}

// newLocal seeds a file with three tasks of mine for noon's day and opens a
// model on it, wired like cmd/vandag-tui's localConfig.
func newLocal(t *testing.T) (*localHarness, Model) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vandag", "local", "work.json")
	store, err := localstore.Open(localstore.Options{Path: path, Context: "work", Timezone: "UTC", Now: func() time.Time { return noon }})
	if err != nil {
		t.Fatal(err)
	}
	me := store.Me().ID
	for i, title := range []string{"Write report", "Call dentist", "Water plants"} {
		if _, err := store.CreateTask(bg, map[string]any{"id": "seed" + string(rune('a'+i)) + "0000000000", "title": title, "assignee": []string{me},
			"due": "2025-11-26T08:00:00.000Z", "all_day": true, "status": "open"}); err != nil {
			t.Fatal(err)
		}
	}
	load := APILoader(store, store.HouseholdID())
	h := &localHarness{t: t, store: store, path: path}
	h.cfg = Config{
		Me:    me,
		Load:  func(ctx context.Context) (Data, error) { store.MarkSeen(); return load(ctx) },
		Write: APIWriter{C: store}, Changed: store.Changed, Now: func() time.Time { return noon },
		Theme: style.Dark(), TickEvery: time.Millisecond, NewID: func() string { return "newtask00000001" },
		Contexts: &ContextConfig{Name: "work", LocalFile: path, All: []screens.ContextRow{{Name: "work", Kind: "local"}}},
	}
	var cur tea.Model = New(h.cfg)
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m := cur.(Model)
	return h, pump(m, m.Init())
}

func (h *localHarness) task(id string) domain.Task {
	h.t.Helper()
	got, err := h.store.GetTask(bg, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return got
}

func TestLocalSessionStartsOnTodayWithNoConnect(t *testing.T) {
	_, m := newLocal(t)
	if m.screen != ScreenToday || !m.loaded || m.err != nil || m.offline {
		t.Fatalf("screen %v loaded %v err %v offline %v", m.screen, m.loaded, m.err, m.offline)
	}
	v := view(m)
	for _, want := range []string{"Write report", "Call dentist", "Water plants"} {
		if !strings.Contains(v, want) {
			t.Fatalf("missing %q:\n%s", want, v)
		}
	}
	if m.cfg.Connect != nil || m.cfg.Realtime != nil || m.cfg.Refresh != nil || m.queue.Len() != 0 {
		t.Fatal("a local session has no connect, stream, refresher or queue")
	}
}

func TestLocalToggleAddEditDeletePersist(t *testing.T) {
	h, m := newLocal(t)

	m = go5(atTask(t, m, "seeda0000000000"), "space")
	if got := h.task("seeda0000000000"); got.Status != domain.StatusDone || got.DoneAt == "" {
		t.Fatalf("toggle not saved: %+v", got)
	}
	m = go5(m, "space")
	if got := h.task("seeda0000000000"); got.Status != domain.StatusOpen || got.DoneAt != "" {
		t.Fatalf("untoggle not saved: %+v", got)
	}

	m, _ = do(m, "a")
	m = typ(m, "Buy stamps")
	m = enter(m)
	created := h.task("newtask00000001") // the client's id is honoured
	if created.Title != "Buy stamps" || created.CreatedBy != h.store.Me().ID || created.Household != h.store.HouseholdID() {
		t.Fatalf("create not saved: %+v", created)
	}

	m = openTaskScreen(t, go5(m, "g"), "seedb0000000000")
	m, _ = do(m, "e")
	if m.screen != ScreenEdit {
		t.Fatalf("screen %v", m.screen)
	}
	m = typ(m, " today")
	m = enter(m)
	if got := h.task("seedb0000000000"); got.Title != "Call dentist today" {
		t.Fatalf("edit not saved: %+v", got)
	}

	m = go5(openTaskScreen(t, go5(escToList(m), "g"), "seedc0000000000"), "d", "y")
	if _, err := h.store.GetTask(bg, "seedc0000000000"); err == nil {
		t.Fatal("delete not saved")
	}
	if countIn(m, "seedc0000000000") != 0 || strings.Contains(statusLine(m), "could not") {
		t.Fatalf("after delete:\n%s", view(m))
	}
	if m.queue.Len() != 0 {
		t.Fatal("a local write must never be queued")
	}
}

// atTask moves the cursor to task id from the top (done tasks sink, so the
// cursor may be past it).
func atTask(t *testing.T, m Model, id string) Model {
	t.Helper()
	return cursorTo(t, go5(m, "g"), id)
}

func escToList(m Model) Model {
	for i := 0; i < 3 && m.screen != ScreenToday; i++ {
		m = go5(m, "esc")
	}
	return m
}

// enter presses enter and runs what it leads to.
func enter(m Model) Model {
	m, cmd := do(m, "enter")
	return pump(m, cmd)
}

func TestLocalWriteFailureRollsBackWithAMessage(t *testing.T) {
	h, m := newLocal(t)
	m = atTask(t, m, "seeda0000000000")
	if err := h.store.DeleteTask(bg, "seeda0000000000"); err != nil { // gone behind the model's back
		t.Fatal(err)
	}
	m = go5(m, "space")
	if !strings.Contains(statusLine(m), "could not save") || m.queue.Len() != 0 {
		t.Fatalf("status %q queue %d", statusLine(m), m.queue.Len())
	}
}

func TestLocalExternalChangeReloadsOnTick(t *testing.T) {
	h, m := newLocal(t)
	if cmd := m.changedCmd(); cmd != nil {
		t.Fatal("nothing changed yet, and the load marked the file as seen")
	}
	// another process (the MCP server) adds a task and completes one
	other, err := localstore.Open(localstore.Options{Path: h.path, Context: "work", Timezone: "UTC", Now: func() time.Time { return noon.Add(time.Minute) }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.CreateTask(bg, map[string]any{"title": "From the MCP server", "assignee": []string{h.store.Me().ID},
		"due": "2025-11-26T08:00:00.000Z", "all_day": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := other.UpdateTask(bg, "seedb0000000000", map[string]any{"status": "done"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(view(m), "From the MCP server") {
		t.Fatal("the change appeared before the tick")
	}
	m = tick(m)
	if !strings.Contains(view(m), "From the MCP server") {
		t.Fatalf("the tick did not reload:\n%s", view(m))
	}
	if got, _ := m.taskByID("seedb0000000000"); got.Status != domain.StatusDone {
		t.Fatalf("completion not seen: %+v", got)
	}
	if cmd := m.changedCmd(); cmd != nil {
		t.Fatal("still changed after the reload")
	}
}

func TestLocalCompletingARepeatingTaskShowsTheNextOneAtOnce(t *testing.T) {
	h, m := newLocal(t)
	me := h.store.Me().ID
	if _, err := h.store.CreateTask(bg, map[string]any{"id": "chore0000000001", "title": "Bins", "assignee": []string{me},
		"due": "2025-11-26T08:30:00.000Z", "type": "chore", "recurrence": "FREQ=DAILY", "series_id": "bins"}); err != nil {
		t.Fatal(err)
	}
	m = tick(m) // picks up the new task
	m = go5(atTask(t, m, "chore0000000001"), "space")
	m = pump(m, m.changedCmd()) // what the save's own command does
	found := false
	for _, task := range m.tasks {
		if task.SeriesID == "bins" && task.Status == domain.StatusOpen && task.Due == "2025-11-27 08:30:00.000Z" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the next occurrence is not in the model: %+v", m.tasks)
	}
}

func TestLocalAccountScreenRows(t *testing.T) {
	_, m := newLocal(t)
	m = go5(m, ",")
	v := view(m)
	for _, want := range []string{"Context", "work", "(local)", "File", "TestLocalAccountScreenRows", "Status", "Local"} {
		if !strings.Contains(v, want) {
			t.Fatalf("missing %q:\n%s", want, v)
		}
	}
	for _, gone := range []string{"Signed in as", "Server", "Household", "Pending", "Last synced", "sign out"} {
		if strings.Contains(v, gone) {
			t.Fatalf("a local context shows %q:\n%s", gone, v)
		}
	}
	// `o` is not offered, and pressing it asks nothing
	if m = go5(m, "o"); strings.Contains(view(m), "SIGN OUT") {
		t.Fatal("o opened the sign-out question on a local context")
	}
}
