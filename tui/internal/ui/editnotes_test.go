package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/screens"
)

// ---- edit: notes as an in-app editor -------------------------------------------------

var (
	keyCtrlS = tea.KeyMsg{Type: tea.KeyCtrlS}
	keyUp    = tea.KeyMsg{Type: tea.KeyUp}
	keyDown  = tea.KeyMsg{Type: tea.KeyDown}
)

func press5(m Model, ks ...tea.KeyMsg) (Model, tea.Cmd) {
	var cmd tea.Cmd
	for _, k := range ks {
		next, c := m.Update(k)
		m, cmd = next.(Model), c
	}
	return m, cmd
}

func paste(m Model, s string) Model {
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s), Paste: true})
	return next.(Model)
}

// editingNotes opens Edit on a1 (which has notes) with the notes stop focused.
func editingNotes(t *testing.T, fw *fakeWriter) Model {
	t.Helper()
	m := editing(t, fw, withNotes, "a1", "")
	m, _ = do(m, "tab", "tab", "tab", "tab")
	if m.edit.Field() != screens.QAFieldNotes {
		t.Fatalf("notes not focused: field %v", m.edit.Field())
	}
	return m
}

func TestTypingIntoNotesAndSavingSendsThem(t *testing.T) {
	fw := &fakeWriter{}
	m := editingNotes(t, fw)
	m = typ(m, " EXTRA")
	if got := m.edit.Notes(); got != lightSwitchNotes+" EXTRA" {
		t.Fatalf("notes %q", got)
	}
	if v := view(m); !strings.Contains(v, "spare switch in the hall cupboard EXTRA") {
		t.Errorf("not shown:\n%s", v)
	}
	m = go5(m, "ctrl+s")
	if got := lastCall(t, fw); !reflect.DeepEqual(got.patch, map[string]any{"notes": lightSwitchNotes + " EXTRA"}) {
		t.Errorf("patch %#v", got.patch)
	}
	if m.screen == ScreenEdit {
		t.Error("still editing after ctrl+s")
	}
}

func TestEnterIsANewlineInNotesAndSavesElsewhere(t *testing.T) {
	fw := &fakeWriter{}
	m := editingNotes(t, fw)
	m, cmd := do(m, "enter")
	if cmd != nil || fw.n() != 0 || m.screen != ScreenEdit {
		t.Fatalf("enter on notes: cmd %v writes %d screen %v", cmd != nil, fw.n(), m.screen)
	}
	m = typ(m, "next")
	if got := m.edit.Notes(); got != lightSwitchNotes+"\nnext" {
		t.Errorf("notes %q", got)
	}
	// on another field enter still saves
	m, _ = do(m, "tab") // title
	m = go5(m, "enter")
	if got := lastCall(t, fw); !reflect.DeepEqual(got.patch, map[string]any{"notes": lightSwitchNotes + "\nnext"}) {
		t.Errorf("patch %#v", got.patch)
	}
}

func TestCtrlSSavesFromTitleAndFromNotes(t *testing.T) {
	fw := &fakeWriter{}
	m := editing(t, fw, withNotes, "a1", "")
	m = typ(m, "!")
	m = go5(m, "ctrl+s")
	if got := lastCall(t, fw); !reflect.DeepEqual(got.patch, map[string]any{"title": "Fix light switch!"}) {
		t.Errorf("from title: %#v", got.patch)
	}
	fw = &fakeWriter{}
	m = editingNotes(t, fw)
	m = go5(typ(m, "?"), "ctrl+s")
	if got := lastCall(t, fw); !reflect.DeepEqual(got.patch, map[string]any{"notes": lightSwitchNotes + "?"}) {
		t.Errorf("from notes: %#v", got.patch)
	}
	// from a chip row too
	fw = &fakeWriter{}
	m = editing(t, fw, withNotes, "a1", "")
	m, _ = do(m, "tab", "right", "space")
	m = go5(m, "ctrl+s")
	if fw.n() != 1 {
		t.Errorf("from the for row: %d writes", fw.n())
	}
}

