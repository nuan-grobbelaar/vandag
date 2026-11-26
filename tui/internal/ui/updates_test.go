package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/seenstore"
	"vandag/tui/internal/ui/screens"
)

// Two tasks Kimberly added: Book car service for Alex (2h ago) and Buy
// lightbulbs for the inbox (5h ago). noon is 10:00Z.
func twoNew(d *Data) {
	for i := range d.Tasks {
		switch d.Tasks[i].ID {
		case "tm1":
			d.Tasks[i].CreatedBy = "m2"
			d.Tasks[i].Created = "2025-11-26 08:00:00.000Z"
		case "i1":
			d.Tasks[i].Created = "2025-11-26 05:00:00.000Z"
		}
	}
}

func newIDs(m Model) []string {
	var ids []string
	for _, t := range m.newSince {
		ids = append(ids, t.ID)
	}
	sort.Strings(ids)
	return ids
}

func badge(m Model) string {
	first := strings.Split(view(m), "\n")[0]
	if i := strings.Index(first, "● "); i >= 0 {
		return strings.TrimSpace(first[i:min(i+12, len(first))])
	}
	return ""
}

// ---- the filter, exactly as UpdatesContext.tsx ---------------------------------------

func TestNewSinceFilterEachConditionNegatedInItsOwnCase(t *testing.T) {
	lastSeen := time.Date(2025, 11, 26, 7, 0, 0, 0, time.UTC)
	seen := &memSeen{ms: lastSeen.UnixMilli()}
	const (
		after  = "2025-11-26 08:00:00.000Z"
		equal  = "2025-11-26 07:00:00.000Z"
		before = "2025-11-26 06:00:00.000Z"
	)
	mk := func(id string, f func(*domain.Task)) domain.Task {
		tk := domain.Task{ID: id, Title: id, Assignee: []string{"m1"}, CreatedBy: "m2", Created: after, Status: domain.StatusOpen}
		if f != nil {
			f(&tk)
		}
		return tk
	}
	tasks := []domain.Task{
		mk("ok", nil),
		mk("inbox", func(t *domain.Task) { t.Assignee = nil }),
		mk("shared", func(t *domain.Task) { t.Assignee = []string{"m2", "m1"} }),
		mk("done-still-new", func(t *domain.Task) { t.Status = domain.StatusDone }),
		// each condition negated, alone:
		mk("no-creator", func(t *domain.Task) { t.CreatedBy = "" }),
		mk("by-me", func(t *domain.Task) { t.CreatedBy = "m1" }),
		mk("for-someone-else", func(t *domain.Task) { t.Assignee = []string{"m2"} }),
		mk("shared-others", func(t *domain.Task) { t.Assignee = []string{"m2", "m3"} }),
		mk("old", func(t *domain.Task) { t.Created = before }),
		mk("exactly-last-seen", func(t *domain.Task) { t.Created = equal }),
		mk("no-created", func(t *domain.Task) { t.Created = "" }),
	}
	m := newS6(t, noon, 80, 24, nil, seen, func(d *Data) { d.Tasks = tasks })
	if got, want := newIDs(m), []string{"done-still-new", "inbox", "ok", "shared"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("new = %v, want %v", got, want)
	}
	if b := badge(m); b != "● 4 NEW u" {
		t.Errorf("badge %q", b)
	}
	// each negated case, alone, leaves the badge off
	for _, tk := range tasks[4:] {
		m := newS6(t, noon, 80, 24, nil, seen, func(d *Data) { d.Tasks = []domain.Task{tk} })
		if badge(m) != "" || len(m.newSince) != 0 {
			t.Errorf("%s counted as new", tk.ID)
		}
	}
	// and the screen lists exactly those four, newest first (equal times keep their order)
	m = go5(m, "u")
	var onScreen []string
	for _, tk := range m.updates.Tasks() {
		onScreen = append(onScreen, tk.ID)
	}
	if want := []string{"ok", "inbox", "shared", "done-still-new"}; !reflect.DeepEqual(onScreen, want) {
		t.Errorf("Updates rows %v, want %v", onScreen, want)
	}
	v := view(m)
	for _, id := range onScreen {
		if !strings.Contains(v, "┃ "+id+" ") && !strings.Contains(v, "  "+id+" ") {
			t.Errorf("%s is not drawn:\n%s", id, v)
		}
	}
	if !strings.Contains(v, "· 4") {
		t.Errorf("the box title counts the rows:\n%s", v)
	}
}

