package localstore

// The next occurrence of a repeating task: a Go port of
// pb_hooks/recurrence.pb.js (design doc §4.3 Hook 2), run inside the write that
// completed the task. The date arithmetic is domain.HookNextDue, which ports
// the hook's own (RRULE with a TZOFFSET floating DTSTART, the BYDAY scan limit
// 7*|interval|+7); this file is the rest of the hook: the open-to-done edge,
// the duplicate guard, the rotation and what is copied.

import (
	"time"

	"vandag/tui/internal/domain"
)

// spawnNext returns the task that completing `after` (which was `before`)
// creates, if the hook would create one. It fires only on the open-to-done
// edge of a task with a recurrence and a due date. A rule the hook rejects (an
// unsupported FREQ) creates nothing and does not fail the update.
func (s *Store) spawnNext(tasks []domain.Task, before, after domain.Task) (domain.Task, bool) {
	if before.Status != domain.StatusOpen || after.Status != domain.StatusDone || after.Recurrence == "" || after.Due == "" {
		return domain.Task{}, false
	}
	due, ok := domain.ParsePBTime(after.Due)
	if !ok {
		return domain.Task{}, false
	}
	if !domain.HookRuleUsable(after.Recurrence) {
		return domain.Task{}, false // a hand-edited INTERVAL or BYMONTHDAY the app never writes
	}
	cur := due.UTC().Truncate(time.Second) // the hook reads due with unix(): whole seconds
	next, err := domain.HookNextDue(after.Recurrence, cur)
	if err != nil {
		return domain.Task{}, false
	}
	if seriesHasLater(tasks, after.SeriesID, cur) {
		return domain.Task{}, false
	}
	stamp, _ := s.stampNow()
	return domain.Task{
		ID:         s.freshID(tasks),
		Household:  after.Household,
		Title:      after.Title,
		Notes:      after.Notes,
		Assignee:   nextAssignee(after.Rotation, after.Assignee),
		CreatedBy:  after.CreatedBy,
		Due:        next.UTC().Format(pbLayout),
		AllDay:     after.AllDay,
		Type:       after.Type,
		Status:     domain.StatusOpen,
		Recurrence: after.Recurrence,
		SeriesID:   after.SeriesID,
		Rotation:   append([]domain.MemberID(nil), after.Rotation...),
		Source:     after.Source,
		Created:    stamp,
		Updated:    stamp,
	}, true
}

// seriesHasLater is the hook's idempotence guard: any task of the series, open
// or done, with a due later than cur blocks a new occurrence (a moved next one
// too). A task with no series id is never guarded.
func seriesHasLater(tasks []domain.Task, series string, cur time.Time) bool {
	if series == "" {
		return false
	}
	for _, t := range tasks {
		if t.SeriesID != series || t.Due == "" {
			continue
		}
		if at, ok := domain.ParsePBTime(t.Due); ok && at.After(cur) {
			return true
		}
	}
	return false
}

// nextAssignee is nextAssigneeFor: with no rotation the assignees are copied
// whole; otherwise the next member of the rotation after the first assignee
// (the first of the rotation when that one is not in it, or there is none).
func nextAssignee(rotation, assignee []domain.MemberID) []domain.MemberID {
	if len(rotation) == 0 {
		return append([]domain.MemberID{}, assignee...)
	}
	first := ""
	if len(assignee) > 0 {
		first = assignee[0]
	}
	return []domain.MemberID{domain.NextAssignee(rotation, first)}
}

// freshID is an id no task in tasks has.
func (s *Store) freshID(tasks []domain.Task) string {
	for {
		if id := s.o.NewID(); idRE.MatchString(id) && indexOf(tasks, id) < 0 {
			return id
		}
	}
}
