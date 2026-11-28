package mcpserver

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/taskops"
	"vandag/tui/internal/writequeue"
)

// ---- whoami ---------------------------------------------------------------

type whoamiIn struct{}

type householdOut struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
}

type whoamiOut struct {
	Member    memberOut    `json:"member"`
	Household householdOut `json:"household"`
	Server    string       `json:"server,omitempty"`
	// Today is the date now in the household's timezone.
	Today string `json:"today"`
	// QueuedWrites are changes waiting on this machine to sync.
	QueuedWrites int `json:"queued_writes"`
	// Offline: the server could not be reached; the rest is from the cache.
	Offline bool `json:"offline,omitempty"`
}

func (s *Service) whoami(ctx context.Context, l *live, _ whoamiIn) (whoamiOut, error) {
	d, err := s.loadMeta(ctx, l)
	if err != nil {
		return whoamiOut{}, err
	}
	me, _ := memberOrMe(d, l, "")
	return whoamiOut{
		Member:       memberRow(me, l.Me.ID),
		Household:    householdOut{ID: safeID(d.Household.ID), Name: d.Household.Name, Timezone: d.tz},
		Server:       s.cfg.Server,
		Today:        domain.TodayKey(s.cfg.Now(), d.tz),
		QueuedWrites: l.queued(),
		Offline:      d.offline || l.Offline,
	}, nil
}

// ---- list_members ---------------------------------------------------------

type listMembersIn struct{}

type listMembersOut struct {
	Members []memberOut `json:"members"`
}

func (s *Service) listMembers(ctx context.Context, l *live, _ listMembersIn) (listMembersOut, error) {
	d, err := s.loadMeta(ctx, l)
	if err != nil {
		return listMembersOut{}, err
	}
	out := listMembersOut{Members: []memberOut{}}
	for _, m := range d.Members {
		out.Members = append(out.Members, memberRow(m, l.Me.ID))
	}
	return out, nil
}

// ---- today ----------------------------------------------------------------

type todayIn struct {
	Member string `json:"member,omitempty" jsonschema:"member name or id; default is the signed-in member"`
	Date   string `json:"date,omitempty" jsonschema:"yyyy-MM-dd, today or tomorrow; default today"`
}

type todayOut struct {
	Member   MemberRef `json:"member"`
	Date     string    `json:"date"`
	Timezone string    `json:"timezone"`
	// Timed and Anytime are the member's own tasks for the day (the app's
	// bucketing: due that day or overdue and still open, plus what they
	// finished that day), timed ones in time order.
	Timed   []TaskView `json:"timed"`
	Anytime []TaskView `json:"anytime"`
	// OverdueCount is how many of those are open and past their due day.
	OverdueCount int `json:"overdue_count"`
	// Watching are tasks the member created for someone else that fall on the day.
	Watching []TaskView `json:"watching"`
	// Tomorrow is what is assigned to the member for the next day.
	Tomorrow []TaskView `json:"tomorrow"`
}

func (s *Service) today(ctx context.Context, l *live, in todayIn) (todayOut, error) {
	d, err := s.loadAll(ctx, l)
	if err != nil {
		return todayOut{}, err
	}
	m, err := memberOrMe(d, l, in.Member)
	if err != nil {
		return todayOut{}, err
	}
	now := s.cfg.Now()
	if strings.TrimSpace(in.Date) != "" {
		_, day, err := dayArg(in.Date, now, d.tz)
		if err != nil {
			return todayOut{}, err
		}
		if now, err = domain.ZonedInstant(day, "12:00", d.loc); err != nil {
			return todayOut{}, err
		}
	}
	v := d.view(l, m.ID, now)
	b := domain.BucketTasksForDay(d.Tasks, m.ID, d.tz, now)
	assigned := func(t domain.Task) bool {
		for _, a := range t.Assignee {
			if a == m.ID {
				return true
			}
		}
		return false
	}
	out := todayOut{Member: v.ref(m.ID), Date: domain.TodayKey(now, d.tz), Timezone: d.tz,
		Timed: []TaskView{}, Anytime: []TaskView{}, Watching: []TaskView{}, Tomorrow: []TaskView{}}
	for _, grp := range []struct {
		src []domain.Task
		dst *[]TaskView
	}{{b.Timed, &out.Timed}, {b.Anytime, &out.Anytime}} {
		for _, t := range grp.src {
			tv := v.task(t, false)
			if !assigned(t) {
				out.Watching = append(out.Watching, tv)
				continue
			}
			if !tv.Done && tv.DaysOverdue > 0 {
				out.OverdueCount++
			}
			*grp.dst = append(*grp.dst, tv)
		}
	}
	tb := domain.BucketAssignedTasksForTomorrow(d.Tasks, m.ID, d.tz, now)
	out.Tomorrow = append(v.tasks(tb.Timed), v.tasks(tb.Anytime)...)
	return out, nil
}

