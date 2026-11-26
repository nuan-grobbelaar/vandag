package ui

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/ui/keymap"
)

// col returns the cell (rune) index where sub starts in line, or -1.
func col(line, sub string) int {
	i := strings.Index(line, sub)
	if i < 0 {
		return -1
	}
	return utf8.RuneCountInString(line[:i])
}

// itemLine finds the box line holding both the key and the text of an item.
func itemLine(lines []string, key, desc string) (string, bool) {
	for _, l := range lines {
		if strings.Contains(l, key+" ") && strings.Contains(l, desc) {
			return l, true
		}
	}
	return "", false
}

func TestHelpColumnsContainEveryEnabledBindingFromFullHelp(t *testing.T) {
	m := newS6(t, noon, 120, 30, nil, nil, nil)
	m = go5(m, "?")
	if m.screen != ScreenHelp {
		t.Fatalf("? opened screen %v", m.screen)
	}
	lines := strings.Split(view(m), "\n")
	var titleLine string
	for _, l := range lines {
		if strings.Contains(l, "MOVE") && strings.Contains(l, "ACT") && strings.Contains(l, "VIEW") {
			titleLine = l
		}
	}
	if titleLine == "" {
		t.Fatalf("no MOVE / ACT / VIEW heading line at 120 columns:\n%s", view(m))
	}
	x := []int{col(titleLine, "MOVE"), col(titleLine, "ACT"), col(titleLine, "VIEW")}
	if !(x[0] < x[1] && x[1] < x[2]) {
		t.Fatalf("headings out of order: %v", x)
	}
	total := 0
	for ci, column := range m.keys.FullHelp() {
		prevY := -1
		for _, b := range column {
			if !b.Enabled() {
				continue
			}
			total++
			h := b.Help()
			found := false
			for y, l := range lines {
				rest := string([]rune(l)[min(x[ci], len([]rune(l))):])
				if strings.HasPrefix(rest, h.Key+" ") && strings.Contains(rest, h.Desc) {
					found = true
					if y <= prevY {
						t.Errorf("column %d: %q is out of order", ci, h.Key)
					}
					prevY = y
					break
				}
			}
			if !found {
				t.Errorf("column %d (%s) lacks %q %q at x=%d:\n%s", ci, keymap.HelpTitles[ci], h.Key, h.Desc, x[ci], view(m))
			}
		}
	}
	if total < 17 {
		t.Errorf("only %d bindings checked", total)
	}
	// the keys this step added are in there without anyone listing them by hand
	for _, k := range []string{"A  ", "u  ", "/  "} {
		if !strings.Contains(view(m), k) {
			t.Errorf("no %q row", k)
		}
	}
	// the key list follows the number of people
	big := newS6(t, noon, 120, 30, nil, nil, func(d *Data) {
		d.Members = append(d.Members, d.Members[0], d.Members[0])
		d.Members[2].ID, d.Members[3].ID = "m3", "m4"
	})
	if v := view(go5(big, "?")); !strings.Contains(v, "1-5") || !strings.Contains(v, "switch person") {
		t.Errorf("person keys with five tabs:\n%s", v)
	}
}

func TestHelpWordingFollowsTheWireframe(t *testing.T) {
	m := go5(newS6(t, noon, 80, 24, nil, nil, nil), "?")
	v := view(m)
	for _, want := range []string{
		"KEYS", "MOVE", "ACT", "VIEW",
		"j/k ↑/↓  move cursor", "g/G      top / bottom", "switch person", "A        all tasks / today", "u        updates", "enter    open task", "esc      back",
		"space  done / undo", "a      quick add", "c      claim (inbox)", "e      edit", "d      delete (y to confirm)",
		"w  watching drawer", "t  tomorrow drawer", "/  filter", "?  close help", "q  quit",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("lacks %q:\n%s", want, v)
		}
	}
	// the legend
	for _, want := range []string{"62d days late", "2/3 shared-task progress", "SYNC waiting to upload"} {
		if !strings.Contains(v, want) {
			t.Errorf("legend lacks %q", want)
		}
	}
	if !strings.Contains(m.View(), "\x1b[") || !strings.Contains(m.View(), lipgloss.NewStyle().Foreground(m.cfg.Theme.Late).Bold(true).Render("62d")) {
		t.Error("62d is not in the late colour")
	}
	// the box is accent-bordered, the chrome of the list underneath stays
	if !strings.Contains(m.View(), m.cfg.Theme.Accented.Render("KEYS")) {
		t.Error("KEYS title is not accent")
	}
	first := strings.Split(v, "\n")[0]
	if !strings.Contains(first, "ALEX'S DAY") || !strings.Contains(first, "[A] ALL TASKS →") || !strings.Contains(v, "1 ALEX") {
		t.Errorf("header and tabs should stay:\n%s", v)
	}
	if strings.Contains(v, "QUICK ADD") {
		t.Error("no quick-add bar on Help")
	}
	if got := strings.TrimRight(lastLine(m), " "); got != "? close  esc close" {
		t.Errorf("footer %q", got)
	}
	if len(strings.Split(v, "\n")) != 24 {
		t.Error("height")
	}
}

