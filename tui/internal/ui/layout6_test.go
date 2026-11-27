package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"vandag/tui/internal/domain"
)

// sweepSizes always includes widths 20, 40, 60, 80 and 120 and heights 6-30.
// -short samples the heights (and fewer extra widths); the default run does
// every height and more widths.
func sweepSizes(short bool) (ws, hs []int) {
	ws = []int{20, 40, 60, 80, 120}
	if short {
		return ws, []int{6, 7, 9, 10, 12, 15, 20, 24, 30}
	}
	ws = append(ws, 21, 24, 28, 33, 47, 55, 65, 70, 75, 90, 100, 140)
	for h := 6; h <= 30; h++ {
		hs = append(hs, h)
	}
	return
}

type scene struct {
	name string
	set  func(t *testing.T, w, h int) Model
	// cursorFrom is the smallest height at which the cursor bar must be visible (0 = no check).
	cursorFrom int
}

func scenes() []scene {
	all := func(edit func(*Data), seq ...string) func(t *testing.T, w, h int) Model {
		return func(t *testing.T, w, h int) Model {
			m := newS6(t, noon, w, h, &fakeWriter{}, nil, edit)
			return typeSeq(go5(m, "A"), seq)
		}
	}
	both := func(d *Data) { manyTasks(d); twoNew(d) }
	return []scene{
		{"all", all(nil), 12},
		{"all-many", all(manyTasks), 12},
		{"all-many-scrolled", all(manyTasks, "G", "k", "k"), 12},
		{"all-filter-typing", all(nil, "/", "~a"), 12},
		{"all-filter-typing-empty", all(nil, "/", "~zzz"), 0},
		{"all-filter-typing-blank", all(nil, "/"), 12},
		{"all-filter-applied", all(nil, "/", "~a", "enter"), 12},
		{"all-filter-long", all(manyTasks, "/", "~day +1", "enter", "j"), 12},
		{"all-quickadd", all(nil, "a"), 0},
		{"all-badge", all(both), 12},
		{"updates", func(t *testing.T, w, h int) Model {
			return go5(newS6(t, noon, w, h, &fakeWriter{}, nil, twoNew), "u")
		}, 10},
		{"updates-many", func(t *testing.T, w, h int) Model {
			many := func(d *Data) {
				twoNew(d)
				for i := 0; i < 15; i++ {
					d.Tasks = append(d.Tasks, fixtureNew(i))
				}
			}
			return go5(newS6(t, noon, w, h, &fakeWriter{}, nil, many), "u", "G", "j", "j", "k")
		}, 10},
		{"updates-empty", func(t *testing.T, w, h int) Model {
			return go5(newS6(t, noon, w, h, nil, nil, nil), "u")
		}, 0},
		{"help", func(t *testing.T, w, h int) Model { return go5(newS6(t, noon, w, h, nil, nil, nil), "?") }, 0},
		{"help-scrolled", func(t *testing.T, w, h int) Model {
			return go5(newS6(t, noon, w, h, nil, nil, nil), "?", "G", "k")
		}, 0},
		{"help-over-all", func(t *testing.T, w, h int) Model { return go5(newS6(t, noon, w, h, nil, nil, twoNew), "A", "?") }, 0},
		{"today-badge", func(t *testing.T, w, h int) Model { return newS6(t, noon, w, h, nil, nil, twoNew) }, 0},
		{"inbox-badge", func(t *testing.T, w, h int) Model { return go5(newS6(t, noon, w, h, nil, nil, twoNew), "3") }, 0},
	}
}

func fixtureNew(i int) (tk domain.Task) {
	return domain.Task{ID: fmt.Sprintf("n%02d", i), Title: fmt.Sprintf("A newly added thing number %d with a long-ish title", i),
		Assignee: []string{"m1"}, CreatedBy: "m2", Created: fmt.Sprintf("2025-11-2%d 0%d:00:00.000Z", 3+i%3, i%9), Status: "open"}
}

// typeSeq plays keys: "~text" types text rune by rune, anything else is a key.
func typeSeq(m Model, seq []string) Model {
	for _, k := range seq {
		if strings.HasPrefix(k, "~") {
			m = typ(m, k[1:])
			continue
		}
		m = go5(m, k)
	}
	return m
}

func TestStep6LayoutSweep(t *testing.T) {
	ws, hs := sweepSizes(testing.Short())
	for _, sc := range scenes() {
		for _, w := range ws {
			for _, h := range hs {
				m := sc.set(t, w, h)
				v := view(m)
				ls := strings.Split(v, "\n")
				if len(ls) != h {
					t.Fatalf("%s %dx%d: %d lines, want %d:\n%s", sc.name, w, h, len(ls), h, v)
				}
				for i, l := range ls {
					if n := lipgloss.Width(l); n > w {
						t.Fatalf("%s %dx%d: line %d is %d wide: %q", sc.name, w, h, i, n, l)
					}
				}
				if sc.cursorFrom > 0 && h >= sc.cursorFrom && w >= 20 && !strings.Contains(v, "┃") {
					t.Fatalf("%s %dx%d: the cursor is off screen:\n%s", sc.name, w, h, v)
				}
				// the raw output stays within the same bounds (no stray escape sequences)
				for _, l := range strings.Split(m.View(), "\n") {
					if lipgloss.Width(l) > w {
						t.Fatalf("%s %dx%d: styled line %d wide", sc.name, w, h, lipgloss.Width(l))
					}
				}
			}
		}
	}
}

// Keys on a short, narrow terminal never break the height either.
func TestStep6KeysKeepTheLayoutExact(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {40, 12}, {20, 6}, {120, 30}} {
		for _, seq := range [][]string{
			{"A", "j", "j", "G", "g", "k"}, {"A", "/", "~t", "j", "enter", "esc"}, {"A", "/", "~qqq", "esc", "esc"},
			{"u", "j", "c", "esc"}, {"u", "enter", "esc", "esc"}, {"?", "j", "G", "g", "?"}, {"A", "?", "esc", "u", "esc", "A"},
			{"A", "enter", "esc", "e", "esc"}, {"3", "A", "u", "esc"}, {"A", "a", "esc", "2", "A"},
		} {
			m := newS6(t, noon, sz[0], sz[1], &fakeWriter{}, nil, func(d *Data) { manyTasks(d); twoNew(d) })
			m = typeSeq(m, seq)
			ls := strings.Split(view(m), "\n")
			if len(ls) != sz[1] {
				t.Errorf("%dx%d after %v: %d lines", sz[0], sz[1], seq, len(ls))
			}
			for _, l := range ls {
				if lipgloss.Width(l) > sz[0] {
					t.Errorf("%dx%d after %v: %q too wide", sz[0], sz[1], seq, l)
				}
			}
		}
	}
}

func TestGoldenStep6(t *testing.T) {
	m := newS6(t, noon, 80, 24, &fakeWriter{}, nil, twoNew)
	golden(t, "today_80x24_new.golden", view(m))
	golden(t, "alltasks_80x24.golden", view(go5(m, "A")))
	golden(t, "alltasks_80x24_filter.golden", view(typeSeq(go5(m, "A"), []string{"/", "~ta"})))
	golden(t, "updates_80x24.golden", view(go5(m, "u")))
	golden(t, "help_80x24.golden", view(go5(m, "?")))
	golden(t, "help_60x24.golden", view(go5(newS6(t, noon, 60, 24, nil, nil, twoNew), "?")))
}
