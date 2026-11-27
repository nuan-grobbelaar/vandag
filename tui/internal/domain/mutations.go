package domain

import "time"

// Pure payload builders, ported from src/data/mutations.ts. Each returns the
// PATCH/POST body as a map so that JSON null can be sent where the TS sends
// null (e.g. done_at: null). A struct with omitempty could not express that.
//
// Field presence rules (shared by the input structs below):
//   - nil pointer / nil slice = field left out of the body (JS undefined).
//   - non-nil value = sent as-is.
//   - Due is **string so it can also be sent as null (JS `due: null`, meaning
//     "no date"): nil = omit, *nil = null, **v = the string.

// NewTaskInput mirrors the TS NewTaskInput. It has no household or created_by
// on purpose: stamp.pb.js sets both server-side (§4.4).
type NewTaskInput struct {
	Title      string
	Notes      *string
	Assignee   []MemberID
	Due        **string
	AllDay     *bool
	Type       *TaskType
	Recurrence *string
	SeriesID   *string
	Rotation   []MemberID
	Source     *TaskSource
}

// TaskEditInput mirrors the TS TaskEditInput: only the fields the caller set
// are sent. Assignee is *[]MemberID so that a pointer to an empty slice can
// clear the assignees (sent as []), and nil means leave alone.
type TaskEditInput struct {
	Title    *string
	Notes    *string
	Assignee *[]MemberID
	Due      **string
	AllDay   *bool
}

// NewTaskPayload is `{...input, status: 'open'}` from createTask.
func NewTaskPayload(in NewTaskInput) map[string]any {
	m := map[string]any{
		"title":  in.Title,
		"status": string(StatusOpen),
	}
	if in.Notes != nil {
		m["notes"] = *in.Notes
	}
	if in.Assignee != nil {
		m["assignee"] = idList(in.Assignee)
	}
	setDue(m, in.Due)
	if in.AllDay != nil {
		m["all_day"] = *in.AllDay
	}
	if in.Type != nil {
		m["type"] = *in.Type
	}
	if in.Recurrence != nil {
		m["recurrence"] = *in.Recurrence
	}
	if in.SeriesID != nil {
		m["series_id"] = *in.SeriesID
	}
	if in.Rotation != nil {
		m["rotation"] = idList(in.Rotation)
	}
	if in.Source != nil {
		m["source"] = *in.Source
	}
	return m
}

// ClaimPatch is `{assignee: [memberId]}` from claim.
func ClaimPatch(memberID MemberID) map[string]any {
	return map[string]any{"assignee": []MemberID{memberID}}
}

// ToggleDonePatch is `{status, done_at}` from toggleDone. done_at is null when
// undone.
func ToggleDonePatch(done bool, now time.Time) map[string]any {
	if done {
		return map[string]any{
			"status":  string(StatusDone),
			"done_at": isoUTC(now),
		}
	}
	return map[string]any{
		"status":  string(StatusOpen),
		"done_at": nil,
	}
}

// ToggleDoneForPatch is toggleTaskDoneFor. A task with at most one assignee
// falls back to ToggleDonePatch. For multi-assign, it records this member's
// completion in completed_by (replacing any earlier entry for the same
// member, so re-toggling never duplicates). status and done_at are a derived
// "done by everyone" flag: done only when every assignee has completed.
func ToggleDoneForPatch(task Task, memberID MemberID, done bool, now time.Time) map[string]any {
	if len(task.Assignee) <= 1 {
		return ToggleDonePatch(done, now)
	}

	completedBy := make([]Completion, 0, len(task.CompletedBy)+1)
	for _, c := range task.CompletedBy {
		if c.Member != memberID {
			completedBy = append(completedBy, c)
		}
	}
	if done {
		completedBy = append(completedBy, Completion{Member: memberID, DoneAt: isoUTC(now)})
	}

	allDone := true
	for _, id := range task.Assignee {
		if !hasCompletion(completedBy, id) {
			allDone = false
			break
		}
	}

	if allDone {
		return map[string]any{
			"completed_by": completedBy,
			"status":       string(StatusDone),
			"done_at":      isoUTC(now),
		}
	}
	return map[string]any{
		"completed_by": completedBy,
		"status":       string(StatusOpen),
		"done_at":      nil,
	}
}

// TaskEditPatch is the body of updateTask: only the fields that are set.
func TaskEditPatch(in TaskEditInput) map[string]any {
	m := map[string]any{}
	if in.Title != nil {
		m["title"] = *in.Title
	}
	if in.Notes != nil {
		m["notes"] = *in.Notes
	}
	if in.Assignee != nil {
		m["assignee"] = idList(*in.Assignee)
	}
	setDue(m, in.Due)
	if in.AllDay != nil {
		m["all_day"] = *in.AllDay
	}
	return m
}

// setDue writes due according to the tri-state rules above.
func setDue(m map[string]any, due **string) {
	if due == nil {
		return
	}
	if *due == nil {
		m["due"] = nil
		return
	}
	m["due"] = **due
}

// idList copies ids into a non-nil slice so an empty list encodes as [] and
// not null.
func idList(ids []MemberID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, string(id))
	}
	return out
}

func hasCompletion(cs []Completion, member MemberID) bool {
	for _, c := range cs {
		if c.Member == member {
			return true
		}
	}
	return false
}

// isoUTC formats t like JS Date.prototype.toISOString(): UTC, millisecond
// precision, trailing Z (e.g. 2026-11-26T09:15:04.123Z).
func isoUTC(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// ISOUTC is isoUTC for other packages: the instant as JS toISOString() would
// print it (the form TaskPage.tsx sends for due).
func ISOUTC(t time.Time) string { return isoUTC(t) }