func TestCtrlSChecksTheTitleLikeEnter(t *testing.T) {
	fw := &fakeWriter{}
	m := editingNotes(t, fw)
	m, _ = do(m, "tab") // title
	for i := 0; i < 20; i++ {
		m, _ = do(m, "backspace")
	}
	m, _ = do(m, "tab", "tab", "tab", "tab")
	m, cmd := do(m, "ctrl+s")
	if cmd != nil || fw.n() != 0 || m.screen != ScreenEdit || m.edit.Field() != screens.QAFieldTitle {
		t.Fatalf("empty title: field %v screen %v writes %d", m.edit.Field(), m.screen, fw.n())
	}
	if !strings.Contains(view(m), "title required") {
		t.Errorf("no message:\n%s", view(m))
	}
	// focus left the notes: letters go to the title now
	m = typ(m, "Z")
	if m.edit.Title() != "Z" || m.edit.Notes() != lightSwitchNotes {
		t.Errorf("title %q notes %q", m.edit.Title(), m.edit.Notes())
	}
}

func TestTabAndShiftTabLeaveNotes(t *testing.T) {
	m := editingNotes(t, &fakeWriter{})
	m, _ = do(m, "tab")
	if m.edit.Field() != screens.QAFieldTitle || strings.Contains(m.edit.Notes(), "\t") || m.edit.Notes() != lightSwitchNotes {
		t.Errorf("tab: field %v notes %q", m.edit.Field(), m.edit.Notes())
	}
	m, _ = do(m, "shift+tab")
	if m.edit.Field() != screens.QAFieldNotes {
		t.Fatalf("shift+tab to notes: %v", m.edit.Field())
	}
	m, _ = do(m, "shift+tab")
	if m.edit.Field() == screens.QAFieldNotes || m.edit.Notes() != lightSwitchNotes {
		t.Errorf("shift+tab: field %v notes %q", m.edit.Field(), m.edit.Notes())
	}
	// typing no longer reaches the notes
	m = typ(m, "x")
	if m.edit.Notes() != lightSwitchNotes {
		t.Errorf("blurred editor took keys: %q", m.edit.Notes())
	}
}

func TestEscCancelsAndDiscardsTypedNotes(t *testing.T) {
	fw := &fakeWriter{}
	m := editingNotes(t, fw)
	m = typ(m, " junk")
	m, cmd := do(m, "esc")
	if cmd != nil || fw.n() != 0 || m.screen != ScreenTask {
		t.Fatalf("esc: %v %d writes", m.screen, fw.n())
	}
	if tk, _ := taskIn(m, "a1"); tk.Notes != lightSwitchNotes {
		t.Errorf("task notes %q", tk.Notes)
	}
	m, _ = do(m, "e")
	if m.edit.Notes() != lightSwitchNotes {
		t.Errorf("reopened with %q", m.edit.Notes())
	}
}

func TestArrowsHomeEndBackspaceInNotes(t *testing.T) {
	fw := &fakeWriter{}
	m := editing(t, fw, setTask(domain.Task{ID: "n1", Title: "Notes task", Assignee: []string{"m1"}, CreatedBy: "m1",
		Notes: "one\ntwo", Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen}), "n1", "")
	for i := 0; i < 6 && m.edit.Field() != screens.QAFieldNotes; i++ {
		m, _ = do(m, "tab")
	}
	if m.edit.Field() != screens.QAFieldNotes {
		t.Fatalf("field %v", m.edit.Field())
	}
	m, _ = press5(m, keyUp, tea.KeyMsg{Type: tea.KeyHome})
	m = typ(m, ">")
	m, _ = press5(m, tea.KeyMsg{Type: tea.KeyEnd})
	m = typ(m, "<")
	m, _ = press5(m, keyDown, tea.KeyMsg{Type: tea.KeyEnd})
	m = typ(m, "!")
	m, _ = do(m, "backspace", "backspace")
	m, _ = press5(m, tea.KeyMsg{Type: tea.KeyLeft})
	m = typ(m, "-")
	if got := m.edit.Notes(); got != ">one<\nt-w" {
		t.Errorf("notes %q", got)
	}
}

