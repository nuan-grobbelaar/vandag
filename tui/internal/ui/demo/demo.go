// Package demo provides in-memory sample data so the TUI can be run with
// `vandag-tui --demo`, without a server or sign-in. Dates are relative to
// the day passed in, so the screens always look populated.
package demo

import (
	"context"
	"fmt"
	"sync"
	"time"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui"
)

// Me is the member the demo is viewed as.
const Me domain.MemberID = "m1"

const tz = "Europe/Amsterdam"

// Store is the in-memory demo backend: it is both the ui.Loader and the
// ui.Writer, so a change made through UpdateTask shows up in later loads, as
// it would against a real server. Safe for concurrent use.
type Store struct {
	now  func() time.Time
	mu   sync.Mutex
	data *ui.Data // built on first use, so dates are relative to then
	seq  int      // ids handed out by CreateTask
}

// NewStore returns a Store whose sample data is built around now() on first
// load.
func NewStore(now func() time.Time) *Store { return &Store{now: now} }

func (s *Store) ensure() *ui.Data {
	if s.data == nil {
		d := Data(s.now())
		s.data = &d
	}
	return s.data
}

// Load implements ui.Loader. It returns copies, so callers cannot change the
// store behind its back.
func (s *Store) Load(context.Context) (ui.Data, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := *s.ensure()
	d.Members = append([]domain.Member(nil), d.Members...)
	d.Tasks = append([]domain.Task(nil), d.Tasks...)
	return d, nil
}

// GetTask implements ui.Writer: the store's current copy.
func (s *Store) GetTask(_ context.Context, id string) (domain.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.ensure().Tasks {
		if t.ID == id {
			return t, nil
		}
	}
	return domain.Task{}, fmt.Errorf("demo: no task %q", id)
}

// UpdateTask implements ui.Writer: it applies patch to its own copy of the
// task and returns the updated record.
func (s *Store) UpdateTask(_ context.Context, id string, patch map[string]any) (domain.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.ensure()
	for i, t := range d.Tasks {
		if t.ID == id {
			d.Tasks[i] = domain.ApplyPatch(t, patch)
			saved := d.Tasks[i]
			if t.Status == domain.StatusOpen && saved.Status == domain.StatusDone {
				s.spawnNext(d, saved)
			}
			return saved, nil
		}
	}
	return domain.Task{}, fmt.Errorf("demo: no task %q", id)
}

// spawnNext is recurrence.pb.js: when a recurring task goes open -> done, the
// next occurrence is created with the due advanced by the rule and the
// assignee advanced along the rotation. s.mu is held.
func (s *Store) spawnNext(d *ui.Data, done domain.Task) {
	if done.Recurrence == "" || done.Due == "" {
		return
	}
	due, ok := domain.ParsePBTime(done.Due)
	if !ok {
		return
	}
	next, err := domain.HookNextDue(done.Recurrence, due)
	if err != nil {
		return
	}
	// Same guard as the hook: skip if the series already has any task (open
	// or done) due later than the completed one, so done -> undo -> done
	// doesn't duplicate, even if the next occurrence was moved. A deleted next
	// occurrence respawns on re-completion (intended).
	if done.SeriesID != "" {
		for _, t := range d.Tasks {
			if t.SeriesID != done.SeriesID {
				continue
			}
			if td, ok := domain.ParsePBTime(t.Due); ok && td.After(due) {
				return
			}
		}
	}
	var current domain.MemberID
	if len(done.Assignee) > 0 {
		current = done.Assignee[0]
	}
	assignee := []domain.MemberID{}
	if id := domain.NextAssignee(done.Rotation, current); id != "" {
		assignee = append(assignee, id)
	}
	s.seq++
	t := done
	t.ID = fmt.Sprintf("demo%04d", s.seq)
	t.Assignee, t.Due = assignee, pb(next)
	t.Status, t.DoneAt, t.CompletedBy = domain.StatusOpen, "", nil
	t.Created = pb(s.now())
	t.Updated = t.Created
	d.Tasks = append(d.Tasks, t)
}

// CreateTask implements ui.Writer: it stores the task like the server would
// (new id, created_by = Me, the household, timestamps) so it survives a
// reload, and returns the saved record.
func (s *Store) CreateTask(_ context.Context, payload map[string]any) (domain.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.ensure()
	s.seq++
	t := domain.NewTaskFromPayload(fmt.Sprintf("demo%04d", s.seq), d.Household.ID, Me, payload)
	t.Created = pb(s.now())
	t.Updated = t.Created
	d.Tasks = append(d.Tasks, t)
	return t, nil
}

