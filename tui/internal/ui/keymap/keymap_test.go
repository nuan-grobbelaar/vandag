package keymap

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/key"
)

// Every exported key.Binding field of Map needs its own row on the Help
// screen (by field name, so a new binding that reuses an existing key still
// has to be listed) or an entry in helpOnly with a reason. A field cannot be
// both.
func TestFullHelpCoversEveryBinding(t *testing.T) {
	m := Default(3)
	rows := map[string]bool{}
	for _, col := range m.HelpFields() {
		for _, fields := range col {
			for _, f := range fields {
				if rows[f] {
					t.Errorf("field %s has two rows", f)
				}
				rows[f] = true
			}
		}
	}
	if len(m.HelpFields()) != len(m.FullHelp()) {
		t.Fatal("HelpFields and FullHelp disagree on the columns")
	}
	for i, col := range m.FullHelp() {
		if len(col) != len(m.HelpFields()[i]) {
			t.Errorf("column %d: %d bindings, %d field lists", i, len(col), len(m.HelpFields()[i]))
		}
		for _, b := range col {
			if !b.Enabled() || b.Help().Key == "" || b.Help().Desc == "" {
				t.Errorf("FullHelp has a disabled or unlabelled binding: %+v", b.Help())
			}
		}
	}
	v := reflect.ValueOf(m)
	bindingT := reflect.TypeOf(key.Binding{})
	n := 0
	for i := 0; i < v.NumField(); i++ {
		f := v.Type().Field(i)
		if f.Type != bindingT || !f.IsExported() {
			continue
		}
		n++
		_, skip := HelpOnly()[f.Name]
		switch {
		case rows[f.Name] && skip:
			t.Errorf("binding %s is both on the Help screen and in helpOnly", f.Name)
		case !rows[f.Name] && !skip:
			t.Errorf("binding %s (keys %v) has no Help row and no helpOnly reason", f.Name, v.Field(i).Interface().(key.Binding).Keys())
		}
		delete(rows, f.Name)
	}
	for name := range rows {
		t.Errorf("a Help row names %q, which is not a binding field of Map", name)
	}
	if n < 30 {
		t.Fatalf("only %d bindings found: the reflection walk is broken", n)
	}
	for name := range HelpOnly() {
		if _, ok := v.Type().FieldByName(name); !ok {
			t.Errorf("helpOnly names %q, which is not a field of Map", name)
		}
	}
}

func TestHelpColumnsAndWording(t *testing.T) {
	cols := Default(3).FullHelp()
	if len(cols) != len(HelpTitles) || strings.Join(HelpTitles, ",") != "MOVE,ACT,VIEW" {
		t.Fatalf("columns %d, titles %v", len(cols), HelpTitles)
	}
	want := [][]string{
		{"j/k ↑/↓ move cursor", "g/G top / bottom", "1-3 switch person", "A all tasks / today", "u updates", "enter open task", "esc back"},
		{"space done / undo", "a quick add", "c claim (inbox)", "e edit", "d delete (y to confirm)"},
		{"w watching drawer", "t tomorrow drawer", "/ filter", ", account/context", "? close help", "q quit"},
	}
	for i, col := range cols {
		var got []string
		for _, b := range col {
			got = append(got, b.Help().Key+" "+b.Help().Desc)
		}
		if !reflect.DeepEqual(got, want[i]) {
			t.Errorf("column %s:\n got %q\nwant %q", HelpTitles[i], got, want[i])
		}
	}
	if got := Default(5).FullHelp()[0][2].Help().Key; got != "1-5" {
		t.Errorf("person key label with 5 tabs = %q", got)
	}
}

func footer(m Map) string {
	var parts []string
	for _, b := range m.ShortHelp() {
		parts = append(parts, b.Help().Key+" "+b.Help().Desc)
	}
	return strings.Join(parts, " | ")
}

func enabledKeys(m Map) []string {
	var out []string
	v := reflect.ValueOf(m)
	for i := 0; i < v.NumField(); i++ {
		if !v.Type().Field(i).IsExported() {
			continue
		}
		if b, ok := v.Field(i).Interface().(key.Binding); ok && b.Enabled() {
			out = append(out, v.Type().Field(i).Name)
		}
	}
	sort.Strings(out)
	return out
}

