package widgets

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// onChips extracts the labels drawn with the ChipOn style (accent background)
// from a rendered row.
func onChips(rendered string) []string {
	re := regexp.MustCompile(`48;2;243;220;127[^m]*m([^\x1b]*)`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(rendered, -1) {
		if l := strings.TrimSpace(m[1]); l != "" { // the padding cells are drawn as separate runs
			out = append(out, l)
		}
	}
	return out
}

func TestChipsSingleMovesAndWraps(t *testing.T) {
	c := NewChips(ChipSingle, "NONE", "TODAY", "TOMORROW")
	if !reflect.DeepEqual(c.Selected(), []int{0}) {
		t.Fatalf("first option starts on: %v", c.Selected())
	}
	c = c.Move(1)
	if c.Cursor() != 1 || !reflect.DeepEqual(c.Selected(), []int{1}) {
		t.Fatalf("→ chooses the next chip: cur=%d sel=%v", c.Cursor(), c.Selected())
	}
	c = c.Move(1).Move(1) // TOMORROW, then wraps to NONE
	if c.Cursor() != 0 || !reflect.DeepEqual(c.Selected(), []int{0}) {
		t.Fatalf("→ past the end wraps to the first: %d", c.Cursor())
	}
	c = c.Move(-1) // wraps back to the last
	if c.Cursor() != 2 || !reflect.DeepEqual(c.Selected(), []int{2}) {
		t.Fatalf("← before the start wraps to the last: %d", c.Cursor())
	}
	if c = c.Toggle(); !reflect.DeepEqual(c.Selected(), []int{2}) {
		t.Fatalf("toggle in single mode keeps the choice: %v", c.Selected())
	}
	if c = c.Move(7); c.Cursor() != 0 { // 2+7 = 9 mod 3
		t.Fatalf("big steps wrap: %d", c.Cursor())
	}
}

func TestChipsMultiToggle(t *testing.T) {
	c := NewChips(ChipMulti, "ALEX", "KIMBERLY", "OMA")
	if len(c.Selected()) != 0 {
		t.Fatalf("multi starts empty without an exclusive option: %v", c.Selected())
	}
	c = c.Toggle().Move(1).Move(1).Toggle() // ALEX and OMA
	if !reflect.DeepEqual(c.Selected(), []int{0, 2}) {
		t.Fatalf("selected = %v", c.Selected())
	}
	c = c.Move(-2).Toggle() // back to ALEX, toggle off
	if !reflect.DeepEqual(c.Selected(), []int{2}) {
		t.Fatalf("selected = %v", c.Selected())
	}
	// moving the cursor in multi mode never changes the selection
	if c = c.Move(1); !reflect.DeepEqual(c.Selected(), []int{2}) || c.Cursor() != 1 {
		t.Fatalf("move changed selection: %v", c.Selected())
	}
	if c = c.Move(1).Move(1); c.Cursor() != 0 {
		t.Fatalf("wrap: %d", c.Cursor())
	}
}

func TestChipsExclusiveOption(t *testing.T) {
	c := NewChips(ChipMulti, "ALEX", "KIMBERLY", "INBOX").WithExclusive(2)
	if !reflect.DeepEqual(c.Selected(), []int{2}) {
		t.Fatalf("nothing else on = the exclusive chip is on: %v", c.Selected())
	}
	c = c.SetCursor(0).Toggle() // a member turns INBOX off
	if !reflect.DeepEqual(c.Selected(), []int{0}) {
		t.Fatalf("member on, INBOX off: %v", c.Selected())
	}
	c = c.SetCursor(1).Toggle()
	if !reflect.DeepEqual(c.Selected(), []int{0, 1}) {
		t.Fatalf("two members: %v", c.Selected())
	}
	c = c.SetCursor(2).Toggle() // INBOX clears the members
	if !reflect.DeepEqual(c.Selected(), []int{2}) {
		t.Fatalf("INBOX clears members: %v", c.Selected())
	}
	if c = c.Toggle(); !reflect.DeepEqual(c.Selected(), []int{2}) {
		t.Fatalf("INBOX cannot be turned off by itself: %v", c.Selected())
	}
	c = c.SetCursor(0).Toggle().Toggle() // on, then off again: back to INBOX
	if !reflect.DeepEqual(c.Selected(), []int{2}) {
		t.Fatalf("last member off = INBOX again: %v", c.Selected())
	}
	if c = c.SetOn(0, 1); !reflect.DeepEqual(c.Selected(), []int{0, 1}) {
		t.Fatalf("SetOn: %v", c.Selected())
	}
	if c = c.SetOn(); !reflect.DeepEqual(c.Selected(), []int{2}) {
		t.Fatalf("SetOn() with nothing: %v", c.Selected())
	}
}

func TestChipsUpdateKeys(t *testing.T) {
	c := NewChips(ChipMulti, "A", "B", "C")
	for _, k := range []tea.KeyMsg{{Type: tea.KeyRight}, {Type: tea.KeyRunes, Runes: []rune{'l'}}} {
		var ok bool
		if c, ok = c.Update(k); !ok {
			t.Fatalf("%v not handled", k)
		}
	}
	if c.Cursor() != 2 {
		t.Fatalf("cursor = %d", c.Cursor())
	}
	c, _ = c.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	if !reflect.DeepEqual(c.Selected(), []int{2}) {
		t.Fatalf("space toggles: %v", c.Selected())
	}
	c, _ = c.Update(tea.KeyMsg{Type: tea.KeyLeft})
	if c.Cursor() != 1 {
		t.Fatalf("← = %d", c.Cursor())
	}
	if _, ok := c.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}}); ok {
		t.Fatal("other keys are not handled")
	}
}

