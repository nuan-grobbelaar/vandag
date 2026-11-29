package ui

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/ui/style"
)

// CreateTask is the server side of quick add: it records the POST body and
// answers with the record the server would store (id srvN, Updated "server").
func (f *fakeWriter) CreateTask(_ context.Context, payload map[string]any) (domain.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, payload)
	if f.createErr != nil {
		if f.storeBeforeErr { // the answer is lost, not the write: it is stored all the same
			f.storeCreate(payload)
		}
		return domain.Task{}, f.createErr
	}
	if id, _ := payload["id"].(string); validClientID(id) {
		for _, t := range f.tasks {
			if t.ID == id { // PocketBase's answer to a client id that is taken
				return domain.Task{}, &pbapi.APIError{Status: 400, Fields: map[string]pbapi.FieldError{
					"id": {Code: "validation_not_unique", Message: "The value must be unique."}}}
			}
		}
	}
	return f.storeCreate(payload), nil
}

// validClientID is what PocketBase accepts as a client-chosen id for the
// vandag_tasks id field: 15 characters of [a-z0-9].
func validClientID(id string) bool {
	if len(id) != 15 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// storeCreate records the record a create makes: with the client's id when it
// is a valid one, else (the readable "tmp-N" ids most tests use stand for "the
// server picks its own") srvN.
func (f *fakeWriter) storeCreate(payload map[string]any) domain.Task {
	id, _ := payload["id"].(string)
	if !validClientID(id) {
		id = fmt.Sprintf("srv%d", len(f.creates))
	}
	t := domain.NewTaskFromPayload(id, "h1", "m1", payload)
	t.Created, t.Updated = "2025-11-26 10:00:00.000Z", "server"
	f.tasks = append(f.tasks, t)
	return t
}

// ---- helpers --------------------------------------------------------------

// qk turns a key name into a message: the names of the bubbletea keys the
// panel uses, or one rune.
func qk(k string) tea.KeyMsg {
	switch k {
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "shift+tab":
		return tea.KeyMsg{Type: tea.KeyShiftTab}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case "ctrl+r":
		return tea.KeyMsg{Type: tea.KeyCtrlR}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	}
	return keyMsg(k) // space, esc, up, down, runes
}

// qtap presses keys without running any command; the last command is returned.
func qtap(m Model, ks ...string) (Model, tea.Cmd) {
	var cmd tea.Cmd
	for _, k := range ks {
		next, c := m.Update(qk(k))
		m, cmd = next.(Model), c
	}
	return m, cmd
}

// typ types s one rune at a time, like a person.
func typ(m Model, s string) Model {
	for _, r := range s {
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(Model)
	}
	return m
}

func open(t *testing.T, now time.Time, w, h int, fw *fakeWriter) Model {
	t.Helper()
	m := newWModel(t, now, w, h, fw, nil)
	m, _ = qtap(m, "a")
	if !m.quickAddOpen {
		t.Fatal("a should open the quick-add panel")
	}
	return m
}

// markOn renders a View with the cells drawn in the ChipOn / next-up accent
// background wrapped in ⟦ ⟧, so a test (and a human) can see which chips are
// on in plain text. A chip is drawn as pad, text (one run per rune when it is
// underlined), pad; two on chips side by side are two pad runs in a row.
func markOn(raw string) string {
	type run struct {
		on   bool
		text string
	}
	var runs []run
	on := false
	sgr := regexp.MustCompile(`^\x1b\[([0-9;]*)m`)
	for i := 0; i < len(raw); {
		if raw[i] == 0x1b {
			if m := sgr.FindStringSubmatch(raw[i:]); m != nil {
				i += len(m[0])
				switch {
				case m[1] == "" || m[1] == "0":
					on = false
				case strings.Contains(m[1], "48;2;243;220;127"):
					on = true
				}
				continue
			}
			i++
			continue
		}
		j := i
		for j < len(raw) && raw[j] != 0x1b {
			j++
		}
		runs = append(runs, run{on, raw[i:j]})
		i = j
	}
	var out strings.Builder
	open := false
	for i, r := range runs {
		switch {
		case r.on && !open:
			out.WriteString("⟦")
			open = true
		case r.on && open && r.text == " " && i > 0 && runs[i-1].on && runs[i-1].text == " ":
			out.WriteString("⟧⟦") // two chips side by side
		case !r.on && open:
			out.WriteString("⟧")
			open = false
		}
		out.WriteString(r.text)
	}
	if open {
		out.WriteString("⟧")
	}
	return out.String()
}

// rowOn returns the labels of the on chips in the panel row that starts with
// label ("for", "when").
func rowOn(m Model, label string) []string {
	for _, l := range strings.Split(markOn(m.View()), "\n") {
		if strings.HasPrefix(strings.TrimLeft(strings.TrimPrefix(l, "│"), " "), label+" ") && strings.Contains(l, "│ "+label) {
			var out []string
			for _, mm := range regexp.MustCompile(`⟦ ?([^⟧]*?) ?⟧`).FindAllStringSubmatch(l, -1) {
				out = append(out, strings.TrimSpace(mm[1]))
			}
			return out
		}
	}
	return nil
}

// sgrPrefix is the escape sequence a style starts its text with.
func sgrPrefix(st lipgloss.Style) string {
	out := st.Render("x")
	return out[:strings.Index(out, "x")]
}

func createsOf(fw *fakeWriter) []map[string]any {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	// The record id a create carries (step 8) is checked on its own
	// (TestCreatesCarryAValidClientID); these tests are about the rest.
	var out []map[string]any
	for _, c := range fw.creates {
		cp := map[string]any{}
		for k, v := range c {
			if k != "id" {
				cp[k] = v
			}
		}
		out = append(out, cp)
	}
	return out
}

func countTitle(m Model, title string) int {
	n := 0
	for _, t := range m.tasks {
		if t.Title == title {
			n++
		}
	}
	return n
}

// want builds the POST body NewTaskPage.tsx would send.
func want(title string, assignee []string, due any, allDay *bool) map[string]any {
	m := map[string]any{
		"title": title, "status": "open", "type": domain.TypeTask, "source": domain.SourceManual,
		"assignee": assignee, "due": due, "recurrence": nil, "series_id": nil, "rotation": nil,
	}
	if allDay != nil {
		m["all_day"] = *allDay
	}
	return m
}

func yes() *bool { b := true; return &b }
func no() *bool  { b := false; return &b }

// ---- opening and closing --------------------------------------------------

func TestAOpensPanelAndEscClosesWithoutWriting(t *testing.T) {
	fw := &fakeWriter{}
	m0 := newWModel(t, noon, 80, 24, fw, nil)
	closed := view(m0)

	m, _ := qtap(m0, "a")
	v := view(m)
	for _, s := range []string{"┌─ QUICK ADD ─", "> What needs doing?", "for ", "ALEX", "INBOX", "when ", "TODAY", "TOMORROW", "at --:--", "enter add"} {
		if !strings.Contains(v, s) {
			t.Errorf("panel lacks %q:\n%s", s, v)
		}
	}
	if strings.Contains(v, "WATCHING") || strings.Contains(v, "TOMORROW ─") {
		t.Errorf("the panel replaces the drawers:\n%s", v)
	}
	if !strings.Contains(v, "TODAY") || !strings.Contains(v, "Fix light switch") {
		t.Errorf("the list stays visible above the panel:\n%s", v)
	}

	m, cmd := qtap(m, "esc")
	if cmd != nil || m.quickAddOpen {
		t.Fatalf("esc closes the panel without a command (cmd=%v open=%v)", cmd != nil, m.quickAddOpen)
	}
	if len(createsOf(fw)) != 0 || fw.n() != 0 {
		t.Fatal("esc must not write")
	}
	if got := view(m); got != closed {
		t.Errorf("view after esc differs from before:\n%s\n--- before ---\n%s", got, closed)
	}

	// typed text is discarded on cancel: reopening starts empty
	m, _ = qtap(m, "a")
	m = typ(m, "draft")
	m, _ = qtap(m, "esc", "a")
	if m.qa.Title() != "" {
		t.Errorf("reopened panel kept %q", m.qa.Title())
	}
}

func TestAOpensFromInboxTabAndDrawers(t *testing.T) {
	m := newWModel(t, evening, 80, 24, &fakeWriter{}, nil)
	m, _ = qtap(m, "w") // cursor in the WATCHING drawer
	m, _ = qtap(m, "a")
	if !m.quickAddOpen || m.today.Focus() != screens.FocusList {
		t.Fatalf("a opens from a drawer (open=%v focus=%v)", m.quickAddOpen, m.today.Focus())
	}
	m, _ = qtap(m, "esc", "3", "a")
	if !m.quickAddOpen || !strings.Contains(view(m), "QUICK ADD ─") {
		t.Fatal("a opens on the INBOX tab")
	}
}

func TestPanelDefaults(t *testing.T) {
	m := open(t, noon, 80, 24, &fakeWriter{})
	if got := rowOn(m, "for"); !reflect.DeepEqual(got, []string{"ALEX"}) {
		t.Errorf("for defaults to the viewed member: %v", got)
	}
	if got := rowOn(m, "when"); !reflect.DeepEqual(got, []string{"TODAY"}) {
		t.Errorf("when defaults to TODAY on a member's day: %v", got)
	}
	if m.qa.Field() != screens.QAFieldTitle {
		t.Errorf("the title is focused first")
	}

	m2 := newWModel(t, noon, 80, 24, &fakeWriter{}, nil)
	m2, _ = qtap(m2, "2", "a") // Kimberly's tab
	if got := rowOn(m2, "for"); !reflect.DeepEqual(got, []string{"KIMBERLY"}) {
		t.Errorf("for follows the active tab: %v", got)
	}

	m3 := newWModel(t, noon, 80, 24, &fakeWriter{}, nil)
	m3, _ = qtap(m3, "3", "a") // INBOX tab
	if got := rowOn(m3, "for"); !reflect.DeepEqual(got, []string{"INBOX"}) {
		t.Errorf("for on the INBOX tab: %v", got)
	}
	if got := rowOn(m3, "when"); !reflect.DeepEqual(got, []string{"NONE"}) {
		t.Errorf("when on the INBOX tab: %v", got)
	}
}

// ---- fields and chips -----------------------------------------------------

func TestTabOrderAndWrap(t *testing.T) {
	m := open(t, noon, 80, 24, &fakeWriter{})
	var order []screens.QAField
	for i := 0; i < 5; i++ {
		order = append(order, m.qa.Field())
		if i < 4 {
			m, _ = qtap(m, "tab")
		}
	}
	want := []screens.QAField{screens.QAFieldTitle, screens.QAFieldFor, screens.QAFieldWhen, screens.QAFieldAt, screens.QAFieldTitle}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("tab order = %v", order)
	}
	m, _ = qtap(m, "shift+tab")
	if m.qa.Field() != screens.QAFieldAt {
		t.Fatalf("shift+tab from the title wraps to at: %v", m.qa.Field())
	}
	m, _ = qtap(m, "shift+tab", "shift+tab")
	if m.qa.Field() != screens.QAFieldFor {
		t.Fatalf("shift+tab x2 = %v", m.qa.Field())
	}
	// with no date there is nothing to set a time on: at is skipped
	m, _ = qtap(m, "tab", "left", "tab") // when: TODAY -> NONE, then tab
	if m.qa.Field() != screens.QAFieldTitle {
		t.Fatalf("at must be skipped while when is NONE: %v", m.qa.Field())
	}
}