func TestUpdatesCountsOnlyOthersForMeNotTheViewedPerson(t *testing.T) {
	// the filter is relative to me (m1), whichever tab is being looked at
	m := newS6(t, noon, 80, 24, nil, nil, twoNew)
	for _, k := range []string{"2", "3", "A", "1"} {
		m = go5(m, k)
		if badge(m) != "● 2 NEW u" {
			t.Errorf("after %s: badge %q", k, badge(m))
		}
	}
}

// ---- the badge --------------------------------------------------------------------------

func TestBadgeVisibilityAndKeyU(t *testing.T) {
	if b := badge(newS6(t, noon, 80, 24, nil, nil, nil)); b != "" {
		t.Errorf("badge with nothing new: %q", b)
	}
	m := newS6(t, noon, 80, 24, nil, nil, twoNew)
	if b := badge(m); b != "● 2 NEW u" {
		t.Fatalf("badge %q", b)
	}
	// u opens Updates from Today, the inbox and All tasks, and esc returns to where it was opened
	for _, start := range [][]string{{}, {"3"}, {"A"}, {"w"}} {
		m := go5(newS6(t, evening, 80, 24, nil, nil, twoNew), start...)
		before := m.screen
		m = go5(m, "u")
		if m.screen != ScreenUpdates {
			t.Fatalf("u after %v: screen %v", start, m.screen)
		}
		m = go5(m, "esc")
		if m.screen != before {
			t.Errorf("esc after u (from %v): screen %v, want %v", start, m.screen, before)
		}
	}
}

func TestUpdatesScreenLooksLikeTheWireframe(t *testing.T) {
	m := go5(newS6(t, noon, 80, 24, nil, nil, twoNew), "u")
	v := view(m)
	ls := strings.Split(v, "\n")
	if !strings.HasPrefix(ls[0], "ALEX'S DAY / UPDATES") || !strings.HasSuffix(strings.TrimRight(ls[0], " "), "WED 26 NOV  [esc] ← BACK") {
		t.Errorf("header %q", ls[0])
	}
	if strings.Contains(ls[0], "NEW") || strings.Contains(v, "TABS") || strings.Contains(v, "1 ALEX") || strings.Contains(v, "QUICK ADD") {
		t.Errorf("a pushed screen has no badge, tabs or quick-add bar:\n%s", v)
	}
	if !strings.Contains(v, "ADDED BY OTHERS SINCE YOU LAST LOOKED · 2") {
		t.Errorf("box title:\n%s", v)
	}
	var rows []string
	for _, l := range ls {
		if strings.Contains(l, "│") && strings.TrimSpace(strings.Trim(l, "│┃ ")) != "" {
			rows = append(rows, strings.Join(strings.Fields(strings.Trim(l, "│┃ ")), " "))
		}
	}
	want := []string{
		"Book car service 2h ago",
		"thu 27 nov 09:00 · for you · by Kimberly",
		"Buy lightbulbs 5h ago",
		"wed 26 nov · inbox · by Kimberly",
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows\n%q\nwant\n%q", rows, want)
	}
	// the cursor is the accent bar on both lines of the first row
	for _, sub := range []string{"Book car service", "thu 27 nov 09:00"} {
		if !strings.Contains(line(m, sub), "┃") {
			t.Errorf("no cursor bar on %q", sub)
		}
	}
	if strings.Contains(line(m, "Buy lightbulbs"), "┃") {
		t.Error("cursor on the second row")
	}
	if got := lastLine(m); got != "j/k move  enter open  c claim  esc back + mark seen"+strings.Repeat(" ", 80-len("j/k move  enter open  c claim  esc back + mark seen")) && strings.TrimRight(got, " ") != "j/k move  enter open  c claim  esc back + mark seen" {
		t.Errorf("footer %q", got)
	}
	if len(ls) != 24 {
		t.Errorf("height %d", len(ls))
	}
	// j/k
	m = go5(m, "j")
	if !strings.Contains(line(m, "Buy lightbulbs"), "┃") || strings.Contains(line(m, "Book car service"), "┃") {
		t.Errorf("j did not move the cursor:\n%s", view(m))
	}
	m = go5(m, "j", "j")
	if !strings.Contains(line(m, "Buy lightbulbs"), "┃") {
		t.Error("j past the end")
	}
	m = go5(m, "k", "k", "k")
	if !strings.Contains(line(m, "Book car service"), "┃") {
		t.Error("k past the start")
	}
}

