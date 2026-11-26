package domain

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// Quick add (§5.7): the pure part. It turns what the panel collected into the
// POST body NewTaskPage.tsx sends, so the TUI creates tasks exactly like the
// web form does.
//
// The TS reference is:
//
//	const due = date ? fromZonedTime(`${date}T${time || '00:00'}`, tz) : null
//	createTask({
//	  title: title.trim(), assignee,
//	  due: due ? due.toISOString() : null,
//	  all_day: date ? !time : undefined,
//	  type: 'task', recurrence: null, series_id: null, rotation: null,
//	  source: 'manual',
//	})   // and createTask adds status: 'open'
//
// A repeating chore (step 7, QuickAddInput.Repeat) instead sends, as the TS
// does with "Repeats" on:
//
//	assignee: [rotation[0] ?? assignee[0]] (none: []), type: 'chore',
//	recurrence: recurrenceString, series_id: randomUUID(),
//	rotation: rotation.length > 0 ? rotation : null
//
// and needs a date. See rrule.go for the string.
//
// So an all-day task is stored as household-local midnight of its day (not
// UTC midnight), with all_day true; a task with no date sends due null and
// leaves all_day out.

// When says which day the task is for.
type When int

const (
	WhenNone     When = iota // no date: due null (the web form's empty date)
	WhenToday                // today in the household zone
	WhenTomorrow             // tomorrow in the household zone
	WhenDate                 // QuickAddInput.Date
)

// QuickAddInput is everything the quick-add panel collects.
type QuickAddInput struct {
	Title string
	// Assignee: empty = inbox, several = shared.
	Assignee []MemberID
	When     When
	// Date is a yyyy-MM-dd day, used when When is WhenDate.
	Date string
	// Clock is the optional time as typed ("" = anytime / all day). It is
	// only used when there is a date, like the web form's disabled time input.
	Clock string
	// Repeat makes it a recurring chore (nil = a plain task). It needs a
	// date; Rotation (members in the order they were picked) is optional.
	// Assignee is then only the fallback for the one assignee, as in
	// NewTaskPage: `[rotation[0] ?? assignee[0]]`.
	Repeat   *Repeat
	Rotation []MemberID
	// SeriesID is the new series' id; "" makes QuickAddPayload draw a fresh
	// one (crypto.randomUUID() in the web). Tests pin it.
	SeriesID string
}

// ParseClock reads a time typed as HH:MM, H:MM, HHMM or HMM and returns it
// as "HH:MM". ok is false for anything else (including 24:00 and :60).
func ParseClock(s string) (clock string, ok bool) {
	s = strings.TrimSpace(s)
	var h, m string
	if strings.Count(s, ":") == 2 { // HH:MM:SS, an <input type=time> value: seconds ignored
		sec := s[strings.LastIndexByte(s, ':')+1:]
		if _, ok := atoiDigits(sec); !ok || len(sec) != 2 {
			return "", false
		}
		if n, _ := atoiDigits(sec); n > 59 {
			return "", false
		}
		s = s[:strings.LastIndexByte(s, ':')]
	}
	if i := strings.IndexByte(s, ':'); i >= 0 {
		h, m = s[:i], s[i+1:]
		if len(h) < 1 || len(h) > 2 || len(m) != 2 {
			return "", false
		}
	} else {
		if len(s) != 3 && len(s) != 4 {
			return "", false
		}
		h, m = s[:len(s)-2], s[len(s)-2:]
	}
	hh, ok1 := atoiDigits(h)
	mm, ok2 := atoiDigits(m)
	if !ok1 || !ok2 || hh > 23 || mm > 59 {
		return "", false
	}
	return pad2(hh) + ":" + pad2(mm), true
}

func atoiDigits(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}

func pad2(n int) string { return string([]byte{byte('0' + n/10), byte('0' + n%10)}) }

// TodayKey is today's yyyy-MM-dd in the household zone (unknown zone: UTC).
func TodayKey(now time.Time, tz string) string { return dayKey(now, mustLoc(tz)) }

// DateKey resolves a When to a yyyy-MM-dd day ("" for WhenNone). Tomorrow is
// the next calendar date, never now+24h, so a DST day cannot skip or repeat
// a day.
func DateKey(w When, date string, now time.Time, tz string) string {
	switch w {
	case WhenToday:
		return TodayKey(now, tz)
	case WhenTomorrow:
		return AddDaysToKey(TodayKey(now, tz), 1)
	case WhenDate:
		return date
	}
	return ""
}