func TestForRowToggleAndInboxExclusion(t *testing.T) {
	m := open(t, noon, 80, 24, &fakeWriter{})
	m, _ = qtap(m, "tab") // for: cursor starts on ALEX (on)
	m, _ = qtap(m, "right", "space")
	if got := rowOn(m, "for"); !reflect.DeepEqual(got, []string{"ALEX", "KIMBERLY"}) {
		t.Fatalf("space toggles a member on: %v", got)
	}
	if !reflect.DeepEqual(m.qa.For(), []string{"m1", "m2"}) {
		t.Fatalf("For = %v", m.qa.For())
	}
	m, _ = qtap(m, "right", "space") // INBOX clears the members
	if got := rowOn(m, "for"); !reflect.DeepEqual(got, []string{"INBOX"}) || len(m.qa.For()) != 0 {
		t.Fatalf("INBOX clears the members: %v / %v", got, m.qa.For())
	}
	m, _ = qtap(m, "left", "left", "space") // ALEX clears INBOX
	if got := rowOn(m, "for"); !reflect.DeepEqual(got, []string{"ALEX"}) {
		t.Fatalf("a member clears INBOX: %v", got)
	}
	m, _ = qtap(m, "space") // last member off: back to INBOX
	if got := rowOn(m, "for"); !reflect.DeepEqual(got, []string{"INBOX"}) {
		t.Fatalf("no members = INBOX: %v", got)
	}
	m, _ = qtap(m, "right", "right", "right") // wraps ALEX <- INBOX
	if m.qa.ForRow().Cursor() != 0 {
		t.Fatalf("→ wraps from the last chip to the first: %d", m.qa.ForRow().Cursor())
	}
	m, _ = qtap(m, "left")
	if m.qa.ForRow().Cursor() != 2 {
		t.Fatalf("← wraps from the first chip to the last: %d", m.qa.ForRow().Cursor())
	}
}

