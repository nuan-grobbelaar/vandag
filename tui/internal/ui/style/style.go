// Package style holds the vandag-tui palette and named lipgloss styles (§6).
//
// It is a leaf package (not ui/style.go) so that widgets and screens can
// import it without an import cycle: ui imports screens imports widgets.
package style

import "github.com/charmbracelet/lipgloss"

// Theme is one resolved palette plus the styles built from it. Pass it by
// pointer; build it once with Dark, Light or Detect.
type Theme struct {
	Dark bool

	BG, FG, Dim, Line, Accent, Late, CursorBG, DoneFG lipgloss.Color

	NextUp    lipgloss.Style // full-width accent bar for the next undone timed task
	CursorRow lipgloss.Style // accent thick left border + lighter background
	ActiveTab lipgloss.Style
	TabOff    lipgloss.Style
	ChipOn    lipgloss.Style
	ChipOff   lipgloss.Style
	Done      lipgloss.Style
	LateBadge lipgloss.Style
	Label     lipgloss.Style // dim caps: box titles, headings
	Title     lipgloss.Style // bold fg
	Muted     lipgloss.Style // dim
	Key       lipgloss.Style // bold fg (help keys, hints)
	Accented  lipgloss.Style // bold accent text
}

// Detect picks the dark or light theme from the terminal background. Call it
// before the bubbletea program starts: HasDarkBackground queries the terminal.
func Detect() *Theme {
	if lipgloss.HasDarkBackground() {
		return Dark()
	}
	return Light()
}

// Dark is the §6 palette.
func Dark() *Theme {
	return build(true, lipgloss.Color("#121212"), lipgloss.Color("#e8e6e1"), lipgloss.Color("#8a8a8a"),
		lipgloss.Color("#3a3a3a"), lipgloss.Color("#f3dc7f"), lipgloss.Color("#e0785a"),
		lipgloss.Color("#1e1d19"), lipgloss.Color("#6a6a6a"))
}

// Light swaps in the web app's paper (#f0eee9) and ink (#111111).
func Light() *Theme {
	return build(false, lipgloss.Color("#f0eee9"), lipgloss.Color("#111111"), lipgloss.Color("#6a6a6a"),
		lipgloss.Color("#bdbab3"), lipgloss.Color("#f3dc7f"), lipgloss.Color("#c2492a"),
		lipgloss.Color("#e4e1d9"), lipgloss.Color("#8a8a8a"))
}

func build(dark bool, bg, fg, dim, line, accent, late, cursorBg, doneFg lipgloss.Color) *Theme {
	t := &Theme{Dark: dark, BG: bg, FG: fg, Dim: dim, Line: line, Accent: accent, Late: late, CursorBG: cursorBg, DoneFG: doneFg}
	t.NextUp = lipgloss.NewStyle().Background(accent).Foreground(lipgloss.Color("#121212")).Bold(true).Padding(0, 1)
	t.CursorRow = lipgloss.NewStyle().Background(cursorBg).
		Border(lipgloss.ThickBorder(), false, false, false, true).BorderForeground(accent).BorderBackground(cursorBg)
	t.ActiveTab = lipgloss.NewStyle().Background(fg).Foreground(bg).Bold(true).Padding(0, 1)
	t.TabOff = lipgloss.NewStyle().Foreground(dim).Padding(0, 1)
	t.ChipOn = lipgloss.NewStyle().Background(accent).Foreground(lipgloss.Color("#121212")).Bold(true).Padding(0, 1)
	t.ChipOff = lipgloss.NewStyle().Foreground(dim).Padding(0, 1)
	t.Done = lipgloss.NewStyle().Strikethrough(true).Foreground(doneFg)
	t.LateBadge = lipgloss.NewStyle().Foreground(late)
	t.Label = lipgloss.NewStyle().Foreground(dim)
	t.Title = lipgloss.NewStyle().Foreground(fg).Bold(true)
	t.Muted = lipgloss.NewStyle().Foreground(dim)
	t.Key = lipgloss.NewStyle().Foreground(fg).Bold(true)
	t.Accented = lipgloss.NewStyle().Foreground(accent).Bold(true)
	return t
}
