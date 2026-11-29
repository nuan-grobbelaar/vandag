package screens

import (
	"testing"
	"time"

	"vandag/tui/internal/domain"
)

func TestDuePartsAllDayUTCMidnight(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	for _, c := range []struct {
		name        string
		tk          domain.Task
		date, clock string
	}{
		{"all-day UTC midnight keeps its date in New York", domain.Task{Due: "2025-07-31 00:00:00.000Z", AllDay: true}, "2025-07-31", ""},
		{"all-day local midnight", domain.Task{Due: "2025-07-31 04:00:00.000Z", AllDay: true}, "2025-07-31", ""},
		{"timed at UTC midnight stays local", domain.Task{Due: "2025-07-31 00:00:00.000Z"}, "2025-07-30", "20:00"},
		{"no due", domain.Task{}, "", ""},
	} {
		d, cl := dueParts(c.tk, ny)
		if d != c.date || cl != c.clock {
			t.Errorf("%s: got %q %q want %q %q", c.name, d, cl, c.date, c.clock)
		}
	}
}

func TestDueDateShortUsesTheSpaceDayAndTheAllDayRule(t *testing.T) {
	for _, c := range []struct {
		name string
		tk   domain.Task
		tz   string
		want string
	}{
		{"all-day UTC midnight keeps its date behind UTC", domain.Task{Due: "2025-11-20 00:00:00.000Z", AllDay: true}, "America/New_York", "20 Nov"},
		{"timed at UTC midnight is the local evening before", domain.Task{Due: "2025-11-20 00:00:00.000Z"}, "America/New_York", "19 Nov"},
		{"all-day at local midnight", domain.Task{Due: "2025-11-19 23:00:00.000Z", AllDay: true}, "Europe/Amsterdam", "20 Nov"},
		{"timed 23:30 local", domain.Task{Due: "2025-11-25 22:30:00.000Z"}, "Europe/Amsterdam", "25 Nov"},
		{"no leading zero", domain.Task{Due: "2025-12-05 10:00:00.000Z"}, "Europe/Amsterdam", "5 Dec"},
	} {
		if got := dueDateShort(c.tk, c.tz); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