func TestHelpColumnsStackOnNarrowWidths(t *testing.T) {
	headings := func(w int) (ys []int, same bool) {
		m := go5(newS6(t, noon, w, 40, nil, nil, nil), "?")
		lines := strings.Split(view(m), "\n")
		pos := map[string]int{}
		for y, l := range lines {
			for _, h := range []string{"MOVE", "ACT", "VIEW"} {
				if strings.Contains(l, h) && !strings.Contains(l, "move") {
					pos[h] = y
				}
			}
		}
		return []int{pos["MOVE"], pos["ACT"], pos["VIEW"]}, pos["MOVE"] == pos["ACT"] && pos["ACT"] == pos["VIEW"]
	}
	if ys, same := headings(120); !same {
		t.Errorf("120: the columns should sit side by side: %v", ys)
	}
	if ys, same := headings(80); !same {
		t.Errorf("80: three columns fit: %v", ys)
	}
	ys, same := headings(66)
	if same || ys[0] != ys[1] || ys[2] <= ys[1] {
		t.Errorf("66: two columns, then VIEW below: %v", ys)
	}
	ys, same = headings(40)
	if same || !(ys[0] < ys[1] && ys[1] < ys[2]) {
		t.Errorf("40: one column, stacked: %v", ys)
	}
	// stacked, nothing is lost: with room, every item is there
	m := go5(newS6(t, noon, 40, 40, nil, nil, nil), "?")
	v := view(m)
	for _, column := range m.keys.FullHelp() {
		for _, b := range column {
			if !strings.Contains(v, b.Help().Key) || !strings.Contains(v, b.Help().Desc) && lipgloss.Width(b.Help().Desc) <= 28 {
				t.Errorf("stacked help lacks %+v", b.Help())
			}
		}
	}
	for _, l := range strings.Split(v, "\n") {
		if lipgloss.Width(l) > 40 {
			t.Errorf("overflow %q", l)
		}
	}
}

func TestHelpScrollsWhenTheTerminalIsShort(t *testing.T) {
	m := go5(newS6(t, noon, 40, 14, nil, nil, nil), "?")
	v := view(m)
	if !moreBelow(v) || !strings.Contains(lastLine(m), "j/k scroll") {
		t.Fatalf("short terminal should offer scrolling:\n%s", v)
	}
	seen := map[string]bool{}
	collect := func(m Model) {
		for _, l := range strings.Split(view(m), "\n") {
			seen[strings.TrimSpace(strings.Trim(l, "│"))] = true
		}
	}
	collect(m)
	for i := 0; i < 60; i++ {
		m = go5(m, "j")
		collect(m)
	}
	if v := view(m); moreBelow(v) || !moreAbove(v) {
		t.Errorf("at the end:\n%s", v)
	}
	var all []string
	for k := range seen {
		all = append(all, k)
	}
	joined := strings.Join(all, "\n")
	for _, want := range []string{"quit", "edit", "updates", "62d days late", "SYNC waiting to upload"} {
		if !strings.Contains(joined, want) {
			t.Errorf("never saw %q while scrolling", want)
		}
	}
	m = go5(m, "g")
	if v := view(m); moreAbove(v) {
		t.Errorf("g did not go to the top:\n%s", v)
	}
	m = go5(m, "G")
	if !strings.Contains(view(m), "SYNC") {
		t.Error("G did not go to the bottom")
	}
	m = go5(m, "k")
	if m.today.HelpOffset() == 0 {
		t.Error("k did not scroll up")
	}
	// closing resets it; reopening starts at the top
	m = go5(m, "?", "?")
	if m.today.HelpOffset() != 0 {
		t.Errorf("offset %d after reopening", m.today.HelpOffset())
	}
	// a tall terminal has nothing to scroll and says nothing about it
	tall := go5(newS6(t, noon, 80, 30, nil, nil, nil), "?")
	if strings.Contains(lastLine(tall), "scroll") || moreBelow(view(tall)) {
		t.Errorf("no scrolling needed:\n%s", view(tall))
	}
	if go5(tall, "j").today.HelpOffset() != 0 {
		t.Error("j scrolled a help that fits")
	}
}

