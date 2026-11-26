package domain

// NewTasksFor ports UpdatesContext.newTasks: the tasks someone else added
// that are assigned to me or sitting in the inbox, created after lastSeenMs
// (milliseconds since the epoch; 0 = never looked). Each condition is the
// web's: created_by is set and is not me; assignee includes me or is empty;
// created is strictly newer than lastSeen. A task whose created time cannot
// be parsed is never new (JS compares NaN > n as false). The input order is
// kept; nothing else (done, due) is looked at, as on the web.
//
// me == "" (the web's kiosk mode) yields nothing.
func NewTasksFor(tasks []Task, me MemberID, lastSeenMs int64) []Task {
	if me == "" {
		return nil
	}
	var out []Task
	for _, t := range tasks {
		if t.CreatedBy == "" || t.CreatedBy == me {
			continue
		}
		if !contains(t.Assignee, me) && len(t.Assignee) != 0 {
			continue
		}
		at, ok := ParsePBTime(t.Created)
		if !ok || at.UnixMilli() <= lastSeenMs {
			continue
		}
		out = append(out, t)
	}
	return out
}
