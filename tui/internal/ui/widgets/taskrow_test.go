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
	r := Row{Time: "09:30", Title: "A fairly long task title that will not fit", Was: "was 28 Nov 09:45", WasShort: "was 28 Nov", Done: true, Progress: "2/3", Syncing: true}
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
	if !strings.HasPrefix(timed, "  09:30   Standup") {
		t.Fatalf("timed: %q", timed)
	}
	if !strings.HasPrefix(anytime, "          Trash") { // blank time keeps titles aligned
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
		{"progress", Row{Title: "x", Progress: "2/3"}, []string{"2/3  [ ]"}, nil},
		{"sync", Row{Title: "x", Syncing: true}, []string{"SYNC  [ ]"}, nil},
		{"all", Row{Title: "x", Progress: "1/2", Syncing: true}, []string{"1/2  SYNC  [ ]"}, nil},
		{"done checkbox", Row{Title: "x", Done: true}, []string{"[x]"}, []string{"[ ]"}},
		{"done late shows by the title, not in the badges", Row{Title: "x", Done: true, Was: "was 9 Nov"}, []string{"[x]", "x was 9 Nov"}, []string{"Nov  [x]  "}},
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
	late := RenderRow(th, Row{Time: "28 Nov", TimeLate: true, Title: "x"}, 40, TimeWidth, false)
	if !strings.Contains(late, "224;120;89") { // #e0785a
		t.Fatalf("late date not in the late colour: %q", late)
	}
	if on := RenderRow(th, Row{Time: "09:30", Title: "x"}, 40, TimeWidth, false); strings.Contains(on, "224;120;89") {
		t.Fatalf("a normal time must not be coral: %q", on)
	}
	was := RenderRow(th, Row{Title: "x", Done: true, Was: "was 28 Nov"}, 40, 0, false)
	if !strings.Contains(was, "224;120;89") {
		t.Fatalf("was suffix not coral: %q", was)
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
	lr := Row{Time: "25 Sep", TimeLate: true, Title: "Fix light switch"}
	plain := RenderRow(th, lr, 40, TimeWidth, false)
	cur := RenderRow(th, lr, 40, TimeWidth, true)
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
	// the late date keeps its colour on the cursor row, and the text is intact
	if !strings.Contains(cur, "224;120;89") || !strings.Contains(ansi.Strip(cur), "25 Sep") {
		t.Fatalf("late date lost on cursor row: %q", cur)
	}
	// content is aligned identically with and without the cursor
	col := func(s string) int { return lipgloss.Width(s[:strings.Index(s, "Fix")]) }
	if col(ansi.Strip(plain)) != col(ansi.Strip(cur)) {
		t.Fatalf("cursor shifts content: %q vs %q", ansi.Strip(plain), ansi.Strip(cur))
	}
}

func TestRowTitleTruncatedWithEllipsis(t *testing.T) {
	r := Row{Title: "Take out the very long paper bin and the glass", Progress: "2/3"}
	got := rowText(r, 30, 0, false)
	if lipgloss.Width(got) != 30 {
		t.Fatalf("width %d", lipgloss.Width(got))
	}
	if !strings.Contains(got, "…") || strings.Contains(got, "glass") {
		t.Fatalf("title not truncated: %q", got)
	}
	if !strings.HasSuffix(got, "2/3  [ ] ") {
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
	if !strings.HasPrefix(plain, "▌ 16:00   Dentist") {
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
	if cur := rowText(r, 40, TimeWidth, true); !strings.HasPrefix(cur, "┃ 16:00   Dentist") || strings.Contains(cur, "▌") {
		t.Fatalf("cursor on next up: %q", cur)
	}
}

// A task ticked late says when it was due right after its struck-through
// title (coral), not in the badge block.
func TestDoneLateWasSitsAfterTheTitle(t *testing.T) {
	r := Row{Time: "20:15", Title: "Leave for the park", Done: true, Was: "was 28 Nov 09:45", WasShort: "was 28 Nov"}
	got := rowText(r, 60, TimeWidth, false)
	if !strings.Contains(got, "Leave for the park was 28 Nov 09:45") || !strings.HasSuffix(strings.TrimRight(got, " "), "[x]") {
		t.Fatalf("done late: %q", got)
	}
	if strings.Count(got, "was") != 1 {
		t.Fatalf("suffix drawn twice: %q", got)
	}
}

// Width pressure: the title is cut first (to a floor), then the suffix loses
// its time, then it is dropped; the row is always exactly the width asked.
func TestWasSuffixDegradesInOrder(t *testing.T) {
	r := Row{Time: "20:15", Title: strings.Repeat("Long title ", 10), Done: true, Was: "was 28 Nov 09:45", WasShort: "was 28 Nov"}
	// time col 6+2, pad+bar 3, right "[x]" 3 + gap 2 = 16 of width fixed
	sawFull, sawShort, sawNone := false, false, false
	prev := 3
	for w := 20; w <= 160; w++ {
		for _, cursor := range []bool{false, true} {
			if n := lipgloss.Width(RenderRow(th, r, w, TimeWidth, cursor)); n != w {
				t.Fatalf("w=%d cursor=%v: width %d", w, cursor, n)
			}
		}
		got := rowText(r, w, TimeWidth, false)
		level := 0 // 0 none, 1 short, 2 full
		switch {
		case strings.Contains(got, "09:45"):
			level, sawFull = 2, true
		case strings.Contains(got, "was 28 Nov"):
			level, sawShort = 1, true
		default:
			sawNone = true
		}
		if level < prev && w > 20 && prev != 3 {
			t.Fatalf("w=%d: suffix came back after being shortened (level %d after %d): %q", w, level, prev, got)
		}
		prev = level
		if level > 0 {
			// the title keeps at least the floor before the suffix is shown
			if i := strings.Index(got, " was "); i < 0 || lipgloss.Width(got[:i])-8-3 < minTitleForWas-1 {
				t.Fatalf("w=%d: title below the floor with a suffix: %q", w, got)
			}
		}
	}
	if !sawFull || !sawShort || !sawNone {
		t.Fatalf("expected all three suffix states over the sweep: full=%v short=%v none=%v", sawFull, sawShort, sawNone)
	}
	// a short title keeps the full suffix as soon as it fits
	short := Row{Title: "Bins", Done: true, Was: "was 28 Nov 09:45", WasShort: "was 28 Nov"}
	if got := rowText(short, 40, 0, false); !strings.Contains(got, "Bins was 28 Nov 09:45") {
		t.Fatalf("short title: %q", got)
	}
}

// A title shorter than the floor keeps itself whole; the suffix degrades full,
// short, none as the width shrinks and the row never changes width.
func TestWasSuffixWithAShortTitle(t *testing.T) {
	r := Row{Time: "10:30", Title: "Bins", Done: true, Was: "was 28 Nov 09:45", WasShort: "was 28 Nov"}
	prev := 2
	for w := 80; w >= 12; w-- {
		for _, cursor := range []bool{false, true} {
			if n := lipgloss.Width(RenderRow(th, r, w, TimeWidth, cursor)); n != w {
				t.Fatalf("w=%d cursor=%v: width %d", w, cursor, n)
			}
		}
		got := rowText(r, w, TimeWidth, false)
		level := 0
		switch {
		case strings.Contains(got, "was 28 Nov 09:45"):
			level = 2
		case strings.Contains(got, "was 28 Nov"):
			level = 1
		}
		if level > prev {
			t.Fatalf("w=%d: suffix grew back while narrowing: %q", w, got)
		}
		prev = level
		if level > 0 && (!strings.Contains(got, "Bins was") || strings.Contains(got, "…")) {
			t.Fatalf("w=%d: short title cut to fit a suffix: %q", w, got)
		}
	}
	if prev != 0 {
		t.Fatal("the suffix should be gone at the narrowest width")
	}
	if got := rowText(r, 40, TimeWidth, false); !strings.Contains(got, "Bins was 28 Nov 09:45") {
		t.Fatalf("roomy row: %q", got)
	}
	if got := rowText(r, 36, TimeWidth, false); !strings.Contains(got, "Bins was 28 Nov ") || strings.Contains(got, "09:45") {
		t.Fatalf("mid width should use the short suffix: %q", got)
	}
}