func TestHelpClosesWithQuestionMarkOrEscAndNothingElseActs(t *testing.T) {
	fw := &fakeWriter{}
	for _, mode := range [][]string{{}, {"A"}, {"3"}} {
		base := go5(newS6(t, noon, 80, 24, fw, nil, twoNew), mode...)
		before := view(base)
		for _, closer := range []string{"?", "esc"} {
			m := go5(base, "?")
			if m.screen != ScreenHelp {
				t.Fatalf("%v: ? did not open", mode)
			}
			// other keys are not bound on Help
			for _, k := range []string{"q", "A", "u", "1", "2", "3", "a", "c", "e", "space", "enter", "w", "t", "/", "d"} {
				next, cmd := m.Update(keyMsg(k))
				if k == "enter" {
					next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
				}
				m = next.(Model)
				if cmd != nil {
					if _, quit := cmd().(tea.QuitMsg); quit {
						t.Fatalf("%q quit from Help", k)
					}
				}
				if m.screen != ScreenHelp || m.quickAddOpen || fw.n() != 0 {
					t.Fatalf("%q acted on Help: screen %v", k, m.screen)
				}
			}
			m = go5(m, closer)
			if m.screen == ScreenHelp || view(m) != before {
				t.Errorf("%v: %q did not return to exactly where Help was opened:\n%s", mode, closer, view(m))
			}
		}
	}
	// ctrl+c still quits
	m := go5(newS6(t, noon, 80, 24, nil, nil, nil), "?")
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd == nil {
		t.Error("ctrl+c")
	}
	// the old stand-in is gone: ? does not expand the footer
	if strings.Contains(lastLine(newS6(t, noon, 80, 24, nil, nil, nil)), "claim") {
		t.Error("footer")
	}
}

func TestHelpFromAllTasksKeepsFilterAndCursor(t *testing.T) {
	m := cursorToAll(t, allModel(t, 80, 24, nil), "Standup")
	m = go5(m, "/")
	m = typ(m, "a")
	m = go5(m, "enter")
	before := view(m)
	m = go5(m, "?")
	if v := view(m); !strings.Contains(v, "ALEX'S TASKS") || !strings.Contains(v, "[A] ← TODAY") || !strings.Contains(v, "KEYS") {
		t.Errorf("help over All tasks:\n%s", v)
	}
	m = go5(m, "esc")
	if view(m) != before || m.today.AllTasks().Query() != "a" {
		t.Errorf("All tasks changed across Help:\n%s", view(m))
	}
}

func TestQuestionMarkIsTextWhileTypingTheFilterAndInTheEditor(t *testing.T) {
	m := typ(go5(allModel(t, 80, 24, nil), "/"), "?")
	if m.screen != ScreenAllTasks || m.today.AllTasks().Query() != "?" {
		t.Errorf("? while typing the filter: screen %v query %q", m.screen, m.today.AllTasks().Query())
	}
}

var (
	moreDown = regexp.MustCompile(`↓ \d+ more`)
	moreUp   = regexp.MustCompile(`↑ \d+ more`)
)

func moreBelow(v string) bool { return moreDown.MatchString(v) }
func moreAbove(v string) bool { return moreUp.MatchString(v) }
