package domain

import (
	"reflect"
	"testing"
	"time"
)

var applyNow = time.Date(2025, 11, 26, 10, 0, 0, 0, time.UTC)

func TestApplyPatchToggleSingleAssignee(t *testing.T) {
	task := Task{ID: "t", Title: "x", Assignee: []string{"m1"}, Status: StatusOpen}
	done := ApplyPatch(task, ToggleDoneForPatch(task, "m1", true, applyNow))
	if done.Status != StatusDone || done.DoneAt != "2025-11-26T10:00:00.000Z" {
		t.Fatalf("done: %+v", done)
	}
	if task.Status != StatusOpen || task.DoneAt != "" {
		t.Fatalf("input modified: %+v", task)
	}
	undone := ApplyPatch(done, ToggleDoneForPatch(done, "m1", false, applyNow))
	if undone.Status != StatusOpen || undone.DoneAt != "" {
		t.Fatalf("undone must clear done_at (JSON null): %+v", undone)
	}
}

func TestApplyPatchSharedTaskTogglesOnlyOnePart(t *testing.T) {
	task := Task{ID: "s", Assignee: []string{"m1", "m2"}, Status: StatusOpen,
		CompletedBy: []Completion{{Member: "m2", DoneAt: "2025-11-26 08:00:00.000Z"}}}
	// m1 finishes their part: everyone has now -> task done.
	all := ApplyPatch(task, ToggleDoneForPatch(task, "m1", true, applyNow))
	if all.Status != StatusDone || len(all.CompletedBy) != 2 || all.DoneAt == "" {
		t.Fatalf("all done: %+v", all)
	}
	// m1 un-finishes: only m2's entry stays, task reopens.
	back := ApplyPatch(all, ToggleDoneForPatch(all, "m1", false, applyNow))
	if back.Status != StatusOpen || back.DoneAt != "" ||
		!reflect.DeepEqual(back.CompletedBy, []Completion{{Member: "m2", DoneAt: "2025-11-26 08:00:00.000Z"}}) {
		t.Fatalf("reopened: %+v", back)
	}
	// 3 people, one finishes: still open, one entry added.
	three := Task{Assignee: []string{"a", "b", "c"}, Status: StatusOpen}
	got := ApplyPatch(three, ToggleDoneForPatch(three, "b", true, applyNow))
	if got.Status != StatusOpen || len(got.CompletedBy) != 1 || got.CompletedBy[0].Member != "b" {
		t.Fatalf("partial: %+v", got)
	}
}

func TestApplyPatchClaim(t *testing.T) {
	task := Task{ID: "i", Status: StatusOpen}
	got := ApplyPatch(task, ClaimPatch("m1"))
	if !reflect.DeepEqual(got.Assignee, []string{"m1"}) {
		t.Fatalf("assignee: %+v", got.Assignee)
	}
	if len(task.Assignee) != 0 {
		t.Fatal("input modified")
	}
}

func TestApplyPatchEditFieldsAndTypes(t *testing.T) {
	due := "2025-12-01 00:00:00.000Z"
	dp := &due
	task := Task{Title: "old", Notes: "n", Due: "2025-11-01 00:00:00.000Z", Assignee: []string{"m1"}}
	got := ApplyPatch(task, TaskEditPatch(TaskEditInput{
		Title: ptr("new"), Notes: ptr(""), Due: &dp, AllDay: ptr(true), Assignee: &[]MemberID{},
	}))
	if got.Title != "new" || got.Notes != "" || got.Due != due || !got.AllDay || len(got.Assignee) != 0 {
		t.Fatalf("%+v", got)
	}
	var nilDue *string
	cleared := ApplyPatch(got, TaskEditPatch(TaskEditInput{Due: &nilDue}))
	if cleared.Due != "" {
		t.Fatalf("due null must clear: %+v", cleared)
	}
	// []any assignee (decoded JSON) works; wrong types and unknown keys are ignored.
	j := ApplyPatch(task, map[string]any{"assignee": []any{"m2", "m3"}, "title": 5, "bogus": 1, "status": 3})
	if !reflect.DeepEqual(j.Assignee, []string{"m2", "m3"}) || j.Title != "old" || j.Status != "" {
		t.Fatalf("%+v", j)
	}
	// empty patch is a copy
	same := ApplyPatch(task, nil)
	same.Assignee[0] = "zz"
	if task.Assignee[0] != "m1" {
		t.Fatal("result shares a slice with the input")
	}
}

func ptr[T any](v T) *T { return &v }

func TestApplyPatchCompletedByJSONShapes(t *testing.T) {
	want := []Completion{{Member: "m2", DoneAt: "2025-11-26T08:00:00.000Z"}}
	for name, v := range map[string]any{
		"[]any":            []any{map[string]any{"member": "m2", "done_at": "2025-11-26T08:00:00.000Z"}},
		"[]map[string]any": []map[string]any{{"member": "m2", "done_at": "2025-11-26T08:00:00.000Z"}},
		"[]Completion":     want,
	} {
		got := ApplyPatch(Task{}, map[string]any{"completed_by": v})
		if !reflect.DeepEqual(got.CompletedBy, want) {
			t.Errorf("%s: %+v", name, got.CompletedBy)
		}
	}
	if got := ApplyPatch(Task{CompletedBy: want}, map[string]any{"completed_by": 5}); !reflect.DeepEqual(got.CompletedBy, want) {
		t.Errorf("garbage must be ignored: %+v", got.CompletedBy)
	}
}

func TestRestorePatchPutsBackOnlyTouchedFields(t *testing.T) {
	before := Task{Title: "a", Notes: "old", Status: StatusOpen, Assignee: []string{"m1", "m2"}}
	patch := ToggleDoneForPatch(before, "m1", true, applyNow)
	patch["assignee"] = []string{"m1"}
	current := ApplyPatch(before, patch)
	current.Notes = "reloaded"
	got := ApplyPatch(current, RestorePatch(before, patch))
	if got.Status != StatusOpen || got.DoneAt != "" || len(got.CompletedBy) != 0 || len(got.Assignee) != 2 {
		t.Fatalf("not restored: %+v", got)
	}
	if got.Notes != "reloaded" {
		t.Fatalf("untouched field clobbered: %+v", got)
	}
}