func TestWhenRowAndDateChip(t *testing.T) {
	m := open(t, noon, 80, 24, &fakeWriter{})
	m, _ = qtap(m, "tab", "tab") // when
	for _, c := range []struct {
		key  string
		want string
	}{{"right", "TOMORROW"}, {"right", "THU 4 DEC"[:0] + "FRI 28 NOV"}, {"right", "NONE"}, {"left", "FRI 28 NOV"}, {"left", "TOMORROW"}, {"left", "TODAY"}} {
		m, _ = qtap(m, c.key)
		if got := rowOn(m, "when"); !reflect.DeepEqual(got, []string{c.want}) {
			t.Fatalf("after %s: on = %v, want %s", c.key, got, c.want)
		}
	}
	// +/- and [/] only act on the date chip: elsewhere they are ignored
	m, _ = qtap(m, "+", "]")
	if m.qa.Date() != "2025-11-28" {
		t.Fatalf("date moved while its chip was not selected: %s", m.qa.Date())
	}
	m, _ = qtap(m, "right", "right", "+", "+", "-", "]", "[", "[")
	if m.qa.Date() != "2025-11-22" { // 28 +1 +1 -1 +7 -7 -7
		t.Fatalf("date = %s", m.qa.Date())
	}
	if got := rowOn(m, "when"); !reflect.DeepEqual(got, []string{"SAT 22 NOV"}) {
		t.Fatalf("the date chip shows the date: %v", got)
	}
	if v := view(m); !strings.Contains(v, "+/- day") {
		t.Errorf("the date chip explains its keys while focused:\n%s", v)
	}
}

func TestTitleTextEditing(t *testing.T) {
	m := open(t, noon, 80, 24, &fakeWriter{})
	m = typ(m, "Buy milz")
	m, _ = qtap(m, "backspace")
	m = typ(m, "k")
	if m.qa.Title() != "Buy milk" {
		t.Fatalf("title = %q", m.qa.Title())
	}
	if v := view(m); !strings.Contains(v, "> Buy milk") {
		t.Errorf("typed title is shown:\n%s", v)
	}
	// space inside the title is a space, not a toggle
	m = typ(m, " x")
	m, _ = qtap(m, "space")
	if m.qa.Title() != "Buy milk x " {
		t.Fatalf("title = %q", m.qa.Title())
	}
}

// ---- global keys do not leak ---------------------------------------------

func TestGlobalKeysAreTextInThePanel(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	viewing := m.viewing
	for _, r := range "q1wtcAa?j3" {
		var cmd tea.Cmd
		m, cmd = qtap(m, string(r))
		if cmd != nil {
			if _, quit := cmd().(tea.QuitMsg); quit {
				t.Fatalf("%q quit the program", r)
			}
		}
	}
	if m.qa.Title() != "q1wtcAa?j3" {
		t.Fatalf("title = %q", m.qa.Title())
	}
	if !m.quickAddOpen || m.viewing != viewing || m.screen != ScreenToday || fw.n() != 0 {
		t.Fatalf("a global key leaked: open=%v viewing=%q screen=%v", m.quickAddOpen, m.viewing, m.screen)
	}
	if m.today.Focus() != screens.FocusList {
		t.Fatal("w/t must not move into a drawer")
	}
	// in the chip rows they are ignored, never acted on
	m, _ = qtap(m, "tab")
	for _, r := range "q1wtc" {
		var cmd tea.Cmd
		m, cmd = qtap(m, string(r))
		if cmd != nil {
			t.Fatalf("%q produced a command in the for row", r)
		}
	}
	if !m.quickAddOpen || m.viewing != viewing || m.qa.Title() != "q1wtcAa?j3" {
		t.Fatalf("keys in the for row leaked: open=%v viewing=%q title=%q", m.quickAddOpen, m.viewing, m.qa.Title())
	}
	// ...but ctrl+c still quits
	_, cmd := qtap(m, "ctrl+c")
	if cmd == nil {
		t.Fatal("ctrl+c must quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+c must quit")
	}
	// and in the at field too
	m, _ = qtap(m, "tab", "tab")
	if m.qa.Field() != screens.QAFieldAt {
		t.Fatalf("setup: field %v", m.qa.Field())
	}
	m = typ(m, "q")
	if m.qa.Clock() != "" || !m.quickAddOpen {
		t.Fatalf("q in the time field: clock=%q open=%v", m.qa.Clock(), m.quickAddOpen)
	}
}

// ---- payloads -------------------------------------------------------------

