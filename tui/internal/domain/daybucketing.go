package domain

// Port of src/data/dayBucketing.ts. The TS file is the source of truth: the
// TUI must bucket tasks exactly like the web app; fixes are made in both
// together (the all-day UTC-midnight rule and TaskProgressFor).
//
// Differences forced by the language, applied uniformly:
//   - Everything that reads "now" (`new Date()` / Date.now() in TS) takes a
//     `now time.Time` parameter instead.
//   - The space timezone is an IANA name, resolved with
//     time.LoadLocation (never time.Local). date-fns-tz throws a RangeError
//     on an unknown zone; here an unknown zone falls back to UTC. Use
//     LoadHouseholdLocation first if you want to surface that error.
//   - TS `string | null` / `string | undefined` results become "" in Go.
//   - TS `new Date(str)` yielding Invalid Date makes formatInTimeZone throw;
//     here an unparseable due/done_at is treated as "no usable instant":
//     the task is skipped by the bucketers and formatters return "".

import (
	"sort"
	"sync"
	"time"
	_ "time/tzdata" // embed the zone database so LoadLocation works anywhere
)

// DayBuckets is the result of bucketing tasks for one day.
type DayBuckets struct {
	// Timed: due != "" && !AllDay, sorted by effective due ascending.
	Timed []Task
	// Anytime: due != "" && AllDay, in input order.
	Anytime []Task
}

var locCache sync.Map // name -> *time.Location

// LoadHouseholdLocation resolves an IANA zone name (cached).
func LoadHouseholdLocation(name string) (*time.Location, error) {
	if v, ok := locCache.Load(name); ok {
		return v.(*time.Location), nil
	}
	l, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	locCache.Store(name, l)
	return l, nil
}

func mustLoc(name string) *time.Location {
	l, err := LoadHouseholdLocation(name)
	if err != nil {
		return time.UTC
	}
	return l
}

var pbLayouts = []string{
	"2006-01-02 15:04:05Z07:00", // PocketBase: "2025-09-24 07:30:00.000Z" (fraction optional)
	"2006-01-02T15:04:05Z07:00", // ISO / RFC3339
	"2006-01-02",                // date-only; JS treats it as UTC midnight
}

