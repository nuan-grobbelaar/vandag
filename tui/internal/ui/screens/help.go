package screens

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/ui/widgets"
)

// HelpItem is one line of the KEYS box: a key and what it does.
type HelpItem struct{ Key, Desc string }

// HelpColumn is one column of the KEYS box (MOVE, ACT, VIEW).
type HelpColumn struct {
	Title string
	Items []HelpItem
}

// HelpColumnsFrom builds the columns from the keymap's FullHelp, so the Help
// screen lists exactly the keymap's rows and a row added there shows up here
// without any change. FullHelp hands out enabled copies, so in practice every
// row is kept; the Enabled check only guards against a future row that is
// switched off.
func HelpColumnsFrom(km keymap.Map) []HelpColumn {
	var cols []HelpColumn
	for i, bs := range km.FullHelp() {
		c := HelpColumn{}
		if i < len(keymap.HelpTitles) {
			c.Title = keymap.HelpTitles[i]
		}
		for _, b := range bs {
			if b.Enabled() {
				c.Items = append(c.Items, HelpItem{Key: b.Help().Key, Desc: b.Help().Desc})
			}
		}
		cols = append(cols, c)
	}
	return cols
}

// legend is the line under the keys: what the badges on a row mean.
var legend = []struct{ badge, text string }{
	{"25 Sep", "overdue since"},
	{"2/3", "shared-task progress"},
	{"SYNC", "waiting to upload"},
}

const (
	helpPad = 1 // blank cells inside the box on each side
	helpGap = 3 // cells between columns (2 when 3 columns only just fit)
)

// Help is the §5.8 KEYS box. Its text is taller than a small terminal, so it
// scrolls; Today owns it and tells it the box's size.
type Help struct {
	th   *style.Theme
	cols []HelpColumn
	off  int
	w, h int // box size, borders included
}

// SetProps hands over the theme and columns; closing the screen scrolls it
// back to the top.
func (h Help) SetProps(th *style.Theme, cols []HelpColumn, open bool) Help {
	h.th, h.cols = th, cols
	if !open {
		h.off = 0
	}
	return h
}

// SetBox sets the size of the box (borders included) and clamps the scroll.
func (h Help) SetBox(w, boxH int) Help {
	h.w, h.h = w, boxH
	return h.clamp()
}

func (h Help) inner() int { return max(h.w, 4) - 2 }

// visible is how many text lines fit in the box.
func (h Help) visible() int { return max(h.h-2, 0) }

func (h Help) clamp() Help {
	h.off = min(max(h.off, 0), max(len(h.lines(h.inner()))-h.visible(), 0))
	return h
}

// Overflows reports whether the text is taller than the box.
func (h Help) Overflows() bool { return len(h.lines(h.inner())) > h.visible() }

// Scroll moves the text by delta lines.
func (h Help) Scroll(delta int) Help {
	h.off += delta
	return h.clamp()
}

// layout picks how many columns sit side by side: all of them when they fit,
// otherwise fewer (the rest stack below), down to one.
func (h Help) layout(avail int) (perRow, gap int) {
	widths := make([]int, len(h.cols))
	for i, c := range h.cols {
		widths[i] = colWidth(c)
	}
	for n := len(h.cols); n >= 1; n-- {
		for _, g := range []int{helpGap, 2} {
			if gridWidth(widths, n, g) <= avail {
				return n, g
			}
		}
	}
	return 1, 2
}

// colWidth is the natural width of a column: key cell, two spaces, text.
func colWidth(c HelpColumn) int {
	kw, dw := 0, 0
	for _, it := range c.Items {
		kw = max(kw, lipgloss.Width(it.Key))
		dw = max(dw, lipgloss.Width(it.Desc))
	}
	return max(kw+2+dw, lipgloss.Width(c.Title))
}

// gridWidth is the width of columns laid out n to a row; a column's width is
// the widest of those that share its position in a row.
func gridWidth(widths []int, n, gap int) int {
	pos := make([]int, n)
	for i, w := range widths {
		pos[i%n] = max(pos[i%n], w)
	}
	total := gap * (n - 1)
	for _, w := range pos {
		total += w
	}
	return total
}

// lines is the box's text, one string per line, each padded to the inner
// width: the columns, a rule, and the legend.
func (h Help) lines(inner int) []string {
	th := h.th
	if th == nil {
		return nil
	}
	avail := max(inner-2*helpPad, 1)
	perRow, gap := h.layout(avail)

	widths := make([]int, perRow)
	for i, c := range h.cols {
		widths[i%perRow] = max(widths[i%perRow], colWidth(c))
	}
	pad := strings.Repeat(" ", helpPad)
	var out []string
	out = append(out, "")
	for start := 0; start < len(h.cols); start += perRow {
		row := h.cols[start:min(start+perRow, len(h.cols))]
		depth := 0
		for _, c := range row {
			depth = max(depth, len(c.Items))
		}
		for li := -1; li < depth; li++ { // -1 is the heading
			var cells []string
			for ci, c := range row {
				cells = append(cells, h.cell(c, li, widths[ci]))
			}
			out = append(out, pad+strings.TrimRight(strings.Join(cells, strings.Repeat(" ", gap)), " "))
		}
		out = append(out, "")
	}
	out = append(out, pad+lipgloss.NewStyle().Foreground(th.Line).Render(strings.Repeat("─", avail)))
	// the legend wraps rather than running off the edge
	line, lw := "", 0
	flush := func() {
		if line != "" {
			out = append(out, pad+line)
		}
		line, lw = "", 0
	}
	for _, e := range legend {
		var badge string
		switch e.badge {
		case "25 Sep":
			badge = th.LateBadge.Bold(true).Render(e.badge)
		default:
			badge = th.Key.Render(e.badge)
		}
		item := badge + " " + th.Muted.Render(e.text)
		iw := lipgloss.Width(e.badge) + 1 + lipgloss.Width(e.text)
		if line != "" && lw+3+iw > avail {
			flush()
		}
		if line != "" {
			line += "   "
			lw += 3
		}
		line += item
		lw += iw
	}
	flush()
	for i, l := range out {
		if lipgloss.Width(l) > inner {
			l = ansi.Truncate(l, inner, "…")
		}
		out[i] = l
	}
	return out
}

// cell renders line li (-1 = the heading) of column c, padded to width w.
func (h Help) cell(c HelpColumn, li, w int) string {
	th := h.th
	var text string
	var used int
	switch {
	case li < 0:
		text, used = th.Label.Render(c.Title), lipgloss.Width(c.Title)
	case li < len(c.Items):
		kw := 0
		for _, it := range c.Items {
			kw = max(kw, lipgloss.Width(it.Key))
		}
		it := c.Items[li]
		kpad := strings.Repeat(" ", kw-lipgloss.Width(it.Key))
		text = th.Key.Render(it.Key) + kpad + "  " + th.Muted.Render(it.Desc)
		used = kw + 2 + lipgloss.Width(it.Desc)
	}
	return text + strings.Repeat(" ", max(w-used, 0))
}

// Render draws the box boxH lines tall.
func (h Help) Render(w, boxH int) string {
	h = h.SetBox(w, boxH)
	th := h.th
	b := widgets.Box{Label: "KEYS", Focused: true, Width: w, Height: boxH}
	lines := h.lines(b.InnerWidth())
	vis := h.visible()
	end := min(h.off+vis, len(lines))
	b.Body = strings.Join(lines[min(h.off, len(lines)):end], "\n")
	b.Hint, b.BottomHint = moreHints(h.off, len(lines)-end)
	return b.Render(th)
}
