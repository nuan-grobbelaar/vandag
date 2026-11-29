package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"vandag/tui/internal/cache"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/taskops"
	"vandag/tui/internal/writequeue"
)

// safeID passes a record id only if it looks like one (letters and digits);
// ids come from the server and are shown to a model.
func safeID(id string) string {
	if validID(id) {
		return id
	}
	return "unknown"
}

// taskType constrains a server-supplied task type to its enum.
func taskType(t domain.TaskType) string {
	switch t {
	case "":
		return ""
	case domain.TypeTask, domain.TypeChore, domain.TypeEvent:
		return string(t)
	}
	return "unknown"
}

// memberRole constrains a role to its enum.
func memberRole(r domain.MemberRole) string {
	if r == domain.RoleAdult || r == domain.RoleChild {
		return string(r)
	}
	return ""
}

// isoTime re-formats a PocketBase time as RFC 3339 UTC ("" if unreadable).
func isoTime(s string) string {
	if t, ok := domain.ParsePBTime(s); ok {
		return t.UTC().Format(time.RFC3339)
	}
	return ""
}

// MemberRef names a space member. Name is written by a space member:
// untrusted text (sanitised).
type MemberRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TaskView is a task as the tools return it. Title and Notes (and the member
// names) are untrusted text written by space members; they are sanitised
// and only ever appear in these fields.
type TaskView struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Notes are only returned by get_task and the write tools.
	Notes string `json:"notes,omitempty"`
	// Date is the space day the task is due (yyyy-MM-dd); empty = no date.
	Date string `json:"date,omitempty"`
	// Time is HH:MM in the space timezone; empty for an "anytime" task.
	Time string `json:"time,omitempty"`
	// For is who it is assigned to; empty = unclaimed (the inbox).
	For []MemberRef `json:"for"`
	// Done is from the viewer's side: for a shared task, whether their own
	// part is done.
	Done bool `json:"done"`
	// DaysOverdue counts whole space days past due (0 = not overdue or done).
	DaysOverdue int `json:"days_overdue,omitempty"`
	// Progress is "x/y" for a shared task its creator is looking at.
	Progress  string     `json:"progress,omitempty"`
	CreatedBy *MemberRef `json:"created_by,omitempty"`
	// Added is when it was created (RFC 3339, UTC), where that matters.
	Added     string `json:"added,omitempty"`
	Type      string `json:"type,omitempty"`
	Recurring bool   `json:"recurring,omitempty"`
	// Pending: a change to this task is queued on this machine, not yet synced.
	Pending bool `json:"pending_sync,omitempty"`
}

// viewCtx renders tasks for one viewer in the space's timezone.
type viewCtx struct {
	members map[string]domain.Member
	loc     *time.Location
	tz      string
	viewer  domain.MemberID
	now     time.Time
	pending map[string]bool // task ids with a queued write
}

func (v viewCtx) ref(id string) MemberRef {
	if m, ok := v.members[id]; ok {
		return MemberRef{ID: safeID(m.ID), Name: m.Name}
	}
	return MemberRef{ID: safeID(id), Name: "unknown member"}
}

func (v viewCtx) refs(ids []string) []MemberRef {
	out := make([]MemberRef, 0, len(ids))
	for _, id := range ids {
		out = append(out, v.ref(id))
	}
	return out
}

// task builds the view; the task must already be sanitised.
func (v viewCtx) task(t domain.Task, withNotes bool) TaskView {
	done := domain.IsTaskDoneFor(t, v.viewer)
	tv := TaskView{ID: safeID(t.ID), Title: t.Title, For: v.refs(t.Assignee), Done: done,
		Type: taskType(t.Type), Recurring: t.Recurrence != ""}
	if withNotes {
		tv.Notes = t.Notes
	}
	if t.Due != "" {
		if day, ok := domain.TaskDayKey(t, t.Due, v.loc); ok {
			tv.Date = day
			if !t.AllDay {
				tv.Time = domain.FormatTaskTime(t.Due, v.tz)
			}
		}
		if !done {
			tv.DaysOverdue = domain.DaysOverdueFor(t, v.tz, v.now)
		}
	}
	tv.Pending = v.pending[t.ID]
	tv.Progress = domain.TaskProgressFor(t, v.viewer)
	if t.CreatedBy != "" {
		r := v.ref(t.CreatedBy)
		tv.CreatedBy = &r
	}
	return tv
}

func (v viewCtx) tasks(ts []domain.Task) []TaskView {
	out := make([]TaskView, 0, len(ts))
	for _, t := range ts {
		out = append(out, v.task(t, false))
	}
	return out
}

