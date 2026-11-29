package pbapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"vandag/tui/internal/backend"
	"vandag/tui/internal/domain"
)

// Collection names, kept in sync with src/pb.ts (Collections).
const (
	collectionHouseholds = "vandag_households"
	collectionMembers    = "vandag_members"
	collectionTasks      = "vandag_tasks"
)

// listPerPage is the page size DataContext's getFullList uses internally.
const listPerPage = 500

// listPage is the PocketBase list envelope. Only the fields we need are read.
type listPage[T any] struct {
	TotalPages int `json:"totalPages"`
	Items      []T `json:"items"`
}

// recordsPath returns /api/collections/<name>/records with the segment escaped.
func recordsPath(collection string) string {
	return "/api/collections/" + url.PathEscape(collection) + "/records"
}

// recordPath returns recordsPath plus the escaped record id.
func recordPath(collection, id string) string {
	return recordsPath(collection) + "/" + url.PathEscape(id)
}

// listAll fetches every page of a collection, like getFullList(). sort and
// filter may be empty. Server rules scope the result to the caller's
// households; a session on one household passes the filter (see Scoped).
func listAll[T any](ctx context.Context, c *Client, collection, sort, filter string) ([]T, error) {
	var all []T
	for page := 1; ; page++ {
		q := url.Values{}
		q.Set("page", strconv.Itoa(page))
		q.Set("perPage", strconv.Itoa(listPerPage))
		if sort != "" {
			q.Set("sort", sort)
		}
		if filter != "" {
			q.Set("filter", filter)
		}
		var res listPage[T]
		if err := c.do(ctx, http.MethodGet, recordsPath(collection)+"?"+q.Encode(), nil, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Items...)
		if page >= res.TotalPages || len(res.Items) == 0 {
			return all, nil
		}
	}
}

// ListMembers returns all members sorted by their sort field: those of every
// household the caller is in (use Scoped for one).
func (c *Client) ListMembers(ctx context.Context) ([]domain.Member, error) {
	return listAll[domain.Member](ctx, c, collectionMembers, "sort", "")
}

// ListTasks returns all tasks visible to the caller.
func (c *Client) ListTasks(ctx context.Context) ([]domain.Task, error) {
	return listAll[domain.Task](ctx, c, collectionTasks, "", "")
}

// GetHousehold returns one household record.
func (c *Client) GetHousehold(ctx context.Context, id domain.HouseholdID) (domain.Household, error) {
	var h domain.Household
	err := c.do(ctx, http.MethodGet, recordPath(collectionHouseholds, id), nil, &h)
	return h, err
}

// CreateTask POSTs a payload built by domain.NewTaskPayload.
func (c *Client) CreateTask(ctx context.Context, payload map[string]any) (domain.Task, error) {
	var t domain.Task
	err := c.do(ctx, http.MethodPost, recordsPath(collectionTasks), payload, &t)
	return t, err
}

// GetTask fetches one task record: the server's current copy.
func (c *Client) GetTask(ctx context.Context, id domain.TaskID) (domain.Task, error) {
	var t domain.Task
	err := c.do(ctx, http.MethodGet, recordPath(collectionTasks, id), nil, &t)
	return t, err
}

// UpdateTask PATCHes a task with a payload from the domain patch builders.
func (c *Client) UpdateTask(ctx context.Context, id domain.TaskID, patch map[string]any) (domain.Task, error) {
	var t domain.Task
	err := c.do(ctx, http.MethodPatch, recordPath(collectionTasks, id), patch, &t)
	return t, err
}

// DeleteTask deletes a task record.
func (c *Client) DeleteTask(ctx context.Context, id domain.TaskID) error {
	return c.do(ctx, http.MethodDelete, recordPath(collectionTasks, id), nil, nil)
}

// *Client is the server side of the backend seam (§11.8.1).
var _ backend.Tasks = (*Client)(nil)
