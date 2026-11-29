package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/ui/style"
)

// zoneModel loads the fixture with the space's time zone replaced by tz and
// the machine's zone set to machine.
func zoneModel(t *testing.T, tz, machine string) Model {
	t.Helper()
	d := fixture()
	d.Household.Timezone = tz
	m := New(Config{
		Me: "m1", Now: func() time.Time { return noon }, Theme: style.Dark(), Zone: machine,
		Load:    func(context.Context) (Data, error) { return d, nil },
		Account: Identity{Server: "https://pb.example.com", User: "u1"},
	})
	var cur tea.Model = m
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	cur, _ = cur.Update(tasksLoadedMsg(d))
	return cur.(Model)
}

// A space record with no time zone used to fall back to UTC, so a task
// typed as 20:00 in Amsterdam was saved as 20:00Z and the web app (which uses
// the device's zone) showed 21:00. The machine's zone stands in now.
func TestASpaceWithNoTimeZoneUsesTheMachinesZone(t *testing.T) {
	for _, tz := range []string{"", "Not/AZone", "Local"} {
		m := zoneModel(t, tz, "Europe/Amsterdam")
		if m.household.Timezone != "Europe/Amsterdam" || !m.zoneFallback {
			t.Fatalf("tz %q: zone %q fallback %v", tz, m.household.Timezone, m.zoneFallback)
		}
		// t1 is due 22:19Z: 23:19 in Amsterdam, never the UTC 22:19
		if v := view(m); !strings.Contains(v, "23:19") || strings.Contains(v, "22:19") {
			t.Fatalf("tz %q: times are not in the machine's zone:\n%s", tz, v)
		}
	}
	// a space with its own zone keeps it, and is not marked as a fallback
	m := zoneModel(t, "America/New_York", "Europe/Amsterdam")
	if m.household.Timezone != "America/New_York" || m.zoneFallback {
		t.Fatalf("own zone replaced: %q %v", m.household.Timezone, m.zoneFallback)
	}
}

func TestAccountShowsTheTimeZoneAndWhenItIsTheMachines(t *testing.T) {
	m := press(zoneModel(t, "", "Europe/Amsterdam"), ",")
	if v := view(m); !strings.Contains(v, "Time zone") || !strings.Contains(v, "Europe/Amsterdam · this computer's") {
		t.Fatalf("fallback row:\n%s", v)
	}
	m = press(zoneModel(t, "Europe/Amsterdam", "UTC"), ",")
	if v := view(m); !strings.Contains(v, "Europe/Amsterdam") || strings.Contains(v, "this computer's") {
		t.Fatalf("own zone row:\n%s", v)
	}
}

// tz? flags a time zone that is set but not a valid name (a misconfigured
// space). One that is simply not set is common, and only the account screen
// says so.
func TestTzMarkerOnlyForAnInvalidZone(t *testing.T) {
	head := func(m Model) string { return strings.Split(view(m), "\n")[0] }
	if h := head(zoneModel(t, "", "Europe/Amsterdam")); strings.Contains(h, "tz?") {
		t.Fatalf("unset zone flagged: %q", h)
	}
	if h := head(zoneModel(t, "Not/AZone", "Europe/Amsterdam")); !strings.Contains(h, "tz?") {
		t.Fatalf("invalid zone not flagged: %q", h)
	}
}