func TestSavePayloads(t *testing.T) {
	const title = "Buy milk"
	dstNow := time.Date(2026, 3, 29, 8, 0, 0, 0, time.UTC) // Sun 29 Mar 2026, 10:00 in Amsterdam (clocks went forward at 02:00)
	eveNow := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		now  time.Time
		keys []string // typed after opening; the title is typed first
		tab  string   // key to open from ("3" first for the inbox tab)
		want map[string]any
	}{
		{"me today anytime", noon, []string{"enter"}, "",
			want(title, []string{"m1"}, "2025-11-25T23:00:00.000Z", yes())},
		{"me today 14:30", noon, []string{"tab", "tab", "tab", "1", "4", ":", "3", "0", "enter"}, "",
			want(title, []string{"m1"}, "2025-11-26T13:30:00.000Z", no())},
		{"time typed as H:MM", noon, []string{"tab", "tab", "tab", "9", ":", "0", "5", "enter"}, "",
			want(title, []string{"m1"}, "2025-11-26T08:05:00.000Z", no())},
		{"time typed as HHMM", noon, []string{"tab", "tab", "tab", "1", "4", "3", "0", "enter"}, "",
			want(title, []string{"m1"}, "2025-11-26T13:30:00.000Z", no())},
		{"DST: today 02:30 does not exist (spring forward)", dstNow, []string{"tab", "tab", "tab", "0", "2", "3", "0", "enter"}, "",
			want(title, []string{"m1"}, "2026-03-29T00:30:00.000Z", no())},
		{"DST: today anytime on the 23h day", dstNow, []string{"enter"}, "",
			want(title, []string{"m1"}, "2026-03-28T23:00:00.000Z", yes())},
		{"DST: tomorrow 03:30 across the change", eveNow, []string{"tab", "tab", "right", "tab", "0", "3", "3", "0", "enter"}, "",
			want(title, []string{"m1"}, "2026-03-29T01:30:00.000Z", no())},
		{"tomorrow anytime", noon, []string{"tab", "tab", "right", "enter"}, "",
			want(title, []string{"m1"}, "2025-11-26T23:00:00.000Z", yes())},
		{"tomorrow at 09:00", noon, []string{"tab", "tab", "right", "tab", "9", "0", "0", "enter"}, "",
			want(title, []string{"m1"}, "2025-11-27T08:00:00.000Z", no())},
		{"custom date (default Fri 28 Nov, +2 = Sun 30 Nov)", noon, []string{"tab", "tab", "right", "right", "+", "+", "enter"}, "",
			want(title, []string{"m1"}, "2025-11-29T23:00:00.000Z", yes())},
		{"custom date next week at 18:15", noon, []string{"tab", "tab", "right", "right", "]", "tab", "1", "8", "1", "5", "enter"}, "",
			want(title, []string{"m1"}, "2025-12-05T17:15:00.000Z", no())},
		{"shared (two members)", noon, []string{"tab", "right", "space", "enter"}, "",
			want(title, []string{"m1", "m2"}, "2025-11-25T23:00:00.000Z", yes())},
		{"someone else's task", noon, []string{"tab", "space", "right", "space", "enter"}, "",
			want(title, []string{"m2"}, "2025-11-25T23:00:00.000Z", yes())},
		{"inbox chosen on a member's tab", noon, []string{"tab", "right", "right", "space", "enter"}, "",
			want(title, []string{}, "2025-11-25T23:00:00.000Z", yes())},
		{"inbox tab default: no assignee, no date", noon, []string{"enter"}, "3",
			want(title, []string{}, nil, nil)},
		{"NONE: no due, no all_day", noon, []string{"tab", "tab", "left", "enter"}, "",
			want(title, []string{"m1"}, nil, nil)},
		{"a time typed before choosing NONE is dropped", noon, []string{"tab", "tab", "tab", "1", "4", "3", "0", "tab", "tab", "tab", "left", "enter"}, "",
			want(title, []string{"m1"}, nil, nil)},
	} {
		t.Run(c.name, func(t *testing.T) {
			fw := &fakeWriter{}
			m := newWModel(t, c.now, 80, 24, fw, nil)
			if c.tab != "" {
				m, _ = qtap(m, c.tab)
			}
			m, _ = qtap(m, "a")
			m = typ(m, title)
			var cmd tea.Cmd
			for _, k := range c.keys {
				m, cmd = qtap(m, k)
			}
			if cmd == nil {
				t.Fatalf("enter should start a write:\n%s", view(m))
			}
			m = settle(m, cmd)
			got := createsOf(fw)
			if len(got) != 1 {
				t.Fatalf("creates = %d", len(got))
			}
			if !reflect.DeepEqual(got[0], c.want) {
				t.Errorf("payload\n got  %#v\n want %#v", got[0], c.want)
			}
			for _, k := range []string{"household", "created_by"} {
				if _, has := got[0][k]; has {
					t.Errorf("client sent %s", k)
				}
			}
			if m.quickAddOpen {
				t.Error("the panel closes after saving")
			}
		})
	}
}

func TestSaveCustomDateInSummerTime(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	m = typ(m, "Pool day")
	m, _ = qtap(m, "tab", "tab", "right", "right") // date chip: Fri 28 Nov
	for i := 0; i < 30; i++ {                      // +30 weeks = Fri 26 Jun 2026
		m, _ = qtap(m, "]")
	}
	if m.qa.Date() != "2026-06-26" {
		t.Fatalf("date = %s", m.qa.Date())
	}
	m, _ = qtap(m, "tab")
	m = typ(m, "14:30")
	m, cmd := qtap(m, "enter")
	settle(m, cmd)
	got := createsOf(fw)
	if len(got) != 1 || got[0]["due"] != "2026-06-26T12:30:00.000Z" || got[0]["all_day"] != false {
		t.Fatalf("payload = %#v", got)
	}
}

// ---- validation -----------------------------------------------------------

