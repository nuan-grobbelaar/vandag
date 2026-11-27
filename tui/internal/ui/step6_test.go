package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"vandag/tui/internal/domain"
)

const evil = "x\x1b]52;c;aGVsbG8=\x07y\x1b]0;pwned\x07z\x1b[2Jw\u009b2J"

func noEscapes(t *testing.T, label, raw string) {
	t.Helper()
	for _, bad := range []string{"\x1b]", "\x1b[2J", "\x07", "\u009b", "\u009d", "\x1b\\"} {
		if strings.Contains(raw, bad) {
			t.Errorf("%s: raw view contains %q", label, bad)
		}
	}
}

func evilData(d *Data) {
	for i := range d.Tasks {
		switch d.Tasks[i].ID {
		case "a1", "i1":
			d.Tasks[i].Title += evil
			d.Tasks[i].Notes = "n" + evil + "\n**b**"
		}
	}
	d.Members[1].Name += evil
	d.Household.Name += evil
}

func TestTerminalControlSequencesInDataNeverReachTheView(t *testing.T) {
	fw := &fakeWriter{}
	m := newW5(t, 100, 30, fw, evilData)
	noEscapes(t, "today", m.View())
	if !strings.Contains(view(m), "Fix light switchx]52;c;aGVsbG8=y]0;pwnedz[2Jw2J") {
		t.Errorf("sanitised title not shown:\n%s", view(m))
	}
	m2, _ := do(m, "3")
	noEscapes(t, "inbox", m2.View())
	noEscapes(t, "tabs", m2.View())
	m2, _ = do(m2, "enter")
	noEscapes(t, "inbox task", m2.View())
	m3 := openTaskScreen(t, m, "a1")
	noEscapes(t, "task", m3.View())
	m3, _ = do(m3, "e")
	noEscapes(t, "edit", m3.View())
	m3, _ = do(m3, "tab", "tab", "tab", "tab")
	noEscapes(t, "edit notes", m3.View())
	noEscapes(t, "quick add", open(t, noon, 100, 30, fw).View())
	// records coming back from the server are cleaned too
	fw.tasks[indexOf(fw.tasks, "a1")].Title = "Fix" + evil
	m4 := openTaskScreen(t, m, "a1")
	m4 = go5(m4, "space")
	noEscapes(t, "after write", m4.View())
	// and so are errors
	m5 := go5(openTaskScreen(t, newW5(t, 100, 30, &fakeWriter{err: errString("bad" + evil)}, nil), "a1"), "space", "esc")
	noEscapes(t, "error line", m5.View())
	// editor output
	m6 := editing(t, fw, nil, "a1", "")
	next, _ := m6.Update(editorFinishedMsg{path: tempNotes(t, "q"+evil)})
	noEscapes(t, "editor notes", next.(Model).View())
}

type errString string

func (e errString) Error() string { return string(e) }

func TestSanitisedDataCausesNoSpuriousDiff(t *testing.T) {
	fw := &fakeWriter{}
	m := editing(t, fw, evilData, "a1", "")
	_, _ = do(m, "enter")
	if fw.n() != 0 {
		t.Fatalf("an untouched sanitised task was saved: %v", fw.calls)
	}
	// editing only the title leaves the (sanitised) notes alone
	m = editing(t, fw, evilData, "a1", "")
	m = typ(m, "!")
	_ = go5(m, "enter")
	if got := lastCall(t, fw).patch; len(got) != 1 || got["title"] == nil || strings.Contains(got["title"].(string), "\x1b") {
		t.Errorf("patch %#v", got)
	}
}

