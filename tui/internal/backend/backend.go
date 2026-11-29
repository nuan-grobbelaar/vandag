// Package backend is the seam between the front ends (the terminal UI and the
// MCP server) and wherever tasks live: a PocketBase server (pbapi.Client) or a
// JSON file on this machine (localstore.Store). It lists exactly the data calls
// a session makes (§11.8.1); sign-in, token refresh and the live stream belong
// to the server and stay outside it.
package backend

import (
	"context"

	"vandag/tui/internal/domain"
)

// Tasks reads and writes one household's members, tasks and household record.
// Implementations answer failures as *pbapi.APIError (a missing record is
// status 404, a refused body status 400), so callers judge them the same way
// whichever side they came from.
type Tasks interface {
	// ListMembers returns all members sorted by their sort field.
	ListMembers(ctx context.Context) ([]domain.Member, error)
	// ListTasks returns all tasks.
	ListTasks(ctx context.Context) ([]domain.Task, error)
	// GetHousehold returns the household record.
	GetHousehold(ctx context.Context, id domain.HouseholdID) (domain.Household, error)
	// GetTask returns the current copy of a task.
	GetTask(ctx context.Context, id domain.TaskID) (domain.Task, error)
	// CreateTask makes a task from a body built by domain.NewTaskPayload or
	// QuickAddPayload and returns the saved record. The client never sends
	// household or created_by; the backend stamps them.
	CreateTask(ctx context.Context, payload map[string]any) (domain.Task, error)
	// UpdateTask applies a PATCH body from the domain patch builders and
	// returns the saved record.
	UpdateTask(ctx context.Context, id domain.TaskID, patch map[string]any) (domain.Task, error)
	// DeleteTask removes a task.
	DeleteTask(ctx context.Context, id domain.TaskID) error
}
