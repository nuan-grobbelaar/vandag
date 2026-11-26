// Package widgets holds the reusable pieces of the vandag-tui screens: the
// titled box and the task row.
package widgets

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/ui/style"
)

// Box is a single-line bordered box whose label is spliced into the top
// border (lipgloss has no border titles) and whose optional hint sits at the
// right of the top or bottom border:
//
//	┌─ ANYTIME ───────────────────── w ─┐
//	│ body                               │
//	└────────────────────────────────────┘
//
// All measuring uses lipgloss.Width / ansi.Truncate, so styled (ANSI) labels,
// hints and body lines are safe. Rendered width is exactly Width (min 4).
type Box struct {
	Label      string
	Hint       string
	HintBottom bool // hint on the bottom border instead of the top
	// BottomHint is shown at the bottom-right regardless of Hint, so a box
	// can carry "↑ N more" on top and "↓ N more" below.
	BottomHint string
	Focused    bool // accent border and label instead of line colour / dim
	Width      int
	Height     int // total height incl. borders; 0 = fit the body
	Body       string
}

// InnerWidth is the width available to each body line.
func (b Box) InnerWidth() int { return max(b.Width, 4) - 2 }

// Render draws the box. Body lines wider than InnerWidth are truncated with
// an ellipsis and shorter ones padded, so every output line is Width wide.
// Rows carry their own horizontal padding (cursor rows fill edge to edge).
func (b Box) Render(th *style.Theme) string {
	w := max(b.Width, 4)
	inner := w - 2
	bc := th.Line
	labelStyle := th.Label
	if b.Focused {
		bc = th.Accent
		labelStyle = th.Accented
	}
	border := lipgloss.NewStyle().Foreground(bc)

	topHint, botHint := b.Hint, b.BottomHint
	if b.HintBottom {
		topHint = ""
		if botHint == "" {
			botHint = b.Hint
		}
	}
	top := border.Render("┌") + edge(border, labelStyle, th, b.Label, topHint, inner) + border.Render("┐")
	bot := border.Render("└") + edge(border, labelStyle, th, "", botHint, inner) + border.Render("┘")

	var lines []string
	if b.Body != "" || b.Height == 0 {
		lines = strings.Split(b.Body, "\n")
	}
	if b.Height > 0 {
		n := max(b.Height-2, 0)
		if len(lines) > n {
			lines = lines[:n]
		}
		for len(lines) < n {
			lines = append(lines, "")
		}
	}
	side := border.Render("│")
	out := make([]string, 0, len(lines)+2)
	out = append(out, top)
	for _, l := range lines {
		if lipgloss.Width(l) > inner {
			l = ansi.Truncate(l, inner, "…")
		}
		if pad := inner - lipgloss.Width(l); pad > 0 {
			l += strings.Repeat(" ", pad)
		}
		out = append(out, side+l+side)
	}
	out = append(out, bot)
	return strings.Join(out, "\n")
}

// edge builds the horizontal run between the two corners (inner cells wide):
// "─ LABEL ───── hint ─". The label is truncated first; if even one label
// cell would not fit beside the hint, the hint is dropped.
func edge(border, labelStyle lipgloss.Style, th *style.Theme, label, hint string, inner int) string {
	const labelFrame = 4 // "─ " + " "
	hintW := lipgloss.Width(hint)
	hintFrame := 0
	if hint != "" {
		hintFrame = hintW + 4 // " " hint " ─" + at least one fill dash
	}
	if label != "" && inner-labelFrame-hintFrame < 1 {
		hint, hintW, hintFrame = "", 0, 0
	}
	if hint != "" && label == "" && inner < hintW+4 {
		hint, hintW = "", 0
	}

	left, leftW := "", 0
	if label != "" {
		maxLabel := inner - labelFrame - hintFrame
		if maxLabel < 1 {
			label = ""
		} else {
			if lipgloss.Width(label) > maxLabel {
				label = ansi.Truncate(label, maxLabel, "…")
			}
			left = border.Render("─") + " " + labelStyle.Render(label) + " "
			leftW = 3 + lipgloss.Width(label)
		}
	}
	right, rightW := "", 0
	if hint != "" {
		right = " " + th.Key.Render(hint) + " " + border.Render("─")
		rightW = hintW + 3
	}
	fill := inner - leftW - rightW
	if fill < 0 {
		fill = 0
	}
	return left + border.Render(strings.Repeat("─", fill)) + right
}