func TestRecurringNoOpSaveKeepsBothAssignees(t *testing.T) {
	rec := domain.Task{ID: "rec2", Title: "Duo", Assignee: []string{"m1", "m2"}, CreatedBy: "m1", Recurrence: "FREQ=DAILY",
		Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen}
	fw := &fakeWriter{}
	m := editing(t, fw, setTask(rec), "rec2", "")
	m = typ(m, "!")
	_ = go5(m, "enter")
	if got := lastCall(t, fw).patch; !reflect.DeepEqual(got, map[string]any{"title": "Duo!"}) {
		t.Errorf("patch %#v", got)
	}
}

func TestUnknownAssigneeSurvivesAToggle(t *testing.T) {
	g := domain.Task{ID: "gh", Title: "Ghost", Assignee: []string{"m1", "ghost"}, CreatedBy: "m1",
		Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen}
	fw := &fakeWriter{}
	m := editing(t, fw, setTask(g), "gh", "")
	_ = go5(m, "tab", "right", "space", "enter") // add Kimberly
	if got := lastCall(t, fw).patch["assignee"]; !reflect.DeepEqual(got, []string{"m1", "ghost", "m2"}) {
		t.Errorf("assignee %v", got)
	}
	// leaving the chips alone keeps it out of the patch
	fw = &fakeWriter{}
	m = editing(t, fw, setTask(g), "gh", "")
	_ = go5(typ(m, "!"), "enter")
	if _, ok := lastCall(t, fw).patch["assignee"]; ok {
		t.Error("assignee sent without being changed")
	}
}