// DeleteTask implements ui.Writer: the task is gone from later loads.
func (s *Store) DeleteTask(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.ensure()
	for i, t := range d.Tasks {
		if t.ID == id {
			d.Tasks = append(d.Tasks[:i:i], d.Tasks[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("demo: no task %q", id)
}

// Data builds a small household around the Amsterdam calendar day of now.
func Data(now time.Time) ui.Data {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	local := now.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)

	// at is a timed due on day+offset at hh:mm Amsterdam time.
	at := func(offset, hh, mm int) string {
		return pb(day.AddDate(0, 0, offset).Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute))
	}
	// allDay is an all-day due on day+offset, stored at household-local
	// midnight of that day, which is what the web form and quick add send.
	allDay := func(offset int) string {
		d := day.AddDate(0, 0, offset)
		return pb(time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc))
	}
	// Next-up: two hours from now, so the bar is always shown (unless that
	// would cross midnight, then 23:30).
	nextUp := local.Add(2 * time.Hour)
	if nextUp.Day() != local.Day() {
		nextUp = time.Date(local.Year(), local.Month(), local.Day(), 23, 30, 0, 0, loc)
	}

	return ui.Data{
		Household: domain.Household{ID: "h1", Name: "Home", Timezone: tz},
		Members: []domain.Member{
			{ID: "m1", Household: "h1", Name: "Alex", User: "u1", Sort: 1},
			{ID: "m2", Household: "h1", Name: "Kimberly", User: "u2", Sort: 2},
		},
		Tasks: []domain.Task{
			{ID: "t1", Title: "Call the school", Assignee: []string{"m1"}, CreatedBy: "m1", Due: pb(nextUp), Status: domain.StatusOpen},
			{ID: "t0", Title: "Standup", Assignee: []string{"m1"}, CreatedBy: "m1", Due: at(0, 9, 30), Status: domain.StatusOpen},
			{ID: "t2", Title: "Dentist", Assignee: []string{"m1"}, CreatedBy: "m2", Due: at(0, 8, 0), Status: domain.StatusDone, DoneAt: at(0, 8, 45)},
			{ID: "a1", Title: "Fix light switch", Notes: "Upstairs landing — the **left** one flickers.\n\n- breaker is `#7`\n- spare switch in the hall cupboard", Assignee: []string{"m1"}, CreatedBy: "m2", Due: allDay(-62), AllDay: true, Status: domain.StatusOpen},
			{ID: "a2", Title: "Take out paper bin", Assignee: []string{"m1"}, CreatedBy: "m1", Due: allDay(-48), AllDay: true, Status: domain.StatusOpen},
			{ID: "a3", Title: "Take out trash", Assignee: []string{"m1"}, CreatedBy: "m1", Due: allDay(-45), AllDay: true, Status: domain.StatusOpen},
			{ID: "a4", Title: "Water the plants", Assignee: []string{"m1"}, CreatedBy: "m1", Due: allDay(0), AllDay: true, Status: domain.StatusOpen},
			{ID: "s1", Title: "Pack bags for the weekend", Assignee: []string{"m1", "m2"}, CreatedBy: "m1", Due: allDay(0), AllDay: true, Status: domain.StatusOpen,
				CompletedBy: []domain.Completion{{Member: "m2", DoneAt: at(0, 8, 0)}}},
			{ID: "w1", Title: "Fix bike tyre", Assignee: []string{"m2"}, CreatedBy: "m1", Due: allDay(0), AllDay: true, Status: domain.StatusOpen},
			{ID: "w2", Title: "Order groceries", Assignee: []string{"m2"}, CreatedBy: "m2", Due: at(0, 17, 0), Status: domain.StatusOpen},
			// Kimberly added these two a few hours ago: the header's ● 2 NEW
			// badge and the Updates screen show in --demo.
			{ID: "tm1", Title: "Book car service", Assignee: []string{"m1"}, CreatedBy: "m2", Due: at(1, 9, 0), Status: domain.StatusOpen, Created: pb(now.Add(-2 * time.Hour))},
			{ID: "tm2", Title: "Bins out", Assignee: []string{"m1"}, CreatedBy: "m1", Due: allDay(1), AllDay: true, Status: domain.StatusOpen},
			{ID: "i1", Title: "Replace smoke alarm battery", CreatedBy: "m2", Due: allDay(2), AllDay: true, Status: domain.StatusOpen, Created: pb(now.Add(-5 * time.Hour))},
			{ID: "i2", Title: "Buy birthday card for Oma", CreatedBy: "m1", Status: domain.StatusOpen},
		},
	}
}

func pb(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05.000Z") }