func TestEmptyTitleBlocksSave(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	for _, in := range []string{"", "   "} {
		m = typ(m, in)
		var cmd tea.Cmd
		m, cmd = qtap(m, "enter")
		if cmd != nil || !m.quickAddOpen || len(createsOf(fw)) != 0 {
			t.Fatalf("an empty title must not save (title %q)", in)
		}
		if v := view(m); !strings.Contains(v, "title required") {
			t.Fatalf("inline hint missing:\n%s", v)
		}
	}
	// the hint goes away on the next key, and typing then saves
	m = typ(m, "x")
	if strings.Contains(view(m), "title required") {
		t.Error("hint should clear once you type")
	}
	// from another field, an empty title sends you back to it
	m = open(t, noon, 80, 24, fw)
	m, _ = qtap(m, "tab", "tab", "enter")
	if m.qa.Field() != screens.QAFieldTitle || !strings.Contains(view(m), "title required") {
		t.Fatalf("focus should return to the title: %v", m.qa.Field())
	}
}

func TestBadTimeBlocksSave(t *testing.T) {
	for _, bad := range []string{"25:00", "12:60", "1:5", "99", "12345", "14:3"} {
		fw := &fakeWriter{}
		m := open(t, noon, 80, 24, fw)
		m = typ(m, "Title")
		m, _ = qtap(m, "tab", "tab", "tab")
		m = typ(m, bad)
		var cmd tea.Cmd
		m, cmd = qtap(m, "enter")
		if cmd != nil || len(createsOf(fw)) != 0 || !m.quickAddOpen {
			t.Fatalf("%q must block save", bad)
		}
		v := view(m)
		if !strings.Contains(v, "time: use HH:MM") {
			t.Fatalf("%q: inline error missing:\n%s", bad, v)
		}
		if m.qa.Field() != screens.QAFieldAt {
			t.Fatalf("%q: focus should be on the time", bad)
		}
		// the field itself is drawn in the late colour
		if raw := m.View(); !strings.Contains(raw, sgrPrefix(style.Dark().LateBadge)) {
			t.Fatalf("%q: bad time should be drawn in the late colour", bad)
		}
		// fix it and save
		for range bad {
			m, _ = qtap(m, "backspace")
		}
		m = typ(m, "07:45")
		m, cmd = qtap(m, "enter")
		if cmd == nil {
			t.Fatalf("%q: a valid time should save:\n%s", bad, view(m))
		}
		settle(m, cmd)
		if got := createsOf(fw); len(got) != 1 || got[0]["due"] != "2025-11-26T06:45:00.000Z" {
			t.Fatalf("payload = %#v", got)
		}
	}
	// only digits and ':' can be typed at all
	m := open(t, noon, 80, 24, &fakeWriter{})
	m, _ = qtap(m, "tab", "tab", "tab")
	m = typ(m, "a1b:c2")
	if m.qa.Clock() != "1:2" {
		t.Fatalf("clock = %q", m.qa.Clock())
	}
	// a bad time is ignored when there is no date for it
	fw := &fakeWriter{}
	m = open(t, noon, 80, 24, fw)
	m = typ(m, "T")
	m, _ = qtap(m, "tab", "tab", "tab")
	m = typ(m, "99:99")
	m, _ = qtap(m, "shift+tab", "left") // when -> NONE
	m, cmd := qtap(m, "enter")
	if cmd == nil {
		t.Fatalf("with no date the time is ignored:\n%s", view(m))
	}
}

func TestReadOnlyKeepsPanelOpen(t *testing.T) {
	m := newWModel(t, noon, 80, 24, nil, nil)
	m, _ = qtap(m, "a")
	m = typ(m, "x")
	m, cmd := qtap(m, "enter")
	if cmd != nil || !m.quickAddOpen || !strings.Contains(view(m), "read-only: not saved") {
		t.Fatalf("read-only:\n%s", view(m))
	}
}

// ---- optimistic create, failure, reload -----------------------------------

func TestOptimisticInsertThenServerRecord(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	m = typ(m, "Buy milk")
	m, cmd := qtap(m, "enter")
	if cmd == nil {
		t.Fatal("enter must start the create")
	}
	if len(createsOf(fw)) != 0 {
		t.Fatal("the POST runs as a command, not inline")
	}
	// optimistic: panel closed, temporary task shown, created_by me
	if m.quickAddOpen {
		t.Fatal("panel should close at once")
	}
	var tmp domain.Task
	for _, tk := range m.tasks {
		if tk.Title == "Buy milk" {
			tmp = tk
		}
	}
	if !strings.HasPrefix(tmp.ID, "tmp-") || tmp.CreatedBy != "m1" || tmp.Household != "h1" || tmp.Status != domain.StatusOpen ||
		!reflect.DeepEqual(tmp.Assignee, []string{"m1"}) || tmp.Due != "2025-11-25T23:00:00.000Z" || !tmp.AllDay {
		t.Fatalf("temporary task = %+v", tmp)
	}
	if got := line(m, "Buy milk"); got == "" || !strings.Contains(got, "[ ]") {
		t.Fatalf("temporary task should be in the list at once:\n%s", view(m))
	}
	if _, busy := m.inflight[tmp.ID]; !busy {
		t.Fatal("the temporary task must be in flight")
	}

	m = settle(m, cmd)
	if countTitle(m, "Buy milk") != 1 {
		t.Fatalf("exactly one copy expected: %+v", m.tasks)
	}
	var saved domain.Task
	for _, tk := range m.tasks {
		if tk.Title == "Buy milk" {
			saved = tk
		}
	}
	if saved.ID != "srv1" || saved.Updated != "server" {
		t.Fatalf("the server record should replace the temporary one: %+v", saved)
	}
	if len(m.inflight) != 0 || len(m.creating) != 0 {
		t.Fatalf("nothing should stay in flight: %v %v", m.inflight, m.creating)
	}
	if got := line(m, "Buy milk"); got == "" {
		t.Fatalf("saved task still listed:\n%s", view(m))
	}
}