func TestChipsRendering(t *testing.T) {
	c := NewChips(ChipMulti, "ALEX", "KIMBERLY", "INBOX").WithExclusive(2)
	out := c.View(th, false)
	if got := ansi.Strip(out); got != " ALEX  KIMBERLY  INBOX " {
		t.Fatalf("plain = %q", got)
	}
	if got := onChips(out); !reflect.DeepEqual(got, []string{"INBOX"}) {
		t.Fatalf("ChipOn chips = %v", got)
	}
	c = c.SetCursor(1).Toggle().SetCursor(0).Toggle()
	if got := onChips(c.View(th, false)); !reflect.DeepEqual(got, []string{"ALEX", "KIMBERLY"}) {
		t.Fatalf("ChipOn chips = %v", got)
	}
	// the focused cursor chip is underlined (SGR 4), unfocused rows are not
	under := regexp.MustCompile(`\x1b\[[0-9;]*\b4[;m]`)
	if !under.MatchString(c.View(th, true)) {
		t.Fatalf("cursor chip should be underlined when focused: %q", c.View(th, true))
	}
	if under.MatchString(c.View(th, false)) {
		t.Fatalf("no underline when unfocused: %q", c.View(th, false))
	}
	if c.Width(th) != 23 {
		t.Fatalf("width = %d", c.Width(th))
	}
	c = c.SetLabel(1, "X")
	if got := ansi.Strip(c.View(th, false)); got != " ALEX  X  INBOX " {
		t.Fatalf("relabelled = %q", got)
	}
	if got := onChips(NewChips(ChipSingle, "A", "B").Move(1).View(th, true)); !reflect.DeepEqual(got, []string{"B"}) {
		t.Fatalf("single: %v", got)
	}
}

func TestChipsEmptyIsSafe(t *testing.T) {
	c := NewChips(ChipSingle)
	c = c.Move(1).Toggle().SetCursor(3).SetOn(1)
	if c.View(th, true) != "" || len(c.Selected()) != 0 {
		t.Fatal("empty row should render nothing and select nothing")
	}
}