func TestUpdatesRowWordingForOddTasks(t *testing.T) {
	odd := func(d *Data) {
		d.Tasks = []domain.Task{
			{ID: "x1", Title: "No due, stranger", CreatedBy: "ghost", Created: "2025-11-26 09:50:00.000Z", Status: domain.StatusOpen},
			{ID: "x2", Title: "Shared, timed", Assignee: []string{"m1", "m2"}, CreatedBy: "m2", Due: "2025-11-30 14:05:00.000Z", Created: "2025-11-25 09:00:00.000Z", Status: domain.StatusOpen},
			{ID: "x3", Title: "Long ago", CreatedBy: "m2", Created: "2025-11-20 09:00:00.000Z", Status: domain.StatusOpen},
			{ID: "x4", Title: "Seconds ago", CreatedBy: "m2", Created: "2025-11-26 09:59:40.000Z", Status: domain.StatusOpen},
		}
	}
	v := view(go5(newS6(t, noon, 80, 24, nil, nil, odd), "u"))
	for _, want := range []string{
		"inbox · by Someone", // no due part when there is no due; unknown creator
		"just now",           // newest first: x4
		"10m ago",            // x1
		"sun 30 nov 15:05 · for you · by Kimberly", // timed, in the household zone
		"1d ago", "6d ago",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("lacks %q:\n%s", want, v)
		}
	}
	order := []string{"Seconds ago", "No due, stranger", "Shared, timed", "Long ago"}
	last := -1
	for _, title := range order {
		i := strings.Index(v, title)
		if i < 0 || i < last {
			t.Fatalf("%q out of order (newest first):\n%s", title, v)
		}
		last = i
	}
}

// ---- opening a task does not mark seen; esc does ----------------------------------------------

func TestEnterOpensTaskAndBackReturnsToUpdatesStillUnseen(t *testing.T) {
	seen := &memSeen{}
	m := go5(newS6(t, noon, 80, 24, nil, seen, twoNew), "u", "j")
	m = go5(m, "enter")
	if m.screen != ScreenTask || m.taskID != "i1" {
		t.Fatalf("enter: screen %v task %q", m.screen, m.taskID)
	}
	if !strings.Contains(view(m), "ALEX'S DAY / TASK") {
		t.Errorf("task header:\n%s", view(m))
	}
	m = go5(m, "esc")
	if m.screen != ScreenUpdates {
		t.Fatalf("esc from the task: screen %v, want Updates", m.screen)
	}
	v := view(m)
	if !strings.Contains(v, "Book car service") || !strings.Contains(v, "Buy lightbulbs") || !strings.Contains(v, "· 2") {
		t.Errorf("the list was emptied by opening a task:\n%s", v)
	}
	if len(seen.saved) != 0 || m.lastSeen != 0 {
		t.Errorf("opening a task marked things seen: %v %d", seen.saved, m.lastSeen)
	}
	if !strings.Contains(line(m, "Buy lightbulbs"), "┃") {
		t.Error("the cursor did not stay on the task that was opened")
	}
	// edit from the task goes through the task too, and is not leaving Updates
	m = go5(m, "enter", "e", "esc", "esc")
	if m.screen != ScreenUpdates || len(seen.saved) != 0 {
		t.Errorf("task -> edit -> back -> back: screen %v saved %v", m.screen, seen.saved)
	}
	// only esc on Updates itself marks seen
	m = go5(m, "esc")
	if m.screen != ScreenToday || !reflect.DeepEqual(seen.saved, []int64{serverNewest.UnixMilli()}) {
		t.Errorf("esc on Updates: screen %v saved %v", m.screen, seen.saved)
	}
	if badge(m) != "" || len(m.newSince) != 0 {
		t.Errorf("badge after seen: %q", badge(m))
	}
}

func TestEscMarksSeenAndWritesTheStateFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vandag")
	path := filepath.Join(dir, "seen.json")
	store := seenstore.New(path, "https://example.test", "u1")
	m := go5(newS6(t, noon, 80, 24, nil, store, twoNew), "u")
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the state file exists before anything was seen")
	}
	m = go5(m, "esc")
	if badge(m) != "" {
		t.Errorf("badge %q", badge(m))
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("state file not written: %v", err)
	}
	if runtime.GOOS != "windows" {
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("file mode %v, want 0600", fi.Mode().Perm())
		}
		if di, _ := os.Stat(dir); di.Mode().Perm() != 0o700 {
			t.Errorf("dir mode %v, want 0700", di.Mode().Perm())
		}
	}
	raw, _ := os.ReadFile(path)
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		t.Fatalf("not JSON: %s", raw)
	}
	if ms, _ := store.LastSeen(); ms != serverNewest.UnixMilli() {
		t.Errorf("stored %d, want %d", ms, serverNewest.UnixMilli())
	}
	// it is its own file: nothing like the sign-in file
	if strings.Contains(string(raw), "token") {
		t.Errorf("state file mentions a token: %s", raw)
	}
}

func TestReloadAfterSeenDoesNotBringItemsBack(t *testing.T) {
	m := go5(newS6(t, noon, 80, 24, nil, &memSeen{}, twoNew), "u", "esc")
	d := fixture()
	twoNew(&d)
	next, _ := m.Update(tasksLoadedMsg(d))
	m = next.(Model)
	if badge(m) != "" || len(m.newSince) != 0 {
		t.Errorf("reload brought %v back", newIDs(m))
	}
	// something created after the stamp is new, though
	d.Tasks = append(d.Tasks, domain.Task{ID: "fresh", Title: "Fresh", Assignee: []string{"m1"}, CreatedBy: "m2",
		Created: "2025-11-26 10:30:00.000Z", Status: domain.StatusOpen})
	next, _ = m.Update(tasksLoadedMsg(d))
	m = next.(Model)
	if !reflect.DeepEqual(newIDs(m), []string{"fresh"}) || badge(m) != "● 1 NEW u" {
		t.Errorf("new after a later task: %v %q", newIDs(m), badge(m))
	}
}

func TestNewSinceIsRecomputedOnLoadsAndWriteResults(t *testing.T) {
	fw := &fakeWriter{}
	m := newS6(t, noon, 80, 24, fw, nil, twoNew)
	if len(m.newSince) != 2 {
		t.Fatal("setup")
	}
	// a load that adds one
	d := fixture()
	twoNew(&d)
	d.Tasks = append(d.Tasks, domain.Task{ID: "n3", Title: "N3", CreatedBy: "m2", Created: "2025-11-26 09:00:00.000Z", Status: domain.StatusOpen})
	next, _ := m.Update(tasksLoadedMsg(d))
	m = next.(Model)
	if len(m.newSince) != 3 {
		t.Errorf("after a load: %v", newIDs(m))
	}
	// a write result: the server's record replaces the optimistic one; if it
	// was deleted meanwhile, it is gone from the count
	m = go5(m, "3", "c") // claim the first inbox task (Call plumber? no: Buy lightbulbs / N3): any claim keeps it new
	if len(m.newSince) != 3 {
		t.Errorf("after a claim: %v", newIDs(m))
	}
	if next, _ = m.Update(taskDeletedMsg{id: "n3"}); next == nil {
		t.Fatal("nil")
	}
	m = next.(Model)
	m.tasks = withoutTask(m.tasks, "n3")
	m = m.sync()
	if len(m.newSince) != 2 {
		t.Errorf("after a delete: %v", newIDs(m))
	}
}

