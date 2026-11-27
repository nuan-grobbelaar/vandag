package domain

import (
	"reflect"
	"testing"
	"time"
)

// All-day tasks are floating dates: stored at household-local midnight by the
// current writers, at UTC midnight by older data. Both must give the same day.
// Mirrors src/data/dayBucketing.allDay.test.ts.
func TestAllDayTaskDayAcrossZonesAndStorage(t *testing.T) {
	cases := []struct{ name, tz, label, utcMid, localMid, noon string }{
		{"New York", "America/New_York", "31 Jul", "2025-07-31 00:00:00.000Z", "2025-07-31 04:00:00.000Z", "2025-07-31 16:00:00.000Z"},
		{"Amsterdam", "Europe/Amsterdam", "31 Jul", "2025-07-31 00:00:00.000Z", "2025-07-30 22:00:00.000Z", "2025-07-31 10:00:00.000Z"},
		{"UTC", "UTC", "31 Jul", "2025-07-31 00:00:00.000Z", "2025-07-31 00:00:00.000Z", "2025-07-31 12:00:00.000Z"},
		{"Auckland", "Pacific/Auckland", "31 Jul", "2025-07-31 00:00:00.000Z", "2025-07-30 12:00:00.000Z", "2025-07-31 00:00:00.000Z"},
		{"New York spring-forward", "America/New_York", "9 Mar", "2025-03-09 00:00:00.000Z", "2025-03-09 05:00:00.000Z", "2025-03-09 16:00:00.000Z"},
		{"New York fall-back", "America/New_York", "2 Nov", "2025-11-02 00:00:00.000Z", "2025-11-02 04:00:00.000Z", "2025-11-02 17:00:00.000Z"},
		{"Amsterdam spring-forward", "Europe/Amsterdam", "30 Mar", "2025-03-30 00:00:00.000Z", "2025-03-29 23:00:00.000Z", "2025-03-30 10:00:00.000Z"},
		{"Amsterdam fall-back", "Europe/Amsterdam", "26 Oct", "2025-10-26 00:00:00.000Z", "2025-10-25 22:00:00.000Z", "2025-10-26 11:00:00.000Z"},
		{"Auckland spring-forward", "Pacific/Auckland", "28 Sep", "2025-09-28 00:00:00.000Z", "2025-09-27 12:00:00.000Z", "2025-09-27 23:00:00.000Z"},
		{"Auckland fall-back", "Pacific/Auckland", "6 Apr", "2025-04-06 00:00:00.000Z", "2025-04-05 11:00:00.000Z", "2025-04-06 00:00:00.000Z"},
	}
	for _, c := range cases {
		for _, st := range []struct{ kind, due string }{{"UTC-midnight", c.utcMid}, {"local-midnight", c.localMid}} {
			name := c.name + " / " + st.kind
			task := Task{ID: "t", Assignee: []string{"a"}, Status: StatusOpen, Due: st.due, AllDay: true}
			if got := FormatTaskDueDateTime(task, c.tz); got != c.label {
				t.Errorf("%s: label %q want %q", name, got, c.label)
			}
			noon := at(t, c.noon)
			if got := ids(BucketTasksForDay([]Task{task}, "a", c.tz, noon).Anytime); !reflect.DeepEqual(got, []string{"t"}) {
				t.Errorf("%s: today bucket %v", name, got)
			}
			if got := DaysOverdueFor(task, c.tz, noon); got != 0 {
				t.Errorf("%s: overdue today %d", name, got)
			}
			prev := noon.Add(-24 * time.Hour)
			if got := BucketTasksForDay([]Task{task}, "a", c.tz, prev); len(got.Anytime) != 0 {
				t.Errorf("%s: day before shows it", name)
			}
			if got := ids(BucketAssignedTasksForTomorrow([]Task{task}, "a", c.tz, prev).Anytime); !reflect.DeepEqual(got, []string{"t"}) {
				t.Errorf("%s: tomorrow bucket %v", name, got)
			}
			next := noon.Add(24 * time.Hour)
			if got := ids(BucketTasksForDay([]Task{task}, "a", c.tz, next).Anytime); !reflect.DeepEqual(got, []string{"t"}) {
				t.Errorf("%s: rollover %v", name, got)
			}
			if got := DaysOverdueFor(task, c.tz, next); got != 1 {
				t.Errorf("%s: overdue next day %d", name, got)
			}
			if got := BucketAssignedTasksForTomorrow([]Task{task}, "a", c.tz, next); len(got.Anytime) != 0 {
				t.Errorf("%s: tomorrow bucket the day after", name)
			}
		}
	}
}

func TestAllDayUTCMidnightRuleScope(t *testing.T) {
	const ny = "America/New_York"
	if got := FormatTaskDueDateTime(Task{Due: "2025-07-31 00:00:00.000Z", AllDay: true}, ny); got != "31 Jul" {
		t.Errorf("all-day UTC midnight: %q", got)
	}
	if got := FormatTaskDueDateTime(Task{Due: "2025-07-31 00:00:00.000Z"}, ny); got != "30 Jul, 20:00" {
		t.Errorf("timed at UTC midnight: %q", got)
	}
	tk := Task{Due: "2025-07-31T00:00:00.001Z", AllDay: true}
	if k, _ := TaskDayKey(tk, tk.Due, mustLoc(ny)); k != "2025-07-30" {
		t.Errorf("1ms past UTC midnight: %q", k)
	}
	now := at(t, "2025-08-02 16:00:00.000Z")
	if got := DaysOverdue("2025-07-31T00:00:00.000Z", ny, now); got != 3 {
		t.Errorf("DaysOverdue timed: %d", got)
	}
	if got := DaysOverdueFor(Task{Due: "2025-07-31T00:00:00.000Z", AllDay: true}, ny, now); got != 2 {
		t.Errorf("DaysOverdueFor all-day: %d", got)
	}
	if got := DaysOverdueFor(Task{}, ny, now); got != 0 {
		t.Errorf("no due: %d", got)
	}
	// done_at is a real instant even on an all-day task.
	done := Task{ID: "d", Assignee: []string{"a"}, Status: StatusDone, Due: "2025-07-31T00:00:00.000Z", AllDay: true, DoneAt: "2025-08-01 14:00:00.000Z"}
	if got := BucketTasksForDay([]Task{done}, "a", ny, at(t, "2025-08-01 16:00:00.000Z")); len(got.Anytime) != 1 {
		t.Errorf("done all-day task not shown on completion day")
	}
}
