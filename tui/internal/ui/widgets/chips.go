package widgets

import (
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/ui/style"
)

// Chips is a horizontal row of options (the `for` / `when` rows of the
// quick-add panel, and later `repeat`, `on` and `rotate`).
//
// Why this is a small custom component and not huh.NewSelect().Inline(true)
// (§1 suggests huh): an inline huh select is a huh.Field, which only works
// inside a huh.Form/Group. That brings its own keymap (it would swallow
// enter, tab and shift+tab to advance its own form), its own theme (it
// cannot draw our ChipOn / ChipOff pills, only its own prefix/suffix
// styling), its own width and height handling, and a Cmd-based
// NextField/PrevField protocol that the quick-add panel would have to
// intercept and translate. It clamps at the ends instead of wrapping, and
// it has no multi-select or exclusive option, so `for` could not use it
// anyway. Using it for `when` alone would put two different chip engines in
// one panel looking and behaving slightly differently. A chip row is ~100
// lines here, renders exactly like the wireframe, and is unit-testable
// without a terminal. (huh is also not in go.mod; adding it would pull in
// catppuccin and more.)
//
// Modes:
//   - ChipSingle: exactly one chip is on and it follows the cursor, like an
//     inline select; ←/→ change the choice.
//   - ChipMulti: any number are on; ←/→ move the cursor, Toggle flips the
//     chip under it. One option can be marked exclusive (WithExclusive):
//     turning it on turns the others off, turning any other on turns it
//     off, and when nothing else is on it is on again. That is the `for`
//     row's INBOX ("no members" = inbox).
//   - ChipOrdered (`rotate`): like ChipMulti, but the on chips are shown
//     numbered in the order they were toggled ("1 ALEX  2 KIMBERLY").
//     Turning one off renumbers the rest. The state already records that
//     order (sel), so only the label needed a case; Order() returns it.
//
// A chip can also be hidden (WithHidden): it is not drawn and ←/→ skip it
// (the `when` row has no NONE chip while repeating).
//
// Chips is a value type: every method returns the updated copy.
type Chips struct {
	opts      []string
	mode      ChipMode
	cur       int
	sel       []int // indices that are on, in the order they were turned on
	exclusive int   // index of the exclusive option, or -1
	hidden    map[int]bool
}

// ChipMode selects how a Chips row behaves.
type ChipMode int

const (
	ChipSingle ChipMode = iota
	ChipMulti
	ChipOrdered
)

// NewChips builds a row. In single mode the first option starts on.
func NewChips(mode ChipMode, opts ...string) Chips {
	c := Chips{opts: append([]string(nil), opts...), mode: mode, exclusive: -1}
	if mode == ChipSingle && len(opts) > 0 {
		c.sel = []int{0}
	}
	return c
}

// WithExclusive marks option i as the exclusive one (multi mode) and turns it
// on if nothing else is.
func (c Chips) WithExclusive(i int) Chips {
	if i >= 0 && i < len(c.opts) {
		c.exclusive = i
		c = c.normalize()
	}
	return c
}

// Options returns the labels.
func (c Chips) Options() []string { return append([]string(nil), c.opts...) }

// SetLabel renames option i (the date chip shows its date).
func (c Chips) SetLabel(i int, label string) Chips {
	if i >= 0 && i < len(c.opts) {
		c.opts = append([]string(nil), c.opts...)
		c.opts[i] = label
	}
	return c
}

// Cursor is the highlighted chip. In single mode it is also the chosen one.
func (c Chips) Cursor() int { return c.cur }

// SetCursor moves the cursor (clamped). In single mode that also chooses it.
func (c Chips) SetCursor(i int) Chips {
	if len(c.opts) == 0 {
		return c
	}
	c.cur = min(max(i, 0), len(c.opts)-1)
	if c.mode == ChipSingle {
		c.sel = []int{c.cur}
	}
	return c
}

// Move shifts the cursor by delta, wrapping at both ends. In single mode the
// chip under the cursor becomes the chosen one.
func (c Chips) Move(delta int) Chips {
	n := len(c.opts)
	if n == 0 {
		return c
	}
	next := c.cur
	for range c.opts { // at most one lap, so all-hidden cannot loop
		next = ((next+delta)%n + n) % n
		if !c.hidden[next] {
			return c.SetCursor(next)
		}
	}
	return c
}

// WithHidden hides (or shows) option i. A hidden chip is not drawn and the
// cursor skips it; its state is kept.
func (c Chips) WithHidden(i int, hidden bool) Chips {
	if i < 0 || i >= len(c.opts) {
		return c
	}
	next := make(map[int]bool, len(c.hidden)+1)
	for k, v := range c.hidden {
		next[k] = v
	}
	if hidden {
		next[i] = true
	} else {
		delete(next, i)
	}
	c.hidden = next
	return c
}

