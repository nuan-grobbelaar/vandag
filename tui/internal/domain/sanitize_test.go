package domain

import (
	"strings"
	"testing"
)

func TestSanitizeText(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "Buy milk", "Buy milk"},
		{"OSC 52 clipboard", "a\x1b]52;c;aGk=\x07b", "a]52;c;aGk=b"},
		{"OSC 52 with ST", "a\x1b]52;c;aGk=\x1b\\b", "a]52;c;aGk=\\b"},
		{"OSC 0 title", "x\x1b]0;pwned\x07y", "x]0;pwnedy"},
		{"CSI clear", "x\x1b[2Jy", "x[2Jy"},
		{"BEL and BS", "a\x07b\x08c", "abc"},
		{"C1 CSI and OSC", "a\u009b2Jb\u009d0;x\u009cc", "a2Jb0;xc"},
		{"DEL", "a\x7fb", "ab"},
		{"newline and tab kept", "a\n\tb", "a\n\tb"},
		{"CRLF", "a\r\nb", "a\nb"},
		{"lone CR", "a\rb", "ab"},
		{"emoji", "Party 🎉👨‍👩‍👧", "Party 🎉👨‍👩‍👧"},
		{"CJK", "買い物 买东西", "買い物 买东西"},
		{"combining", "é ä", "é ä"},
		{"nbsp and latin-1 text kept", "a b é ü", "a b é ü"},
	}
	for _, c := range cases {
		if got := SanitizeText(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if got := SanitizeText(SanitizeText(c.in)); got != c.want {
			t.Errorf("%s: not idempotent: %q", c.name, got)
		}
	}
	if strings.ContainsRune(SanitizeText("\x1b[31m"), 0x1b) {
		t.Error("ESC survived")
	}
}

func TestSanitizeRecords(t *testing.T) {
	tk := SanitizeTask(Task{ID: "x\x1b", Title: "t\x1b]0;a\x07", Notes: "n\x1b[2J"})
	if tk.Title != "t]0;a" || tk.Notes != "n[2J" || tk.ID != "x\x1b" {
		t.Errorf("%+v", tk)
	}
	ms := SanitizeMembers([]Member{{Name: "N\x1b[2Ju", Initial: "\x1b"}})
	if ms[0].Name != "N[2Ju" || ms[0].Initial != "" {
		t.Errorf("%+v", ms)
	}
	h := SanitizeHousehold(Household{Name: "H\x07", Timezone: "Europe/Amsterdam\x1b"})
	if h.Name != "H" || h.Timezone != "Europe/Amsterdam" {
		t.Errorf("%+v", h)
	}
}