func TestCtrlEOpensTheEditorWithTheCurrentContentsAndTheResultReplacesIt(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("EDITOR", "true")
	m := editingNotes(t, &fakeWriter{})
	m = typ(m, " typed")
	m, cmd := do(m, "ctrl+e")
	if cmd == nil || m.screen != ScreenEdit {
		t.Fatalf("ctrl+e: %v %v", cmd != nil, m.screen)
	}
	files := globNotes(t, tmp)
	if len(files) != 1 {
		t.Fatalf("temp files %v", files)
	}
	if got := readFile(t, files[0]); got != lightSwitchNotes+" typed\n" {
		t.Errorf("editor got %q", got)
	}
	if err := writeFile(files[0], "from the editor\nline two\n"); err != nil {
		t.Fatal(err)
	}
	next, _ := m.Update(editorFinishedMsg{path: files[0]})
	m = next.(Model)
	if m.edit.Notes() != "from the editor\nline two" || m.edit.Field() != screens.QAFieldNotes {
		t.Errorf("notes %q field %v", m.edit.Notes(), m.edit.Field())
	}
	// the cursor is at the end: typing appends
	m = typ(m, "!")
	if m.edit.Notes() != "from the editor\nline two!" {
		t.Errorf("notes %q", m.edit.Notes())
	}
}

func TestPastedEscapeSequencesAreSanitisedOnSaveAndRender(t *testing.T) {
	fw := &fakeWriter{}
	m := editingNotes(t, fw)
	m = paste(m, "\n\x1b]52;c;QQ==\x07evil \x1b[2Jtext\r\nnext\tline\x00")
	if v := view(m); strings.ContainsRune(v, 0x1b) || strings.ContainsRune(v, 0x07) || strings.ContainsRune(v, 0) {
		t.Errorf("control characters in the render: %q", v)
	}
	if m.edit.Field() != screens.QAFieldNotes {
		t.Fatal("paste moved focus")
	}
	raw := m.View()
	if strings.Contains(raw, "\x1b]") || strings.Contains(raw, "\x1b[2J") {
		t.Errorf("escape sequence reached the screen: %q", raw)
	}
	m = go5(m, "ctrl+s")
	got, _ := lastCall(t, fw).patch["notes"].(string)
	if strings.ContainsAny(got, "\x1b\x07\x00\r") || !strings.Contains(got, "evil") || !strings.Contains(got, "text\nnext") {
		t.Errorf("saved %q", got)
	}
	// a paste keeps its newlines and does not save
	if fw.n() != 1 {
		t.Errorf("%d writes", fw.n())
	}
}

func TestUnfocusedPreviewShowsTheEditedText(t *testing.T) {
	m := editingNotes(t, &fakeWriter{})
	m = typ(m, " EDITED")
	m, _ = do(m, "tab")
	if m.edit.Field() == screens.QAFieldNotes {
		t.Fatal("still on notes")
	}
	if v := view(m); !strings.Contains(v, "hall cupboard EDITED") {
		t.Errorf("preview lacks the edit:\n%s", v)
	}
}

func TestEditNotesFooterAndHints(t *testing.T) {
	m := editingNotes(t, &fakeWriter{})
	if f := strings.TrimSpace(lastLine(m)); f != "enter newline  ctrl+s save  ctrl+e $EDITOR  tab next  esc cancel" {
		t.Errorf("footer %q", f)
	}
	if v := view(m); !strings.Contains(v, "ctrl+s save") {
		t.Errorf("no corner hint:\n%s", v)
	}
	m, _ = do(m, "tab")
	if f := lastLine(m); strings.Contains(f, "ctrl+s") || !strings.Contains(f, "enter save") {
		t.Errorf("title footer %q", f)
	}
	if v := view(m); !strings.Contains(v, "enter save") {
		t.Errorf("title corner hint:\n%s", v)
	}
}