func TestChipsOrderedNumbersInToggleOrder(t *testing.T) {
	c := NewChips(ChipOrdered, "ALEX", "KIMBERLY", "OMA")
	if len(c.Selected()) != 0 || strings.Contains(ansi.Strip(c.View(th, false)), "1") {
		t.Fatalf("starts empty and unnumbered: %q", ansi.Strip(c.View(th, false)))
	}
	// toggle KIMBERLY, then ALEX: KIMBERLY is 1, ALEX is 2 (not their position in the row)
	c = c.Move(1).Toggle().Move(-1).Toggle()
	if got := ansi.Strip(c.View(th, false)); got != " 2 ALEX  1 KIMBERLY  OMA " {
		t.Fatalf("view = %q", got)
	}
	if !reflect.DeepEqual(c.Order(), []int{1, 0}) || !reflect.DeepEqual(c.Selected(), []int{0, 1}) {
		t.Fatalf("order=%v selected=%v", c.Order(), c.Selected())
	}
	if got := onChips(c.View(th, false)); !reflect.DeepEqual(got, []string{"2 ALEX", "1 KIMBERLY"}) {
		t.Fatalf("on chips = %v", got)
	}
	// a third: OMA is 3
	c = c.Move(2).Toggle()
	if got := ansi.Strip(c.View(th, false)); got != " 2 ALEX  1 KIMBERLY  3 OMA " {
		t.Fatalf("view = %q", got)
	}
	// untoggle KIMBERLY (1): ALEX becomes 1 and OMA becomes 2
	c = c.Move(-1).Toggle()
	if got := ansi.Strip(c.View(th, false)); got != " 1 ALEX  KIMBERLY  2 OMA " {
		t.Fatalf("after untoggle: %q", got)
	}
	if !reflect.DeepEqual(c.Order(), []int{0, 2}) {
		t.Fatalf("order = %v", c.Order())
	}
	// toggling the first one back on puts it last
	c = c.Move(-1).Toggle() // cursor was on KIMBERLY(1); -1 = ALEX: off
	if got := ansi.Strip(c.View(th, false)); got != " ALEX  KIMBERLY  1 OMA " {
		t.Fatalf("%q", got)
	}
	c = c.Toggle()
	if got := ansi.Strip(c.View(th, false)); got != " 2 ALEX  KIMBERLY  1 OMA " {
		t.Fatalf("%q", got)
	}
	// space through Update, and the label helper
	c2, ok := NewChips(ChipOrdered, "A", "B").Update(tea.KeyMsg{Type: tea.KeySpace})
	if !ok || !reflect.DeepEqual(c2.Order(), []int{0}) || c2.Label(0) != "1 A" || c2.Label(1) != "B" {
		t.Fatalf("update: %v %q", c2.Order(), c2.Label(0))
	}
	// the plain multi row never numbers
	m := NewChips(ChipMulti, "A", "B").Toggle()
	if m.Label(0) != "A" {
		t.Fatalf("multi label = %q", m.Label(0))
	}
}

func TestChipsHiddenAreSkippedAndNotDrawn(t *testing.T) {
	c := NewChips(ChipSingle, "NONE", "TODAY", "TOMORROW").SetCursor(1).WithHidden(0, true)
	if got := ansi.Strip(c.View(th, false)); got != " TODAY  TOMORROW " {
		t.Fatalf("view = %q", got)
	}
	if c = c.Move(-1); c.Cursor() != 2 { // would land on NONE: skips it, wraps to the last
		t.Fatalf("cursor = %d", c.Cursor())
	}
	if c = c.Move(1); c.Cursor() != 1 {
		t.Fatalf("cursor = %d", c.Cursor())
	}
	c = c.WithHidden(0, false)
	if got := ansi.Strip(c.View(th, false)); got != " NONE  TODAY  TOMORROW " {
		t.Fatalf("shown again: %q", got)
	}
	// everything hidden but the cursor chip: Move stays put and does not loop
	all := NewChips(ChipSingle, "A", "B").WithHidden(1, true)
	if all.Move(1).Cursor() != 0 {
		t.Fatal("a lone visible chip stays")
	}
	if got := len(c.Items(th, true)); got != 3 {
		t.Fatalf("items = %d", got)
	}
}
