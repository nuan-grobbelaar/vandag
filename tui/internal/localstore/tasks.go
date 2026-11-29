package localstore

// The write side: create, update and delete with the server's validation and
// stamps (§11.8.2). Errors are *pbapi.APIError (wrapped for a readable
// message), so callers judge them as they judge the server's.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
)

// refusal is an *pbapi.APIError with a message for people: errors.As finds the
// APIError, Error() reads well in the TUI.
type refusal struct {
	api *pbapi.APIError
	msg string
}

func (r *refusal) Error() string { return r.msg }
func (r *refusal) Unwrap() error { return r.api }

// LocalRefusal marks the error as the local file's, so a front end can word it
// as that and not as the server's.
func (r *refusal) LocalRefusal() {}

func notFound(what string) error {
	return &refusal{api: &pbapi.APIError{Status: 404}, msg: "no such " + what}
}

// invalid is a 400 for the fields in bad (field -> validation code).
func invalid(bad map[string]string) error {
	fields := make(map[string]pbapi.FieldError, len(bad))
	names := make([]string, 0, len(bad))
	for f, code := range bad {
		fields[f] = pbapi.FieldError{Code: code}
		names = append(names, f)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, f := range names {
		parts[i] = f + ": " + strings.TrimPrefix(bad[f], "validation_")
	}
	return &refusal{api: &pbapi.APIError{Status: 400, Fields: fields}, msg: "invalid task (" + strings.Join(parts, ", ") + ")"}
}

var idRE = regexp.MustCompile(`^[a-z0-9]{15}$`)

// Validation codes, as PocketBase names them.
const (
	codeRequired = "validation_required"
	codeOption   = "validation_invalid_option"
	codeRelation = "validation_missing_rel_records"
	codeDate     = "validation_invalid_date"
	codePattern  = "validation_match_invalid"
	codeUnique   = "validation_not_unique"
	codeInvalid  = "validation_invalid_value"
	codeTooLong  = "validation_max_text_constraint"
	maxAssignees = 20
	// maxText is PocketBase's limit for a text field with no max of its own
	// (v0.40: 5000 characters). Like the server, a title of only spaces is fine:
	// "required" means non-empty, not non-blank.
	maxText = 5000
)

// stamped keys are set by the store, never taken from a client (stamp.pb.js).
var stamped = map[string]bool{"id": true, "household": true, "created_by": true, "created": true, "updated": true}

// taskFields are the keys of a body that reach the record; others are ignored,
// as PocketBase ignores unknown fields.
var taskFields = map[string]bool{
	"title": true, "notes": true, "assignee": true, "due": true, "all_day": true, "type": true,
	"status": true, "done_at": true, "completed_by": true, "recurrence": true, "series_id": true,
	"rotation": true, "source": true,
}

// jsonMap is v as a map of raw JSON values (so typed slices and nil from the
// domain builders read the same as a body that came over the wire).
func jsonMap(v any) (map[string]json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// applyFields lays body over t: a value sets the field, null clears it. Only
// task fields count; a value of the wrong type is a 400 on that field.
func applyFields(t domain.Task, body map[string]any) (domain.Task, error) {
	cur, err := jsonMap(t)
	if err != nil {
		return t, err
	}
	in, err := jsonMap(body)
	if err != nil {
		return t, invalid(map[string]string{"body": codeInvalid})
	}
	for k, v := range in {
		if !taskFields[k] {
			continue
		}
		if string(v) == "null" {
			delete(cur, k)
			continue
		}
		cur[k] = v
	}
	b, err := json.Marshal(cur)
	if err != nil {
		return t, err
	}
	next := domain.Task{ID: t.ID, Household: t.Household, CreatedBy: t.CreatedBy, Created: t.Created, Updated: t.Updated}
	if err := json.Unmarshal(b, &next); err != nil {
		field := "body"
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) && te.Field != "" {
			field = strings.SplitN(te.Field, ".", 2)[0]
		}
		return t, invalid(map[string]string{field: codeInvalid})
	}
	if next.Assignee == nil {
		next.Assignee = []domain.MemberID{}
	}
	return next, nil
}

// normalizeDates puts due and done_at in PocketBase's format; an unreadable
// date is a bad field.
func normalizeDates(t *domain.Task, bad map[string]string) {
	for field, v := range map[string]*string{"due": &t.Due, "done_at": &t.DoneAt} {
		if *v == "" {
			continue
		}
		at, ok := domain.ParsePBTime(*v)
		if !ok {
			bad[field] = codeDate
			continue
		}
		*v = at.UTC().Format(pbLayout)
	}
}

func oneOf(v string, allowed ...string) bool {
	if v == "" {
		return true
	}
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

// check validates t as the schema does and normalises its dates.
func check(t *domain.Task, members []domain.Member) error {
	bad := map[string]string{}
	if t.Title == "" {
		bad["title"] = codeRequired
	}
	for field, v := range map[string]string{"title": t.Title, "notes": t.Notes, "recurrence": t.Recurrence, "series_id": t.SeriesID} {
		if len([]rune(v)) > maxText {
			bad[field] = codeTooLong
		}
	}
	if !oneOf(string(t.Type), "task", "chore", "event") {
		bad["type"] = codeOption
	}
	if !oneOf(string(t.Status), "open", "done") {
		bad["status"] = codeOption
	}
	if !oneOf(string(t.Source), "manual", "calendar") {
		bad["source"] = codeOption
	}
	if len(t.Assignee) > maxAssignees || !allMembers(t.Assignee, members) {
		bad["assignee"] = codeRelation
	}
	normalizeDates(t, bad)
	if len(bad) > 0 {
		return invalid(bad)
	}
	return nil
}

func allMembers(ids []domain.MemberID, members []domain.Member) bool {
	for _, id := range ids {
		found := false
		for _, m := range members {
			found = found || m.ID == id
		}
		if !found {
			return false
		}
	}
	return true
}

// newTaskID is the client's id when it sent one (it must be free and well
// formed), else a fresh one.
func (s *Store) newTaskID(d *document, payload map[string]any) (string, error) {
	if raw, ok := payload["id"]; ok && raw != nil {
		id, _ := raw.(string)
		if !idRE.MatchString(id) {
			return "", invalid(map[string]string{"id": codePattern})
		}
		if indexOf(d.Tasks, id) >= 0 {
			return "", invalid(map[string]string{"id": codeUnique})
		}
		return id, nil
	}
	return s.freshID(d.Tasks), nil
}

// CreateTask implements backend.Tasks. household and created_by are stamped
// from the file, whatever the body says.
func (s *Store) CreateTask(ctx context.Context, payload map[string]any) (domain.Task, error) {
	var out domain.Task
	err := s.update(ctx, func(d *document) error {
		id, err := s.newTaskID(d, payload)
		if err != nil {
			return err
		}
		base := domain.Task{ID: id, Household: d.Household.ID, CreatedBy: d.Members[0].ID, Status: domain.StatusOpen}
		t, err := applyFields(base, payload)
		if err != nil {
			return err
		}
		if err := check(&t, d.Members); err != nil {
			return err
		}
		stamp, _ := s.stampNow()
		t.Created, t.Updated = stamp, stamp
		d.Tasks = append(d.Tasks, t)
		out = t
		return nil
	})
	return out, err
}

// UpdateTask implements backend.Tasks. A task that goes from open to done and
// repeats gets its next occurrence in the same write (recurrence.go).
func (s *Store) UpdateTask(ctx context.Context, id domain.TaskID, patch map[string]any) (domain.Task, error) {
	var out domain.Task
	err := s.update(ctx, func(d *document) error {
		i := indexOf(d.Tasks, id)
		if i < 0 {
			return notFound("task")
		}
		before := d.Tasks[i]
		t, err := applyFields(before, patch)
		if err != nil {
			return err
		}
		if err := check(&t, d.Members); err != nil {
			return err
		}
		t.Updated = s.nextUpdated(before.Updated)
		d.Tasks[i] = t
		if next, ok := s.spawnNext(d.Tasks, before, t); ok {
			d.Tasks = append(d.Tasks, next)
		}
		out = t
		return nil
	})
	return out, err
}

// nextUpdated is the new `updated`: now, but always later than old, so the
// newer-wins comparison of a client never ties for one task.
func (s *Store) nextUpdated(old string) string {
	stamp, at := s.stampNow()
	if prev, ok := domain.ParsePBTime(old); ok && !at.After(prev) {
		return prev.Add(time.Millisecond).UTC().Format(pbLayout)
	}
	return stamp
}

// DeleteTask implements backend.Tasks.
func (s *Store) DeleteTask(ctx context.Context, id domain.TaskID) error {
	return s.update(ctx, func(d *document) error {
		i := indexOf(d.Tasks, id)
		if i < 0 {
			return notFound("task")
		}
		d.Tasks = append(d.Tasks[:i:i], d.Tasks[i+1:]...)
		return nil
	})
}