// ---- list_tasks -----------------------------------------------------------

type listTasksIn struct {
	Member      string `json:"member,omitempty" jsonschema:"member name or id (assigned to or created by them); default is the signed-in member; not with inbox"`
	Inbox       bool   `json:"inbox,omitempty" jsonschema:"true lists the unclaimed open tasks instead of a member's"`
	From        string `json:"from,omitempty" jsonschema:"first day, yyyy-MM-dd; with from or to, undated tasks are left out"`
	To          string `json:"to,omitempty" jsonschema:"last day, yyyy-MM-dd"`
	IncludeDone bool   `json:"include_done,omitempty" jsonschema:"also return tasks that are done (default false)"`
}

type dayGroup struct {
	// Day is yyyy-MM-dd in the household timezone, or "no-date".
	Day     string     `json:"day"`
	Weekday string     `json:"weekday,omitempty"`
	Tasks   []TaskView `json:"tasks"`
}

type listTasksOut struct {
	Scope string `json:"scope"` // "member" or "inbox"
	// Member is the member whose tasks these are (not set for the inbox).
	Member    *MemberRef `json:"member,omitempty"`
	From      string     `json:"from,omitempty"`
	To        string     `json:"to,omitempty"`
	Groups    []dayGroup `json:"groups"`
	Count     int        `json:"count"`
	Truncated bool       `json:"truncated,omitempty"`
}

const maxListed = 500

func (s *Service) listTasks(ctx context.Context, l *live, in listTasksIn) (listTasksOut, error) {
	if in.Inbox && strings.TrimSpace(in.Member) != "" {
		return listTasksOut{}, errors.New("pass either member or inbox, not both")
	}
	d, err := s.loadAll(ctx, l)
	if err != nil {
		return listTasksOut{}, err
	}
	now := s.cfg.Now()
	var from, to string
	for _, f := range []struct {
		in  string
		dst *string
	}{{in.From, &from}, {in.To, &to}} {
		if strings.TrimSpace(f.in) == "" {
			continue
		}
		_, day, err := dayArg(f.in, now, d.tz)
		if err != nil {
			return listTasksOut{}, err
		}
		*f.dst = day
	}
	if from != "" && to != "" && from > to {
		return listTasksOut{}, errors.New("from is after to")
	}
	ranged := from != "" || to != ""

	out := listTasksOut{From: from, To: to, Groups: []dayGroup{}}
	var pool []domain.Task
	var viewer domain.MemberID
	if in.Inbox {
		out.Scope, viewer = "inbox", l.Me.ID
		pool = domain.InboxTasks(d.Tasks)
	} else {
		m, err := memberOrMe(d, l, in.Member)
		if err != nil {
			return listTasksOut{}, err
		}
		out.Scope, viewer = "member", m.ID
		r := MemberRef{ID: m.ID, Name: m.Name}
		out.Member = &r
		for _, t := range d.Tasks {
			if domain.IsRelevantToMember(t, m.ID) {
				pool = append(pool, t)
			}
		}
	}
	v := d.view(l, viewer, now)

	type item struct {
		t   domain.Task
		day string
		at  time.Time
	}
	var items []item
	for _, t := range pool {
		if !in.IncludeDone && domain.IsTaskDoneFor(t, viewer) {
			continue
		}
		day := "no-date"
		var at time.Time
		if t.Due != "" {
			inst := domain.EffectiveDueFor(t, viewer)
			if k, ok := domain.TaskDayKey(t, inst, d.loc); ok {
				day = k
				at, _ = domain.ParsePBTime(inst)
			}
		}
		if ranged {
			if day == "no-date" || (from != "" && day < from) || (to != "" && day > to) {
				continue
			}
		}
		items = append(items, item{t, day, at})
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if (a.day == "no-date") != (b.day == "no-date") {
			return a.day == "no-date" // undated first, as in the app's All tasks
		}
		if a.day != b.day {
			return a.day < b.day
		}
		return a.at.Before(b.at)
	})
	if len(items) > maxListed {
		items, out.Truncated = items[:maxListed], true
	}
	for _, it := range items {
		if n := len(out.Groups); n == 0 || out.Groups[n-1].Day != it.day {
			g := dayGroup{Day: it.day, Tasks: []TaskView{}}
			if it.day != "no-date" {
				if dt, err := time.Parse("2006-01-02", it.day); err == nil {
					g.Weekday = dt.Weekday().String()
				}
			}
			out.Groups = append(out.Groups, g)
		}
		g := &out.Groups[len(out.Groups)-1]
		g.Tasks = append(g.Tasks, v.task(it.t, false))
		out.Count++
	}
	return out, nil
}

