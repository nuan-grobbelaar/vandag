package mcpserver

import (
	"testing"

	"vandag/tui/internal/domain"
)

// A space with no time zone uses the machine's (here $TZ), as the web app
// uses the device's; it used to fall back to UTC, an hour off in winter CET.
func TestSetZoneFallsBackToTheMachinesZone(t *testing.T) {
	t.Setenv("TZ", "Europe/Amsterdam")
	d := data{Household: domain.Household{ID: "h1"}}
	d.setZone()
	if d.tz != "Europe/Amsterdam" || d.loc.String() != "Europe/Amsterdam" || d.Household.Timezone != "Europe/Amsterdam" {
		t.Fatalf("tz %q loc %v household %q", d.tz, d.loc, d.Household.Timezone)
	}
	d = data{Household: domain.Household{ID: "h1", Timezone: "America/New_York"}}
	d.setZone()
	if d.tz != "America/New_York" {
		t.Fatalf("own zone replaced: %q", d.tz)
	}
}