// data is what a tool works on: sanitised copies of the space's records.
type data struct {
	Members   []domain.Member
	Tasks     []domain.Task
	Household domain.Household
	tz        string
	loc       *time.Location
	// offline: Members and Space come from the read cache.
	offline bool
	// queued are the offline writes laid over Tasks (see loadAll).
	queued []writequeue.Entry
}

func (d *data) setZone() {
	// A space with no (or no valid) time zone uses this machine's, as the
	// web app uses the device's; UTC would put every time off by the offset.
	d.Household, _ = domain.WithZone(d.Household, domain.LocalZone())
	d.tz = d.Household.Timezone
	loc, err := domain.LoadHouseholdLocation(d.tz)
	if err != nil || loc == nil {
		loc, d.tz = time.UTC, "UTC"
	}
	d.loc = loc
}

func (d *data) view(l *live, viewer domain.MemberID, now time.Time) viewCtx {
	ms := make(map[string]domain.Member, len(d.Members))
	for _, m := range d.Members {
		ms[m.ID] = m
	}
	if _, ok := ms[l.Me.ID]; !ok && l.Me.ID != "" {
		ms[l.Me.ID] = domain.SanitizeMembers([]domain.Member{l.Me})[0]
	}
	pend := map[string]bool{}
	for _, e := range d.queued {
		if id := e.Target(); id != "" {
			pend[id] = true
		}
	}
	return viewCtx{members: ms, loc: d.loc, tz: d.tz, viewer: viewer, now: now, pending: pend}
}

// errUnreachable marks "the server could not be reached" (offline).
var errUnreachable = errors.New("cannot reach the vandag server")

var errOffline = fmt.Errorf("%w (offline)", errUnreachable)

// errNoTask is a 404 for a task id.
var errNoTask = errors.New("no such task (it may have been deleted, or it is not in your space)")

// loadAll reads members, tasks and the space.
func (s *Service) loadAll(ctx context.Context, l *live) (*data, error) {
	if l.Offline {
		return nil, errOffline
	}
	var d data
	err := s.call(ctx, l, func(ctx context.Context) error {
		var err error
		if d.Members, err = l.Client.ListMembers(ctx); err != nil {
			return err
		}
		if d.Tasks, err = l.Client.ListTasks(ctx); err != nil {
			return err
		}
		d.Household, err = l.Client.GetHousehold(ctx, l.Space)
		return err
	})
	if err != nil {
		return nil, s.wrapNet(err)
	}
	d.Members = domain.SanitizeMembers(d.Members)
	d.Household = domain.SanitizeHousehold(d.Household)
	// What this machine has queued but not yet synced is laid over the
	// server's tasks, as the TUI does, so a read shows the user's own changes.
	d.queued = l.pending()
	d.Tasks = domain.SanitizeTasks(taskops.Overlay(d.Tasks, nil, d.queued, d.Household.ID, l.Me.ID))
	d.setZone()
	return &d, nil
}

// wrapNet words a failed read; sign-in errors pass through untouched.
func (s *Service) wrapNet(err error) error {
	if pbapi.IsNetworkFailure(err) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %s", errUnreachable, domain.SanitizeText(err.Error()))
	}
	if strings.HasPrefix(err.Error(), "not signed in") {
		return err
	}
	return errors.New(describe(err))
}

// loadMeta reads members and the space, which is all a write needs. When
// the server cannot be reached the TUI's read cache stands in, so a write can
// still be queued.
func (s *Service) loadMeta(ctx context.Context, l *live) (*data, error) {
	var d data
	var err error
	if !l.Offline {
		err = s.call(ctx, l, func(ctx context.Context) error {
			var e error
			if d.Members, e = l.Client.ListMembers(ctx); e != nil {
				return e
			}
			d.Household, e = l.Client.GetHousehold(ctx, l.Space)
			return e
		})
	} else {
		err = errOffline
	}
	if err == nil {
		d.Members = domain.SanitizeMembers(d.Members)
		d.Household = domain.SanitizeHousehold(d.Household)
		d.setZone()
		return &d, nil
	}
	if !(l.Offline || pbapi.IsNetworkFailure(err) || errors.Is(err, context.DeadlineExceeded)) {
		return nil, s.wrapNet(err)
	}
	snap := s.snapshot(l)
	if snap == nil || snap.Household.ID == "" || len(snap.Members) == 0 {
		return nil, errors.New("cannot reach the vandag server and there is no cached space to work from")
	}
	d = data{Members: domain.SanitizeMembers(snap.Members), Household: domain.SanitizeHousehold(snap.Household), offline: true}
	d.setZone()
	return &d, nil
}

