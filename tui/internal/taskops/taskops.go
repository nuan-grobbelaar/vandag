// Package taskops is the write side of vandag-tui shared by the terminal UI
// and the MCP server: the Writer both send tasks through, how a queued write
// is replayed (intents, the claim race, the idempotent create, the expired
// token), and the client-side task id.
//
// It was factored out of internal/ui so a second front end can replay the
// same offline queue file with the same semantics. See the comment at the top
// of internal/ui/queue.go for how a failed replay is judged.
package taskops

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"time"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/writequeue"
)

// WriteTimeout bounds one write. A timeout is a network failure like any
// other: the write is queued (a create that did reach the server before the
// timeout would then be made twice, as on the web).
const WriteTimeout = 20 * time.Second

// Writer saves a task change. It is injected so tests never touch the network
// and --demo can keep its data in memory.
type Writer interface {
	// GetTask fetches the server's current copy of a task.
	GetTask(ctx context.Context, id string) (domain.Task, error)
	// UpdateTask applies a PATCH body (see domain.ToggleDoneForPatch,
	// domain.ClaimPatch) to a task and returns the saved record.
	UpdateTask(ctx context.Context, id string, patch map[string]any) (domain.Task, error)
	// CreateTask POSTs a body from domain.QuickAddPayload / NewTaskPayload and
	// returns the saved record. The client never sends household or
	// created_by; the server stamps them.
	CreateTask(ctx context.Context, payload map[string]any) (domain.Task, error)
	// DeleteTask removes a task.
	DeleteTask(ctx context.Context, id string) error
}

// IntentTime is the instant an intent was recorded (now if unreadable).
func IntentTime(in *writequeue.Intent) time.Time {
	if at, err := time.Parse(time.RFC3339Nano, in.At); err == nil {
		return at
	}
	return time.Now()
}

// idAlphabet and idLength are the vandag_tasks id field: ^[a-z0-9]+$, 15
// characters (vandag-pb-schema.json: min 15, max 15, the same as PocketBase's
// own autogeneratePattern [a-z0-9]{15}).
const (
	idAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	idLength   = 15
)

// NewTaskID is a fresh record id a client may send in a create.
func NewTaskID() string {
	out := make([]byte, 0, idLength)
	var buf [32]byte
	for len(out) < idLength {
		_, _ = rand.Read(buf[:])
		for _, b := range buf {
			if b >= 252 { // 252 = 7*36: reject the tail so every letter is equally likely
				continue
			}
			out = append(out, idAlphabet[int(b)%len(idAlphabet)])
			if len(out) == idLength {
				break
			}
		}
	}
	return string(out)
}

// ClaimedError says a claim lost the race: the task has an assignee now.
type ClaimedError struct{ By []domain.MemberID }

func (ClaimedError) Error() string { return "already claimed" }

// VerdictOf judges a failed replay (see the comment at the top of the file).
func VerdictOf(err error) writequeue.Verdict {
	if pbapi.IsRetryable(err) {
		return writequeue.Retry
	}
	var ae *pbapi.APIError
	if errors.As(err, &ae) {
		switch s := ae.Status; {
		case s == http.StatusUnauthorized, s == http.StatusRequestTimeout, s == http.StatusTooManyRequests, s >= 500:
			return writequeue.Retry
		case s >= 400:
			return writequeue.Drop
		}
	}
	return writequeue.Retry // not a refusal we recognise: keep the write
}

