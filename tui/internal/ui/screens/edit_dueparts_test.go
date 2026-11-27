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
