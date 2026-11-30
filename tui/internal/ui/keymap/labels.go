package keymap

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/key"
)

// Label is how the first key of action is written (`esc`, `space`, `A`), or
// "" when the action is unbound. Screens use it for the key names they draw
// in headers and hints, so a rebound key shows up there too. A zero Map gives
// the defaults.
func (m Map) Label(action string) string {
	a, ok := Lookup(action)
	if !ok {
		return ""
	}
	ks := m.cfg.keysOf(a)
	if len(ks) == 0 {
		return ""
	}
	return DisplayKey(ks[0])
}

// PersonIndex says which person tab (0-based) msg selects, if any.
func (m Map) PersonIndex(msg fmt.Stringer) (int, bool) {
	if !m.Person.Enabled() {
		return 0, false
	}
	s := msg.String()
	for i := 0; i < m.tabs && i < len(m.persons); i++ {
		for _, k := range m.persons[i] {
			if k == s {
				return i, true
			}
		}
	}
	return 0, false
}

// lbl is the first key of b, as written in the footer.
func (m Map) lbl(b key.Binding) string {
	ks := b.Keys()
	if len(ks) == 0 {
		return ""
	}
	return DisplayKey(ks[0])
}

func (m Map) joinLbl(a, b key.Binding) string { return pairLabel(m.lbl(a), m.lbl(b)) }

func pairLabel(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "/" + b
}

func union(ls ...[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range ls {
		for _, k := range l {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	return out
}

func contains(l []string, k string) bool {
	for _, x := range l {
		if x == k {
			return true
		}
	}
	return false
}

func without(l []string, k string) []string {
	var out []string
	for _, x := range l {
		if x != k {
			out = append(out, x)
		}
	}
	return out
}

func at(l []string, i int) string {
	if i < len(l) {
		return DisplayKey(l[i])
	}
	return ""
}

// keepNamed is b with only its non-printable keys: the typed ones are text
// where a filter field has the focus.
func keepNamed(b key.Binding) key.Binding {
	var ks []string
	for _, k := range b.Keys() {
		if !IsPrintable(k) {
			ks = append(ks, k)
		}
	}
	nb := key.NewBinding()
	if len(ks) > 0 {
		nb.SetKeys(ks...)
	}
	nb.SetHelp(b.Help().Key, b.Help().Desc)
	return nb
}

// moveLabel writes the up/down keys: `j/k` in the footer, `j/k ↑/↓` on the
// Help screen (full).
func (m Map) moveLabel(full bool) string {
	dn, up := m.Down.Keys(), m.Up.Keys()
	dOther, uOther := without(dn, "down"), without(up, "up")
	var parts []string
	for i := 0; i < max(len(dOther), len(uOther)); i++ {
		parts = append(parts, pairLabel(at(dOther, i), at(uOther, i)))
		if !full {
			break
		}
	}
	arrows := ""
	switch hasD, hasU := contains(dn, "down"), contains(up, "up"); {
	case hasD && hasU:
		arrows = "↑/↓"
	case hasD:
		arrows = "↓"
	case hasU:
		arrows = "↑"
	}
	if arrows != "" && (full || len(parts) == 0) {
		parts = append(parts, arrows)
	}
	return strings.Join(parts, " ")
}

// personLabel is `1-3` for consecutive keys, else the keys with a slash.
func personLabel(firsts []string) string {
	switch len(firsts) {
	case 0:
		return ""
	case 1:
		return DisplayKey(firsts[0])
	}
	run := true
	for i, k := range firsts {
		if utf8.RuneCountInString(k) != 1 {
			run = false
			break
		}
		if i > 0 {
			p, _ := utf8.DecodeRuneInString(firsts[i-1])
			r, _ := utf8.DecodeRuneInString(k)
			if r != p+1 {
				run = false
				break
			}
		}
	}
	if run {
		return firsts[0] + "-" + firsts[len(firsts)-1]
	}
	var out []string
	for _, k := range firsts {
		out = append(out, DisplayKey(k))
	}
	return strings.Join(out, "/")
}

// finish rebuilds what depends on the keys: the person keys, the help labels
// of every binding and the footer's combined entries.
func (m *Map) finish(tabs int) {
	m.tabs = min(max(tabs, 1), 9)
	var pk, firsts []string
	for i := 0; i < m.tabs && i < len(m.persons); i++ {
		pk = append(pk, m.persons[i]...)
		if len(m.persons[i]) > 0 {
			firsts = append(firsts, m.persons[i][0])
		}
	}
	m.Person.SetKeys(pk...)
	if len(pk) == 0 {
		m.Person.SetKeys()
	}
	m.Person.SetHelp(personLabel(firsts), "person")

	for _, b := range []*key.Binding{&m.Help, &m.Quit, &m.Toggle, &m.Claim, &m.Watching, &m.Tomorrow, &m.Back, &m.Add,
		&m.Open, &m.Edit, &m.All, &m.Updates, &m.Filter, &m.Delete, &m.Yes, &m.No, &m.FilterKeep, &m.FilterClear,
		&m.FilterOff, &m.MarkSeenBack, &m.HelpEsc, &m.openFooter, &m.ConnEnter, &m.ConnBack, &m.Account,
		&m.AcctSwitch, &m.AcctSignOut, &m.AcctChoose, &m.AcctYes, &m.AcctNo, &m.EditNotes, &m.EditSave,
		&m.QANext, &m.QAPrev, &m.QAToggle, &m.QASave, &m.QACancel, &m.QADayUp, &m.QADayDown, &m.QAWeekUp,
		&m.QAWeekDown, &m.QARepeat} {
		b.SetHelp(m.lbl(*b), b.Help().Desc)
	}

	// Combined entries: their keys only say whether they are on.
	set := func(b *key.Binding, ks []string, label, desc string) {
		b.SetKeys(ks...)
		if len(ks) == 0 {
			b.SetKeys()
		}
		b.SetHelp(label, desc)
	}
	move := m.moveLabel(false)
	set(&m.moveHelp, union(m.Down.Keys(), m.Up.Keys()), move, "move")
	set(&m.scrollHelp, union(m.Down.Keys(), m.Up.Keys()), move, "scroll notes")
	set(&m.HelpScroll, union(m.Down.Keys(), m.Up.Keys()), move, "scroll")
	both := pairLabel(m.lbl(m.Top), m.lbl(m.Bot))
	set(&m.topBotHelp, union(m.Top.Keys(), m.Bot.Keys()), both, "top/bottom")
	set(&m.drawersHelp, union(m.Watching.Keys(), m.Tomorrow.Keys()), m.joinLbl(m.Watching, m.Tomorrow), "drawers")
	set(&m.qaChangeHelp, union(m.QALeft.Keys(), m.QARight.Keys()),
		pairLabel(glyphKey(first(m.QALeft.Keys())), glyphKey(first(m.QARight.Keys()))), "change")
	set(&m.ConnMove, union(m.ConnNext.Keys(), m.ConnPrev.Keys()), m.lbl(m.ConnNext), "contexts")
}

func first(l []string) string {
	if len(l) == 0 {
		return ""
	}
	return l[0]
}