func TestLastSeenPersistsAcrossModelsUsingTheSameFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vandag", "seen.json")
	store := func(server, user string) SeenStore { return seenstore.New(path, server, user) }
	m1 := go5(newS6(t, noon, 80, 24, nil, store("https://a", "u1"), twoNew), "u", "esc")
	if badge(m1) != "" {
		t.Fatal("setup")
	}
	// "restart": a new model, same file
	m2 := newS6(t, noon.Add(time.Minute), 80, 24, nil, store("https://a", "u1"), twoNew)
	if badge(m2) != "" || m2.lastSeen != serverNewest.UnixMilli() {
		t.Errorf("restarted model: badge %q lastSeen %d", badge(m2), m2.lastSeen)
	}
	// another server, or another user, has its own
	for _, s := range []SeenStore{store("https://b", "u1"), store("https://a", "u2")} {
		if m := newS6(t, noon, 80, 24, nil, s, twoNew); badge(m) != "● 2 NEW u" {
			t.Errorf("a different scope shares the stamp: %q", badge(m))
		}
	}
}

func TestCorruptStateFileIsIgnoredSafely(t *testing.T) {
	for _, junk := range []string{"{nope", "", "[1,2", "\x00\xff", `{"entries":"x"}`} {
		path := filepath.Join(t.TempDir(), "seen.json")
		if err := os.WriteFile(path, []byte(junk), 0o600); err != nil {
			t.Fatal(err)
		}
		m := newS6(t, noon, 80, 24, nil, seenstore.New(path, "s", "u"), twoNew)
		if badge(m) != "● 2 NEW u" {
			t.Errorf("%q: badge %q (a corrupt file reads as 'never looked')", junk, badge(m))
		}
		if m.writeErr != "" || strings.Contains(view(m), "could not") {
			t.Errorf("%q: the corrupt file was reported as an error: %q", junk, view(m))
		}
		m = go5(m, "u", "esc")
		if badge(m) != "" {
			t.Errorf("%q: seen did not stick", junk)
		}
		if ms, err := seenstore.New(path, "s", "u").LastSeen(); err != nil || ms != serverNewest.UnixMilli() {
			t.Errorf("%q: file not repaired: %d %v", junk, ms, err)
		}
	}
}

func TestSaveFailureIsShownButSeenStillHolds(t *testing.T) {
	m := go5(newS6(t, noon, 80, 24, nil, &memSeen{err: os.ErrPermission}, twoNew), "u", "esc")
	if badge(m) != "" || m.screen != ScreenToday {
		t.Errorf("badge %q screen %v: seen must still hold for this run", badge(m), m.screen)
	}
	if !strings.Contains(statusLine(m), "could not remember what you have seen") {
		t.Errorf("status %q", statusLine(m))
	}
}

func TestDemoModeNeedsNoStore(t *testing.T) {
	m := go5(newS6(t, noon, 80, 24, nil, nil, twoNew), "u", "esc") // Seen == nil
	if badge(m) != "" || m.writeErr != "" {
		t.Errorf("in-memory seen: badge %q err %q", badge(m), m.writeErr)
	}
}

// ---- claim from Updates ---------------------------------------------------------------------------