func TestFailedCreateRemovesTaskAndShowsError(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{{errors.New("pocketbase: HTTP 400"), "could not save: pocketbase: HTTP 400"}} { // a network failure queues the create instead: see offline8_test.go
		fw := &fakeWriter{createErr: c.err}
		m := open(t, noon, 80, 24, fw)
		m = typ(m, "Buy milk")
		m, cmd := qtap(m, "enter")
		if countTitle(m, "Buy milk") != 1 {
			t.Fatal("optimistic copy expected")
		}
		m = settle(m, cmd)
		if countTitle(m, "Buy milk") != 0 {
			t.Fatalf("the temporary task must be removed: %+v", m.tasks)
		}
		if got := statusLine(m); !strings.Contains(got, c.want) {
			t.Fatalf("status line = %q, want %q", got, c.want)
		}
		if strings.Contains(view(m), "Buy milk") {
			t.Fatalf("task still visible:\n%s", view(m))
		}
		if len(m.inflight) != 0 || len(m.creating) != 0 {
			t.Fatal("inflight must be cleared on failure")
		}
		m, _ = qtap(m, "j") // any key acknowledges the error
		if strings.Contains(view(m), c.want) {
			t.Error("error should clear on the next key")
		}
	}
}

func TestReloadDuringInflightCreateKeepsExactlyOneCopy(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	m = typ(m, "Buy milk")
	m, cmd := qtap(m, "enter")

	// a reload lands before the server answered, and does not have the task yet
	next, _ := m.Update(tasksLoadedMsg(fixture()))
	m = next.(Model)
	if n := countTitle(m, "Buy milk"); n != 1 {
		t.Fatalf("a reload must not drop the in-flight create (copies: %d)", n)
	}
	if got := line(m, "Buy milk"); got == "" {
		t.Fatalf("still visible after the reload:\n%s", view(m))
	}
	// a second reload changes nothing
	next, _ = m.Update(tasksLoadedMsg(fixture()))
	m = next.(Model)
	if n := countTitle(m, "Buy milk"); n != 1 {
		t.Fatalf("copies: %d", n)
	}
	m = settle(m, cmd)
	if n := countTitle(m, "Buy milk"); n != 1 {
		t.Fatalf("after the answer: copies %d: %+v", n, m.tasks)
	}
	for _, tk := range m.tasks {
		if strings.HasPrefix(tk.ID, "tmp-") {
			t.Fatalf("temporary task left over: %+v", tk)
		}
	}

	// the server already had it when the reload ran: still one copy after the answer
	fw2 := &fakeWriter{}
	m = open(t, noon, 80, 24, fw2)
	m = typ(m, "Buy milk")
	m, cmd = qtap(m, "enter")
	msg := cmd() // the create completes on the server...
	d := fixture()
	d.Tasks = append(d.Tasks, fw2.tasks[len(fw2.tasks)-1]) // ...and a reload that includes it arrives first
	next, _ = m.Update(tasksLoadedMsg(d))
	m = next.(Model)
	next, _ = m.Update(msg)
	m = next.(Model)
	if n := countTitle(m, "Buy milk"); n != 1 {
		t.Fatalf("copies after reload + answer: %d: %+v", n, m.tasks)
	}

	// a reload after a failed create must not resurrect the task
	fw3 := &fakeWriter{createErr: errors.New("nope")}
	m = open(t, noon, 80, 24, fw3)
	m = typ(m, "Buy milk")
	m, cmd = qtap(m, "enter")
	m = settle(m, cmd)
	next, _ = m.Update(tasksLoadedMsg(fixture()))
	m = next.(Model)
	if countTitle(m, "Buy milk") != 0 {
		t.Fatal("a failed create must stay gone after a reload")
	}
}

func TestNothingActsOnATemporaryTask(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	m = typ(m, "Buy milk")
	m, cmd := qtap(m, "enter")
	if !strings.HasPrefix(m.today.CursorID(), "tmp-") {
		t.Fatalf("setup: cursor on %q", m.today.CursorID())
	}
	m, c2 := qtap(m, "space") // toggle
	if c2 != nil || fw.n() != 0 {
		t.Fatal("space on an unsaved task must not write")
	}
	for _, tk := range m.tasks {
		if tk.Title == "Buy milk" && tk.Status != domain.StatusOpen {
			t.Fatal("the unsaved task must not be toggled")
		}
	}
	m = settle(m, cmd)
	m, c2 = qtap(m, "space") // saved now: works
	if c2 == nil {
		t.Fatal("space on the saved task should write")
	}
	m = settle(m, c2)
	if fw.n() != 1 || fw.calls[0].id != "srv1" {
		t.Fatalf("calls = %+v", fw.calls)
	}

	// claim, on the inbox tab
	fw = &fakeWriter{}
	m = newWModel(t, noon, 80, 24, fw, nil)
	m, _ = qtap(m, "3", "a")
	m = typ(m, "Loose end")
	m, cmd = qtap(m, "enter")
	if !strings.HasPrefix(m.today.CursorID(), "tmp-") {
		t.Fatalf("setup: cursor on %q", m.today.CursorID())
	}
	m, c2 = qtap(m, "c")
	if c2 != nil || fw.n() != 0 {
		t.Fatal("claim on an unsaved task must not write")
	}
	m = settle(m, cmd)
	m, c2 = qtap(m, "c")
	if c2 == nil {
		t.Fatal("claim on the saved task should write")
	}
}

// ---- cursor ---------------------------------------------------------------

