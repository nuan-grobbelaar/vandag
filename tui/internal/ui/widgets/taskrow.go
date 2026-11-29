package widgets

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"vandag/tui/internal/ui/style"
)

// Row is everything a task row shows. It is plain data so the widget has no
// dependency on domain logic; screens fill it from the domain functions.
//
// Why a plain function and not a list.ItemDelegate: the Today list is short
// (a day's tasks), has no filtering, paging or status bar, and its height is
// dictated by the surrounding layout. bubbles' list.Model would bring all of
// that chrome (which has to be switched off piece by piece) plus its own
// pagination, while the screen needs exactly "cursor index, scroll offset,
// clamp". A tiny custom list is simpler and renders to an exact width. If
// All tasks later needs built-in filtering (§5.3), that screen can wrap this
// same RenderRow in a delegate.
type Row struct {
	Time     string // time column: "HH:mm", or a short date ("28 Nov") for an open late task; "" for an anytime task
	TimeLate bool   // the time column is a late date: coral instead of dim
	Title    string
	Done     bool
	Was      string // coral "was 28 Nov 09:45" right after the title of a task ticked late today
	WasShort string // the same without the time ("was 28 Nov"), used when Was does not fit; "" = none
	Progress string // "2/3"
	Syncing  bool   // queued write: "SYNC"
	Observer string // watching-drawer label (assignee / INBOX) in place of the checkbox
	Meta     string // dim text before the badges (the Inbox's due date)
	Chip     string // accent action chip after the badges ("c CLAIM"), cursor rows only
	NoCheck  bool   // draw no checkbox (Inbox rows: you claim first)
	NextUp   bool   // the day's next undone task: accent bar on the left edge, accent time and title
}

const (
	checkOpen = "[ ]"
	checkDone = "[x]"
	// TimeWidth is the time column ("23:19", or a late date "28 Nov").
	TimeWidth = 6
	// minTitleForWas is how much of a title must stay visible before the "was
	// ..." suffix is shortened or dropped to make room (shorter titles count in full).
	minTitleForWas = 10
)

// RenderRow renders one row exactly width cells wide. timeW is the width of
// the time column (0 = none, otherwise TimeWidth), so a list mixing timed and
// anytime rows keeps its titles aligned. With cursor set, the row gets the
// CursorRow style: accent thick bar on the left edge and a lighter background.
//
//	 23:19  Fix light switch                 [ ]
//	 28 Nov Fix light switch                 [ ]
//	┃       Take Out Trash         2/3  SYNC  [x]
func RenderRow(th *style.Theme, r Row, width, timeW int, cursor bool) string {
	if width < 6 {
		width = 6
	}
	// Layout: [bar|space] [pad] content [pad]; the bar is the CursorRow's
	// left border (1 cell), so content is width-3 in both cases.
	cw := width - 3

	// Inside a cursor row every segment must carry the cursor background,
	// otherwise each segment's ANSI reset punches holes in it.
	seg := func(s lipgloss.Style) lipgloss.Style {
		if cursor {
			return s.Background(th.CursorBG)
		}
		return s
	}
	gap := seg(lipgloss.NewStyle()).Render("  ")

	// Right-hand side, built right to left: checkbox, badges.
	var rightParts []string
	rightW := 0
	add := func(text string, st lipgloss.Style) {
		if text == "" {
			return
		}
		if len(rightParts) > 0 {
			rightParts = append(rightParts, gap)
			rightW += 2
		}
		rightParts = append(rightParts, seg(st).Render(text))
		rightW += lipgloss.Width(text)
	}
	// Order left-to-right: meta, progress, SYNC, chip, then checkbox/observer.
	add(r.Meta, th.Muted)
	add(r.Progress, th.Muted)
	if r.Syncing {
		add("SYNC", th.Accented)
	}
	if r.Chip != "" {
		add(" "+r.Chip+" ", lipgloss.NewStyle().Background(th.Accent).Foreground(lipgloss.Color("#121212")).Bold(true))
	}
	switch {
	case r.NoCheck:
	case r.Observer != "":
		add(strings.ToUpper(r.Observer), th.Label)
	case r.Done:
		add(checkDone, th.Muted.Bold(true))
	default:
		add(checkOpen, th.Title)
	}
	right := strings.Join(rightParts, "")

	// Left-hand side: time column then title.
	timeCol := ""
	timeUsed := 0
	if timeW > 0 {
		timeStyle := th.Muted
		if r.NextUp {
			timeStyle = th.Accented
		}
		if r.TimeLate {
			timeStyle = th.LateBadge
		}
		timeCol = seg(timeStyle).Render(padRight(r.Time, timeW)) + gap
		timeUsed = timeW + 2
	}
	rightGap := 2 // gap before the right block
	titleAvail := cw - timeUsed - rightW - rightGap
	// A task ticked late keeps when it was due, in coral right after its
	// struck-through title. The title gives way first (down to a floor), then
	// the suffix loses its time, then it goes.
	was, suffixW := "", 0
	for _, cand := range []string{r.Was, r.WasShort} {
		if cand == "" {
			continue
		}
		if w := 1 + lipgloss.Width(cand); titleAvail-w >= min(lipgloss.Width(r.Title), minTitleForWas) {
			was, suffixW = cand, w
			break
		}
	}
	titleW := titleAvail - suffixW
	if titleW < 1 {
		titleW = 1
	}
	title := r.Title
	if lipgloss.Width(title) > titleW {
		title = ansi.Truncate(title, titleW, "…")
	}
	titleStyle := lipgloss.NewStyle().Foreground(th.FG)
	if r.Done {
		titleStyle = th.Done
	} else if r.NextUp {
		titleStyle = th.Accented
	}
	titleR := seg(titleStyle).Render(title)
	if was != "" {
		titleR += seg(lipgloss.NewStyle()).Render(" ") + seg(th.LateBadge).Render(was)
	}
	fill := cw - timeUsed - lipgloss.Width(title) - suffixW - rightW
	if fill < 0 {
		fill = 0
	}
	content := timeCol + titleR + seg(lipgloss.NewStyle()).Render(strings.Repeat(" ", fill)) + right
	// Last-resort clamp for absurdly narrow widths.
	if lipgloss.Width(content) > cw {
		content = ansi.Truncate(content, cw, "")
	}

	pad := seg(lipgloss.NewStyle()).Render(" ")
	if cursor {
		return th.CursorRow.Render(pad + content + pad)
	}
	lead := " "
	if r.NextUp { // the cursor row keeps its own (thick) edge
		lead = lipgloss.NewStyle().Foreground(th.Accent).Render("▌")
	}
	return lead + " " + content + " "
}

func padRight(s string, w int) string {
	if n := w - lipgloss.Width(s); n > 0 {
		return s + strings.Repeat(" ", n)
	}
	return s
}
