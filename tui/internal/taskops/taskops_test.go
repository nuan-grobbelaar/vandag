package taskops

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"testing"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/writequeue"
)

func TestNewTaskIDFormat(t *testing.T) {
	re := regexp.MustCompile(`^[a-z0-9]{15}$`)
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id := NewTaskID()
		if !re.MatchString(id) || seen[id] {
			t.Fatalf("bad or repeated id %q", id)
		}
		seen[id] = true
	}
}

func TestVerdictOf(t *testing.T) {
	for _, c := range []struct {
		err  error
		want writequeue.Verdict
	}{
		{&pbapi.APIError{Status: 401}, writequeue.Retry},
		{&pbapi.APIError{Status: 429}, writequeue.Retry},
		{&pbapi.APIError{Status: 503}, writequeue.Retry},
		{&pbapi.APIError{Status: 400}, writequeue.Drop},
		{&pbapi.APIError{Status: 404}, writequeue.Drop},
		{context.DeadlineExceeded, writequeue.Retry},
		{errors.New("odd"), writequeue.Retry},
	} {
		if got := VerdictOf(c.err); got != c.want {
			t.Errorf("%v: %v, want %v", c.err, got, c.want)
		}
	}
}

type fakeWriter struct {
	task    domain.Task
	getErr  error
	created []map[string]any
	createE error
	patches []map[string]any
}

func (f *fakeWriter) GetTask(context.Context, string) (domain.Task, error) { return f.task, f.getErr }
func (f *fakeWriter) UpdateTask(_ context.Context, id string, p map[string]any) (domain.Task, error) {
	f.patches = append(f.patches, p)
	return domain.Task{ID: id}, nil
}
func (f *fakeWriter) CreateTask(_ context.Context, p map[string]any) (domain.Task, error) {
	f.created = append(f.created, p)
	return domain.Task{ID: "x"}, f.createE
}
func (f *fakeWriter) DeleteTask(context.Context, string) error { return nil }

func TestReplayIntents(t *testing.T) {
	ctx := context.Background()
	shared := domain.Task{ID: "t1", Assignee: []string{"a", "b"}, CompletedBy: []domain.Completion{{Member: "b", DoneAt: "2026-11-26T08:00:00.000Z"}}}
	w := &fakeWriter{task: shared}
	fn := ReplayFunc(w, map[string]domain.Task{}, nil)
	out := fn(ctx, writequeue.Entry{Action: writequeue.Update, RecordID: "t1", Data: map[string]any{},
		Intent: &writequeue.Intent{Kind: writequeue.IntentToggle, Member: "a", Done: true, At: "2026-11-26T09:00:00.000Z"}})
	if out.Verdict != writequeue.Done || len(w.patches) != 1 {
		t.Fatalf("toggle: %+v", out)
	}
	if cb := w.patches[0]["completed_by"].([]domain.Completion); len(cb) != 2 {
		t.Errorf("the other member's completion was lost: %+v", cb)
	}

	// a claim someone else won
	w = &fakeWriter{task: domain.Task{ID: "t2", Assignee: []string{"b"}}}
	fn = ReplayFunc(w, map[string]domain.Task{}, nil)
	out = fn(ctx, writequeue.Entry{Action: writequeue.Update, RecordID: "t2", Data: domain.ClaimPatch("a"),
		Intent: &writequeue.Intent{Kind: writequeue.IntentClaim, Member: "a"}})
	var ce ClaimedError
	if out.Verdict != writequeue.Drop || !errors.As(out.Err, &ce) || ce.By[0] != "b" || len(w.patches) != 0 {
		t.Errorf("claim conflict: %+v", out)
	}

	// a create whose answer was lost is adopted (400 id exists, then a GET)
	w = &fakeWriter{task: domain.Task{ID: "new"}, createE: &pbapi.APIError{Status: 400, Fields: map[string]pbapi.FieldError{"id": {Code: "validation_not_unique"}}}}
	fn = ReplayFunc(w, map[string]domain.Task{}, nil)
	out = fn(ctx, writequeue.Entry{Action: writequeue.Create, TempID: "new", Data: map[string]any{"id": "new"}})
	if out.Verdict != writequeue.Done || out.NewID != "new" {
		t.Errorf("adopt: %+v", out)
	}

	// a 403/404 with a session that is not good is kept, not dropped
	w = &fakeWriter{getErr: &pbapi.APIError{Status: http.StatusNotFound}}
	check := SessionCheck(func() bool { return false }, func(context.Context) error { return nil })
	fn = ReplayFunc(w, map[string]domain.Task{}, check)
	out = fn(ctx, writequeue.Entry{Action: writequeue.Update, RecordID: "t3", Data: map[string]any{},
		Intent: &writequeue.Intent{Kind: writequeue.IntentClaim, Member: "a"}})
	if out.Verdict != writequeue.Retry || !IsUnauthorized(out.Err) {
		t.Errorf("expired token: %+v", out)
	}
}
