package screens

import (
	"strings"
	"testing"
)

func TestPrintable(t *testing.T) {
	for in, want := range map[string]bool{
		"Home": true, "a": true, strings.Repeat("é", 64): true,
		"": false, strings.Repeat("a", 65): false, "two\nlines": false, "tab\there": false,
		"bell\x07": false, "esc\x1b[2J": false, "nul\x00": false,
	} {
		if got := printable(in); got != want {
			t.Errorf("printable(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestDefaultName(t *testing.T) {
	taken := map[string]bool{"home": true, "home-2": true}
	free := func(n string) bool { return taken[n] }
	for in, want := range map[string]string{
		"Home": "home-3", "Our House": "our-house", "": "", "   ": "", "!!!": "space",
	} {
		if got := DefaultName(in, free); got != want {
			t.Errorf("DefaultName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestContextColumnsLineUp(t *testing.T) {
	got := contextColumns([]ContextRow{
		{Name: "default", Kind: "server", Server: "https://pb.example.com"},
		{Name: "work", Kind: "local"},
		{Name: "bad\x1b[2J", Kind: "local"},
	})
	want := []string{
		"default  server  https://pb.example.com",
		"work     local",
		"bad[2J   local",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("columns:\n%q\nwant\n%q", got, want)
	}
}
