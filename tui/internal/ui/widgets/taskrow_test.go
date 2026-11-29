package widgets

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func rowText(r Row, w, timeW int, cursor bool) string {
	return ansi.Strip(RenderRow(th, r, w, timeW, cursor))
}

func TestRowWidthExact(t *testing.T) {
	r := Row{Time: "09:30", Title: "A fairly long task title that will not fit", Late: 62, Progress: "2/3", Syncing: true}
	for _, w := range []int{6, 10, 20, 40, 80, 120} {
		for _, cursor := range []bool{false, true} {
			if got := lipgloss.Width(RenderRow(th, r, w, TimeWidth, cursor)); got != w {
				t.Errorf("w=%d cursor=%v: width %d", w, cursor, got)
			}
		}
	}
}

func TestRowBasicLayout(t *testing.T) {
	got := rowText(Row{Title: "Take Out Trash"}, 30, 0, false)
	want := "  Take Out Trash          [ ] "
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestRowTimeColumn(t *testing.T) {
	timed := rowText(Row{Time: "09:30", Title: "Standup"}, 40, TimeWidth, false)
	anytime := rowText(Row{Title: "Trash"}, 40, TimeWidth, false)
	if !strings.HasPrefix(timed, "  09:30  Standup") {
		t.Fatalf("timed: %q", timed)
	}
	if !strings.HasPrefix(anytime, "         Trash") { // blank time keeps titles aligned
		t.Fatalf("anytime: %q", anytime)
	}
	if strings.Index(timed, "Standup")-strings.Index(anytime, "Trash") != 0 {
		t.Fatal("titles not aligned")
	}
}

func TestRowBadges(t *testing.T) {
	cases := []struct {
		name string
		r    Row
		want []string
		not  []string
	}{
		{"late", Row{Title: "x", Late: 62}, []string{"62d  [ ]"}, nil},
		{"progress", Row{Title: "x", Progress: "2/3"}, []string{"2/3  [ ]"}, nil},
		{"sync", Row{Title: "x", Syncing: true}, []string{"SYNC  [ ]"}, nil},
		{"all", Row{Title: "x", Late: 5, Progress: "1/2", Syncing: true}, []string{"5d  1/2  SYNC  [ ]"}, nil},
		{"done checkbox", Row{Title: "x", Done: true}, []string{"[x]"}, []string{"[ ]"}},
		{"done late shows by the title, not in the badges", Row{Title: "x", Done: true, Late: 9}, []string{"[x]", "x 9d"}, []string{"9d  [x]"}},
		{"observer replaces checkbox", Row{Title: "Fix bike tyre", Observer: "Kimberly"}, []string{"KIMBERLY"}, []string{"[ ]", "[x]"}},
		{"inbox observer", Row{Title: "x", Observer: "Inbox"}, []string{"INBOX"}, []string{"[ ]"}},
	}
	for _, c := range cases {
		got := rowText(c.r, 50, 0, false)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q missing %q", c.name, got, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(got, n) {
				t.Errorf("%s: %q should not contain %q", c.name, got, n)
			}
		}
	}
}

func TestRowBadgeColoursAndDoneStyle(t *testing.T) {
	late := RenderRow(th, Row{Title: "x", Late: 62}, 40, 0, false)
	if !strings.Contains(late, "224;120;89") { // #e0785a
		t.Fatalf("late badge not in the late colour: %q", late)
	}
	done := RenderRow(th, Row{Title: "strike me", Done: true}, 40, 0, false)
	if !strings.Contains(done, "\x1b[9m") && !strings.Contains(done, ";9m") {
		t.Fatalf("done title should be struck through: %q", done)
	}
	if !strings.Contains(done, "105;105;105") { // #6a6a6a
		t.Fatalf("done title should be grey: %q", done)
	}
}