func TestCursorLandsOnTheNewTask(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	m = typ(m, "Buy milk")
	m, cmd := qtap(m, "enter")
	rows := m.today.Rows()
	if rows[m.today.Cursor()].Title != "Buy milk" {
		t.Fatalf("cursor should be on the new task, got %+v (cursor %d)", rows, m.today.Cursor())
	}
	if got := line(m, "Buy milk"); !strings.Contains(got, "┃") {
		t.Fatalf("cursor bar missing on the new row: %q", got)
	}
	// it stays on the task when the server's record replaces the temporary one
	m = settle(m, cmd)
	if id := m.today.CursorID(); id != "srv1" {
		t.Fatalf("cursor id after the answer = %q", id)
	}
	if got := line(m, "Buy milk"); !strings.Contains(got, "┃") {
		t.Fatalf("cursor lost after the swap: %q", got)
	}

	// a timed task later today is the next-up row if it is the next one, and the cursor lands on it
	m = open(t, noon, 80, 24, &fakeWriter{})
	m = typ(m, "Early call")
	m, _ = qtap(m, "tab", "tab", "tab")
	m = typ(m, "11:30") // 11:00 now, earlier than 23:19
	m, _ = qtap(m, "enter")
	if m.today.NextUp().Title != "Early call" || m.today.Rows()[m.today.Cursor()].Title != "Early call" {
		t.Fatalf("the new next-up task should hold the cursor (cursor on %q)", m.today.Rows()[m.today.Cursor()].Title)
	}

	// not visible on this view: the cursor stays put
	m = open(t, noon, 80, 24, &fakeWriter{})
	m, _ = qtap(m, "j", "j") // (panel open: these are typed) -- so close and move first
	m, _ = qtap(m, "esc", "j", "j")
	before := m.today.CursorID()
	m, _ = qtap(m, "a")
	m = typ(m, "For Kimberly")
	m, _ = qtap(m, "tab", "space", "right", "space", "enter") // Alex off, Kimberly on
	if got := m.today.CursorID(); got != before {
		t.Fatalf("cursor moved to a task this view does not list: %q -> %q", before, got)
	}
	if countTitle(m, "For Kimberly") != 1 {
		t.Fatal("task should still be created")
	}
	// tomorrow's task is not on today's list either
	m = open(t, noon, 80, 24, &fakeWriter{})
	m = typ(m, "Tomorrow thing")
	m, _ = qtap(m, "tab", "tab", "right", "enter")
	if got := m.today.CursorID(); strings.HasPrefix(got, "tmp-") {
		t.Fatalf("cursor on a task from another day: %q", got)
	}

	// the inbox tab: cursor goes to the new row, at the end of the list
	fw = &fakeWriter{}
	m = newWModel(t, noon, 80, 24, fw, nil)
	m, _ = qtap(m, "3", "a")
	m = typ(m, "Loose end")
	m, cmd = qtap(m, "enter")
	in := m.today.Inbox()
	if len(in) != 3 || in[m.today.InboxCursor()].Title != "Loose end" {
		t.Fatalf("inbox cursor: %d of %+v", m.today.InboxCursor(), in)
	}
	m = settle(m, cmd)
	if in = m.today.Inbox(); in[m.today.InboxCursor()].ID != "srv1" {
		t.Fatalf("inbox cursor after the answer: %+v", in[m.today.InboxCursor()])
	}
}

// ---- footer, layout, chrome ----------------------------------------------

func TestPanelFooterFromKeymapContext(t *testing.T) {
	m := newWModel(t, noon, 80, 24, &fakeWriter{}, nil)
	normal := lastLine(m)
	m, _ = qtap(m, "?", "?") // the Help screen, closed again, must leave nothing behind in the panel
	m, _ = qtap(m, "a")
	const want = "tab next field  ←/→ change  space toggle  ctrl+r repeat  enter add  esc cancel"
	if got := strings.TrimRight(lastLine(m), " "); got != want {
		t.Fatalf("panel footer = %q\nwant %q", got, want)
	}
	for _, bad := range []string{"quit", "j/k", "person", "drawers"} {
		if strings.Contains(lastLine(m), bad) {
			t.Errorf("footer shows %q while typing", bad)
		}
	}
	// the footer is the same in every field
	for i := 0; i < 4; i++ {
		m, _ = qtap(m, "tab")
		if strings.TrimRight(lastLine(m), " ") != want {
			t.Fatalf("footer changed in field %d: %q", i, lastLine(m))
		}
	}
	m, _ = qtap(m, "esc")
	if got := lastLine(m); strings.Contains(got, "tab next") || strings.Contains(got, "esc cancel") {
		t.Fatalf("footer should return to the list's: %q (was %q)", got, normal)
	}
}

func TestQuickAddBarFillsSolidWhileOpen(t *testing.T) {
	const accentBG = "48;2;243;220;127"
	m := newWModel(t, noon, 80, 24, &fakeWriter{}, nil)
	barLine := func(m Model) string {
		ls := strings.Split(m.View(), "\n")
		return ls[len(ls)-3]
	}
	closed := barLine(m)
	if strings.Contains(closed, accentBG) {
		t.Fatal("closed bar is an outline, not filled")
	}
	m, _ = qtap(m, "a")
	open := barLine(m)
	if !strings.Contains(open, accentBG) || !strings.Contains(plain(open), "[ + QUICK ADD ]") {
		t.Fatalf("open bar should be solid accent: %q", open)
	}
	if lipgloss.Width(open) != 80 {
		t.Fatalf("bar width %d", lipgloss.Width(open))
	}
	// the list behind the panel is dimmed: no accent cursor bar, grey text
	raw := m.View()
	for _, l := range strings.Split(raw, "\n") {
		if strings.Contains(plain(l), "Fix light switch") && (strings.Contains(l, sgrPrefix(style.Dark().Accented)) || !strings.Contains(l, sgrPrefix(lipgloss.NewStyle().Foreground(style.Dark().DoneFG)))) {
			t.Fatalf("list row should be dimmed: %q", l)
		}
	}
}