func TestClaimFromUpdates(t *testing.T) {
	fw := &fakeWriter{}
	seen := &memSeen{}
	m := go5(newS6(t, noon, 80, 24, fw, seen, twoNew), "u")
	// c on a task that is already Alex's does nothing
	m = go5(m, "c")
	if fw.n() != 0 {
		t.Fatalf("c on an assigned row wrote %v", fw.calls)
	}
	m = go5(m, "j")
	if !strings.Contains(view(m), "wed 26 nov · inbox · by Kimberly") {
		t.Fatalf("setup:\n%s", view(m))
	}
	m, cmd := tap(m, "c")
	if got := taskByID(m, "i1").Assignee; !reflect.DeepEqual(got, []string{"m1"}) {
		t.Fatalf("not optimistic: %v", got)
	}
	if !strings.Contains(view(m), "wed 26 nov · for you · by Kimberly") {
		t.Errorf("row not updated in place:\n%s", view(m))
	}
	m = settle(m, cmd)
	if c := lastCall(t, fw); c.id != "i1" || !reflect.DeepEqual(c.patch["assignee"], []string{"m1"}) {
		t.Errorf("call %+v", c)
	}
	// the claimed task is still new (assigned to me now) and the screen is the same one
	if m.screen != ScreenUpdates || len(m.newSince) != 2 || len(seen.saved) != 0 {
		t.Errorf("screen %v new %d saved %v", m.screen, len(m.newSince), seen.saved)
	}
	// it is no longer claimable: a second c writes nothing
	n := fw.n()
	m = go5(m, "c")
	if fw.n() != n {
		t.Error("a claimed row was claimed again")
	}
	// a failed claim goes back to inbox
	bad := &fakeWriter{err: errString("boom")}
	m = go5(newS6(t, noon, 80, 24, bad, nil, twoNew), "u", "j", "c")
	if got := taskByID(m, "i1").Assignee; len(got) != 0 || !strings.Contains(view(m), "inbox · by Kimberly") {
		t.Errorf("failed claim not undone: %v", got)
	}
}

func TestUpdatesIgnoresGlobalKeys(t *testing.T) {
	fw := &fakeWriter{}
	m := go5(newS6(t, noon, 80, 24, fw, nil, twoNew), "u")
	for _, k := range []string{"q", "A", "1", "2", "3", "?", "u", "a", "w", "t", "e", "d", "y", "space", "/", "G", "g"} {
		next, cmd := m.Update(keyMsg(k))
		m = next.(Model)
		if cmd != nil {
			if _, quit := cmd().(tea.QuitMsg); quit {
				t.Fatalf("%q quit from Updates", k)
			}
		}
		if m.screen != ScreenUpdates || m.quickAddOpen || m.viewing != "m1" || fw.n() != 0 {
			t.Fatalf("%q acted on Updates: screen %v", k, m.screen)
		}
	}
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd == nil {
		t.Error("ctrl+c must quit")
	}
}

func TestUpdatesEmptyAndEscStillWorks(t *testing.T) {
	seen := &memSeen{}
	m := go5(newS6(t, noon, 80, 24, nil, seen, nil), "u")
	if !strings.Contains(view(m), "No updates.") || !strings.Contains(view(m), "· 0") {
		t.Errorf("empty:\n%s", view(m))
	}
	if go5(m, "j", "k", "enter", "c").screen != ScreenUpdates {
		t.Error("keys on an empty list")
	}
	m = go5(m, "esc")
	if m.screen != ScreenToday || len(seen.saved) != 1 {
		t.Errorf("esc: %v %v", m.screen, seen.saved)
	}
}

func TestRelativeAgeAndSort(t *testing.T) {
	now := time.Date(2025, 11, 26, 10, 0, 0, 0, time.UTC)
	for created, want := range map[string]string{
		"2025-11-26 09:59:30.000Z": "just now", "2025-11-26 10:00:30.000Z": "just now", // a little clock skew
		"2025-11-26 09:59:00.000Z": "1m ago", "2025-11-26 09:05:00.000Z": "55m ago",
		"2025-11-26 08:00:00.000Z": "2h ago", "2025-11-25 11:00:00.000Z": "23h ago",
		"2025-11-25 10:00:00.000Z": "1d ago", "2025-11-19 10:00:00.000Z": "7d ago", "": "", "garbage": "",
	} {
		if got := relAge(created, now); got != want {
			t.Errorf("age of %q = %q, want %q", created, got, want)
		}
	}
}