// ZonedInstant is date-fns-tz fromZonedTime for a "yyyy-MM-ddTHH:mm" string:
// the instant at which the wall clock in loc reads date and clock ("" =
// midnight).
//
// In the two DST edge cases the TS is only partly defined, and this port
// pins them down:
//   - a time that does not exist (spring forward, 02:30 in Amsterdam): the
//     TS uses the offset in force after the change, so 02:30 becomes
//     00:30Z, i.e. 01:30 CET. Ported exactly.
//   - a time that happens twice (fall back): the TS answer depends on the
//     browser's own time zone (verified: it flips between the two instants
//     with TZ=UTC and TZ=America/Los_Angeles), so there is no single answer
//     to port. This picks the first occurrence (the earlier instant).
func ZonedInstant(date, clock string, loc *time.Location) (time.Time, error) {
	d, err := time.Parse(dayKeyLayout, date)
	if err != nil {
		return time.Time{}, errors.New("invalid date " + date)
	}
	hh, mm := 0, 0
	if clock != "" {
		c, ok := ParseClock(clock)
		if !ok {
			return time.Time{}, errors.New("invalid time " + clock)
		}
		hh, _ = atoiDigits(c[:2])
		mm, _ = atoiDigits(c[3:])
	}
	wall := time.Date(d.Year(), d.Month(), d.Day(), hh, mm, 0, 0, time.UTC) // the wall clock, read as UTC
	offAt := func(t time.Time) int { _, o := t.In(loc).Zone(); return o }
	offs := []int{offAt(wall.Add(-24 * time.Hour)), offAt(wall.Add(24 * time.Hour))}
	if offs[0] == offs[1] {
		offs = offs[:1]
	}
	var valid []time.Time
	maxOff := offs[0]
	for _, o := range offs {
		maxOff = max(maxOff, o)
		if inst := wall.Add(-time.Duration(o) * time.Second); offAt(inst) == o {
			valid = append(valid, inst)
		}
	}
	switch len(valid) {
	case 0: // the gap
		return wall.Add(-time.Duration(maxOff) * time.Second), nil
	default: // 1 = normal; 2 = the repeated hour, earliest first
		sort.Slice(valid, func(i, j int) bool { return valid[i].Before(valid[j]) })
		return valid[0], nil
	}
}

// QuickAddPayload builds the POST body for a quick-add task, as
// NewTaskPage.tsx's handleSubmit does. The client never sends household or
// created_by (stamp.pb.js sets them). It returns an error for an empty
// title, a bad Clock, or a bad Date.
func QuickAddPayload(in QuickAddInput, tz string, now time.Time) (map[string]any, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, errors.New("title required")
	}
	assignee := append([]MemberID{}, in.Assignee...) // non-nil: sends [] for the inbox
	typ, src := TypeTask, SourceManual
	if in.Repeat != nil {
		typ = TypeChore
		// Recurring tasks stay single-assignee: rotation[0], else the one
		// plain pick, else nobody.
		assignee = []MemberID{}
		if id := SeriesAssignee(in.Rotation, in.Assignee); id != "" {
			assignee = []MemberID{id}
		}
	}
	ni := NewTaskInput{Title: title, Assignee: assignee, Type: &typ, Source: &src}

	date := DateKey(in.When, in.Date, now, tz)
	if in.Repeat != nil && date == "" {
		return nil, errors.New("repeat needs a date")
	}
	var none *string
	ni.Due = &none // due: null unless there is a date
	clock := strings.TrimSpace(in.Clock)
	if date != "" {
		inst, err := ZonedInstant(date, clock, mustLoc(tz))
		if err != nil {
			return nil, err
		}
		s := isoUTC(inst)
		p := &s
		ni.Due = &p
		allDay := clock == ""
		ni.AllDay = &allDay
	}
	if in.Repeat != nil {
		rule, err := BuildRRule(*in.Repeat, date, clock, mustLoc(tz))
		if err != nil {
			return nil, err
		}
		id := in.SeriesID
		if id == "" {
			id = NewSeriesID()
		}
		ni.Recurrence, ni.SeriesID = &rule, &id
		if len(in.Rotation) > 0 {
			ni.Rotation = append([]MemberID{}, in.Rotation...)
		}
	}
	m := NewTaskPayload(ni)
	// NewTaskPage sends these three as explicit nulls when they do not
	// apply; NewTaskInput cannot express null for them.
	for _, k := range []string{"recurrence", "series_id", "rotation"} {
		if _, ok := m[k]; !ok {
			m[k] = nil
		}
	}
	return m, nil
}

// NewTaskFromPayload is the local twin of the server creating a task from a
// QuickAddPayload: the optimistic record shown before the server answers.
// household and createdBy are what stamp.pb.js adds server-side.
func NewTaskFromPayload(id TaskID, household HouseholdID, createdBy MemberID, payload map[string]any) Task {
	t := ApplyPatch(Task{ID: id, Household: household, CreatedBy: createdBy, Status: StatusOpen}, payload)
	if v, ok := payload["type"].(TaskType); ok {
		t.Type = v
	}
	if v, ok := payload["source"].(TaskSource); ok {
		t.Source = v
	}
	if v, ok := payload["recurrence"].(string); ok {
		t.Recurrence = v
	}
	if v, ok := payload["series_id"].(string); ok {
		t.SeriesID = v
	}
	if ids, ok := patchIDs(payload["rotation"]); ok && len(ids) > 0 {
		t.Rotation = ids
	}
	if t.Assignee == nil {
		t.Assignee = []MemberID{}
	}
	return t
}