func TestReloadWhileEditingKeepsTypedNotes(t *testing.T) {
	m := editingNotes(t, &fakeWriter{})
	m = typ(m, " typed")
	m = m.sync()
	next, _ := m.Update(tea.WindowSizeMsg{Width: 70, Height: 20})
	m = next.(Model)
	if m.edit.Notes() != lightSwitchNotes+" typed" || m.edit.Field() != screens.QAFieldNotes {
		t.Errorf("notes %q", m.edit.Notes())
	}
	// a reload of the same tasks keeps the form as typed
	next, _ = m.Update(tasksLoadedMsg(Data{Tasks: m.tasks, Members: m.members, Household: m.household}))
	if mm, ok := next.(Model); ok {
		m = mm
	}
	if m.screen != ScreenEdit || m.edit.Notes() != lightSwitchNotes+" typed" {
		t.Errorf("after reload: %v %q", m.screen, m.edit.Notes())
	}
}

func TestEditNotesLayoutSweep(t *testing.T) {
	if testing.Short() {
		t.Skip("exhaustive layout sweep: runs without -short")
	}
	long := all(withNotes, func(d *Data) {
		for i := range d.Tasks {
			if d.Tasks[i].ID == "a1" {
				d.Tasks[i].Notes += "\n\n" + longNotes(30) + strings.Repeat("wordy ", 40)
			}
		}
	})
	widths := append(append([]int{}, sweepWidths...), 160)
	for _, w := range widths {
		for _, h := range sweepHeights() {
			m := newW5(t, w, h, &fakeWriter{}, long)
			m = cursorTo(t, m, "a1")
			m, _ = do(m, "enter", "e", "tab", "tab", "tab", "tab")
			m = typ(m, " end¶")
			m, _ = press5(m, tea.KeyMsg{Type: tea.KeyLeft}) // the cursor sits on the last character
			v := view(m)
			label := fmt.Sprintf("notes focused %dx%d", w, h)
			frameOK(t, label, v, w, h)
			if strings.Contains(v, "notes") && !strings.Contains(v, "¶") {
				t.Errorf("%s: the cursor's line is not in view:\n%s", label, v)
			}
			// cursor movement and a resize keep it visible
			next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h + 1})
			m = next.(Model)
			v = view(m)
			frameOK(t, label+" resized", v, w, h+1)
			if strings.Contains(v, "notes") && !strings.Contains(v, "¶") {
				t.Errorf("%s resized: the cursor's line is not in view:\n%s", label, v)
			}
			// moving up and back down keeps frames intact
			m, _ = press5(m, keyUp, keyUp, keyDown)
			frameOK(t, label+" moved", view(m), w, h+1)
			if t.Failed() {
				return
			}
		}
	}
}

func TestEditNotesGoldens(t *testing.T) {
	for _, sz := range [][2]int{{60, 24}, {80, 24}} {
		m := newW5(t, sz[0], sz[1], &fakeWriter{}, withNotes)
		m = openTaskScreen(t, m, "a1")
		m, _ = do(m, "e", "tab", "tab", "tab", "tab")
		m = typ(m, " Typed")
		golden(t, fmt.Sprintf("edit_notes_%dx%d.golden", sz[0], sz[1]), view(m))
	}
}

func globNotes(t *testing.T, dir string) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "vandag-notes-*.md"))
	return files
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestBareCRIsANewlineEverywhere(t *testing.T) {
	fw := &fakeWriter{}
	m := editingNotes(t, fw)
	for _, in := range []string{"a\rb", "a\r\nb"} {
		m = paste(m, "\n"+in)
		if v := view(m); !strings.Contains(v, "a") || !strings.Contains(m.edit.Notes(), "\na\nb") {
			t.Errorf("%q: notes %q", in, m.edit.Notes())
		}
	}
	m = go5(m, "ctrl+s")
	got, _ := lastCall(t, fw).patch["notes"].(string)
	if !strings.HasSuffix(got, "\na\nb\na\nb") {
		t.Errorf("saved %q", got)
	}
	if ls := screens.PreviewLinesForTest("p\rq"); len(ls) != 2 {
		t.Errorf("preview %q", ls)
	}
}

