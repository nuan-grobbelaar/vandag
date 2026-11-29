package domain

import (
	"reflect"
	"testing"
	"time"
)

const ams = "Europe/Amsterdam"

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, ok := ParsePBTime(s)
	if !ok {
		t.Fatalf("bad time %q", s)
	}
	return v
}

func ids(ts []Task) []string {
	out := []string{}
	for _, t := range ts {
		out = append(out, t.ID)
	}
	return out
}

func TestParsePBTime(t *testing.T) {
	for _, s := range []string{"2025-09-24 07:30:00.000Z", "2025-09-24T07:30:00.000Z", "2025-09-24 07:30:00Z", "2025-09-24T09:30:00+02:00"} {
		got, ok := ParsePBTime(s)
		if !ok || !got.Equal(time.Date(2025, 9, 24, 7, 30, 0, 0, time.UTC)) {
			t.Errorf("%q -> %v %v", s, got, ok)
		}
	}
	if got, ok := ParsePBTime("2025-09-24"); !ok || !got.Equal(time.Date(2025, 9, 24, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("date-only: %v %v", got, ok)
	}
	for _, s := range []string{"", "garbage"} {
		if _, ok := ParsePBTime(s); ok {
			t.Errorf("%q should fail", s)
		}
	}
}

func TestEffectiveDue(t *testing.T) {
	tests := []struct {
		name string
		task Task
		want string
	}{
		{"open uses due", Task{Status: StatusOpen, Due: "D", DoneAt: "X"}, "D"},
		{"done uses done_at", Task{Status: StatusDone, Due: "D", DoneAt: "X"}, "X"},
		{"done without done_at falls back", Task{Status: StatusDone, Due: "D"}, "D"},
		{"no due", Task{Status: StatusOpen}, ""},
	}
	for _, tc := range tests {
		if got := EffectiveDue(tc.task); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestIsTaskDoneFor(t *testing.T) {
	shared := Task{
		Assignee:    []string{"a", "b"},
		CreatedBy:   "c",
		Status:      StatusOpen,
		CompletedBy: []Completion{{Member: "a"}},
	}
	sharedAllDone := shared
	sharedAllDone.Status = StatusDone
	tests := []struct {
		name   string
		task   Task
		member string
		want   bool
	}{
		{"single open", Task{Assignee: []string{"a"}, Status: StatusOpen}, "a", false},
		{"single done", Task{Assignee: []string{"a"}, Status: StatusDone}, "a", true},
		{"inbox done", Task{Status: StatusDone}, "a", true},
		{"shared: a done", shared, "a", true},
		{"shared: b not done", shared, "b", false},
		{"shared: creator waits for everyone", shared, "c", false},
		{"shared: creator sees all done", sharedAllDone, "c", true},
		{"shared: assignee ignores task status", Task{Assignee: []string{"a", "b"}, Status: StatusDone}, "a", false},
		{"nil completed_by", Task{Assignee: []string{"a", "b"}}, "a", false},
	}
	for _, tc := range tests {
		if got := IsTaskDoneFor(tc.task, tc.member); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestRelevantObserverLabelProgress(t *testing.T) {
	members := []Member{{ID: "a", Name: "Anna"}, {ID: "b", Name: "Ben"}}
	tests := []struct {
		name     string
		task     Task
		member   string
		relevant bool
		observer bool
		label    string
		progress string
	}{
		{"assignee only", Task{Assignee: []string{"a"}, CreatedBy: "b"}, "a", true, false, "Anna", ""},
		{"creator observing single", Task{Assignee: []string{"a"}, CreatedBy: "b"}, "b", true, true, "Anna", ""},
		{"creator observing inbox", Task{CreatedBy: "b"}, "b", true, true, "Inbox", ""},
		{"unrelated", Task{Assignee: []string{"a"}, CreatedBy: "b"}, "z", false, false, "Anna", ""},
		{"unknown assignee", Task{Assignee: []string{"zz"}, CreatedBy: "b"}, "b", true, true, "?", ""},
		{"creator also assignee", Task{Assignee: []string{"a"}, CreatedBy: "a"}, "a", true, false, "Anna", ""},
		{"multi, creator observing", Task{Assignee: []string{"a", "b"}, CreatedBy: "c", CompletedBy: []Completion{{Member: "a"}}}, "c", true, true, "", "1/2"},
		{"multi, creator is assignee", Task{Assignee: []string{"a", "b"}, CreatedBy: "a", CompletedBy: []Completion{{Member: "a"}, {Member: "b"}}}, "a", true, false, "", "2/2"},
		{"multi, non-creator assignee sees no progress", Task{Assignee: []string{"a", "b"}, CreatedBy: "c", CompletedBy: []Completion{{Member: "a"}}}, "a", true, false, "", ""},
		{"multi, removed member not counted", Task{Assignee: []string{"a", "b"}, CreatedBy: "a", CompletedBy: []Completion{{Member: "a"}, {Member: "x"}, {Member: "y"}}}, "a", true, false, "", "1/2"},
		{"multi, duplicate completion counted once", Task{Assignee: []string{"a", "b"}, CreatedBy: "a", CompletedBy: []Completion{{Member: "a"}, {Member: "a"}}}, "a", true, false, "", "1/2"},
		{"multi, zero done", Task{Assignee: []string{"a", "b", "c"}, CreatedBy: "c"}, "c", true, false, "", "0/3"},
	}
	for _, tc := range tests {
		if got := IsRelevantToMember(tc.task, tc.member); got != tc.relevant {
			t.Errorf("%s relevant: got %v", tc.name, got)
		}
		if got := IsObserverRow(tc.task, tc.member); got != tc.observer {
			t.Errorf("%s observer: got %v", tc.name, got)
		}
		if got := ObserverLabelFor(tc.task, members); got != tc.label {
			t.Errorf("%s label: got %q want %q", tc.name, got, tc.label)
		}
		if got := TaskProgressFor(tc.task, tc.member); got != tc.progress {
			t.Errorf("%s progress: got %q want %q", tc.name, got, tc.progress)
		}
	}
}

func TestBucketTasksForDay(t *testing.T) {
	// "Now" = 2025-09-24 14:00 Amsterdam (CEST) = 12:00Z.
	now := at(t, "2025-09-24 12:00:00.000Z")
	tasks := []Task{
		{ID: "late-timed", Assignee: []string{"a"}, Status: StatusOpen, Due: "2025-09-22 08:00:00.000Z"},
		{ID: "today-late", Assignee: []string{"a"}, Status: StatusOpen, Due: "2025-09-24 10:00:00.000Z"},
		{ID: "today-early", Assignee: []string{"a"}, Status: StatusOpen, Due: "2025-09-24 05:00:00.000Z"},
		{ID: "future", Assignee: []string{"a"}, Status: StatusOpen, Due: "2025-09-25 05:00:00.000Z"},
		{ID: "anytime-today", Assignee: []string{"a"}, Status: StatusOpen, AllDay: true, Due: "2025-09-24 00:00:00.000Z"},
		{ID: "anytime-old", Assignee: []string{"a"}, Status: StatusOpen, AllDay: true, Due: "2025-09-20 00:00:00.000Z"},
		{ID: "backlog", Assignee: []string{"a"}, Status: StatusOpen},
		{ID: "other-person", Assignee: []string{"b"}, CreatedBy: "b", Status: StatusOpen, Due: "2025-09-24 05:00:00.000Z"},
		{ID: "observed", Assignee: []string{"b"}, CreatedBy: "a", Status: StatusOpen, Due: "2025-09-24 06:00:00.000Z"},
		{ID: "inbox-mine", CreatedBy: "a", Status: StatusOpen, Due: "2025-09-24 06:30:00.000Z"},
		{ID: "inbox-other", CreatedBy: "b", Status: StatusOpen, Due: "2025-09-24 06:30:00.000Z"},
		// done, finished today though due days ago -> shows today, sorted by done_at
		{ID: "done-today-late-due", Assignee: []string{"a"}, Status: StatusDone, Due: "2025-09-20 08:00:00.000Z", DoneAt: "2025-09-24 09:00:00.000Z"},
		// done yesterday -> gone
		{ID: "done-yesterday", Assignee: []string{"a"}, Status: StatusDone, Due: "2025-09-23 08:00:00.000Z", DoneAt: "2025-09-23 09:00:00.000Z"},
		// done, but no done_at, due today -> effectiveDue falls back to due
		{ID: "done-no-doneat", Assignee: []string{"a"}, Status: StatusDone, Due: "2025-09-24 07:15:00.000Z"},
	}
	got := BucketTasksForDay(tasks, "a", ams, now)
	wantTimed := []string{"late-timed", "today-early", "observed", "inbox-mine", "done-no-doneat", "done-today-late-due", "today-late"}
	// sorted by effective instant: 09-22 08:00, 05:00, 06:00, 06:30, 07:15, 09:00, 10:00
	// ("late-timed" is earliest because it is a 09-22 instant)
	if !reflect.DeepEqual(ids(got.Timed), wantTimed) {
		t.Errorf("timed = %v\nwant    %v", ids(got.Timed), wantTimed)
	}
	if want := []string{"anytime-today", "anytime-old"}; !reflect.DeepEqual(ids(got.Anytime), want) {
		t.Errorf("anytime = %v want %v", ids(got.Anytime), want)
	}
}

func TestBucketSharedTaskPerMemberDone(t *testing.T) {
	now := at(t, "2025-09-24 12:00:00.000Z")
	shared := Task{
		ID: "s", Assignee: []string{"a", "b"}, CreatedBy: "c", Status: StatusOpen,
		Due:         "2025-09-24 08:00:00.000Z",
		CompletedBy: []Completion{{Member: "a", DoneAt: "2025-09-24 09:00:00.000Z"}},
	}
	// a finished their part but the task is still open: done for a, and
	// effectiveDue is the due day (today) so it still shows today.
	if got := ids(BucketTasksForDay([]Task{shared}, "a", ams, now).Timed); !reflect.DeepEqual(got, []string{"s"}) {
		t.Errorf("a: %v", got)
	}
	// b is not done: shows (open + due today).
	if got := ids(BucketTasksForDay([]Task{shared}, "b", ams, now).Timed); !reflect.DeepEqual(got, []string{"s"}) {
		t.Errorf("b: %v", got)
	}
	// Rolled-over variant (due 2 days ago, a finished today). b still sees
	// it (open, overdue); a sees it on the day they finished their part.
	shared.Due = "2025-09-22 08:00:00.000Z"
	if got := ids(BucketTasksForDay([]Task{shared}, "a", ams, now).Timed); !reflect.DeepEqual(got, []string{"s"}) {
		t.Errorf("a overdue shared, finished today: %v", got)
	}
	// The day after a finished, it's gone from a's view.
	if got := ids(BucketTasksForDay([]Task{shared}, "a", ams, now.Add(24*time.Hour)).Timed); len(got) != 0 {
		t.Errorf("a day after finishing: %v", got)
	}
	if got := EffectiveDueFor(shared, "a"); got != "2025-09-24 09:00:00.000Z" {
		t.Errorf("EffectiveDueFor(a) = %q", got)
	}
	if got := EffectiveDueFor(shared, "b"); got != shared.Due {
		t.Errorf("EffectiveDueFor(b) = %q", got)
	}
	if got := ids(BucketTasksForDay([]Task{shared}, "b", ams, now).Timed); !reflect.DeepEqual(got, []string{"s"}) {
		t.Errorf("b overdue shared: %v", got)
	}
	// Creator c observes; open, overdue -> shown.
	if got := ids(BucketTasksForDay([]Task{shared}, "c", ams, now).Timed); !reflect.DeepEqual(got, []string{"s"}) {
		t.Errorf("c: %v", got)
	}
}

func TestBucketEmptyAndNil(t *testing.T) {
	now := at(t, "2025-09-24 12:00:00.000Z")
	for _, in := range [][]Task{nil, {}} {
		got := BucketTasksForDay(in, "a", ams, now)
		if got.Timed == nil || got.Anytime == nil || len(got.Timed) != 0 || len(got.Anytime) != 0 {
			t.Errorf("empty day: %#v", got)
		}
		got = BucketAssignedTasksForTomorrow(in, "a", ams, now)
		if got.Timed == nil || got.Anytime == nil || len(got.Timed) != 0 || len(got.Anytime) != 0 {
			t.Errorf("empty tomorrow: %#v", got)
		}
	}
}

func TestBucketTomorrow(t *testing.T) {
	now := at(t, "2025-09-24 16:30:00.000Z") // 18:30 Amsterdam
	tasks := []Task{
		{ID: "t-late", Assignee: []string{"a"}, Due: "2025-09-25 15:00:00.000Z"},
		{ID: "t-early", Assignee: []string{"a"}, Due: "2025-09-25 06:00:00.000Z"},
		{ID: "t-any", Assignee: []string{"a"}, AllDay: true, Due: "2025-09-25 00:00:00.000Z"},
		{ID: "today", Assignee: []string{"a"}, Due: "2025-09-24 20:00:00.000Z"},
		{ID: "day-after", Assignee: []string{"a"}, Due: "2025-09-26 06:00:00.000Z"},
		{ID: "not-mine", Assignee: []string{"b"}, Due: "2025-09-25 06:00:00.000Z"},
		{ID: "observed-only", Assignee: []string{"b"}, CreatedBy: "a", Due: "2025-09-25 06:00:00.000Z"},
		{ID: "inbox", CreatedBy: "a", Due: "2025-09-25 06:00:00.000Z"},
		{ID: "no-due", Assignee: []string{"a"}},
		// 22:30Z on the 24th is 00:30 on the 25th in Amsterdam -> tomorrow.
		{ID: "after-midnight-local", Assignee: []string{"a"}, Due: "2025-09-24 22:30:00.000Z"},
		// tomorrow no rollover for open tasks and done status is ignored.
		{ID: "done-tomorrow", Assignee: []string{"a"}, Status: StatusDone, Due: "2025-09-25 08:00:00.000Z"},
	}
	got := BucketAssignedTasksForTomorrow(tasks, "a", ams, now)
	want := []string{"after-midnight-local", "t-early", "done-tomorrow", "t-late"}
	if !reflect.DeepEqual(ids(got.Timed), want) {
		t.Errorf("timed = %v want %v", ids(got.Timed), want)
	}
	if !reflect.DeepEqual(ids(got.Anytime), []string{"t-any"}) {
		t.Errorf("anytime = %v", ids(got.Anytime))
	}
}

func TestBucketZonesWhereUTCDayDiffers(t *testing.T) {
	tests := []struct {
		name string
		tz   string
		now  string // instant
		due  string
		day  bool // expected on "today"
	}{
		// 23:30 Amsterdam (CEST) on Sep 24 = 21:30Z. now = 22:00Z (00:00 Sep 25 local).
		// Due is on yesterday local -> overdue, but same UTC day as now: shown (rolls forward).
		{"ams 23:30 yesterday rolls forward", ams, "2025-09-24 22:00:00.000Z", "2025-09-24 21:30:00.000Z", true},
		// now = 21:45Z (23:45 local Sep 24): due 21:30Z is same local day -> today.
		{"ams 23:30 same local day", ams, "2025-09-24 21:45:00.000Z", "2025-09-24 21:30:00.000Z", true},
		// Due 23:30 Amsterdam on Sep 25 (21:30Z), now 10:00 Amsterdam Sep 25: later today, shown.
		{"ams 23:30 later today", ams, "2025-09-25 08:00:00.000Z", "2025-09-25 21:30:00.000Z", true},
		// Same due, but now is Sep 24: 23:30 Sep 25 is tomorrow, hidden.
		{"ams 23:30 tomorrow", ams, "2025-09-24 08:00:00.000Z", "2025-09-25 21:30:00.000Z", false},
		// 00:30 Sep 25 in Auckland (NZST+12, before DST in late Sep? NZDT starts Sep 28) = 12:30Z Sep 24.
		// UTC day (24) differs from local (25). now = 2025-09-24 20:00Z = 08:00 Sep 25 local.
		{"auckland 00:30 local is today", "Pacific/Auckland", "2025-09-24 20:00:00.000Z", "2025-09-24 12:30:00.000Z", true},
		// Same due, but now is 2025-09-24 10:00Z = 22:00 Sep 24 local -> due is tomorrow local.
		{"auckland 00:30 local not yet today", "Pacific/Auckland", "2025-09-24 10:00:00.000Z", "2025-09-24 12:30:00.000Z", false},
		// New York 23:30 Sep 24 (EDT) = 03:30Z Sep 25. now = 2025-09-25 02:00Z = 22:00 Sep 24 local -> due is today.
		{"new york 23:30 local, UTC next day", "America/New_York", "2025-09-25 02:00:00.000Z", "2025-09-25 03:30:00.000Z", true},
		// now = 2025-09-25 05:00Z = 01:00 Sep 25 local -> that due is yesterday local, overdue, still shown.
		{"new york overdue next day", "America/New_York", "2025-09-25 05:00:00.000Z", "2025-09-25 03:30:00.000Z", true},
	}
	for _, tc := range tests {
		task := Task{ID: "x", Assignee: []string{"a"}, Status: StatusOpen, Due: tc.due}
		got := BucketTasksForDay([]Task{task}, "a", tc.tz, at(t, tc.now))
		if (len(got.Timed) == 1) != tc.day {
			t.Errorf("%s: shown=%v want %v", tc.name, len(got.Timed) == 1, tc.day)
		}
	}
}

func TestDaysOverdueAndZones(t *testing.T) {
	// Due 23:30 Amsterdam on Sep 20 = 21:30Z.
	due := "2025-09-20 21:30:00.000Z"
	tests := []struct {
		name string
		now  string
		want int
	}{
		{"same local day", "2025-09-20 21:45:00.000Z", 0},
		{"23:30 local, 15 min later = next local day (UTC day same)", "2025-09-20 22:15:00.000Z", 1},
		{"three days", "2025-09-23 10:00:00.000Z", 3},
		{"future", "2025-09-19 10:00:00.000Z", 0},
	}
	for _, tc := range tests {
		if got := DaysOverdue(due, ams, at(t, tc.now)); got != tc.want {
			t.Errorf("%s: got %d want %d", tc.name, got, tc.want)
		}
	}
	// Same instants judged in UTC: 21:30Z and 22:15Z are the same day.
	if got := DaysOverdue(due, "UTC", at(t, "2025-09-20 22:15:00.000Z")); got != 0 {
		t.Errorf("UTC: %d", got)
	}
	if got := DaysOverdue("junk", ams, at(t, "2025-09-20 22:15:00.000Z")); got != 0 {
		t.Errorf("junk due: %d", got)
	}
}

func TestDST(t *testing.T) {
	// Spring forward: Sun 2025-03-30, 02:00 CET -> 03:00 CEST (23h day).
	// 2025-03-30 01:30Z = 03:30 CEST (02:30 never existed).
	if got := FormatTaskTime("2025-03-30 01:30:00.000Z", ams); got != "03:30" {
		t.Errorf("spring fwd format: %q", got)
	}
	if got := FormatTaskTime("2025-03-30 00:30:00.000Z", ams); got != "01:30" { // CET
		t.Errorf("pre-gap format: %q", got)
	}
	if got := FormatTaskTime("2025-03-30 00:59:00.000Z", ams); got != "01:59" {
		t.Errorf("gap edge: %q", got)
	}
	// Fall back: Sun 2025-10-26, 03:00 CEST -> 02:00 CET (25h day).
	// 00:30Z = 02:30 CEST, 01:30Z = 02:30 CET: same wall-clock, distinct instants.
	if a, b := FormatTaskTime("2025-10-26 00:30:00.000Z", ams), FormatTaskTime("2025-10-26 01:30:00.000Z", ams); a != "02:30" || b != "02:30" {
		t.Errorf("fall back format: %q %q", a, b)
	}

	// Bucketing on the spring-forward day. now = 14:00 CEST = 12:00Z.
	now := at(t, "2025-03-30 12:00:00.000Z")
	tasks := []Task{
		{ID: "mar29-2330", Assignee: []string{"a"}, Due: "2025-03-29 22:30:00.000Z"}, // 23:30 CET Mar 29: overdue 1d
		{ID: "mar30-0030", Assignee: []string{"a"}, Due: "2025-03-29 23:30:00.000Z"}, // 00:30 CET Mar 30: today
		{ID: "mar30-0330", Assignee: []string{"a"}, Due: "2025-03-30 01:30:00.000Z"}, // 03:30 CEST: today
		{ID: "mar30-2350", Assignee: []string{"a"}, Due: "2025-03-30 21:50:00.000Z"}, // 23:50 CEST: today
		{ID: "mar31-0010", Assignee: []string{"a"}, Due: "2025-03-30 22:10:00.000Z"}, // 00:10 CEST Mar 31: future
	}
	got := BucketTasksForDay(tasks, "a", ams, now)
	want := []string{"mar29-2330", "mar30-0030", "mar30-0330", "mar30-2350"}
	if !reflect.DeepEqual(ids(got.Timed), want) {
		t.Errorf("dst today = %v want %v", ids(got.Timed), want)
	}
	if d := DaysOverdue("2025-03-29 22:30:00.000Z", ams, now); d != 1 {
		t.Errorf("dst days overdue: %d", d)
	}
	// Whole-day difference across the spring change is exact (calendar-key based).
	if d := DaysOverdue("2025-03-28 12:00:00.000Z", ams, now); d != 2 {
		t.Errorf("across spring DST: %d", d)
	}
	if d := DaysOverdue("2025-10-25 12:00:00.000Z", ams, at(t, "2025-10-27 12:00:00.000Z")); d != 2 {
		t.Errorf("across fall DST: %d", d)
	}

	// At 23:30 CET Mar 29, now+24h would be 00:30 CEST Mar 31 (the 30th has
	// only 23 hours). Tomorrow must still be Mar 30.
	late := at(t, "2025-03-29 22:30:00.000Z")
	tt := []Task{
		{ID: "mar30", Assignee: []string{"a"}, Due: "2025-03-30 08:00:00.000Z"},
		{ID: "mar31", Assignee: []string{"a"}, Due: "2025-03-31 08:00:00.000Z"},
	}
	if got := ids(BucketAssignedTasksForTomorrow(tt, "a", ams, late).Timed); !reflect.DeepEqual(got, []string{"mar30"}) {
		t.Errorf("tomorrow across spring DST = %v", got)
	}
	// Fall back: 23:30 CEST Oct 25 -> tomorrow is Oct 26.
	fall := []Task{{ID: "oct26", Assignee: []string{"a"}, Due: "2025-10-26 10:00:00.000Z"}}
	if got := ids(BucketAssignedTasksForTomorrow(fall, "a", ams, at(t, "2025-10-25 21:30:00.000Z")).Timed); !reflect.DeepEqual(got, []string{"oct26"}) {
		t.Errorf("tomorrow across fall DST = %v", got)
	}
	for _, c := range []struct {
		key  string
		n    int
		want string
	}{{"2025-03-29", 1, "2025-03-30"}, {"2025-10-26", -1, "2025-10-25"}, {"2025-12-31", 1, "2026-01-01"}, {"2024-02-28", 1, "2024-02-29"}, {"bad", 1, ""}} {
		if got := AddDaysToKey(c.key, c.n); got != c.want {
			t.Errorf("AddDaysToKey(%q,%d) = %q want %q", c.key, c.n, got, c.want)
		}
	}
	// Earlier that evening it behaves normally.
	if got := ids(BucketAssignedTasksForTomorrow(tt, "a", ams, at(t, "2025-03-29 20:00:00.000Z")).Timed); !reflect.DeepEqual(got, []string{"mar30"}) {
		t.Errorf("tomorrow before DST edge = %v", got)
	}
}

func TestFormatTaskDueDateTime(t *testing.T) {
	tests := []struct {
		name string
		task Task
		tz   string
		want string
	}{
		{"timed", Task{Due: "2025-07-31 11:00:00.000Z"}, ams, "31 Jul, 13:00"},
		{"all day", Task{Due: "2025-07-31 11:00:00.000Z", AllDay: true}, ams, "31 Jul"},
		{"single digit day, no pad", Task{Due: "2025-09-05 07:30:00.000Z"}, ams, "5 Sep, 09:30"},
		{"no due", Task{}, ams, ""},
		{"date crosses in zone", Task{Due: "2025-07-31 22:30:00.000Z"}, ams, "1 Aug, 00:30"},
		{"all-day stored at UTC midnight keeps its UTC date in a negative zone", Task{Due: "2025-07-31 00:00:00.000Z", AllDay: true}, "America/New_York", "31 Jul"},
		{"all-day at UTC midnight in Amsterdam", Task{Due: "2025-07-31 00:00:00.000Z", AllDay: true}, ams, "31 Jul"},
	}
	for _, tc := range tests {
		if got := FormatTaskDueDateTime(tc.task, tc.tz); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	if got := FormatTaskTime("2025-09-24 07:30:00.000Z", ams); got != "09:30" {
		t.Errorf("FormatTaskTime: %q", got)
	}
	if got := FormatTaskTime("2025-09-24 07:30:00.000Z", "Asia/Tokyo"); got != "16:30" {
		t.Errorf("FormatTaskTime tokyo: %q", got)
	}
	if got := FormatTaskTime("nope", ams); got != "" {
		t.Errorf("bad: %q", got)
	}
}

func TestInboxUnassignedNotInDayViewUnlessCreator(t *testing.T) {
	now := at(t, "2025-09-24 12:00:00.000Z")
	tasks := []Task{{ID: "i", CreatedBy: "b", Status: StatusOpen, Due: "2025-09-24 08:00:00.000Z"}}
	if got := BucketTasksForDay(tasks, "a", ams, now); len(got.Timed) != 0 {
		t.Errorf("inbox task leaked to non-creator: %v", ids(got.Timed))
	}
	if got := BucketTasksForDay(tasks, "b", ams, now); len(got.Timed) != 1 {
		t.Errorf("creator should observe inbox task")
	}
	if l := ObserverLabelFor(tasks[0], nil); l != "Inbox" {
		t.Errorf("label %q", l)
	}
}

func TestUnknownTimezoneFallsBackToUTC(t *testing.T) {
	if got := FormatTaskTime("2025-09-24 07:30:00.000Z", "Not/AZone"); got != "07:30" {
		t.Errorf("got %q", got)
	}
}

func TestWithZone(t *testing.T) {
	for in, want := range map[string]bool{"": true, "Local": true, "Not/AZone": true, "/etc/localtime": true, "Europe/Amsterdam": false} {
		h, used := WithZone(Household{Timezone: in}, "Europe/London")
		if used != want {
			t.Errorf("%q: fallback %v, want %v", in, used, want)
		}
		if want && h.Timezone != "Europe/London" || !want && h.Timezone != in {
			t.Errorf("%q: zone %q", in, h.Timezone)
		}
	}
}

func TestDoneLateDaysFor(t *testing.T) {
	now := at(t, "2025-11-26 10:00:00.000Z") // Wed 26 Nov, 11:00 Amsterdam
	task := func(due, doneAt string) Task {
		tk := Task{ID: "x", Assignee: []string{"m1"}, Due: due, Status: StatusOpen}
		if doneAt != "" {
			tk.Status, tk.DoneAt = StatusDone, doneAt
		}
		return tk
	}
	for name, c := range map[string]struct {
		tk   Task
		want int
	}{
		"yesterday's, ticked today":        {task("2025-11-25 08:00:00.000Z", "2025-11-26 09:00:00.000Z"), 1},
		"a week late, ticked today":        {task("2025-11-19 08:00:00.000Z", "2025-11-26 09:00:00.000Z"), 7},
		"today's, ticked today":            {task("2025-11-26 08:00:00.000Z", "2025-11-26 09:00:00.000Z"), 0},
		"late, but ticked yesterday":       {task("2025-11-20 08:00:00.000Z", "2025-11-25 09:00:00.000Z"), 0},
		"not done":                         {task("2025-11-25 08:00:00.000Z", ""), 0},
		"ticked just after midnight local": {task("2025-11-25 08:00:00.000Z", "2025-11-25 23:30:00.000Z"), 1},
		"all-day yesterday, ticked today":  {Task{ID: "y", Assignee: []string{"m1"}, Due: "2025-11-25 00:00:00.000Z", AllDay: true, Status: StatusDone, DoneAt: "2025-11-26 09:00:00.000Z"}, 1},
	} {
		if got := DoneLateDaysFor(c.tk, "m1", ams, now); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	// a shared task counts from the member's own completion
	shared := Task{ID: "s", Assignee: []string{"m1", "m2"}, Due: "2025-11-24 08:00:00.000Z", Status: StatusOpen,
		CompletedBy: []Completion{{Member: "m1", DoneAt: "2025-11-26 09:00:00.000Z"}, {Member: "m2", DoneAt: "2025-11-24 09:00:00.000Z"}}}
	if got := DoneLateDaysFor(shared, "m1", ams, now); got != 2 {
		t.Errorf("shared, mine today: %d", got)
	}
	if got := DoneLateDaysFor(shared, "m2", ams, now); got != 0 {
		t.Errorf("shared, theirs on time: %d", got)
	}
}
