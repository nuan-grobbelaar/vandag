package style

import "testing"

func TestThemes(t *testing.T) {
	d, l := Dark(), Light()
	if !d.Dark || l.Dark {
		t.Fatal("Dark flag wrong")
	}
	for name, c := range map[string][2]string{
		"bg": {string(d.BG), "#121212"}, "fg": {string(d.FG), "#e8e6e1"}, "dim": {string(d.Dim), "#8a8a8a"},
		"line": {string(d.Line), "#3a3a3a"}, "accent": {string(d.Accent), "#f3dc7f"}, "late": {string(d.Late), "#e0785a"},
		"cursorBg": {string(d.CursorBG), "#1e1d19"}, "done": {string(d.DoneFG), "#6a6a6a"},
	} {
		if c[0] != c[1] {
			t.Errorf("dark %s = %s, want %s (§6)", name, c[0], c[1])
		}
	}
	if l.BG != "#f0eee9" || l.FG != "#111111" {
		t.Fatalf("light palette should be paper/ink: %+v", l)
	}
	if Detect() == nil {
		t.Fatal("Detect returned nil")
	}
}