// Toggle flips the chip under the cursor in multi mode (and honours the
// exclusive option). In single mode it just chooses the cursor chip.
func (c Chips) Toggle() Chips {
	if len(c.opts) == 0 {
		return c
	}
	if c.mode == ChipSingle {
		c.sel = []int{c.cur}
		return c
	}
	if c.On(c.cur) {
		if c.cur == c.exclusive {
			return c // INBOX stays on: turning it off would leave nothing
		}
		next := make([]int, 0, len(c.sel))
		for _, i := range c.sel {
			if i != c.cur {
				next = append(next, i)
			}
		}
		c.sel = next
	} else if c.cur == c.exclusive {
		c.sel = []int{c.cur}
	} else {
		next := make([]int, 0, len(c.sel)+1)
		for _, i := range c.sel {
			if i != c.exclusive {
				next = append(next, i)
			}
		}
		c.sel = append(next, c.cur)
	}
	return c.normalize()
}

// SetOn replaces the selection (multi mode; single mode takes the first).
func (c Chips) SetOn(idx ...int) Chips {
	c.sel = nil
	for _, i := range idx {
		if i >= 0 && i < len(c.opts) && !c.On(i) {
			c.sel = append(c.sel, i)
		}
	}
	if c.mode == ChipSingle {
		if len(c.sel) == 0 && len(c.opts) > 0 {
			c.sel = []int{0}
		}
		if len(c.sel) > 1 {
			c.sel = c.sel[:1]
		}
		if len(c.sel) == 1 {
			c.cur = c.sel[0]
		}
	}
	return c.normalize()
}

// normalize applies the exclusive rule: nothing else on = the exclusive
// option on; the exclusive option on together with others = others off.
func (c Chips) normalize() Chips {
	if c.exclusive < 0 || c.mode == ChipSingle {
		return c
	}
	others := 0
	for _, i := range c.sel {
		if i != c.exclusive {
			others++
		}
	}
	switch {
	case others == 0:
		c.sel = []int{c.exclusive}
	case c.On(c.exclusive):
		next := make([]int, 0, len(c.sel))
		for _, i := range c.sel {
			if i != c.exclusive {
				next = append(next, i)
			}
		}
		c.sel = next
	}
	return c
}

// On reports whether option i is on.
func (c Chips) On(i int) bool {
	for _, s := range c.sel {
		if s == i {
			return true
		}
	}
	return false
}

// Selected returns the indices that are on, ascending.
func (c Chips) Selected() []int {
	out := append([]int(nil), c.sel...)
	sort.Ints(out)
	return out
}

// Order returns the indices that are on in the order they were turned on
// (click order, as the web form's assignee list is). Selected is the sorted
// form; ChipOrdered (step 7's rotate row) numbers its chips from this.
func (c Chips) Order() []int { return append([]int(nil), c.sel...) }

// Update handles ←/→ (and h/l) to move and space to toggle. It reports
// whether the key was one of those.
func (c Chips) Update(msg tea.KeyMsg) (Chips, bool) {
	switch msg.String() {
	case "left", "h":
		return c.Move(-1), true
	case "right", "l":
		return c.Move(1), true
	case " ", "space":
		return c.Toggle(), true
	}
	return c, false
}

// Label is chip i's text as drawn: in ordered mode an on chip carries its
// 1-based position in the toggle order.
func (c Chips) Label(i int) string {
	if c.mode == ChipOrdered {
		for pos, s := range c.sel {
			if s == i {
				return strconv.Itoa(pos+1) + " " + c.opts[i]
			}
		}
	}
	return c.opts[i]
}

// Items renders each visible chip on its own, so a caller can wrap them.
func (c Chips) Items(th *style.Theme, focused bool) []string {
	var out []string
	for i := range c.opts {
		if c.hidden[i] {
			continue
		}
		st := th.ChipOff
		if c.On(i) {
			st = th.ChipOn
		}
		if focused && i == c.cur {
			st = st.Underline(true)
		}
		out = append(out, st.Render(c.Label(i)))
	}
	return out
}

// View renders the chips, on ones as ChipOn and the rest as ChipOff. With
// focused set, the chip under the cursor is underlined so you can see where
// ←/→ and space act (in single mode that is the chosen chip itself).
func (c Chips) View(th *style.Theme, focused bool) string {
	return strings.Join(c.Items(th, focused), "")
}

// Width is the rendered width of View.
func (c Chips) Width(th *style.Theme) int { return lipgloss.Width(c.View(th, false)) }
