package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 11, 26, 9, 15, 4, 123_000_000, time.UTC)

const testNowISO = "2026-11-26T09:15:04.123Z"

func strPtr(s string) *string { return &s }

func boolPtr(b bool) *bool { return &b }

// dueVal builds the **string for a set due value.
func dueVal(s string) **string {
	p := &s
	return &p
}

// dueNull builds the **string for an explicit JS null due.
func dueNull() **string {
	var p *string
	return &p
}

func marshalString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNewTaskPayload(t *testing.T) {
	tests := []struct {
		name string
		in   NewTaskInput
		want map[string]any
	}{
		{
			name: "title only",
			in:   NewTaskInput{Title: "Buy milk"},
			want: map[string]any{"title": "Buy milk", "status": "open"},
		},
		{
			name: "all fields set",
			in: NewTaskInput{
				Title:      "Dentist",
				Notes:      strPtr("bring card"),
				Assignee:   []MemberID{"m1", "m2"},
				Due:        dueVal("2026-11-27 09:00:00.000Z"),
				AllDay:     boolPtr(false),
				Type:       ptrTo(TypeEvent),
				Recurrence: strPtr("FREQ=WEEKLY"),
				SeriesID:   strPtr("s1"),
				Rotation:   []MemberID{"m1"},
				Source:     ptrTo(SourceManual),
			},
			want: map[string]any{
				"title":      "Dentist",
				"status":     "open",
				"notes":      "bring card",
				"assignee":   []string{"m1", "m2"},
				"due":        "2026-11-27 09:00:00.000Z",
				"all_day":    false,
				"type":       TypeEvent,
				"recurrence": "FREQ=WEEKLY",
				"series_id":  "s1",
				"rotation":   []string{"m1"},
				"source":     SourceManual,
			},
		},
		{
			name: "explicit null due",
			in:   NewTaskInput{Title: "Inbox idea", Due: dueNull()},
			want: map[string]any{"title": "Inbox idea", "status": "open", "due": nil},
		},
		{
			name: "empty assignee sends []",
			in:   NewTaskInput{Title: "Pool", Assignee: []MemberID{}},
			want: map[string]any{"title": "Pool", "status": "open", "assignee": []string{}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NewTaskPayload(tt.in)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("payload = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestNewTaskPayloadNeverHasHouseholdOrCreatedBy(t *testing.T) {
	in := NewTaskInput{
		Title:    "x",
		Notes:    strPtr("n"),
		Assignee: []MemberID{"m1"},
		Due:      dueVal("2026-01-01"),
		AllDay:   boolPtr(true),
		Type:     ptrTo(TypeChore),
		Source:   ptrTo(SourceCalendar),
	}
	got := NewTaskPayload(in)
	for _, k := range []string{"household", "created_by"} {
		if _, ok := got[k]; ok {
			t.Errorf("payload contains %q: %s", k, marshalString(t, got))
		}
	}
}

func TestClaimPatch(t *testing.T) {
	got := ClaimPatch("m9")
	want := map[string]any{"assignee": []MemberID{"m9"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ClaimPatch = %#v, want %#v", got, want)
	}
}

func TestToggleDonePatch(t *testing.T) {
	tests := []struct {
		name string
		done bool
		want map[string]any
	}{
		{name: "done", done: true, want: map[string]any{"status": "done", "done_at": testNowISO}},
		{name: "undone", done: false, want: map[string]any{"status": "open", "done_at": nil}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ToggleDonePatch(tt.done, testNow)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestToggleDoneForPatch(t *testing.T) {
	earlier := "2026-11-26T08:00:00.000Z"
	tests := []struct {
		name string
		task Task
		who  MemberID
		done bool
		want map[string]any
	}{
		{
			name: "single assignee falls back to ToggleDonePatch",
			task: Task{Assignee: []MemberID{"a"}},
			who:  "a",
			done: true,
			want: ToggleDonePatch(true, testNow),
		},
		{
			name: "no assignee falls back, undone",
			task: Task{},
			who:  "a",
			done: false,
			want: ToggleDonePatch(false, testNow),
		},
		{
			name: "multi: first of two done",
			task: Task{Assignee: []MemberID{"a", "b"}},
			who:  "a",
			done: true,
			want: map[string]any{
				"completed_by": []Completion{{Member: "a", DoneAt: testNowISO}},
				"status":       "open",
				"done_at":      nil,
			},
		},
		{
			name: "multi: second of two completes the task",
			task: Task{
				Assignee:    []MemberID{"a", "b"},
				CompletedBy: []Completion{{Member: "a", DoneAt: earlier}},
			},
			who:  "b",
			done: true,
			want: map[string]any{
				"completed_by": []Completion{{Member: "a", DoneAt: earlier}, {Member: "b", DoneAt: testNowISO}},
				"status":       "done",
				"done_at":      testNowISO,
			},
		},
		{
			name: "multi: undoing one after all were done reverts",
			task: Task{
				Assignee: []MemberID{"a", "b"},
				Status:   StatusDone,
				DoneAt:   earlier,
				CompletedBy: []Completion{
					{Member: "a", DoneAt: earlier},
					{Member: "b", DoneAt: earlier},
				},
			},
			who:  "b",
			done: false,
			want: map[string]any{
				"completed_by": []Completion{{Member: "a", DoneAt: earlier}},
				"status":       "open",
				"done_at":      nil,
			},
		},
		{
			name: "multi: re-toggling the same member does not duplicate",
			task: Task{
				Assignee:    []MemberID{"a", "b"},
				CompletedBy: []Completion{{Member: "a", DoneAt: earlier}},
			},
			who:  "a",
			done: true,
			want: map[string]any{
				"completed_by": []Completion{{Member: "a", DoneAt: testNowISO}},
				"status":       "open",
				"done_at":      nil,
			},
		},
		{
			name: "multi: undoing a leaves no completions",
			task: Task{
				Assignee:    []MemberID{"a", "b"},
				CompletedBy: []Completion{{Member: "a", DoneAt: earlier}},
			},
			who:  "a",
			done: false,
			want: map[string]any{
				"completed_by": []Completion{},
				"status":       "open",
				"done_at":      nil,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ToggleDoneForPatch(tt.task, tt.who, tt.done, testNow)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %s\nwant %s", marshalString(t, got), marshalString(t, tt.want))
			}
		})
	}
}

func TestToggleDoneForPatchRetoggleNoDuplicates(t *testing.T) {
	// Toggle "a" done twice in a row, feeding the result back in as the task's
	// completed_by. Only one entry for "a" may remain.
	task := Task{Assignee: []MemberID{"a", "b"}}
	p := ToggleDoneForPatch(task, "a", true, testNow)
	task.CompletedBy = p["completed_by"].([]Completion)
	p = ToggleDoneForPatch(task, "a", true, testNow)
	cb := p["completed_by"].([]Completion)
	if len(cb) != 1 || cb[0].Member != "a" {
		t.Fatalf("completed_by = %#v, want one entry for a", cb)
	}
}

func TestTaskEditPatch(t *testing.T) {
	empty := []MemberID{}
	tests := []struct {
		name string
		in   TaskEditInput
		want map[string]any
	}{
		{name: "nothing set", in: TaskEditInput{}, want: map[string]any{}},
		{name: "title only", in: TaskEditInput{Title: strPtr("New")}, want: map[string]any{"title": "New"}},
		{
			name: "clear due to null, clear assignee to []",
			in:   TaskEditInput{Due: dueNull(), Assignee: &empty},
			want: map[string]any{"due": nil, "assignee": []string{}},
		},
		{
			name: "set due, notes, all_day, assignee",
			in: TaskEditInput{
				Notes:    strPtr(""),
				Assignee: &[]MemberID{"m1"},
				Due:      dueVal("2026-11-27"),
				AllDay:   boolPtr(true),
			},
			want: map[string]any{
				"notes":    "",
				"assignee": []string{"m1"},
				"due":      "2026-11-27",
				"all_day":  true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TaskEditPatch(tt.in)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestPatchesEncodeExplicitNull(t *testing.T) {
	tests := []struct {
		name string
		v    any
		want string
	}{
		{name: "toggle undone", v: ToggleDonePatch(false, testNow), want: `"done_at":null`},
		{name: "multi reverted", v: ToggleDoneForPatch(Task{Assignee: []MemberID{"a", "b"}}, "a", false, testNow), want: `"done_at":null`},
		{name: "edit clears due", v: TaskEditPatch(TaskEditInput{Due: dueNull()}), want: `"due":null`},
		{name: "create null due", v: NewTaskPayload(NewTaskInput{Title: "t", Due: dueNull()}), want: `"due":null`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if s := marshalString(t, tt.v); !strings.Contains(s, tt.want) {
				t.Fatalf("json %s does not contain %s", s, tt.want)
			}
		})
	}
}

func TestISOUTCFormat(t *testing.T) {
	tests := []struct {
		in   time.Time
		want string
	}{
		{time.Date(2026, 11, 26, 9, 15, 4, 123_000_000, time.UTC), "2026-11-26T09:15:04.123Z"},
		{time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "2026-01-02T03:04:05.000Z"},
		{time.Date(2026, 11, 26, 11, 15, 0, 0, time.FixedZone("CET", 2*3600)), "2026-11-26T09:15:00.000Z"},
	}
	for _, tt := range tests {
		if got := isoUTC(tt.in); got != tt.want {
			t.Errorf("isoUTC(%v) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func ptrTo[T any](v T) *T { return &v }