func TestRowCursorStyle(t *testing.T) {
	plain := RenderRow(th, Row{Title: "Fix light switch", Late: 62}, 40, 0, false)
	cur := RenderRow(th, Row{Title: "Fix light switch", Late: 62}, 40, 0, true)
	if strings.Contains(ansi.Strip(plain), "┃") || !strings.HasPrefix(ansi.Strip(cur), "┃") {
		t.Fatalf("cursor bar: plain=%q cursor=%q", ansi.Strip(plain), ansi.Strip(cur))
	}
	if !strings.Contains(cur, "243;220;127") { // accent bar
		t.Fatalf("bar not accent: %q", cur)
	}
	if !strings.Contains(cur, "30;29;25") { // #1e1d19 cursor background
		t.Fatalf("no cursor background: %q", cur)
	}
	if strings.Contains(plain, "30;29;25") {
		t.Fatal("non-cursor row must not carry the cursor background")
	}
	// the late badge keeps its colour on the cursor row, and the text is intact
	if !strings.Contains(cur, "224;120;89") || !strings.Contains(ansi.Strip(cur), "62d") {
		t.Fatalf("late badge lost on cursor row: %q", cur)
	}
	// content is aligned identically with and without the cursor
	col := func(s string) int { return lipgloss.Width(s[:strings.Index(s, "Fix")]) }
	if col(ansi.Strip(plain)) != col(ansi.Strip(cur)) {
		t.Fatalf("cursor shifts content: %q vs %q", ansi.Strip(plain), ansi.Strip(cur))
	}
}

func TestRowTitleTruncatedWithEllipsis(t *testing.T) {
	r := Row{Title: "Take out the very long paper bin and the glass", Late: 48}
	got := rowText(r, 30, 0, false)
	if lipgloss.Width(got) != 30 {
		t.Fatalf("width %d", lipgloss.Width(got))
	}
	if !strings.Contains(got, "…") || strings.Contains(got, "glass") {
		t.Fatalf("title not truncated: %q", got)
	}
	if !strings.HasSuffix(got, "48d  [ ] ") {
		t.Fatalf("badges must stay intact when the title is cut: %q", got)
	}
	// no ellipsis when it fits
	if strings.Contains(rowText(Row{Title: "short"}, 30, 0, false), "…") {
		t.Fatal("unexpected ellipsis")
	}
	// very narrow still renders the exact width
	if w := lipgloss.Width(RenderRow(th, r, 8, 0, true)); w != 8 {
		t.Fatalf("narrow width %d", w)
	}
}

func TestNextUpRowHasAccentBarAndKeepsItsWidth(t *testing.T) {
	r := Row{Time: "16:00", Title: "Dentist", NextUp: true}
	plain := rowText(r, 40, TimeWidth, false)
	if !strings.HasPrefix(plain, "▌ 16:00  Dentist") {
		t.Fatalf("next-up row: %q", plain)
	}
	if raw := RenderRow(th, r, 40, TimeWidth, false); !strings.Contains(raw, "243;220;127") {
		t.Fatalf("not accent: %q", raw)
	}
	for _, w := range []int{6, 20, 40} {
		for _, cursor := range []bool{false, true} {
			if got := lipgloss.Width(RenderRow(th, r, w, TimeWidth, cursor)); got != w {
				t.Errorf("w=%d cursor=%v: width %d", w, cursor, got)
			}
		}
	}
	// under the cursor the thick edge replaces the bar, the accent text stays
	if cur := rowText(r, 40, TimeWidth, true); !strings.HasPrefix(cur, "┃ 16:00  Dentist") || strings.Contains(cur, "▌") {
		t.Fatalf("cursor on next up: %q", cur)
	}
}

// A task ticked late shows how late right after its struck-through title,
// not in the badge block; an open late task keeps its badge on the right.
func TestDoneLateBadgeSitsAfterTheTitle(t *testing.T) {
	got := rowText(Row{Title: "Take Out Trash", Done: true, Late: 1}, 40, 0, false)
	if !strings.Contains(got, "Take Out Trash 1d") || !strings.HasSuffix(strings.TrimRight(got, " "), "[x]") {
		t.Fatalf("done late: %q", got)
	}
	if strings.Count(got, "1d") != 1 {
		t.Fatalf("badge drawn twice: %q", got)
	}
	open := rowText(Row{Title: "Take Out Trash", Late: 1}, 40, 0, false)
	if strings.Contains(open, "Trash 1d") || !strings.Contains(open, "1d  [ ]") {
		t.Fatalf("open late: %q", open)
	}
	// a long title is cut so the badge still fits, and the row stays exact
	long := Row{Time: "09:30", Title: strings.Repeat("Long title ", 10), Done: true, Late: 12}
	for _, w := range []int{12, 20, 40, 80} {
		for _, cursor := range []bool{false, true} {
			if n := lipgloss.Width(RenderRow(th, long, w, TimeWidth, cursor)); n != w {
				t.Errorf("w=%d cursor=%v: width %d", w, cursor, n)
			}
		}
	}
	if got := rowText(long, 40, TimeWidth, false); !strings.Contains(got, "… 12d") {
		t.Fatalf("long: %q", got)
	}
}