func TestEditorOutputLineEndings(t *testing.T) {
	for in, want := range map[string]string{
		"a\r\nb\r\n": "a\nb", "a\rb\r": "a\nb", "a\nb\n\n": "a\nb", "x\r\n\r\ny": "x\n\ny",
	} {
		if got := editorNotes(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
	m := editing(t, &fakeWriter{}, nil, "a1", "")
	next, _ := m.Update(editorFinishedMsg{path: tempNotes(t, "one\r\ntwo\r\n")})
	if got := next.(Model).edit.Notes(); got != "one\ntwo" {
		t.Errorf("notes %q", got)
	}
}

func TestSplitWords(t *testing.T) {
	cases := map[string][]string{
		`code --wait`:                     {"code", "--wait"},
		`nvim -u NONE`:                    {"nvim", "-u", "NONE"},
		`"/Applications/My Editor/ed" -w`: {"/Applications/My Editor/ed", "-w"},
		`'/opt/my ed/ed' --x "a b"`:       {"/opt/my ed/ed", "--x", "a b"},
		`/opt/my\ ed/ed -w`:               {"/opt/my ed/ed", "-w"},
		`  vi  `:                          {"vi"},
		`ed "say \"hi\""`:                 {"ed", `say "hi"`},
		`a""b`:                            {"ab"},
	}
	for in, want := range cases {
		got, err := splitWords(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q %v, want %q", in, got, err, want)
		}
	}
	if _, err := splitWords(`"open`); err == nil {
		t.Error("unterminated quote accepted")
	}
	env := func(k string) string {
		if k == "EDITOR" {
			return `"/Applications/My Editor/ed" -w`
		}
		return ""
	}
	cmd, path, err := notesEditorCmd(env, t.TempDir(), "x")
	if err != nil || !reflect.DeepEqual(cmd.Args, []string{"/Applications/My Editor/ed", "-w", path}) {
		t.Errorf("%v %v", cmd, err)
	}
	if _, _, err := notesEditorCmd(func(string) string { return `"oops` }, t.TempDir(), "x"); err == nil {
		t.Error("bad EDITOR accepted")
	}
}

func TestSweepStaleNotes(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	mk := func(name string, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := mk("vandag-notes-111.md", 48*time.Hour)
	fresh := mk("vandag-notes-222.md", time.Hour)
	other := mk("something-else.md", 48*time.Hour)
	otherExt := mk("vandag-notes-333.txt", 48*time.Hour)
	SweepStaleNotes(dir, now, 24*time.Hour)
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	if exists(old) || !exists(fresh) || !exists(other) || !exists(otherExt) {
		t.Errorf("old %v fresh %v other %v ext %v", exists(old), exists(fresh), exists(other), exists(otherExt))
	}
	SweepStaleNotes(filepath.Join(dir, "missing"), now, time.Hour) // best effort: no panic
}

// A task as the server stores it must come back out of Edit unchanged: open,
// save, and nothing is sent.
func TestEditRoundTripSendsNothing(t *testing.T) {
	base := func(id string) domain.Task {
		return domain.Task{ID: id, Title: id, Assignee: []string{"m1"}, CreatedBy: "m1", Due: "2025-11-26 08:30:00.000Z", Status: domain.StatusOpen}
	}
	with := func(id string, f func(*domain.Task)) func(*Data) {
		tk := base(id)
		f(&tk)
		return setTask(tk)
	}
	extra := all(
		with("secs", func(t *domain.Task) { t.Due = "2025-11-26 08:30:15.250Z" }),
		with("utcmid", func(t *domain.Task) { t.Due, t.AllDay = "2025-11-26 00:00:00.000Z", true }),
		with("localmid", func(t *domain.Task) { t.Due, t.AllDay = "2025-11-25 23:00:00.000Z", true }),
		with("noduein", func(t *domain.Task) { t.Due, t.Assignee = "", nil }),
		with("shared", func(t *domain.Task) {
			t.Assignee = []string{"m1", "m2"}
			t.CompletedBy = []domain.Completion{{Member: "m2", DoneAt: "2025-11-26 07:00:00.000Z"}}
		}),
		with("rec1", func(t *domain.Task) { t.Recurrence = "FREQ=DAILY" }),
		with("rec2", func(t *domain.Task) { t.Recurrence, t.Assignee = "FREQ=DAILY", []string{"m1", "m2"} }),
		with("recinbox", func(t *domain.Task) { t.Recurrence, t.Assignee = "FREQ=DAILY", nil }),
		with("ghost", func(t *domain.Task) { t.Assignee = []string{"ghost", "m1"} }),
		with("crlf", func(t *domain.Task) { t.Notes = "line one\r\n\r\nline two\r\n" }),
		with("padded", func(t *domain.Task) { t.Title, t.Notes = "  spaced  ", "  note \n" }),
		with("evil", func(t *domain.Task) { t.Title, t.Notes = "e"+evil, "n"+evil }),
		with("invalid", func(t *domain.Task) { t.Due, t.Assignee = "garbage", nil }),
	)
	for _, c := range []struct{ id, tab string }{
		{"secs", ""}, {"utcmid", ""}, {"localmid", ""}, {"noduein", "3"}, {"shared", ""},
		{"rec1", ""}, {"rec2", ""}, {"recinbox", "3"}, {"ghost", ""},
		{"crlf", ""}, {"padded", ""}, {"evil", ""}, {"invalid", "3"}, {"a1", ""}, {"t0", ""},
	} {
		t.Run(c.id, func(t *testing.T) {
			fw := &fakeWriter{}
			m := editing(t, fw, extra, c.id, c.tab)
			if p := m.edit.Patch(); len(p) != 0 {
				t.Fatalf("untouched form has a patch: %#v", p)
			}
			m, cmd := do(m, "enter")
			m = settle(m, cmd)
			if fw.n() != 0 || m.screen != ScreenTask {
				t.Errorf("writes %v, screen %v", fw.calls, m.screen)
			}
		})
	}
}

// Sanitised creates / updates from the Writer replace the optimistic copy.
func TestWriterResultsAreSanitised(t *testing.T) {
	fw := &fakeWriter{}
	m := open(t, noon, 100, 30, fw)
	m = typ(m, "Hello")
	m, cmd := qtap(m, "enter")
	msg := cmd().(taskCreatedMsg)
	msg.task.Title = "Hello" + evil
	next, _ := m.Update(msg)
	noEscapes(t, "created", next.(Model).View())
}