// ---- get_task -------------------------------------------------------------

type getTaskIn struct {
	ID string `json:"id" jsonschema:"the task id"`
}

type completionOut struct {
	Member MemberRef `json:"member"`
	Done   bool      `json:"done"`
	DoneAt string    `json:"done_at,omitempty"`
}

type getTaskOut struct {
	Task TaskView `json:"task"`
	// Completion is each assignee's part of a shared task. Like the Task
	// screen it is only given to the member who created the task.
	Completion []completionOut `json:"completion,omitempty"`
	// Repeat is the parsed repeat rule of a chore (null when there is none, or
	// when the stored rule is not one the app writes: then RecurrenceInvalid is
	// true). The raw stored string is never returned.
	Repeat            *RepeatView `json:"repeat"`
	RecurrenceInvalid bool        `json:"recurrence_invalid,omitempty"`
	// Rotation is who takes turns on a repeating chore.
	Rotation []MemberRef `json:"rotation,omitempty"`
}

func (s *Service) getTask(ctx context.Context, l *live, in getTaskIn) (getTaskOut, error) {
	t, _, err := s.fetchTask(ctx, l, in.ID)
	queued := l.pending()
	if err != nil {
		// a task created offline is not on the server yet
		for _, e := range queued {
			if e.Action == writequeue.Create && e.TempID == in.ID {
				t, err = taskops.TempTask(in.ID, l.Household, l.Me.ID, e.Data), nil
			}
		}
		if err != nil {
			return getTaskOut{}, err
		}
	}
	d, err := s.loadMeta(ctx, l)
	if err != nil {
		return getTaskOut{}, err
	}
	d.queued = queued
	if o := taskops.Overlay([]domain.Task{t}, nil, queued, d.Household.ID, l.Me.ID); len(o) > 0 {
		for _, c := range o {
			if c.ID == t.ID {
				t = domain.SanitizeTask(c)
			}
		}
	}
	v := d.view(l, l.Me.ID, s.cfg.Now())
	tv := v.task(t, true)
	tv.Added = addedOf(t)
	out := getTaskOut{Task: tv}
	if t.Recurrence != "" {
		if r, ok := parseRecurrence(t.Recurrence); ok {
			out.Repeat = r
		} else {
			out.RecurrenceInvalid = true
		}
	}
	if len(t.Rotation) > 0 {
		out.Rotation = v.refs(t.Rotation)
	}
	if len(t.Assignee) > 1 && t.CreatedBy == l.Me.ID {
		for _, id := range t.Assignee {
			c := completionOut{Member: v.ref(id)}
			for _, cb := range t.CompletedBy {
				if cb.Member == id {
					c.Done, c.DoneAt = true, isoTime(cb.DoneAt)
				}
			}
			out.Completion = append(out.Completion, c)
		}
	}
	return out, nil
}