func TestContextsOfStep6(t *testing.T) {
	m := Default(3)
	has := func(ctx Context, name string) bool {
		for _, n := range enabledKeys(m.For(ctx)) {
			if n == name {
				return true
			}
		}
		return false
	}
	for _, c := range []struct {
		ctx  Context
		name string
		want bool
	}{
		{CtxToday, "All", true}, {CtxWatching, "All", true}, {CtxTomorrow, "All", true}, {CtxAll, "All", true},
		{CtxInbox, "All", false}, // the INBOX tab has no All tasks
		{CtxToday, "Updates", true}, {CtxAll, "Updates", true}, {CtxInbox, "Updates", true},
		{CtxQuickAdd, "Updates", false}, {CtxEdit, "All", false}, {CtxTask, "Updates", false},
		{CtxAll, "Filter", true}, {CtxToday, "Filter", false}, {CtxInbox, "Filter", false},
		{CtxAll, "Toggle", true}, {CtxAll, "Claim", false}, {CtxAll, "Watching", false}, {CtxAll, "Tomorrow", false},
		{CtxAll, "Edit", true}, {CtxAll, "Open", true}, {CtxAll, "Add", true}, {CtxAll, "Person", true},
		{CtxUpdates, "Claim", true}, {CtxUpdates, "Open", true}, {CtxUpdates, "Toggle", false}, {CtxUpdates, "Person", false},
		{CtxUpdates, "Quit", false}, {CtxUpdates, "Help", false},
		{CtxHelp, "Help", true}, {CtxHelp, "HelpEsc", true}, {CtxHelp, "Quit", false}, {CtxHelp, "All", false},
		{CtxHelp, "HelpScroll", false}, // only while the text overflows
		{CtxFilter, "FilterKeep", true}, {CtxFilter, "FilterClear", true}, {CtxFilter, "Quit", false},
		{CtxFilter, "Help", false}, {CtxFilter, "All", false}, {CtxFilter, "Person", false}, {CtxFilter, "Add", false},
	} {
		if got := has(c.ctx, c.name); got != c.want {
			t.Errorf("ctx %d: %s enabled = %v, want %v", c.ctx, c.name, got, c.want)
		}
	}
	if !m.For(CtxHelp).WithScroll(true).HelpScroll.Enabled() {
		t.Error("WithScroll(true)")
	}
}

func TestFooterWording(t *testing.T) {
	m := Default(3)
	if got := footer(m.For(CtxAll)); !strings.Contains(got, "A today") || !strings.Contains(got, "/ filter") || !strings.Contains(got, "enter open") {
		t.Errorf("All footer: %s", got)
	}
	if got := footer(m.For(CtxToday)); !strings.Contains(got, "A all tasks") {
		t.Errorf("Today footer: %s", got)
	}
	if got := footer(m.For(CtxUpdates)); got != "j/k move | enter open | c claim | esc back + mark seen" {
		t.Errorf("Updates footer: %s", got)
	}
	if got := footer(m.For(CtxHelp)); got != "? close | esc close" {
		t.Errorf("Help footer: %s", got)
	}
	if got := footer(m.For(CtxHelp).WithScroll(true)); got != "j/k scroll | ? close | esc close" {
		t.Errorf("Help footer, overflowing: %s", got)
	}
	if got := footer(m.For(CtxFilter)); got != "enter keep | esc clear" {
		t.Errorf("filter footer: %s", got)
	}
	if got := footer(m.For(CtxAll).WithFilterOff(true)); !strings.Contains(got, "esc clear filter") {
		t.Errorf("applied-filter footer: %s", got)
	}
	if got := footer(m.For(CtxAll)); strings.Contains(got, "esc") {
		t.Errorf("esc shown with no filter: %s", got)
	}
}

func TestAccountKeyAndItsContexts(t *testing.T) {
	m := Default(3)
	for _, ctx := range []Context{CtxToday, CtxWatching, CtxTomorrow, CtxInbox, CtxAll} {
		if !m.For(ctx).Account.Enabled() {
			t.Errorf("`,` is not bound in context %d", ctx)
		}
	}
	for _, ctx := range []Context{CtxQuickAdd, CtxEdit, CtxFilter, CtxTask, CtxHelp, CtxConnect, CtxUpdates} {
		if m.For(ctx).Account.Enabled() {
			t.Errorf("`,` is bound in context %d, which owns its keys", ctx)
		}
	}
	if got := footer(m.For(CtxAccount)); got != "s switch context | o sign out | esc back" {
		t.Errorf("account footer: %q", got)
	}
	if got := footer(m.For(CtxAccount).WithAccount(false, false)); got != "esc back" {
		t.Errorf("account footer without actions: %q", got)
	}
	if got := footer(m.For(CtxAccountPick)); got != "j/k move | enter choose | esc cancel" {
		t.Errorf("picker footer: %q", got)
	}
	if got := footer(m.For(CtxAccountConfirm)); got != "y sign out | n cancel" {
		t.Errorf("confirm footer: %q", got)
	}
	// the footer lists it where it fits, and drops it first where it does not
	wide := footer(m.For(CtxToday))
	if !strings.Contains(wide, ", account") {
		t.Errorf("list footer: %q", wide)
	}
	short := m.For(CtxToday).Short(func(bs []key.Binding) bool { return len(bs) <= len(m.For(CtxToday).ShortHelp())-1 })
	for _, b := range short {
		if b.Help().Key == "," {
			t.Error("`,` survived the first cut")
		}
	}
}