// snapshot is the TUI's last read cache for this user, if any.
func (s *Service) snapshot(l *live) *cache.Snapshot {
	if l.Snapshot != nil {
		return l.Snapshot
	}
	if l.cache != nil {
		if snap, err := l.cache.Load(); err == nil {
			return &snap
		}
	}
	return nil
}

// cachedTask finds a task in the read cache (for an offline write).
func (s *Service) cachedTask(l *live, id string) (domain.Task, bool) {
	if snap := s.snapshot(l); snap != nil {
		for _, t := range snap.Tasks {
			if t.ID == id {
				return domain.SanitizeTask(t), true
			}
		}
	}
	return domain.Task{}, false
}

// fetchTask is the server's current copy of a task (sanitised). If the server
// cannot be reached the cached copy is used (cached = true), when there is one.
func (s *Service) fetchTask(ctx context.Context, l *live, id string) (t domain.Task, cached bool, err error) {
	if !validID(id) {
		return t, false, errors.New("invalid task id")
	}
	if !l.Offline {
		err = s.call(ctx, l, func(ctx context.Context) error {
			var e error
			t, e = l.Client.GetTask(ctx, id)
			return e
		})
		if err == nil {
			return domain.SanitizeTask(t), false, nil
		}
	} else {
		err = errOffline
	}
	if l.Offline || pbapi.IsNetworkFailure(err) || errors.Is(err, context.DeadlineExceeded) {
		if ct, ok := s.cachedTask(l, id); ok {
			return ct, true, nil
		}
	}
	var ae *pbapi.APIError
	if errors.As(err, &ae) && ae.Status == 404 {
		return t, false, errNoTask
	}
	if l.Offline {
		return t, false, err
	}
	return t, false, s.wrapNet(err)
}

func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// resolveMember finds a member by id or by name, case-insensitively. An id
// match wins over a name match; an unknown or ambiguous name is an error.
func resolveMember(members []domain.Member, ref string) (domain.Member, error) {
	ref = strings.TrimSpace(domain.SanitizeText(ref))
	if ref == "" {
		return domain.Member{}, errors.New("empty member reference")
	}
	for _, m := range members {
		if strings.EqualFold(m.ID, ref) {
			return m, nil
		}
	}
	var hits []domain.Member
	for _, m := range members {
		if strings.EqualFold(strings.TrimSpace(m.Name), ref) {
			hits = append(hits, m)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		names := make([]string, 0, len(members))
		for _, m := range members {
			names = append(names, m.Name)
		}
		sort.Strings(names)
		return domain.Member{}, userError("unknown member %q; the space has: %s", ref, strings.Join(names, ", "))
	}
	var opts []string
	for _, m := range hits {
		opts = append(opts, fmt.Sprintf("%s (id %s)", m.Name, m.ID))
	}
	return domain.Member{}, userError("ambiguous member %q matches %s; use an id", ref, strings.Join(opts, " and "))
}

// resolveMembers resolves each reference once, in order.
func resolveMembers(members []domain.Member, refs []string) ([]domain.Member, error) {
	var out []domain.Member
	seen := map[string]bool{}
	for _, r := range refs {
		m, err := resolveMember(members, r)
		if err != nil {
			return nil, err
		}
		if !seen[m.ID] {
			seen[m.ID] = true
			out = append(out, m)
		}
	}
	return out, nil
}

// memberOrMe resolves ref, or the signed-in member when ref is empty.
func memberOrMe(d *data, l *live, ref string) (domain.Member, error) {
	if strings.TrimSpace(ref) != "" {
		return resolveMember(d.Members, ref)
	}
	for _, m := range d.Members {
		if m.ID == l.Me.ID {
			return m, nil
		}
	}
	return domain.SanitizeMembers([]domain.Member{l.Me})[0], nil
}

// dayArg reads a date argument: yyyy-MM-dd, "today" or "tomorrow".
func dayArg(s string, now time.Time, tz string) (when domain.When, date string, err error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "":
		return domain.WhenNone, "", nil
	case "today":
		return domain.WhenToday, domain.TodayKey(now, tz), nil
	case "tomorrow":
		return domain.WhenTomorrow, domain.DateKey(domain.WhenTomorrow, "", now, tz), nil
	}
	if _, perr := time.Parse("2006-01-02", s); perr != nil {
		return 0, "", userError("invalid date %q: use yyyy-MM-dd, today or tomorrow", s)
	}
	return domain.WhenDate, s, nil
}
