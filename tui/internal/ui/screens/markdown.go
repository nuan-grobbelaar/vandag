package screens

import (
	"strings"

	"github.com/charmbracelet/glamour"
	gansi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/style"
)

func ptr[T any](v T) *T { return &v }

// markdownStyle is the glamour style for notes, drawn from the theme's
// palette instead of one of glamour's own (which would also have to detect the
// terminal background). Plain text stays readable with the colours stripped:
// bullets are "• ", inline code is padded, headings keep their "#" marks.
func markdownStyle(th *style.Theme) gansi.StyleConfig {
	fg, dim, accent := string(th.FG), string(th.Dim), string(th.Accent)
	code := string(th.CursorBG)
	return gansi.StyleConfig{
		Document:  gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Color: &fg}, Margin: ptr(uint(0))},
		Paragraph: gansi.StyleBlock{},
		BlockQuote: gansi.StyleBlock{
			StylePrimitive: gansi.StylePrimitive{Color: &dim},
			Indent:         ptr(uint(1)), IndentToken: ptr("│ "),
		},
		List: gansi.StyleList{LevelIndent: 2},
		Heading: gansi.StyleBlock{
			StylePrimitive: gansi.StylePrimitive{Bold: ptr(true), Color: &accent},
		},
		H1:            gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Prefix: "# "}},
		H2:            gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Prefix: "## "}},
		H3:            gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Prefix: "### "}},
		H4:            gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Prefix: "#### "}},
		Strong:        gansi.StylePrimitive{Bold: ptr(true)},
		Emph:          gansi.StylePrimitive{Italic: ptr(true)},
		Strikethrough: gansi.StylePrimitive{CrossedOut: ptr(true)},
		HorizontalRule: gansi.StylePrimitive{
			Color: &dim, Format: "────────",
		},
		Item:        gansi.StylePrimitive{BlockPrefix: "• ", Color: &accent},
		Enumeration: gansi.StylePrimitive{BlockPrefix: ". ", Color: &accent},
		Task:        gansi.StyleTask{Ticked: "[x] ", Unticked: "[ ] "},
		Link:        gansi.StylePrimitive{Color: &accent, Underline: ptr(true)},
		LinkText:    gansi.StylePrimitive{Color: &accent},
		Code: gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{
			Color: &fg, BackgroundColor: &code, Prefix: " ", Suffix: " ",
		}},
		CodeBlock: gansi.StyleCodeBlock{StyleBlock: gansi.StyleBlock{
			StylePrimitive: gansi.StylePrimitive{Color: &fg},
			Indent:         ptr(uint(1)),
		}},
	}
}

// RenderMarkdown renders notes as terminal text width cells wide (word
// wrapped), one string per line, without the blank lines glamour puts around
// the document. It never fails: if glamour does, the raw text is returned.
func RenderMarkdown(th *style.Theme, notes string, width int) []string {
	width = max(width, 8)
	notes = domain.SanitizeText(notes) // defence in depth: the root already did
	r, err := glamour.NewTermRenderer(glamour.WithStyles(markdownStyle(th)), glamour.WithWordWrap(width))
	var out string
	if err == nil {
		out, err = r.Render(notes)
	}
	if err != nil {
		out = notes
	}
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	for i, l := range lines {
		if ansi.StringWidth(l) > width { // glamour wraps; this only guards a long unbreakable word
			lines[i] = ansi.Truncate(l, width, "…")
		}
	}
	blank := func(l string) bool { return strings.TrimSpace(ansi.Strip(l)) == "" }
	for len(lines) > 0 && blank(lines[0]) {
		lines = lines[1:]
	}
	for len(lines) > 0 && blank(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	return lines
}
