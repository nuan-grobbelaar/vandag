package domain

import "encoding/json"

// ApplyPatch returns task with a PATCH body (as built by ToggleDonePatch,
// ToggleDoneForPatch, ClaimPatch or TaskEditPatch) applied, so a client can
// show a write before the server has answered. It is the local twin of what
// PocketBase does with the same body.
//
// Handled keys: status, done_at (nil clears it), completed_by, assignee,
// title, notes, due (nil clears it), all_day. Unknown keys and values of an
// unexpected type are ignored. The input is never modified and the result
// shares no slices with it.
func ApplyPatch(task Task, patch map[string]any) Task {
	out := task
	out.Assignee = append([]MemberID(nil), task.Assignee...)
	out.CompletedBy = append([]Completion(nil), task.CompletedBy...)
	out.Rotation = append([]MemberID(nil), task.Rotation...)

	for k, v := range patch {
		switch k {
		case "status":
			switch s := v.(type) {
			case string:
				out.Status = TaskStatus(s)
			case TaskStatus:
				out.Status = s
			}
		case "done_at":
			out.DoneAt = patchString(v, out.DoneAt)
		case "due":
			out.Due = patchString(v, out.Due)
		case "title":
			if s, ok := v.(string); ok {
				out.Title = s
			}
		case "notes":
			if s, ok := v.(string); ok {
				out.Notes = s
			}
		case "all_day":
			if b, ok := v.(bool); ok {
				out.AllDay = b
			}
		case "assignee":
			if ids, ok := patchIDs(v); ok {
				out.Assignee = ids
			}
		case "completed_by":
			if cs, ok := patchCompletions(v); ok {
				out.CompletedBy = cs
			}
		}
	}
	return out
}

// patchString: nil clears the field, a string sets it, anything else keeps it.
func patchString(v any, old string) string {
	switch s := v.(type) {
	case nil:
		return ""
	case string:
		return s
	}
	return old
}

func patchIDs(v any) ([]MemberID, bool) {
	switch ids := v.(type) {
	case []MemberID: // same type as []string
		return append([]MemberID{}, ids...), true
	case []any:
		out := make([]MemberID, 0, len(ids))
		for _, x := range ids {
			s, ok := x.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// patchCompletions accepts []Completion, or any JSON-shaped equivalent
// ([]any of maps, []map[string]any) by a JSON round trip.
func patchCompletions(v any) ([]Completion, bool) {
	if cs, ok := v.([]Completion); ok {
		return append([]Completion{}, cs...), true
	}
	if v == nil {
		return nil, false
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	var cs []Completion
	if err := json.Unmarshal(b, &cs); err != nil {
		return nil, false
	}
	return cs, true
}

// RestorePatch builds a patch that puts back, from before, exactly the
// fields patch touched. Applying it to a newer copy of the task undoes the
// patch without discarding unrelated changes that arrived in between (a
// reload that changed the notes, say).
func RestorePatch(before Task, patch map[string]any) map[string]any {
	r := map[string]any{}
	for k := range patch {
		switch k {
		case "status":
			r[k] = string(before.Status)
		case "done_at":
			r[k] = before.DoneAt // "" clears
		case "due":
			r[k] = before.Due
		case "title":
			r[k] = before.Title
		case "notes":
			r[k] = before.Notes
		case "all_day":
			r[k] = before.AllDay
		case "assignee":
			r[k] = append([]MemberID{}, before.Assignee...)
		case "completed_by":
			r[k] = append([]Completion{}, before.CompletedBy...)
		}
	}
	return r
}