// ParsePBTime parses a raw PocketBase (or ISO 8601) timestamp into an
// instant, mirroring what JS `new Date(str)` accepts for these inputs.
func ParsePBTime(s string) (time.Time, bool) {
	for _, layout := range pbLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

const dayKeyLayout = "2006-01-02" // date-fns 'yyyy-MM-dd'

func dayKey(t time.Time, loc *time.Location) string { return t.In(loc).Format(dayKeyLayout) }

// isUTCMidnight: t is exactly 00:00:00.000 UTC.
func isUTCMidnight(t time.Time) bool {
	u := t.UTC()
	return u.Hour() == 0 && u.Minute() == 0 && u.Second() == 0 && u.Nanosecond() == 0
}

// TaskDayKey is the yyyy-MM-dd day an instant falls on for task (port of
// taskDayKey). An all-day task has no time of day: an `all_day` task's Due that
// is exactly 00:00:00.000 UTC takes its date from the UTC date (older data and
// other writers store UTC midnight, which reads a day early in zones behind
// UTC); everything else uses the space-local date. Current writers store
// all-day tasks at space-local midnight, which this leaves alone. Only
// task.Due gets the rule; done_at etc. are real instants.
func TaskDayKey(task Task, instant string, loc *time.Location) (string, bool) {
	t, ok := ParsePBTime(instant)
	if !ok {
		return "", false
	}
	if task.AllDay && instant == task.Due && isUTCMidnight(t) {
		return t.UTC().Format(dayKeyLayout), true
	}
	return dayKey(t, loc), true
}

// EffectiveDue is the instant a task is "on": done_at for a done task that
// has one, otherwise due. "" = none (TS null).
func EffectiveDue(task Task) string {
	if task.Status == StatusDone && task.DoneAt != "" {
		return task.DoneAt
	}
	return task.Due
}

// EffectiveDueFor is EffectiveDue from memberID's point of view: for a
// multi-assign task they've finished their part of, their own completion
// time (the task itself stays open until everyone is done).
func EffectiveDueFor(task Task, memberID MemberID) string {
	if len(task.Assignee) > 1 && contains(task.Assignee, memberID) {
		for _, c := range task.CompletedBy {
			if c.Member == memberID && c.DoneAt != "" {
				return c.DoneAt
			}
		}
	}
	return EffectiveDue(task)
}

// AddDaysToKey shifts a yyyy-MM-dd day key by whole calendar days. Done on
// the date, never as now ± 24h, which lands on the wrong day near midnight
// on a 23h/25h DST day. Returns "" for an unparseable key.
func AddDaysToKey(key string, days int) string {
	d, err := time.Parse(dayKeyLayout, key)
	if err != nil {
		return ""
	}
	return d.AddDate(0, 0, days).Format(dayKeyLayout)
}

func contains(ids []MemberID, id MemberID) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// IsTaskDoneFor reports whether task is done from memberID's point of view.
func IsTaskDoneFor(task Task, memberID MemberID) bool {
	if len(task.Assignee) <= 1 {
		return task.Status == StatusDone
	}
	if contains(task.Assignee, memberID) {
		for _, c := range task.CompletedBy {
			if c.Member == memberID {
				return true
			}
		}
		return false
	}
	return task.Status == StatusDone
}

// IsRelevantToMember: assignee or creator.
func IsRelevantToMember(task Task, memberID MemberID) bool {
	return contains(task.Assignee, memberID) || task.CreatedBy == memberID
}

// IsObserverRow: created by memberID but not assigned to them.
func IsObserverRow(task Task, memberID MemberID) bool {
	return task.CreatedBy == memberID && !contains(task.Assignee, memberID)
}

// ObserverLabelFor: single assignee's name ("?" if unknown), "Inbox" if
// unclaimed, "" for multi-assign.
func ObserverLabelFor(task Task, members []Member) string {
	if len(task.Assignee) > 1 {
		return ""
	}
	if len(task.Assignee) == 1 {
		for _, m := range members {
			if m.ID == task.Assignee[0] {
				return m.Name
			}
		}
		return "?"
	}
	return "Inbox"
}

// TaskProgressFor returns "x/y" for a multi-assign task's creator, or ""
// (TS undefined) otherwise. x counts distinct completions by members still in
// Assignee, so a member removed since never pushes it past y.
func TaskProgressFor(task Task, memberID MemberID) string {
	if task.CreatedBy != memberID || len(task.Assignee) <= 1 {
		return ""
	}
	done := map[MemberID]bool{}
	for _, c := range task.CompletedBy {
		if contains(task.Assignee, c.Member) {
			done[c.Member] = true
		}
	}
	return itoa(len(done)) + "/" + itoa(len(task.Assignee))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func sortTimed(ts []Task, instant func(Task) string) {
	// JS Array.prototype.sort is stable; so is this.
	sort.SliceStable(ts, func(i, j int) bool {
		a, _ := ParsePBTime(instant(ts[i]))
		b, _ := ParsePBTime(instant(ts[j]))
		return a.Before(b)
	})
}

func split(relevant []Task, instant func(Task) string) DayBuckets {
	b := DayBuckets{Timed: []Task{}, Anytime: []Task{}}
	for _, t := range relevant {
		if t.AllDay {
			b.Anytime = append(b.Anytime, t)
		} else {
			b.Timed = append(b.Timed, t)
		}
	}
	sortTimed(b.Timed, instant)
	return b
}

// BucketTasksForDay ports bucketTasksForDay. `now` replaces new Date().
// A task done for memberID shows on the day they finished it
// (EffectiveDueFor), including their part of a still-open shared task.
func BucketTasksForDay(tasks []Task, memberID MemberID, spaceTimezone string, now time.Time) DayBuckets {
	loc := mustLoc(spaceTimezone)
	todayKey := dayKey(now, loc)

	var relevant []Task
	for _, t := range tasks {
		if !IsRelevantToMember(t, memberID) || t.Due == "" {
			continue
		}
		if IsTaskDoneFor(t, memberID) {
			k, ok := TaskDayKey(t, EffectiveDueFor(t, memberID), loc)
			if ok && k == todayKey {
				relevant = append(relevant, t)
			}
			continue
		}
		k, ok := TaskDayKey(t, t.Due, loc)
		if ok && k <= todayKey {
			relevant = append(relevant, t)
		}
	}
	return split(relevant, func(t Task) string { return EffectiveDueFor(t, memberID) })
}

// BucketAssignedTasksForTomorrow ports bucketAssignedTasksForTomorrow.
// Tomorrow is today's space day key + 1 calendar day (AddDaysToKey).
func BucketAssignedTasksForTomorrow(tasks []Task, memberID MemberID, spaceTimezone string, now time.Time) DayBuckets {
	loc := mustLoc(spaceTimezone)
	tomorrowKey := AddDaysToKey(dayKey(now, loc), 1)

	var relevant []Task
	for _, t := range tasks {
		if !contains(t.Assignee, memberID) || t.Due == "" {
			continue
		}
		if k, ok := TaskDayKey(t, t.Due, loc); ok && k == tomorrowKey {
			relevant = append(relevant, t)
		}
	}
	return split(relevant, func(t Task) string { return t.Due })
}

// DaysOverdue: whole space-calendar days between due's day and today;
// 0 if due today/future (or unparseable). Treats due as a timed instant; use
// DaysOverdueFor for a task so the all-day UTC-midnight rule applies.
func DaysOverdue(due string, spaceTimezone string, now time.Time) int {
	return daysOverdue(Task{Due: due}, spaceTimezone, now)
}

// DaysOverdueFor is DaysOverdue for a task (port of daysOverdueFor): 0 without
// a due, and an all-day task at UTC midnight counts by its UTC date.
func DaysOverdueFor(task Task, spaceTimezone string, now time.Time) int {
	if task.Due == "" {
		return 0
	}
	return daysOverdue(task, spaceTimezone, now)
}

func daysOverdue(task Task, spaceTimezone string, now time.Time) int {
	loc := mustLoc(spaceTimezone)
	todayKey := dayKey(now, loc)
	dueKey, ok := TaskDayKey(task, task.Due, loc)
	if !ok || dueKey >= todayKey {
		return 0
	}
	today, _ := time.Parse(dayKeyLayout, todayKey)
	d, _ := time.Parse(dayKeyLayout, dueKey)
	return int((today.Sub(d).Hours() + 12) / 24) // exact multiples of 24h; Round()
}

// DoneLateDaysFor is, for a task memberID finished today, how many days
// after its due day that was: 1 for yesterday's task ticked today. 0 when the
// task is not done (for them), was finished on an earlier day, or was not
// late. The Today and All tasks rows show it next to the struck-through title.
func DoneLateDaysFor(task Task, memberID MemberID, spaceTimezone string, now time.Time) int {
	if task.Due == "" || !IsTaskDoneFor(task, memberID) {
		return 0
	}
	loc := mustLoc(spaceTimezone)
	doneAt, ok := ParsePBTime(EffectiveDueFor(task, memberID))
	if !ok || dayKey(doneAt, loc) != dayKey(now, loc) {
		return 0
	}
	return daysOverdue(task, spaceTimezone, now)
}

// FormatTaskTime formats due as "HH:mm" in the space zone. "" if unparseable.
func FormatTaskTime(due string, spaceTimezone string) string {
	t, ok := ParsePBTime(due)
	if !ok {
		return ""
	}
	return t.In(mustLoc(spaceTimezone)).Format("15:04")
}

// FormatTaskDueDateTime: "31 Jul, 13:00" for timed, "31 Jul" for all-day,
// "" when no due. Month abbreviations are English (date-fns en-US default).
func FormatTaskDueDateTime(task Task, spaceTimezone string) string {
	if task.Due == "" {
		return ""
	}
	t, ok := ParsePBTime(task.Due)
	if !ok {
		return ""
	}
	if task.AllDay {
		// Format the (floating) day key itself, so the UTC-midnight rule holds.
		key, _ := TaskDayKey(task, task.Due, mustLoc(spaceTimezone))
		d, _ := time.Parse(dayKeyLayout, key)
		return d.Format("2 Jan")
	}
	date := t.In(mustLoc(spaceTimezone)).Format("2 Jan")
	return date + ", " + FormatTaskTime(task.Due, spaceTimezone)
}
