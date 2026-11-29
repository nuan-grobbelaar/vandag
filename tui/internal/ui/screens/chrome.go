package screens

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/ui/widgets"
)

// Whose is the possessive used in titles such as "MY DAY" and "ALEX'S TASKS":
// "MY" for the signed-in member, else the upper-cased name with 'S.
func Whose(name string, self bool) string {
	if self {
		return "MY"
	}
	return strings.ToUpper(name) + "'S"
}

// pageHeader is the header of a pushed screen (§4): a breadcrumb (`ALEX'S DAY
// / TASK`) at the left, the date and `[esc] ← BACK` at the right. When the
// line is too narrow the date goes first, then the hint, then the breadcrumb
// is cut.
func pageHeader(th *style.Theme, w int, crumb, title, dateText, hintKey, hintText string) string {
	left := th.Muted.Render(crumb) + " " + th.Title.Render(title)
	hint := th.Muted.Render(hintKey) + " " + th.Title.Render(hintText)
	date := th.Muted.Render(dateText)
	for _, right := range []string{date + "  " + hint, hint, ""} {
		if lipgloss.Width(left)+lipgloss.Width(right)+1 <= w || right == "" {
			if right == "" {
				return ansi.Truncate(left, w, "…")
			}
			gap := w - lipgloss.Width(left) - lipgloss.Width(right)
			return left + strings.Repeat(" ", gap) + right
		}
	}
	return ""
}

// clipLines cuts or pads lines to exactly n lines.
func clipLines(lines []string, n int) []string {
	if len(lines) > n {
		lines = lines[:n]
	}
	for len(lines) < n {
		lines = append(lines, "")
	}
	return lines
}

// widgetsBox is a plain titled box of the given size.
func widgetsBox(label string, w, h int) widgets.Box {
	return widgets.Box{Label: label, Width: w, Height: h}
}