func TestEditOtherTaskAfterEscShowsItsOwnNotes(t *testing.T) {
	fw := &fakeWriter{}
	other := domain.Task{ID: "o1", Title: "Other", Assignee: []string{"m1"}, CreatedBy: "m1", Notes: "other notes",
		Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen}
	m := newW5(t, 100, 30, fw, all(withNotes, setTask(other)))
	m = cursorTo(t, m, "a1")
	m, _ = do(m, "enter", "e", "tab", "tab", "tab", "tab")
	m = typ(m, " typed")
	m, _ = do(m, "esc", "esc")
	m = cursorTo(t, m, "o1")
	m, _ = do(m, "enter", "e")
	if m.screen != ScreenEdit || m.edit.Notes() != "other notes" {
		t.Fatalf("screen %v notes %q", m.screen, m.edit.Notes())
	}
	m = go5(m, "ctrl+s")
	if fw.n() != 0 {
		t.Errorf("%d writes", fw.n())
	}
	if tk, _ := taskIn(m, "a1"); tk.Notes != lightSwitchNotes {
		t.Errorf("a1 notes %q", tk.Notes)
	}
}

func TestUntouchedOddServerNotesSendNoNotesKey(t *testing.T) {
	for name, notes := range map[string]string{"tabs": "a\tb\n\tc", "crlf": "a\r\nb\r\n", "bare cr": "a\rb", "control": "a\x07b\x1b[2Jc\x00"} {
		fw := &fakeWriter{}
		m := editing(t, fw, setTask(domain.Task{ID: "odd", Title: "Odd", Assignee: []string{"m1"}, CreatedBy: "m1", Notes: notes,
			Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen}), "odd", "")
		m = typ(m, "!") // change the title only
		m = go5(m, "ctrl+s")
		got := lastCall(t, fw).patch
		if _, has := got["notes"]; has || got["title"] != "Odd!" {
			t.Errorf("%s: patch %#v", name, got)
		}
	}
}

func TestEditorFailureKeepsTypedNotesAndSendsNothing(t *testing.T) {
	fw := &fakeWriter{}
	m := editingNotes(t, fw)
	m = typ(m, " unsaved")
	next, _ := m.Update(editorFinishedMsg{path: tempNotes(t, "other"), err: errors.New("exit status 1")})
	m = next.(Model)
	if m.edit.Notes() != lightSwitchNotes+" unsaved" || fw.n() != 0 {
		t.Errorf("notes %q writes %d", m.edit.Notes(), fw.n())
	}
	m = go5(m, "ctrl+s")
	if got := lastCall(t, fw).patch["notes"]; got != lightSwitchNotes+" unsaved" {
		t.Errorf("saved %v", got)
	}
}

func TestPastedTabSavesAsFourSpaces(t *testing.T) {
	fw := &fakeWriter{}
	m := editingNotes(t, fw)
	m = paste(m, "\n\tx")
	m = go5(m, "ctrl+s")
	if got, _ := lastCall(t, fw).patch["notes"].(string); !strings.HasSuffix(got, "\n    x") || strings.Contains(got, "\t") {
		t.Errorf("saved %q", got)
	}
}

func TestViewIsRepeatableAndDoesNotMoveTheEditor(t *testing.T) {
	m := editingNotes(t, &fakeWriter{})
	m = paste(m, "\n"+longNotes(30))
	m, _ = press5(m, keyUp, keyUp, keyUp)
	v1 := m.View()
	n1 := m.edit.Notes()
	v2 := m.View()
	if v1 != v2 || m.edit.Notes() != n1 {
		t.Errorf("View changed between calls:\n%s\n---\n%s", v1, v2)
	}
	// and a typed key lands where the cursor was shown
	m = typ(m, "Q")
	if v := view(m); !strings.Contains(v, "Q") {
		t.Errorf("typed key not visible:\n%s", v)
	}
}
