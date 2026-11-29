package ui

// The household picker (§11.9.6): a sign-in that cannot say which household to
// open shows the Connect screen's picker; choosing builds the session.

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/screens"
	"vandag/tui/internal/ui/style"
)

var (
	kDown = tea.KeyMsg{Type: tea.KeyDown}
)

// choice is a ChoiceError of two households whose Pick records what it was
// asked.
func (f *cfake) choice(picked *[]string) *ChoiceError {
	return &ChoiceError{
		Email: "alex@example.com",
		Options: []HouseholdOption{
			{ID: "hh0000000000001", Name: "Home", Member: domain.Member{ID: "m1", Household: "hh0000000000001", User: "u1"}},
			{ID: "hh0000000000002", Name: "Work", Member: domain.Member{ID: "m1", Household: "hh0000000000002", User: "u1"}},
		},
		Pick: func(_ context.Context, o HouseholdOption, cur Identity) (Session, error) {
			*picked = append(*picked, o.ID)
			s := f.session("u1", nil, &fakeWriter{})
			s.Identity.Household = o.ID
			return s, nil
		},
	}
}

func TestSignInInSeveralHouseholdsShowsThePickerAndChoosingBuildsTheSession(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	var picked []string
	ce := f.choice(&picked)
	f.finishFn = func(string, Identity) (Session, error) { return Session{}, ce }
	m := New(Config{ConnectFirst: true, Connect: f.conn(srvURL, ""), Now: clk.now, Theme: style.Dark()})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	p := newPump()
	m = toCode(t, f, p, m)
	close(f.gate)
	m = p.settle(m)
	if m.connect.Stage() != screens.StagePick {
		t.Fatalf("stage %v, want the picker:\n%s", m.connect.Stage(), view(m))
	}
	v := view(m)
	for _, want := range []string{"CHOOSE A HOUSEHOLD", "Home", "Work", "choose"} {
		if !strings.Contains(v, want) {
			t.Errorf("picker lacks %q:\n%s", want, v)
		}
	}
	m = p.key(m, kDown)
	m = p.key(m, kEnter)
	if len(picked) != 1 || picked[0] != "hh0000000000002" {
		t.Fatalf("picked %v, want the second household", picked)
	}
	if m.screen != ScreenToday || !m.loaded || m.account.Household != "hh0000000000002" {
		t.Fatalf("screen %v loaded %v account %+v\n%s", m.screen, m.loaded, m.account, view(m))
	}
}

func TestPickerStartsTheScreenWhenTheStoredSignInWorks(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	var picked []string
	conn := f.conn(srvURL, "")
	conn.Choice = f.choice(&picked)
	m := New(Config{ConnectFirst: true, Connect: conn, Now: clk.now, Theme: style.Dark()})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	if m.connect.Stage() != screens.StagePick || !strings.Contains(view(m), "Work") {
		t.Fatalf("not on the picker:\n%s", view(m))
	}
	// j/k move, the cursor stays inside the list
	p := newPump()
	m = p.send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	m = p.send(m, kDown)
	m = p.send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	m = p.key(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	m = p.key(m, kEnter)
	if len(picked) != 1 || picked[0] != "hh0000000000001" {
		t.Fatalf("picked %v, want the first", picked)
	}
	if m.screen != ScreenToday || !m.loaded {
		t.Fatalf("not on Today:\n%s", view(m))
	}
}

func TestPickerEscGoesBackToTheServerField(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	var picked []string
	conn := f.conn(srvURL, "")
	conn.Choice = f.choice(&picked)
	m := New(Config{ConnectFirst: true, Connect: conn, Now: clk.now, Theme: style.Dark()})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	m = newPump().key(m, kEsc)
	if m.connect.Stage() != screens.StageURL || m.choice != nil || len(picked) != 0 {
		t.Fatalf("stage %v choice %v picked %v", m.connect.Stage(), m.choice, picked)
	}
}

func TestPickerNamesAreSanitisedOnScreen(t *testing.T) {
	f, clk := newCfake(), newClock(noon)
	var picked []string
	conn := f.conn(srvURL, "")
	ce := f.choice(&picked)
	ce.Options[0].Name = "Ho\x1b[31mme"
	conn.Choice = ce
	m := New(Config{ConnectFirst: true, Connect: conn, Now: clk.now, Theme: style.Dark()})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	if strings.Contains(view(m), "\x1b[31m") {
		t.Fatalf("escape sequence reached the screen: %q", view(m))
	}
	if !strings.Contains(ce.Error(), "several households") || strings.Contains(ce.Error(), "\x1b") {
		t.Fatalf("error text: %q", ce.Error())
	}
}
