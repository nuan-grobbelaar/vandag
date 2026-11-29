package pbapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"vandag/tui/internal/backend"
	"vandag/tui/internal/domain"
)

// Several households per account (docs/tui-design.md §11.9).

var householdIDRE = regexp.MustCompile(`^[a-z0-9]{15}$`)

// ValidHouseholdID reports whether id looks like a PocketBase record id. It is
// checked before an id is put in a list filter or a file name.
func ValidHouseholdID(id string) bool { return householdIDRE.MatchString(id) }

// ListHouseholds returns every household the caller has a member in.
func (c *Client) ListHouseholds(ctx context.Context) ([]domain.Household, error) {
	return listAll[domain.Household](ctx, c, collectionHouseholds, "created", "")
}

// NewHousehold is the body of POST /api/vandag/households.
type NewHousehold struct {
	Name       string `json:"name"`
	Timezone   string `json:"timezone"`
	MemberName string `json:"member_name"`
	Color      string `json:"color,omitempty"`
}

// CreatedHousehold is its answer: the household and the caller's member in it.
type CreatedHousehold struct {
	Household domain.Household `json:"household"`
	Member    domain.Member    `json:"member"`
}

// CreateHousehold creates a household and the caller's member in one request.
func (c *Client) CreateHousehold(ctx context.Context, h NewHousehold) (CreatedHousehold, error) {
	var out CreatedHousehold
	err := c.do(ctx, http.MethodPost, "/api/vandag/households", h, &out)
	return out, err
}

// Scoped is a backend.Tasks on one household of an account that may have
// several. Lists are filtered by the server AND checked here (a record of
// another household is dropped, whatever the server said); a single record of
// another household is refused as not found; creates carry the household, so a
// queued create replays into the right one; an update never carries it.
type Scoped struct {
	C         *Client
	Household domain.HouseholdID
}

// NewScoped is the client's view of one household.
func NewScoped(c *Client, household domain.HouseholdID) *Scoped {
	return &Scoped{C: c, Household: household}
}

var filterQuote = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

var _ backend.Tasks = (*Scoped)(nil)

// filter is the list filter; the id is quoted, so whatever it holds stays a string.
func (s *Scoped) filter() string { return `household = "` + filterQuote.Replace(s.Household) + `"` }

func (s *Scoped) notHere() error {
	return &APIError{Status: http.StatusNotFound, Code: "not_in_household"}
}

// ListMembers implements backend.Tasks.
func (s *Scoped) ListMembers(ctx context.Context) ([]domain.Member, error) {
	all, err := listAll[domain.Member](ctx, s.C, collectionMembers, "sort", s.filter())
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, m := range all {
		if m.Household == s.Household {
			out = append(out, m)
		}
	}
	return out, nil
}

// ListTasks implements backend.Tasks.
func (s *Scoped) ListTasks(ctx context.Context) ([]domain.Task, error) {
	all, err := listAll[domain.Task](ctx, s.C, collectionTasks, "", s.filter())
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, t := range all {
		if t.Household == s.Household {
			out = append(out, t)
		}
	}
	return out, nil
}

// GetHousehold implements backend.Tasks. Only this session's household can be
// asked for.
func (s *Scoped) GetHousehold(ctx context.Context, id domain.HouseholdID) (domain.Household, error) {
	if id != s.Household {
		return domain.Household{}, s.notHere()
	}
	return s.C.GetHousehold(ctx, id)
}

// GetTask implements backend.Tasks.
func (s *Scoped) GetTask(ctx context.Context, id domain.TaskID) (domain.Task, error) {
	t, err := s.C.GetTask(ctx, id)
	if err == nil && t.Household != s.Household {
		return domain.Task{}, s.notHere()
	}
	return t, err
}

// CreateTask implements backend.Tasks: the body gets this household.
func (s *Scoped) CreateTask(ctx context.Context, payload map[string]any) (domain.Task, error) {
	body := make(map[string]any, len(payload)+1)
	for k, v := range payload {
		body[k] = v
	}
	body["household"] = s.Household
	t, err := s.C.CreateTask(ctx, body)
	if err == nil && t.Household != s.Household {
		return domain.Task{}, fmt.Errorf("pocketbase: the server created the task in another household")
	}
	return t, err
}

// UpdateTask implements backend.Tasks. The task is looked up first: a task of
// another household (an id a model or a stale queue entry made up) is "not
// found" and is not touched. The patch never carries a household.
func (s *Scoped) UpdateTask(ctx context.Context, id domain.TaskID, patch map[string]any) (domain.Task, error) {
	if _, err := s.GetTask(ctx, id); err != nil {
		return domain.Task{}, err
	}
	body := make(map[string]any, len(patch))
	for k, v := range patch {
		if k != "household" {
			body[k] = v
		}
	}
	return s.C.UpdateTask(ctx, id, body)
}

// DeleteTask implements backend.Tasks. The task is looked up first, like
// UpdateTask: another household's task is not deleted.
func (s *Scoped) DeleteTask(ctx context.Context, id domain.TaskID) error {
	if _, err := s.GetTask(ctx, id); err != nil {
		return err
	}
	return s.C.DeleteTask(ctx, id)
}

// OnlyHousehold passes on every event of in except the record events of
// another household (with household "" it passes everything) (a user in several households is told about all of them
// by the server). Events that are not records, and records that carry no
// household, pass. The returned channel closes when in does.
func OnlyHousehold(in <-chan Event, household domain.HouseholdID) <-chan Event {
	if household == "" {
		return in
	}
	out := make(chan Event, eventBuffer)
	go func() {
		defer close(out)
		for ev := range in {
			if ev.Kind == EventRecord {
				var r struct {
					Household string `json:"household"`
				}
				if json.Unmarshal(ev.Record, &r) == nil && r.Household != "" && r.Household != household {
					continue
				}
			}
			out <- ev
		}
	}()
	return out
}
