package domain

import (
	"reflect"
	"testing"
	"time"
)

// UpdatesContext.newTasks, one condition at a time: a task that passes them
// all is new, and negating any single one makes it not new.
func TestNewTasksForEachConditionAlone(t *testing.T) {
	const seen = int64(1_000_000)
	after := time.UnixMilli(seen + 1).UTC().Format("2006-01-02 15:04:05.000Z")
	atSeen := time.UnixMilli(seen).UTC().Format("2006-01-02 15:04:05.000Z")
	before := time.UnixMilli(seen - 1).UTC().Format("2006-01-02 15:04:05.000Z")
	base := Task{ID: "t", Title: "T", Assignee: []string{"me"}, CreatedBy: "other", Created: after, Status: StatusOpen}
	with := func(f func(*Task)) Task { c := base; f(&c); return c }

	for name, tc := range map[string]struct {
		task Task
		want bool
	}{
		"passes every condition":             {base, true},
		"unassigned (inbox)":                 {with(func(t *Task) { t.Assignee = nil }), true},
		"shared with me":                     {with(func(t *Task) { t.Assignee = []string{"x", "me"} }), true},
		"done does not matter":               {with(func(t *Task) { t.Status = StatusDone }), true},
		"no due does not matter":             {with(func(t *Task) { t.Due = "" }), true},
		"created_by empty":                   {with(func(t *Task) { t.CreatedBy = "" }), false},
		"created by me":                      {with(func(t *Task) { t.CreatedBy = "me" }), false},
		"assigned to someone else":           {with(func(t *Task) { t.Assignee = []string{"x"} }), false},
		"shared between others":              {with(func(t *Task) { t.Assignee = []string{"x", "y"} }), false},
		"created exactly at lastSeen":        {with(func(t *Task) { t.Created = atSeen }), false},
		"created before lastSeen":            {with(func(t *Task) { t.Created = before }), false},
		"created missing (NaN > n is false)": {with(func(t *Task) { t.Created = "" }), false},
		"created unparseable":                {with(func(t *Task) { t.Created = "yesterday" }), false},
	} {
		got := NewTasksFor([]Task{tc.task}, "me", seen)
		if (len(got) == 1) != tc.want {
			t.Errorf("%s: new = %v, want %v", name, len(got) == 1, tc.want)
		}
	}
}

func TestNewTasksForKeepsOrderAndIgnoresKiosk(t *testing.T) {
	mk := func(id, created string) Task {
		return Task{ID: id, Assignee: []string{"me"}, CreatedBy: "o", Created: created}
	}
	ts := []Task{mk("a", "2025-11-26 10:00:00.000Z"), mk("b", "2025-11-26 08:00:00.000Z"), mk("c", "2025-11-26 09:00:00.000Z")}
	var ids []string
	for _, t := range NewTasksFor(ts, "me", 0) {
		ids = append(ids, t.ID)
	}
	if !reflect.DeepEqual(ids, []string{"a", "b", "c"}) {
		t.Errorf("order %v", ids)
	}
	if got := NewTasksFor(ts, "", 0); got != nil {
		t.Errorf("no me (kiosk): %v", got)
	}
}
