package domain

import "strings"

// SanitizeText makes server-supplied text safe to draw in a terminal. It
// removes ESC (and with it every escape sequence's introducer: OSC 52
// clipboard writes, OSC 0 titles, CSI screen clears), the other C0 controls
// (BEL, BS, ...) except \n and \t, DEL, the C1 range U+0080-U+009F (which
// includes the 8-bit CSI and OSC introducers) and CR. CRLF becomes LF and a
// lone CR is dropped. All other Unicode (emoji, CJK, combining marks) is
// kept. Note that the body of a removed sequence ("]52;c;...") is left as
// harmless plain text.
func SanitizeText(s string) string {
	clean := true
	for _, r := range s {
		if badRune(r) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !badRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func badRune(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true // C0 (incl. ESC and CR), DEL, C1
	}
	return false
}

// SanitizeTask sanitises the text fields of a task.
func SanitizeTask(t Task) Task {
	t.Title = SanitizeText(t.Title)
	t.Notes = SanitizeText(t.Notes)
	return t
}

// SanitizeTasks returns sanitised copies.
func SanitizeTasks(ts []Task) []Task {
	out := make([]Task, len(ts))
	for i, t := range ts {
		out[i] = SanitizeTask(t)
	}
	return out
}

// SanitizeMembers returns sanitised copies.
func SanitizeMembers(ms []Member) []Member {
	out := make([]Member, len(ms))
	for i, m := range ms {
		m.Name = SanitizeText(m.Name)
		m.Initial = SanitizeText(m.Initial)
		m.Color = SanitizeText(m.Color)
		out[i] = m
	}
	return out
}

// SanitizeHousehold sanitises the household's text fields.
func SanitizeHousehold(h Household) Household {
	h.Name = SanitizeText(h.Name)
	h.Timezone = SanitizeText(h.Timezone)
	return h
}