func StatusOf(err error) int {
	var ae *pbapi.APIError
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

// SessionCheck is the question "is the sign-in good?" asked when a replay
// gets 404 or 403. An expired token is no; otherwise one refresh is tried per
// drain (a refresh 401 is no). nil when there is nothing to ask.
func SessionCheck(valid func() bool, renew func(context.Context) error) func(context.Context) error {
	if valid == nil || renew == nil {
		return nil
	}
	var done bool
	var res error
	return func(ctx context.Context) error {
		if !valid() {
			return pbapi.ErrUnauthorized
		}
		if !done {
			done, res = true, renew(ctx)
		}
		return res
	}
}

// NotSure runs the session check for a 404 that would be taken as success: bad
// is true, with the outcome that keeps the entry, when the session is not known
// to be good.
func NotSure(ctx context.Context, check func(context.Context) error) (writequeue.Outcome, bool) {
	if check == nil {
		return writequeue.Outcome{}, false
	}
	if err := check(ctx); err != nil {
		if errors.Is(err, pbapi.ErrUnauthorized) {
			err = &pbapi.APIError{Status: http.StatusUnauthorized}
		}
		return writequeue.Outcome{Verdict: writequeue.Retry, Err: err}, true
	}
	return writequeue.Outcome{}, false
}

func IsUnauthorized(err error) bool {
	var ae *pbapi.APIError
	return errors.As(err, &ae) && ae.Status == http.StatusUnauthorized
}

func IsNotFound(err error) bool {
	var ae *pbapi.APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// ReplayFunc sends one queued entry to the server and says what became of it.
func ReplayFunc(w Writer, saved map[string]domain.Task, check func(context.Context) error) writequeue.ReplayFunc {
	return func(ctx context.Context, e writequeue.Entry) writequeue.Outcome {
		ctx, cancel := context.WithTimeout(ctx, WriteTimeout)
		defer cancel()
		fail := func(err error) writequeue.Outcome {
			// 404 and 403 are what an expired token looks like (it is anonymous
			// to PocketBase): drop the entry only if the session is known good.
			if status := StatusOf(err); (status == http.StatusNotFound || status == http.StatusForbidden) && check != nil {
				if cerr := check(ctx); cerr != nil {
					if errors.Is(cerr, pbapi.ErrUnauthorized) {
						cerr = &pbapi.APIError{Status: http.StatusUnauthorized}
					}
					return writequeue.Outcome{Verdict: writequeue.Retry, Err: cerr}
				}
			}
			return writequeue.Outcome{Verdict: VerdictOf(err), Err: err}
		}
		switch e.Action {
		case writequeue.Create:
			rec, err := w.CreateTask(ctx, e.Data)
			var ae *pbapi.APIError
			if errors.As(err, &ae) && ae.IDExists() && e.TempID != "" {
				// An earlier send of this very create got through (its answer
				// was lost): the record is on the server. Adopt it.
				rec, err = w.GetTask(ctx, e.TempID)
			}
			if err != nil {
				return fail(err)
			}
			if rec.ID == "" {
				return writequeue.Outcome{Verdict: writequeue.Drop, Err: errors.New("the server returned no record")}
			}
			saved[e.ID] = rec
			return writequeue.Outcome{Verdict: writequeue.Done, NewID: rec.ID}
		case writequeue.Delete:
			err := w.DeleteTask(ctx, e.RecordID)
			if IsNotFound(err) {
				if out, bad := NotSure(ctx, check); bad {
					return out // the 404 may be the expired token's, not "already gone"
				}
				err = nil // already gone: what the user wanted
			}
			if err != nil {
				return fail(err)
			}
			return writequeue.Outcome{Verdict: writequeue.Done}
		default:
			patch := e.Data
			if in := e.Intent; in != nil {
				// A toggle rebuilds its patch from the server's copy as it is
				// now, so another member's completion is kept. A claim checks
				// that nobody claimed the task meanwhile.
				server, err := w.GetTask(ctx, e.RecordID)
				if err != nil {
					return fail(err)
				}
				server = domain.SanitizeTask(server)
				switch in.Kind {
				case writequeue.IntentToggle:
					patch = domain.ToggleDoneForPatch(server, in.Member, in.Done, IntentTime(in))
				case writequeue.IntentClaim:
					if len(server.Assignee) == 1 && server.Assignee[0] == in.Member {
						saved[e.ID] = server // already mine
						return writequeue.Outcome{Verdict: writequeue.Done}
					}
					if len(server.Assignee) > 0 {
						return writequeue.Outcome{Verdict: writequeue.Drop, Err: ClaimedError{By: server.Assignee}}
					}
				}
			}
			rec, err := w.UpdateTask(ctx, e.RecordID, patch)
			if err != nil {
				return fail(err)
			}
			if rec.ID != "" {
				saved[e.ID] = rec
			}
			return writequeue.Outcome{Verdict: writequeue.Done}
		}
	}
}

// Overlay lays queued writes over tasks (useTasks.ts): queued creates add a
// temporary task (old has the copy the user already sees, if any), queued
// deletes hide the record, queued updates are applied, oldest first so a later
// edit wins on the same field. It never modifies tasks. household and me
// stamp a queued create, as the server will.
func Overlay(tasks, old []domain.Task, entries []writequeue.Entry, household domain.HouseholdID, me domain.MemberID) []domain.Task {
	if len(entries) == 0 {
		return tasks
	}
	out := append([]domain.Task(nil), tasks...)
	for _, e := range entries {
		if e.Action != writequeue.Create || indexOf(out, e.TempID) >= 0 {
			continue
		}
		if i := indexOf(old, e.TempID); i >= 0 {
			out = append(out, old[i])
		} else {
			out = append(out, TempTask(e.TempID, household, me, e.Data))
		}
	}
	hidden := map[domain.TaskID]bool{}
	for _, e := range entries {
		switch e.Action {
		case writequeue.Delete:
			hidden[e.RecordID] = true
		case writequeue.Update:
			i := indexOf(out, e.RecordID)
			if i < 0 {
				continue
			}
			out[i] = domain.ApplyPatch(out[i], EntryPatch(out[i], e))
		}
	}
	if len(hidden) > 0 {
		kept := out[:0:0]
		for _, t := range out {
			if !hidden[t.ID] {
				kept = append(kept, t)
			}
		}
		out = kept
	}
	return out
}

// TempTask is the task shown for a queued create. The payload may have come
// back from the queue file, where its typed values are plain strings.
func TempTask(id domain.TaskID, household domain.HouseholdID, me domain.MemberID, payload map[string]any) domain.Task {
	t := domain.NewTaskFromPayload(id, household, me, payload)
	if s, ok := payload["type"].(string); ok {
		t.Type = domain.TaskType(s)
	}
	if s, ok := payload["source"].(string); ok {
		t.Source = domain.TaskSource(s)
	}
	return t
}

// EntryPatch is the patch an update entry shows on t. A toggle intent is
// rebuilt from t as it is now.
func EntryPatch(t domain.Task, e writequeue.Entry) map[string]any {
	if in := e.Intent; in != nil && in.Kind == writequeue.IntentToggle {
		return domain.ToggleDoneForPatch(t, in.Member, in.Done, IntentTime(in))
	}
	return e.Data
}

func indexOf(ts []domain.Task, id domain.TaskID) int {
	for i, t := range ts {
		if t.ID == id {
			return i
		}
	}
	return -1
}