func relAge(created string, now time.Time) string { return screens.RelativeAge(created, now) }

// serverNewest is the newest `created` in twoNew: that is what lastSeen is
// stamped with (the server's clock), not the local clock (noon).
var serverNewest = time.Date(2025, 11, 26, 8, 0, 0, 0, time.UTC)

func TestLastSeenIsStampedWithTheServersNewestCreated(t *testing.T) {
	// no task has a parseable created: the local clock is the fallback
	seen := &memSeen{}
	go5(newS6(t, noon, 80, 24, nil, seen, nil), "u", "esc")
	if !reflect.DeepEqual(seen.saved, []int64{noon.UnixMilli()}) {
		t.Errorf("fallback stamp %v, want local now", seen.saved)
	}
	// it never moves backwards
	seen = &memSeen{ms: noon.UnixMilli() + 5000}
	go5(newS6(t, noon, 80, 24, nil, seen, twoNew), "u", "esc")
	if !reflect.DeepEqual(seen.saved, []int64{noon.UnixMilli() + 5000}) {
		t.Errorf("stamp went backwards: %v", seen.saved)
	}
}

// Server clock behind the local one by an hour: its newest task is 09:00Z
// while the local clock says 10:00Z. A task it creates at 09:30Z after we
// looked must show up (a local-clock stamp of 10:00Z would lose it).
func TestServerBehindDoesNotLoseNewTasks(t *testing.T) {
	behind := func(d *Data) {
		twoNew(d)
		d.Tasks = append(d.Tasks, domain.Task{ID: "latest", Title: "Latest", Assignee: []string{"m1"}, CreatedBy: "m2",
			Created: "2025-11-26 09:00:00.000Z", Status: domain.StatusOpen})
	}
	m := go5(newS6(t, noon, 80, 24, nil, &memSeen{}, behind), "u", "esc")
	if badge(m) != "" {
		t.Fatalf("setup: %q", badge(m))
	}
	d := fixture()
	behind(&d)
	d.Tasks = append(d.Tasks, domain.Task{ID: "after", Title: "After", Assignee: []string{"m1"}, CreatedBy: "m2",
		Created: "2025-11-26 09:30:00.000Z", Status: domain.StatusOpen})
	next, _ := m.Update(tasksLoadedMsg(d))
	if got := newIDs(next.(Model)); !reflect.DeepEqual(got, []string{"after"}) {
		t.Errorf("new after the stamp = %v, want [after]", got)
	}
}

// Server clock ahead: its newest task is 11:00Z while the local clock says
// 10:00Z. A local-clock stamp would bring that task back; this one must not.
func TestServerAheadDoesNotResurrectSeenTasks(t *testing.T) {
	ahead := func(d *Data) {
		twoNew(d)
		d.Tasks = append(d.Tasks, domain.Task{ID: "future", Title: "Future", Assignee: []string{"m1"}, CreatedBy: "m2",
			Created: "2025-11-26 11:00:00.000Z", Status: domain.StatusOpen})
	}
	seen := &memSeen{}
	m := go5(newS6(t, noon, 80, 24, nil, seen, ahead), "u", "esc")
	if badge(m) != "" || len(newIDs(m)) != 0 {
		t.Fatalf("still new after seen: %v", newIDs(m))
	}
	if seen.ms != time.Date(2025, 11, 26, 11, 0, 0, 0, time.UTC).UnixMilli() {
		t.Errorf("stamp %d", seen.ms)
	}
	d := fixture()
	ahead(&d)
	next, _ := m.Update(tasksLoadedMsg(d))
	if got := newIDs(next.(Model)); len(got) != 0 {
		t.Errorf("a reload resurrected %v", got)
	}
}