func addedOf(t domain.Task) string {
	if at, ok := domain.ParsePBTime(t.Created); ok {
		return at.UTC().Format(time.RFC3339)
	}
	return ""
}

// ---- updates --------------------------------------------------------------

type updatesIn struct{}

type updatesOut struct {
	// Since is when the member last looked at Updates ("never" if they have not).
	Since string     `json:"since"`
	Tasks []TaskView `json:"tasks"`
	Count int        `json:"count"`
}

func (s *Service) updates(ctx context.Context, l *live, _ updatesIn) (updatesOut, error) {
	d, err := s.loadAll(ctx, l)
	if err != nil {
		return updatesOut{}, err
	}
	var last int64
	if l.seen != nil {
		if ms, err := l.seen.LastSeen(); err == nil {
			last = ms
		}
	}
	out := updatesOut{Since: "never", Tasks: []TaskView{}}
	if last > 0 {
		out.Since = time.UnixMilli(last).UTC().Format(time.RFC3339)
	}
	v := d.view(l, l.Me.ID, s.cfg.Now())
	for _, t := range domain.NewTasksFor(d.Tasks, l.Me.ID, last) {
		tv := v.task(t, false)
		tv.Added = addedOf(t)
		out.Tasks = append(out.Tasks, tv)
	}
	out.Count = len(out.Tasks)
	return out, nil
}

// RepeatView is a repeat rule, parsed.
type RepeatView struct {
	Freq     string   `json:"freq"` // daily, weekly or monthly
	Interval int      `json:"interval"`
	Weekdays []string `json:"weekdays,omitempty"`
	// MonthDay is the day of the month of a monthly repeat.
	MonthDay int `json:"month_day,omitempty"`
}

var (
	bydayRE = regexp.MustCompile(`^(MO|TU|WE|TH|FR|SA|SU)(,(MO|TU|WE|TH|FR|SA|SU))*$`)
	numRE   = regexp.MustCompile(`^[0-9]{1,4}$`)
	tzRE    = regexp.MustCompile(`^-?[0-9]{1,4}$`)
)

// parseRecurrence reads the RRULE string the app writes
// (FREQ=x[;INTERVAL=n][;BYDAY=a,b][;BYMONTHDAY=d];TZOFFSET=m). Anything else,
// including unknown keys, repeated keys and any free text, is not ok: the
// stored string is server-controlled and must never reach a model verbatim.
func parseRecurrence(rule string) (*RepeatView, bool) {
	if len(rule) > 200 {
		return nil, false
	}
	r := &RepeatView{Interval: 1}
	seen := map[string]bool{}
	for _, part := range strings.Split(rule, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok || seen[k] {
			return nil, false
		}
		seen[k] = true
		switch k {
		case "FREQ":
			switch v {
			case "DAILY", "WEEKLY", "MONTHLY":
				r.Freq = strings.ToLower(v)
			default:
				return nil, false
			}
		case "INTERVAL":
			n, err := strconv.Atoi(v)
			if !numRE.MatchString(v) || err != nil || n < 1 || n > 366 {
				return nil, false
			}
			r.Interval = n
		case "BYDAY":
			if !bydayRE.MatchString(v) {
				return nil, false
			}
			r.Weekdays = strings.Split(v, ",")
		case "BYMONTHDAY":
			n, err := strconv.Atoi(v)
			if !numRE.MatchString(v) || err != nil || n < 1 || n > 31 {
				return nil, false
			}
			r.MonthDay = n
		case "TZOFFSET":
			if !tzRE.MatchString(v) {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	if r.Freq == "" {
		return nil, false
	}
	return r, true
}
