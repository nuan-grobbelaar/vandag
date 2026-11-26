package domain

import "testing"

func TestInboxTasksMatchesWebFilterAndKeepsOrder(t *testing.T) {
	tasks := []Task{
		{ID: "a", Status: StatusOpen},
		{ID: "b", Assignee: []string{"m1"}, Status: StatusOpen},
		{ID: "c", Status: StatusDone},
		{ID: "d", Assignee: []string{}, Status: StatusOpen},
	}
	got := InboxTasks(tasks)
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "d" {
		t.Fatalf("%+v", got)
	}
	if InboxTasks(nil) != nil {
		t.Fatal("empty input should give an empty list")
	}
}
