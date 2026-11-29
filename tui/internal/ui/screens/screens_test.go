package screens

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/style"
)

var members = []domain.Member{{ID: "m1", Name: "Alex"}, {ID: "m2", Name: "Kimberly"}}

var now = time.Date(2025, 11, 26, 10, 0, 0, 0, time.UTC)

func newEdit(tk domain.Task) EditScreen {
	return NewEditScreen(EditProps{Theme: style.Dark(), Members: members, Task: tk, Timezone: "Europe/Amsterdam", Now: now, Crumb: "X /"}).
		SetLayout(80, 24, "", "", "")
}

func press(e EditScreen, ks ...tea.KeyMsg) EditScreen {
	km := keymap.Default(3).For(keymap.CtxEdit)
	for _, k := range ks {
		e, _ = e.Update(k, km)
	}
	return e
}

var (
	tab   = tea.KeyMsg{Type: tea.KeyTab}
	right = tea.KeyMsg{Type: tea.KeyRight}
	space = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
)

func TestEditPatchOnlyHasChangedFields(t *testing.T) {
	tk := domain.Task{ID: "t", Title: "Water", Assignee: []string{"m1"}, Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen}
	e := newEdit(tk)
	if p := e.Patch(); len(p) != 0 {
		t.Fatalf("%v", p)
	}
	e = press(e, tab, right, space) // add Kimberly
	p := e.Patch()
	if len(p) != 1 || len(p["assignee"].([]string)) != 2 {
		t.Errorf("%v", p)
	}
}

func TestEditKeepsUnknownAssigneesInPlace(t *testing.T) {
	tk := domain.Task{ID: "t", Title: "G", Assignee: []string{"ghost", "m1"}, Status: domain.StatusOpen}
	e := press(newEdit(tk), tab, right, space)
	got := e.Patch()["assignee"].([]string)
	if strings.Join(got, ",") != "ghost,m1,m2" {
		t.Errorf("%v", got)
	}
}

func TestCanToggleAndClaimable(t *testing.T) {
	shared := domain.Task{Assignee: []string{"m1", "m2"}, Status: domain.StatusOpen}
	if !CanToggle(shared, "m1") || CanToggle(shared, "m3") || !CanToggle(domain.Task{Assignee: []string{"m1"}}, "m3") {
		t.Error("CanToggle")
	}
	if !Claimable(domain.Task{Status: domain.StatusOpen}) || Claimable(domain.Task{Status: domain.StatusDone}) || Claimable(domain.Task{Assignee: []string{"m1"}, Status: domain.StatusOpen}) {
		t.Error("Claimable")
	}
}

func TestRenderMarkdownIsPlainAndSafe(t *testing.T) {
	lines := RenderMarkdown(style.Dark(), "**bold** and `code`\x1b]52;c;x\x07\n\n- one\n- two", 30)
	text := ansi.Strip(strings.Join(lines, "\n"))
	for _, want := range []string{"bold and  code", "• one", "• two"} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(strings.Join(lines, ""), "\x1b]") || strings.Contains(strings.Join(lines, ""), "\x07") {
		t.Error("escape sequence survived")
	}
	for _, l := range lines {
		if ansi.StringWidth(l) > 30 {
			t.Errorf("too wide: %q", l)
		}
	}
}

func TestEditLoadsBareCRNotesAsLines(t *testing.T) {
	tk := domain.Task{ID: "t", Title: "G", Notes: "one\rtwo\r\nthree", Status: domain.StatusOpen}
	e := newEdit(tk)
	if e.Notes() != "one\ntwo\nthree" {
		t.Errorf("loaded %q", e.Notes())
	}
	if p := e.Patch(); len(p) != 0 {
		t.Errorf("untouched notes patched: %v", p)
	}
	if got := e.SetNotes("a\rb").Notes(); got != "a\nb" {
		t.Errorf("SetNotes %q", got)
	}
}