func TestPanelLayoutAtManySizes(t *testing.T) {
	if testing.Short() {
		t.Skip("exhaustive layout sweep: runs without -short")
	}
	for w := 20; w <= 140; w++ {
		for h := 6; h <= 30; h++ {
			base := newWModel(t, noon, w, h, &fakeWriter{}, nil)
			for _, tab := range []string{"", "3"} {
				mm := base
				if tab != "" {
					mm, _ = qtap(mm, tab)
				}
				mm, _ = qtap(mm, "a")
				for _, k := range []string{"", "tab", "tab", "right", "right", "tab"} {
					if k != "" {
						mm, _ = qtap(mm, k)
					}
					v := view(mm)
					lines := strings.Split(v, "\n")
					if len(lines) != h {
						t.Fatalf("%dx%d tab=%q after %q: %d lines", w, h, tab, k, len(lines))
					}
					for i, l := range lines {
						if lipgloss.Width(l) > w {
							t.Fatalf("%dx%d tab=%q after %q: line %d is %d wide: %q", w, h, tab, k, i, lipgloss.Width(l), l)
						}
					}
					// the panel itself must be on screen at every size: its
					// input line (boxed or compact) is there, and the screen is
					// not the too-small fallback
					seen := false
					for _, l := range lines {
						if strings.HasPrefix(l, "│ > ") || strings.HasPrefix(l, " > ") {
							seen = true
						}
					}
					if !seen || strings.Contains(v, "too small") {
						t.Fatalf("%dx%d tab=%q after %q: panel not visible:\n%s", w, h, tab, k, v)
					}
				}
			}
		}
	}
}

func TestPanelFitsShortTerminals(t *testing.T) {
	// 80x24: boxed panel, list shrinks, nothing else lost
	m := open(t, noon, 80, 24, &fakeWriter{})
	v := view(m)
	for _, s := range []string{"MY DAY", "INBOX·2", "23:19   Test", "TODAY", "┌─ QUICK ADD ─", "for ", "when ", "at ", "[ + QUICK ADD ]", "esc cancel"} {
		if !strings.Contains(v, s) {
			t.Errorf("80x24 lacks %q:\n%s", s, v)
		}
	}

	// 80x10: still boxed, the list gives way (priority: panel, header, tabs, list...)
	v = view(open(t, noon, 80, 10, &fakeWriter{}))
	if !strings.Contains(v, "┌─ QUICK ADD ─") || !strings.Contains(v, "enter add") || !strings.Contains(v, "when ") {
		t.Errorf("80x10:\n%s", v)
	}
	// 80x8: compact panel (no box) but all three rows and the footer
	v = view(open(t, noon, 80, 8, &fakeWriter{}))
	for _, s := range []string{"> ", "for ", "when ", "[ + QUICK ADD ]", "esc cancel"} {
		if !strings.Contains(v, s) {
			t.Errorf("80x8 lacks %q:\n%s", s, v)
		}
	}
	if strings.Contains(v, "┌─ QUICK ADD") {
		t.Errorf("80x8 should use the compact panel:\n%s", v)
	}
	// 80x6: the panel replaces the bar, so the compact panel still shows
	v = view(open(t, noon, 80, 6, &fakeWriter{}))
	if strings.Contains(v, "too small") || !strings.Contains(v, " > ") || !strings.Contains(v, "esc cancel") {
		t.Errorf("80x6:\n%s", v)
	}
	// narrow: `at` moves to its own row
	v = view(open(t, noon, 50, 24, &fakeWriter{}))
	if !strings.Contains(v, "│ at ") {
		t.Errorf("50x24 should stack the at row:\n%s", v)
	}
}

func TestGoldenQuickAdd(t *testing.T) {
	m := open(t, noon, 80, 24, &fakeWriter{})
	golden(t, "quickadd_80x24.golden", view(m))
	m = typ(m, "Buy milk")
	m, _ = qtap(m, "tab", "right", "space", "tab", "right", "tab")
	m = typ(m, "14:30")
	golden(t, "quickadd_80x24_filled.golden", view(m))
	// the same with the on chips marked, so the golden shows who is selected
	golden(t, "quickadd_80x24_filled_marked.golden", markOn(m.View()))
}

// Two creates in a row, both unsaved: each keeps its own temporary id and
// both end up as exactly one saved task.
func TestTwoCreatesInFlight(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	m = typ(m, "First")
	m, c1 := qtap(m, "enter")
	m, _ = qtap(m, "a")
	m = typ(m, "Second")
	m, c2 := qtap(m, "enter")
	if len(m.creating) != 2 || countTitle(m, "First") != 1 || countTitle(m, "Second") != 1 {
		t.Fatalf("both should be pending: %v", m.creating)
	}
	m = settle(m, c2) // answers can come back in any order
	m = settle(m, c1)
	if len(m.creating) != 0 || countTitle(m, "First") != 1 || countTitle(m, "Second") != 1 {
		t.Fatalf("after both answers: %v %+v", m.creating, m.tasks)
	}
	for _, tk := range m.tasks {
		if strings.HasPrefix(tk.ID, "tmp-") {
			t.Fatalf("temporary task left: %+v", tk)
		}
	}
}

func TestSharedAssigneeIsInClickOrder(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 80, 24, fw, nil)
	m, _ = qtap(m, "3", "a") // INBOX tab: nobody is on yet
	m = typ(m, "Both")
	m, _ = qtap(m, "tab", "left", "space") // the cursor starts on INBOX: ← is KIMBERLY
	m, _ = qtap(m, "left", "space")        // then ALEX
	m, cmd := qtap(m, "enter")
	settle(m, cmd)
	got := createsOf(fw)
	if len(got) != 1 || !reflect.DeepEqual(got[0]["assignee"], []string{"m2", "m1"}) {
		t.Fatalf("assignee should be click order: %#v", got)
	}
}

func TestTimeIsNormalisedWhenLeavingTheField(t *testing.T) {
	m := open(t, noon, 80, 24, &fakeWriter{})
	m, _ = qtap(m, "tab", "tab", "tab")
	m = typ(m, "0930")
	m, _ = qtap(m, "tab")
	if m.qa.Clock() != "09:30" || !strings.Contains(view(m), "at 09:30") {
		t.Fatalf("clock = %q", m.qa.Clock())
	}
}

func TestLongTitleIsNotCut(t *testing.T) {
	m := open(t, noon, 80, 24, &fakeWriter{})
	long := strings.Repeat("x", 1500)
	m = typ(m, long)
	if m.qa.Title() != long {
		t.Fatalf("title cut to %d", len(m.qa.Title()))
	}
}
