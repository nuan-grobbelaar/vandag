package widgets

import (
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"vandag/tui/internal/ui/style"
)

func TestMain(m *testing.M) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	os.Exit(m.Run())
}

var th = style.Dark()

func lines(s string) []string { return strings.Split(ansi.Strip(s), "\n") }

func TestBoxLabelInTopBorder(t *testing.T) {
	out := Box{Label: "ANYTIME", Width: 30, Body: "hello"}.Render(th)
	ls := lines(out)
	if len(ls) != 3 {
		t.Fatalf("want 3 lines, got %d", len(ls))
	}
	if !strings.HasPrefix(ls[0], "┌─ ANYTIME ─") || !strings.HasSuffix(ls[0], "─┐") {
		t.Fatalf("label not spliced into top border: %q", ls[0])
	}
	if !strings.HasPrefix(ls[1], "│hello") || !strings.HasSuffix(ls[1], "│") {
		t.Fatalf("body line: %q", ls[1])
	}
	if ls[2] != "└"+strings.Repeat("─", 28)+"┘" {
		t.Fatalf("bottom: %q", ls[2])
	}
}

func TestBoxWidthExactAtSeveralSizes(t *testing.T) {
	for _, w := range []int{4, 5, 8, 12, 20, 37, 40, 79, 80, 120} {
		for _, b := range []Box{
			{Label: "ANYTIME", Width: w, Body: "short\nanother line that is rather long for narrow boxes"},
			{Label: "▾ WATCHING", Hint: "w", Width: w, Height: 4, Body: "x"},
			{Label: "LONG LABEL HERE", Hint: "enter save", HintBottom: true, Width: w, Focused: true},
			{Width: w, Height: 3, Body: "no label"},
			{Hint: "hint only", Width: w},
		} {
			for i, l := range strings.Split(b.Render(th), "\n") {
				if got := lipgloss.Width(l); got != w {
					t.Errorf("w=%d label=%q line %d: width %d: %q", w, b.Label, i, got, ansi.Strip(l))
				}
			}
		}
	}
}

func TestBoxHintTopAndBottomRight(t *testing.T) {
	top := lines(Box{Label: "▾ TOMORROW", Hint: "t", Width: 30}.Render(th))
	if !strings.HasSuffix(top[0], " t ─┐") || !strings.Contains(top[0], "▾ TOMORROW") {
		t.Fatalf("top-right hint: %q", top[0])
	}
	bot := lines(Box{Label: "EDIT TASK", Hint: "enter save", HintBottom: true, Width: 40}.Render(th))
	if !strings.HasSuffix(bot[len(bot)-1], " enter save ─┘") {
		t.Fatalf("bottom-right hint: %q", bot[len(bot)-1])
	}
	if strings.Contains(bot[0], "enter save") {
		t.Fatalf("bottom hint leaked to the top border: %q", bot[0])
	}
}

func TestBoxLongLabelTruncated(t *testing.T) {
	out := lines(Box{Label: "UNCLAIMED · ANYONE CAN TAKE", Hint: "w", Width: 24}.Render(th))
	top := out[0]
	if lipgloss.Width(top) != 24 || !strings.Contains(top, "…") {
		t.Fatalf("label should be truncated with an ellipsis to 24 cells: %q (%d)", top, lipgloss.Width(top))
	}
	if !strings.HasSuffix(top, " w ─┐") {
		t.Fatalf("hint should survive when a label cell still fits: %q", top)
	}
	// no room for both: the hint is dropped before the label disappears
	tiny := lines(Box{Label: "ANYTIME", Hint: "enter add", Width: 12}.Render(th))[0]
	if lipgloss.Width(tiny) != 12 || strings.Contains(tiny, "enter") {
		t.Fatalf("tiny box: %q", tiny)
	}
}

func TestBoxHeightPadsAndClips(t *testing.T) {
	if got := len(lines(Box{Width: 20, Height: 6, Body: "a"}.Render(th))); got != 6 {
		t.Fatalf("padded height = %d", got)
	}
	if got := len(lines(Box{Width: 20, Height: 4, Body: "a\nb\nc\nd"}.Render(th))); got != 4 {
		t.Fatalf("clipped height = %d", got)
	}
}

func TestBoxStyledBodyMeasuredWithoutANSI(t *testing.T) {
	styled := th.Accented.Render("styled") + " text"
	for _, l := range strings.Split(Box{Width: 20, Body: styled}.Render(th), "\n") {
		if lipgloss.Width(l) != 20 {
			t.Fatalf("width %d for %q", lipgloss.Width(l), ansi.Strip(l))
		}
	}
}

func TestBoxFocusedUsesAccentBorder(t *testing.T) {
	plainBox := Box{Width: 12}.Render(th)
	focused := Box{Width: 12, Focused: true}.Render(th)
	if plainBox == focused {
		t.Fatal("focused box should differ")
	}
	if !strings.Contains(focused, "243;220;127") { // #f3dc7f
		t.Fatalf("focused border is not accent: %q", focused)
	}
	if !strings.Contains(plainBox, "58;58;58") { // #3a3a3a
		t.Fatalf("normal border is not the line colour: %q", plainBox)
	}
}
