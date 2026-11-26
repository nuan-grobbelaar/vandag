package ui

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/screens"
)

// Step 7: ctrl+r, the repeat rows, the RRULE payload.
//
// The fixture clock is Wed 26 Nov 2025 10:00Z in Amsterdam (CET, TZOFFSET=60);
// members are Alex (m1) and Kimberly (m2); the panel opens on Alex's tab.

// panelLines are the rendered lines of the open panel between its borders.
func panelLines(m Model) []string {
	var out []string
	in := false
	for _, l := range strings.Split(view(m), "\n") {
		switch {
		case strings.HasPrefix(l, "┌─ QUICK ADD"):
			in = true
		case in && strings.HasPrefix(l, "└"):
			return out
		case in:
			out = append(out, strings.TrimRight(strings.Trim(l, "│"), " "))
		}
	}
	return out
}

func rowText(m Model, label string) string {
	for _, l := range panelLines(m) {
		if strings.HasPrefix(strings.TrimLeft(l, " "), label+" ") {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

func hasRow(m Model, label string) bool { return rowText(m, label) != "" }

// wireframeRepeat drives the panel to QuickAddRepeat.dc.html's state: "Bins
// out", Sunday 30 Nov at 20:00, WEEKLY every 1 on SU, rotating Alex then
// Kimberly. It returns the model with focus on `rotate`.
func wireframeRepeat(t *testing.T, fw *fakeWriter, w, h int) Model {
	t.Helper()
	m := open(t, noon, w, h, fw)
	m = typ(m, "Bins out")
	m, _ = qtap(m, "ctrl+r", "tab")            // when
	m, _ = qtap(m, "right", "right", "+", "+") // TODAY -> TOMORROW -> the date chip, then +2 days
	m, _ = qtap(m, "tab")                      // at
	m = typ(m, "20:00")
	m, _ = qtap(m, "tab", "right")                                                // repeat: WEEKLY
	m, _ = qtap(m, "tab", "tab")                                                  // every, on
	m, _ = qtap(m, "right", "right", "right", "right", "right", "right", "space") // SU
	m, _ = qtap(m, "tab", "space", "right", "space")                              // rotate: 1 ALEX, 2 KIMBERLY
	return m
}

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestCtrlRTurnsRepeatOnAndOffAndRestoresThePanel(t *testing.T) {
	m := open(t, noon, 80, 24, &fakeWriter{})
	before := view(m)
	if hasRow(m, "repeat") || hasRow(m, "rotate") || hasRow(m, "next") || !hasRow(m, "for") {
		t.Fatalf("the plain panel has no repeat rows:\n%s", before)
	}
	m, _ = qtap(m, "ctrl+r")
	if !m.qa.Repeating() {
		t.Fatal("ctrl+r should turn repeating on")
	}
	v := view(m)
	if !strings.Contains(v, "┌─ QUICK ADD · REPEATING ─") {
		t.Errorf("title:\n%s", v)
	}
	for _, r := range []string{"when", "repeat", "rotate", "next"} {
		if !hasRow(m, r) {
			t.Errorf("no %q row:\n%s", r, v)
		}
	}
	if hasRow(m, "for") {
		t.Errorf("rotate replaces for:\n%s", v)
	}
	if hasRow(m, "on") {
		t.Errorf("`on` is weekly only (the default is daily):\n%s", v)
	}
	m, _ = qtap(m, "ctrl+r")
	if m.qa.Repeating() || view(m) != before {
		t.Errorf("ctrl+r again should restore the panel exactly:\n%s\nwas:\n%s", view(m), before)
	}
	// and again: a round trip leaves nothing behind
	m, _ = qtap(m, "ctrl+r", "ctrl+r")
	if view(m) != before {
		t.Errorf("second round trip differs:\n%s", view(m))
	}
}

func TestCtrlRKeepsTheTitleAndFocus(t *testing.T) {
	m := open(t, noon, 80, 24, &fakeWriter{})
	m = typ(m, "Bins")
	m, _ = qtap(m, "ctrl+r")
	if m.qa.Field() != screens.QAFieldTitle {
		t.Fatalf("focus moved to %v", m.qa.Field())
	}
	m = typ(m, " out")
	if m.qa.Title() != "Bins out" {
		t.Fatalf("title = %q; ctrl+r must not eat or add text", m.qa.Title())
	}
	m, _ = qtap(m, "ctrl+r")
	m = typ(m, "!")
	if m.qa.Title() != "Bins out!" || m.qa.Field() != screens.QAFieldTitle {
		t.Fatalf("title = %q", m.qa.Title())
	}
	// from the `for` row, whose row is hidden while repeating, focus moves to when
	m, _ = qtap(m, "tab")
	if m.qa.Field() != screens.QAFieldFor {
		t.Fatal("setup")
	}
	m, _ = qtap(m, "ctrl+r")
	if m.qa.Field() != screens.QAFieldWhen {
		t.Fatalf("focus = %v", m.qa.Field())
	}
	// from a repeat-only row, turning it off moves to when too
	m, _ = qtap(m, "tab", "tab") // at, repeat
	if m.qa.Field() != screens.QAFieldRepeat {
		t.Fatalf("setup: %v", m.qa.Field())
	}
	m, _ = qtap(m, "ctrl+r")
	if m.qa.Repeating() || m.qa.Field() != screens.QAFieldWhen {
		t.Fatalf("repeating=%v focus=%v", m.qa.Repeating(), m.qa.Field())
	}
}

func TestFooterShowsCtrlR(t *testing.T) {
	m := open(t, noon, 120, 24, &fakeWriter{})
	if got := lastLine(m); !strings.Contains(got, "ctrl+r repeat") || strings.Contains(got, "repeat off") {
		t.Errorf("footer = %q", got)
	}
	m, _ = qtap(m, "ctrl+r")
	if got := lastLine(m); !strings.Contains(got, "ctrl+r repeat off") {
		t.Errorf("footer while repeating = %q", got)
	}
	// at 80 columns it does not all fit: ctrl+r stays, `space toggle` is what goes
	m = open(t, noon, 80, 24, &fakeWriter{})
	m, _ = qtap(m, "ctrl+r")
	if got := lastLine(m); !strings.Contains(got, "ctrl+r repeat off") || !strings.Contains(got, "enter add") || !strings.Contains(got, "esc cancel") {
		t.Errorf("80-col footer while repeating = %q", got)
	}
	// not in the list, and not on the Edit screen
	m, _ = qtap(m, "esc")
	if strings.Contains(lastLine(m), "ctrl+r") {
		t.Errorf("list footer = %q", lastLine(m))
	}
}

func TestRepeatRowOptionsAndWeekdayRow(t *testing.T) {
	m := open(t, noon, 100, 30, &fakeWriter{})
	m, _ = qtap(m, "ctrl+r")
	if got := m.qa.FreqRow().Options(); !reflect.DeepEqual(got, []string{"OFF", "DAILY", "WEEKLY", "MONTHLY"}) {
		t.Fatalf("freq options = %v", got)
	}
	if got := rowOn(m, "repeat"); !reflect.DeepEqual(got, []string{"DAILY"}) {
		t.Fatalf("default frequency = %v (the web starts on Day)", got)
	}
	m, _ = qtap(m, "tab", "tab", "tab") // when, at, repeat
	if m.qa.Field() != screens.QAFieldRepeat {
		t.Fatalf("field %v", m.qa.Field())
	}
	m, _ = qtap(m, "right")
	if got := rowOn(m, "repeat"); !reflect.DeepEqual(got, []string{"WEEKLY"}) {
		t.Fatalf("weekly: %v", got)
	}
	if on := strings.Fields(rowText(m, "on")); !reflect.DeepEqual(on, []string{"on", "MO", "TU", "WE", "TH", "FR", "SA", "SU"}) {
		t.Fatalf("weekday row = %q", on)
	}
	m, _ = qtap(m, "right")
	if hasRow(m, "on") || !reflect.DeepEqual(rowOn(m, "repeat"), []string{"MONTHLY"}) {
		t.Fatalf("monthly has no weekday row:\n%s", view(m))
	}
	m, _ = qtap(m, "right") // wraps onto OFF: that is ctrl+r again
	if m.qa.Repeating() || hasRow(m, "repeat") || m.qa.Field() != screens.QAFieldWhen {
		t.Fatalf("OFF should turn repeating off, focus=%v:\n%s", m.qa.Field(), view(m))
	}
	// and the plain panel's `when` has its NONE chip back
	if !strings.Contains(rowText(m, "when"), "NONE") {
		t.Fatalf("when row = %q", rowText(m, "when"))
	}
	// turning it on again starts from DAILY, not from the OFF chip it left on
	m, _ = qtap(m, "ctrl+r")
	if got := rowOn(m, "repeat"); !reflect.DeepEqual(got, []string{"DAILY"}) {
		t.Fatalf("after OFF and back: %v", got)
	}
}

func TestWeekdayTogglesKeepClickOrder(t *testing.T) {
	m := open(t, noon, 100, 30, &fakeWriter{})
	m, _ = qtap(m, "ctrl+r", "tab", "tab", "tab", "right", "tab", "tab") // on row
	if m.qa.Field() != screens.QAFieldOn {
		t.Fatalf("field %v", m.qa.Field())
	}
	// SA, then MO, then WE; WE toggled off again
	m, _ = qtap(m, "right", "right", "right", "right", "right", "space") // SA
	m, _ = qtap(m, "left", "left", "left", "left", "left", "space")      // MO
	m, _ = qtap(m, "right", "right", "space")                            // WE
	if got := rowOn(m, "on"); !reflect.DeepEqual(got, []string{"MO", "WE", "SA"}) {
		t.Fatalf("on chips = %v", got)
	}
	m, _ = qtap(m, "space")
	if got := rowOn(m, "on"); !reflect.DeepEqual(got, []string{"MO", "SA"}) {
		t.Fatalf("after untoggling WE: %v", got)
	}
	if r := m.qa.Repeat(); r.Freq != domain.FreqWeekly || !reflect.DeepEqual(r.ByDay, []string{"SA", "MO"}) {
		t.Fatalf("repeat = %+v (BYDAY is in toggle order, like the web)", r)
	}
	// weekdays are not sent for another frequency, but come back with weekly
	m, _ = qtap(m, "shift+tab", "shift+tab", "right")
	if r := m.qa.Repeat(); r.Freq != domain.FreqMonthly || r.ByDay != nil {
		t.Fatalf("monthly repeat = %+v", r)
	}
	m, _ = qtap(m, "left")
	if got := rowOn(m, "on"); !reflect.DeepEqual(got, []string{"MO", "SA"}) {
		t.Fatalf("weekdays should be kept: %v", got)
	}
}

func TestRotateOrderNumbersAndRenumbers(t *testing.T) {
	m := open(t, noon, 100, 30, &fakeWriter{})
	m, _ = qtap(m, "ctrl+r", "tab", "tab", "tab", "tab", "tab") // repeat, every, rotate (daily: no `on`)
	if m.qa.Field() != screens.QAFieldRotate {
		t.Fatalf("field %v", m.qa.Field())
	}
	if got := rowText(m, "rotate"); !strings.HasPrefix(got, "rotate  ALEX  KIMBERLY") {
		t.Fatalf("rotate row = %q", got)
	}
	// Kimberly first, then Alex: numbers follow the toggle order, not the row
	m, _ = qtap(m, "right", "space", "left", "space")
	if got := rowOn(m, "rotate"); !reflect.DeepEqual(got, []string{"2 ALEX", "1 KIMBERLY"}) {
		t.Fatalf("rotate chips = %v", got)
	}
	if !reflect.DeepEqual(m.qa.Rotation(), []domain.MemberID{"m2", "m1"}) {
		t.Fatalf("rotation = %v", m.qa.Rotation())
	}
	// untoggle Kimberly: Alex renumbers to 1
	m, _ = qtap(m, "right", "space")
	if got := rowOn(m, "rotate"); !reflect.DeepEqual(got, []string{"1 ALEX"}) {
		t.Fatalf("after untoggle: %v", got)
	}
	// toggle her again: she is 2 now
	m, _ = qtap(m, "space")
	if got := rowOn(m, "rotate"); !reflect.DeepEqual(got, []string{"1 ALEX", "2 KIMBERLY"}) {
		t.Fatalf("after re-toggle: %v", got)
	}
	if !reflect.DeepEqual(m.qa.Rotation(), []domain.MemberID{"m1", "m2"}) {
		t.Fatalf("rotation = %v", m.qa.Rotation())
	}
}

func TestEveryField(t *testing.T) {
	m := open(t, noon, 100, 30, &fakeWriter{})
	m, _ = qtap(m, "ctrl+r", "tab", "tab", "tab", "tab") // every
	if m.qa.Field() != screens.QAFieldEvery || m.qa.Interval() != 1 {
		t.Fatalf("field %v interval %d", m.qa.Field(), m.qa.Interval())
	}
	m = typ(m, "q,x ") // letters, punctuation and spaces are ignored
	if m.qa.Interval() != 1 || !strings.Contains(rowText(m, "repeat"), "every 1") {
		t.Fatalf("interval %d, row %q", m.qa.Interval(), rowText(m, "repeat"))
	}
	m = typ(m, "0")
	if m.qa.Interval() != 1 { // Math.max(1, parseInt || 1)
		t.Fatalf("0 reads as %d", m.qa.Interval())
	}
	m, _ = qtap(m, "backspace")
	m = typ(m, "3")
	if m.qa.Interval() != 3 || !strings.Contains(rowText(m, "repeat"), "every 3") {
		t.Fatalf("interval %d, row %q", m.qa.Interval(), rowText(m, "repeat"))
	}
	m, _ = qtap(m, "+", "+")
	if m.qa.Interval() != 5 {
		t.Fatalf("+ twice: %d", m.qa.Interval())
	}
	m, _ = qtap(m, "-", "-", "-", "-", "-", "-")
	if m.qa.Interval() != 1 {
		t.Fatalf("- never goes below 1: %d", m.qa.Interval())
	}
	// "007" is tidied to 7 when you leave
	m, _ = qtap(m, "backspace")
	m = typ(m, "007")
	m, _ = qtap(m, "tab")
	if got := rowText(m, "repeat"); !strings.Contains(got, "every 7") {
		t.Fatalf("row = %q", got)
	}
	// typing in the field never reaches the global keys
	if !m.quickAddOpen {
		t.Fatal("panel closed")
	}
}

func TestNextPreviewIsLive(t *testing.T) {
	m := open(t, noon, 100, 30, &fakeWriter{})
	m, _ = qtap(m, "ctrl+r")
	// when = TODAY (Wed 26 Nov), daily
	if got := m.qa.NextPreview(); !reflect.DeepEqual(got, []string{"WED 26 NOV alex", "THU 27 NOV alex", "FRI 28 NOV alex"}) {
		t.Fatalf("daily: %v", got)
	}
	// when: TOMORROW
	m, _ = qtap(m, "tab", "right")
	if got := m.qa.NextPreview(); got[0] != "THU 27 NOV alex" {
		t.Fatalf("tomorrow: %v", got)
	}
	// when: the date chip, then +1 day and +1 week
	m, _ = qtap(m, "right", "+", "]")
	if got := m.qa.NextPreview(); got[0] != "SAT 6 DEC alex" {
		t.Fatalf("date chip: %v", got)
	}
	// at changes nothing visible (only the date is shown) but must not break it
	m, _ = qtap(m, "tab")
	m = typ(m, "08:15")
	if got := m.qa.NextPreview(); got[0] != "SAT 6 DEC alex" || len(got) != 3 {
		t.Fatalf("at: %v", got)
	}
	// every 3 days
	m, _ = qtap(m, "tab", "tab")
	m = typ(m, "3")
	if got := m.qa.NextPreview(); !reflect.DeepEqual(got, []string{"SAT 6 DEC alex", "TUE 9 DEC alex", "FRI 12 DEC alex"}) {
		t.Fatalf("every 3: %v", got)
	}
	// weekly on MO and TH: the task itself (a Saturday) comes first, then the hook's next days
	m, _ = qtap(m, "shift+tab", "right")
	m, _ = qtap(m, "tab", "tab") // every, on
	if m.qa.Field() != screens.QAFieldOn {
		t.Fatalf("setup: %v", m.qa.Field())
	}
	m, _ = qtap(m, "space") // MO
	m, _ = qtap(m, "right", "right", "right", "space")
	if got := rowOn(m, "on"); !reflect.DeepEqual(got, []string{"MO", "TH"}) {
		t.Fatalf("on = %v", got)
	}
	if got := m.qa.NextPreview(); got[0] != "SAT 6 DEC alex" {
		t.Fatalf("weekly: %v", got)
	}
	if got := rowText(m, "next"); !strings.HasPrefix(got, "next    SAT 6 DEC alex · ") {
		t.Fatalf("next row = %q", got)
	}
	// rotation: names follow it. Kimberly first.
	m, _ = qtap(m, "tab", "right", "space", "left", "space")
	if got := m.qa.NextPreview(); !strings.HasSuffix(got[0], "kimberly") || !strings.HasSuffix(got[1], "alex") || !strings.HasSuffix(got[2], "kimberly") {
		t.Fatalf("rotation names: %v", got)
	}
	// the row on screen
	if got := rowText(m, "next"); !strings.Contains(got, "SAT 6 DEC kimberly · ") {
		t.Fatalf("next row = %q", got)
	}
}

func TestNextPreviewForInboxHasNoNames(t *testing.T) {
	m := newWModel(t, noon, 100, 30, &fakeWriter{}, nil)
	m, _ = qtap(m, "3", "a", "ctrl+r") // the inbox tab, where `when` opens on NONE
	// INBOX tab: `when` was NONE; repeating forces a date
	if got := m.qa.NextPreview(); len(got) != 3 || strings.Contains(got[0], "alex") || got[0] != "WED 26 NOV" {
		t.Fatalf("inbox preview = %v", got)
	}
}

func TestRepeatNeedsADate(t *testing.T) {
	fw := &fakeWriter{}
	m := newWModel(t, noon, 100, 30, fw, nil)
	m, _ = qtap(m, "3", "a") // the inbox tab, where `when` starts on NONE
	if got := rowOn(m, "when"); !reflect.DeepEqual(got, []string{"NONE"}) {
		t.Fatalf("inbox tab opens on NONE: %v", got)
	}
	m, _ = qtap(m, "ctrl+r")
	// the web disables the Repeats toggle until a date is picked; here a missing
	// date is forced to TODAY and NONE cannot be chosen while repeating
	if got := rowOn(m, "when"); !reflect.DeepEqual(got, []string{"TODAY"}) {
		t.Fatalf("forced date: %v", got)
	}
	if strings.Contains(rowText(m, "when"), "NONE") {
		t.Fatalf("NONE must not be offered while repeating: %q", rowText(m, "when"))
	}
	m, _ = qtap(m, "tab", "left", "left", "left")
	if got := rowOn(m, "when"); got[0] == "NONE" {
		t.Fatalf("arrowing must skip NONE: %v", got)
	}
	// turning repeat off again puts back what the user had (NONE) if they never chose a day
	m, _ = qtap(m, "ctrl+r") // `when` was moved by the user above, so it stays
	if m.qa.When() == domain.WhenNone {
		t.Fatal("a chosen day must survive ctrl+r")
	}
	// but untouched, it goes back
	m, _ = qtap(m, "esc", "a", "ctrl+r", "ctrl+r")
	if m.qa.When() != domain.WhenNone {
		t.Fatalf("an untouched forced date should revert to NONE, got %v", m.qa.When())
	}
	if fw.n() != 0 {
		t.Fatal("nothing should have been saved")
	}
}

func TestRepeatBlockedForSeveralAssignees(t *testing.T) {
	m := open(t, noon, 100, 30, &fakeWriter{})
	m, _ = qtap(m, "tab", "right", "space") // for: Alex and Kimberly
	m, _ = qtap(m, "ctrl+r")
	if m.qa.Repeating() || !strings.Contains(view(m), "single assignee only") {
		t.Fatalf("repeating=%v:\n%s", m.qa.Repeating(), view(m))
	}
	m, _ = qtap(m, "space") // untick Kimberly? the cursor is on her
	m, _ = qtap(m, "ctrl+r")
	if !m.qa.Repeating() {
		t.Fatalf("one assignee is fine:\n%s", view(m))
	}
}

func TestSaveRepeatingSendsTheWebPayload(t *testing.T) {
	fw := &fakeWriter{}
	m := wireframeRepeat(t, fw, 80, 24)
	if got := m.qa.NextPreview(); !reflect.DeepEqual(got, []string{"SUN 30 NOV alex", "SUN 7 DEC kimberly", "SUN 14 DEC alex"}) {
		t.Fatalf("preview = %v\n%s", got, view(m))
	}
	m, cmd := qtap(m, "enter")
	if cmd == nil || m.quickAddOpen {
		t.Fatalf("enter should save and close (open=%v)", m.quickAddOpen)
	}
	m = settle(m, cmd)
	cs := createsOf(fw)
	if len(cs) != 1 {
		t.Fatalf("%d creates", len(cs))
	}
	p := cs[0]
	sid, _ := p["series_id"].(string)
	if !uuidRE.MatchString(sid) {
		t.Fatalf("series_id = %v", p["series_id"])
	}
	wantP := map[string]any{
		"title": "Bins out", "status": "open", "type": domain.TypeChore, "source": domain.SourceManual,
		"assignee": []string{"m1"}, "due": "2025-11-30T19:00:00.000Z", "all_day": false,
		"recurrence": "FREQ=WEEKLY;BYDAY=SU;TZOFFSET=60", "series_id": sid, "rotation": []string{"m1", "m2"},
	}
	if !reflect.DeepEqual(p, wantP) {
		t.Fatalf("payload\n got %#v\nwant %#v", p, wantP)
	}
}

func TestSaveRepeatingVariants(t *testing.T) {
	for _, c := range []struct {
		name string
		keys []string
		want map[string]any // the keys that matter
	}{
		{"daily all-day, plain assignee kept", []string{"enter"}, map[string]any{
			"recurrence": "FREQ=DAILY;TZOFFSET=60", "assignee": []string{"m1"}, "rotation": nil, "all_day": true,
			"due": "2025-11-25T23:00:00.000Z", "type": domain.TypeChore}},
		{"every 2 months", []string{"tab", "tab", "tab", "tab", "2", "enter"}, map[string]any{
			"recurrence": "FREQ=DAILY;INTERVAL=2;TZOFFSET=60"}},
		{"monthly keeps the day of the month", []string{"tab", "tab", "tab", "right", "right", "enter"}, map[string]any{
			"recurrence": "FREQ=MONTHLY;BYMONTHDAY=26;TZOFFSET=60"}},
		{"rotation first member overrides the for pick", []string{"tab", "tab", "tab", "tab", "tab", "right", "space", "enter"}, map[string]any{
			"assignee": []string{"m2"}, "rotation": []string{"m2"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			fw := &fakeWriter{}
			m := open(t, noon, 100, 30, fw)
			m = typ(m, "Chore")
			m, _ = qtap(m, "ctrl+r")
			var cmd tea.Cmd
			for _, k := range c.keys {
				m, cmd = qtap(m, k)
			}
			settle(m, cmd)
			cs := createsOf(fw)
			if len(cs) != 1 {
				t.Fatalf("%d creates:\n%s", len(cs), view(m))
			}
			for k, v := range c.want {
				if !reflect.DeepEqual(cs[0][k], v) {
					t.Errorf("%s = %#v, want %#v", k, cs[0][k], v)
				}
			}
			if sid, _ := cs[0]["series_id"].(string); !uuidRE.MatchString(sid) {
				t.Errorf("series_id = %v", cs[0]["series_id"])
			}
		})
	}
}

func TestPlainSaveAfterRepeatToggledOffIsUnchanged(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	m = typ(m, "Buy milk")
	m, _ = qtap(m, "ctrl+r", "tab", "tab", "tab", "right", "ctrl+r") // repeating, weekly, and off again
	m, cmd := qtap(m, "enter")
	settle(m, cmd)
	cs := createsOf(fw)
	if len(cs) != 1 || !reflect.DeepEqual(cs[0], want("Buy milk", []string{"m1"}, "2025-11-25T23:00:00.000Z", yes())) {
		t.Fatalf("payload = %#v", cs)
	}
}

func TestOptimisticInsertCarriesRecurrence(t *testing.T) {
	fw := &fakeWriter{}
	m := wireframeRepeat(t, fw, 80, 24)
	m, cmd := qtap(m, "enter")
	if cmd == nil {
		t.Fatal("no create")
	}
	var tmp domain.Task
	for _, tk := range m.tasks {
		if tk.Title == "Bins out" {
			tmp = tk
		}
	}
	if !strings.HasPrefix(tmp.ID, "tmp-") || tmp.Type != domain.TypeChore ||
		tmp.Recurrence != "FREQ=WEEKLY;BYDAY=SU;TZOFFSET=60" || !uuidRE.MatchString(tmp.SeriesID) ||
		!reflect.DeepEqual(tmp.Rotation, []domain.MemberID{"m1", "m2"}) || !reflect.DeepEqual(tmp.Assignee, []domain.MemberID{"m1"}) ||
		tmp.Due != "2025-11-30T19:00:00.000Z" || tmp.AllDay {
		t.Fatalf("temporary task = %+v", tmp)
	}
	m = settle(m, cmd)
	var saved domain.Task
	for _, tk := range m.tasks {
		if tk.Title == "Bins out" {
			saved = tk
		}
	}
	if saved.ID != "srv1" || saved.Recurrence != tmp.Recurrence || saved.SeriesID != tmp.SeriesID || !reflect.DeepEqual(saved.Rotation, tmp.Rotation) {
		t.Fatalf("saved = %+v", saved)
	}
}

func TestGlobalKeysDoNotLeakWhileRepeating(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	viewing := m.viewing
	m, _ = qtap(m, "ctrl+r")
	// every field, every global key: none quits, switches tab or saves
	for f := 0; f < 8; f++ {
		for _, r := range "q1w3tcAa?jk" {
			var cmd tea.Cmd
			m, cmd = qtap(m, string(r))
			if cmd != nil {
				if _, quit := cmd().(tea.QuitMsg); quit {
					t.Fatalf("%q quit the program in field %v", r, m.qa.Field())
				}
			}
		}
		m, _ = qtap(m, "tab")
	}
	if !m.quickAddOpen || m.viewing != viewing || m.screen != ScreenToday || fw.n() != 0 || !m.qa.Repeating() {
		t.Fatalf("a global key leaked: open=%v viewing=%q screen=%v writes=%d", m.quickAddOpen, m.viewing, m.screen, fw.n())
	}
	if _, cmd := qtap(m, "ctrl+c"); cmd == nil {
		t.Fatal("ctrl+c must still quit")
	}
	// ctrl+r outside the panel does nothing
	m, _ = qtap(m, "esc")
	m, cmd := qtap(m, "ctrl+r")
	if cmd != nil || m.quickAddOpen {
		t.Fatal("ctrl+r on the list must be inert")
	}
}

func TestEscCancelsARepeatingPanelWithoutWriting(t *testing.T) {
	fw := &fakeWriter{}
	m := wireframeRepeat(t, fw, 80, 24)
	m, _ = qtap(m, "esc")
	if m.quickAddOpen || fw.n() != 0 {
		t.Fatalf("open=%v writes=%d", m.quickAddOpen, fw.n())
	}
	// reopening gives the plain panel again
	m, _ = qtap(m, "a")
	if m.qa.Repeating() {
		t.Fatal("a new panel starts plain")
	}
}

func TestEmptyTitleStillBlocksARepeatingSave(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 80, 24, fw)
	m, _ = qtap(m, "ctrl+r", "enter")
	if !m.quickAddOpen || m.qa.Message() != "title required" || fw.n() != 0 {
		t.Fatalf("open=%v msg=%q", m.quickAddOpen, m.qa.Message())
	}
}

// ---- Edit: a task made with recurrence round-trips ------------------------------

func TestEditOfARepeatingTaskCreatedHereSendsNothingOnNoOpSave(t *testing.T) {
	now := noon
	payload, err := domain.QuickAddPayload(domain.QuickAddInput{
		Title: "Bins out", Assignee: []domain.MemberID{"m1"}, When: domain.WhenDate, Date: "2025-11-26",
		Repeat: &domain.Repeat{Freq: domain.FreqWeekly, ByDay: []string{"SU"}}, Rotation: []domain.MemberID{"m1", "m2"},
		SeriesID: "11111111-2222-4333-8444-555555555555",
	}, "Europe/Amsterdam", now)
	if err != nil {
		t.Fatal(err)
	}
	tk := domain.NewTaskFromPayload("bins", "h1", "m1", payload)
	tk.Due = strings.Replace(tk.Due, "T", " ", 1) // PocketBase's own format
	tk.Created, tk.Updated = "2025-11-26 10:00:00.000Z", "2025-11-26 10:00:00.000Z"
	fw := &fakeWriter{}
	m := editing(t, fw, setTask(tk), "bins", "")
	// ctrl+r on the Edit screen is not a thing: it must not turn anything on or change the title
	m, _ = do(m, "ctrl+r")
	if strings.Contains(view(m), "REPEATING") || !strings.Contains(view(m), "Bins out") {
		t.Fatalf("ctrl+r in Edit:\n%s", view(m))
	}
	m, cmd := do(m, "enter")
	m = settle(m, cmd)
	if fw.n() != 0 {
		t.Fatalf("a no-op save wrote %v", fw.calls)
	}
	if m.screen != ScreenTask {
		t.Fatalf("screen %v", m.screen)
	}
	got, _ := taskIn(m, "bins")
	if got.Recurrence != tk.Recurrence || !reflect.DeepEqual(got.Rotation, tk.Rotation) || got.SeriesID != tk.SeriesID {
		t.Fatalf("recurrence fields changed: %+v", got)
	}
}

// ---- layout -----------------------------------------------------------------

func TestRepeatPanelGoldens(t *testing.T) {
	m := open(t, noon, 80, 24, &fakeWriter{})
	m, _ = qtap(m, "ctrl+r")
	golden(t, "quickadd_repeat_80x24.golden", view(m))
	m = wireframeRepeat(t, &fakeWriter{}, 80, 24)
	golden(t, "quickadd_repeat_80x24_filled.golden", view(m))
	golden(t, "quickadd_repeat_80x24_filled_marked.golden", markOn(m.View()))
}

func TestRepeatPanelWrapsOnNarrowTerminals(t *testing.T) {
	m := wireframeRepeat(t, &fakeWriter{}, 40, 30)
	v := view(m)
	for _, l := range strings.Split(v, "\n") {
		if lipgloss.Width(l) > 40 {
			t.Fatalf("line wider than 40: %q", l)
		}
	}
	// the repeat row has wrapped: MONTHLY and `every` are not on the same line as OFF
	if !strings.Contains(v, "every") || !strings.Contains(v, "SUN 7 DEC") {
		t.Fatalf("40-col panel lost content:\n%s", v)
	}
	// the weekday row itself still has Monday and Sunday (wrapped over lines)
	var onRow []string
	in := false
	for _, l := range panelLines(m) {
		f := strings.Fields(l)
		switch {
		case len(f) > 0 && f[0] == "on":
			in = true
			onRow = append(onRow, f[1:]...)
		case in && len(f) > 0 && f[0] != "rotate" && len(l) > 2 && strings.HasPrefix(l, "         "):
			onRow = append(onRow, f...)
		default:
			in = false
		}
	}
	if !reflect.DeepEqual(onRow, []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}) {
		t.Fatalf("on row = %v:\n%s", onRow, v)
	}
	if len(panelLines(m)) <= 6 {
		t.Fatalf("expected wrapped rows at 40 columns:\n%s", v)
	}
}

func TestRepeatPanelSurvivesShortTerminals(t *testing.T) {
	// the boxed panel needs 8 rows plus the footer at 80 columns; below that it
	// loses its box, then rows, but never the input line
	for _, h := range []int{24, 16, 14, 12, 10, 8, 7, 6} {
		m := wireframeRepeat(t, &fakeWriter{}, 80, h)
		m, _ = qtap(m, "shift+tab") // focus a row that is not the title
		v := view(m)
		lines := strings.Split(v, "\n")
		if len(lines) != h {
			t.Fatalf("80x%d: %d lines", h, len(lines))
		}
		if strings.Contains(v, "too small") || !strings.Contains(v, " > Bins out") {
			t.Fatalf("80x%d: input line missing:\n%s", h, v)
		}
		if h >= 14 && !strings.Contains(v, "next") {
			t.Errorf("80x%d: lost the next row:\n%s", h, v)
		}
		if h <= 8 && h >= 7 && !strings.Contains(v, "rotate") { // the focused row stays visible when it can
			t.Errorf("80x%d: focused row clipped away:\n%s", h, v)
		}
	}
}

func checkSizes(t *testing.T, ws, hs []int, keys [][]string, everyTab bool) {
	t.Helper()
	for _, w := range ws {
		for _, h := range hs {
			for _, tab := range []string{"", "3"} {
				if tab == "3" && !everyTab && (w+h)%3 != 0 { // the inbox tab only differs in its defaults: sample it
					continue
				}
				base := newWModel(t, noon, w, h, &fakeWriter{}, nil)
				if tab != "" {
					base, _ = qtap(base, tab)
				}
				for _, ks := range keys {
					mm, _ := qtap(base, "a", "ctrl+r")
					for _, k := range ks {
						mm, _ = qtap(mm, k)
						v := view(mm)
						lines := strings.Split(v, "\n")
						if len(lines) != h {
							t.Fatalf("%dx%d tab=%q keys=%v after %q: %d lines\n%s", w, h, tab, ks, k, len(lines), v)
						}
						seen := false
						for _, l := range lines {
							if lipgloss.Width(l) > w {
								t.Fatalf("%dx%d tab=%q keys=%v after %q: %d wide: %q", w, h, tab, ks, k, lipgloss.Width(l), l)
							}
							if strings.HasPrefix(l, "│ > ") || strings.HasPrefix(l, " > ") {
								seen = true
							}
						}
						if !seen || strings.Contains(v, "too small") {
							t.Fatalf("%dx%d tab=%q keys=%v after %q: input line not visible:\n%s", w, h, tab, ks, k, v)
						}
					}
				}
			}
		}
	}
}

// Every key sequence walks the focus over the repeat rows, weekly (with the
// weekday row) and not, and wraps the rows differently at each width.
var repeatWalks = [][]string{
	{"tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab"},
	{"tab", "tab", "tab", "right", "tab", "tab", "tab", "tab", "tab", "shift+tab"},
	{"tab", "right", "right", "tab", "5", "tab", "tab", "tab", "right", "space"},
}

func TestRepeatPanelLayoutSample(t *testing.T) {
	checkSizes(t, []int{20, 37, 60, 100, 140}, []int{6, 8, 12, 18, 30}, repeatWalks, true)
}

func TestRepeatPanelLayoutAtManySizes(t *testing.T) {
	if testing.Short() {
		t.Skip("exhaustive layout sweep: runs without -short")
	}
	var ws, hs []int
	for w := 20; w <= 140; w++ {
		ws = append(ws, w)
	}
	for h := 6; h <= 30; h++ {
		hs = append(hs, h)
	}
	checkSizes(t, ws, hs, repeatWalks[1:2], false) // one walk: weekly, every row, on, rotate
}

// Weekly `every` stops at 52: the hook cannot find a BYDAY match 58+ weeks out
// (400-day scan), so the TUI does not offer it. Other frequencies keep 999.
func TestEveryIsCappedAt52ForWeekly(t *testing.T) {
	m := open(t, noon, 100, 30, &fakeWriter{})
	m, _ = qtap(m, "ctrl+r", "tab", "tab", "tab", "right") // weekly
	m, _ = qtap(m, "tab")                                  // every
	m = typ(m, "99")
	if m.qa.Interval() != 52 || !strings.Contains(rowText(m, "repeat"), "every 52") {
		t.Fatalf("interval %d, row %q", m.qa.Interval(), rowText(m, "repeat"))
	}
	m, _ = qtap(m, "+", "+")
	if m.qa.Interval() != 52 {
		t.Fatalf("+ past the cap: %d", m.qa.Interval())
	}
	// switching to monthly lifts the cap; going back to weekly caps what was typed
	m, _ = qtap(m, "shift+tab", "right")
	m, _ = qtap(m, "tab")
	m, _ = qtap(m, "backspace", "backspace")
	m = typ(m, "99")
	if m.qa.Interval() != 99 {
		t.Fatalf("monthly keeps 99: %d", m.qa.Interval())
	}
	m, _ = qtap(m, "shift+tab", "left")
	if r := m.qa.Repeat(); r.Freq != domain.FreqWeekly || r.Interval != 52 {
		t.Fatalf("repeat = %+v", r)
	}
}
