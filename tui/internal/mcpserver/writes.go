package mcpserver

import (
	"context"
	"errors"
	"slices"
	"strings"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/taskops"
	"vandag/tui/internal/writequeue"
)

// SyncNote tells that a queued change was dropped when it was replayed.
type SyncNote struct {
	Action string `json:"action"`
	// Title is the dropped task's title: untrusted text.
	Title  string `json:"title,omitempty"`
	Reason string `json:"reason"`
}

// WriteResult is what every write tool returns.
type WriteResult struct {
	// Status is "done" (saved on the server), "queued" (saved on this machine
	// and sent later) or "unchanged" (nothing to do).
	Status  string `json:"status"`
	Message string `json:"message"`
	// Task is the task after the change (for "queued", as it will be).
	Task *TaskView `json:"task,omitempty"`
	// Date is the task's resolved due day (yyyy-MM-dd, household timezone),
	// whatever relative form (today, tomorrow) was asked for; empty = no date.
	Date string `json:"date,omitempty"`
	// NextOccurrences, for a repeating chore: the server's next dates, the
	// first being the task just created, and who holds each.
	NextOccurrences []Occurrence `json:"next_occurrences,omitempty"`
	// QueuedWrites is how many changes are waiting to sync (when any).
	QueuedWrites int `json:"queued_writes,omitempty"`
	// SyncNotes: earlier queued changes the server refused since the last write.
	SyncNotes []SyncNote `json:"sync_notes,omitempty"`
}

// Occurrence is one date of a repeating chore.
type Occurrence struct {
	Date    string `json:"date"`
	Weekday string `json:"weekday"`
	Time    string `json:"time,omitempty"`
	// Assignee is who holds it ("" = nobody).
	Assignee *MemberRef `json:"assignee,omitempty"`
}

const queuedMsg = "queued offline, will sync"

func (s *Service) finish(l *live, r WriteResult) WriteResult {
	if n := l.queued(); n > 0 {
		r.QueuedWrites = n
	}
	if r.Task != nil {
		r.Date = r.Task.Date
	}
	r.SyncNotes = append(r.SyncNotes, s.takeNotes()...)
	return r
}

// enqueue puts a write in the user's queue file.
func (s *Service) enqueue(l *live, e writequeue.Entry) error {
	if l.queue == nil {
		return errors.New("the server cannot be reached and this server is read-only")
	}
	if _, err := l.queue.Enqueue(e); err != nil && !errors.Is(err, writequeue.ErrCorrupt) {
		return userError("the server cannot be reached and the change could not be queued: %v", err)
	}
	return nil
}

// sendOrQueue runs a write against the server. A network failure queues the
// entry instead (queued = true); a 401 is the not-signed-in error and the
// write is not queued; any other failure is returned as it is.
func (s *Service) sendOrQueue(ctx context.Context, l *live, op func(ctx context.Context) error, e writequeue.Entry) (queued bool, err error) {
	if l.Offline {
		return true, s.enqueue(l, e)
	}
	err = s.call(ctx, l, func(ctx context.Context) error {
		c, cancel := context.WithTimeout(ctx, taskops.WriteTimeout)
		defer cancel()
		return op(c)
	})
	switch {
	case err == nil:
		return false, nil
	case pbapi.IsNetworkFailure(err) || errors.Is(err, context.DeadlineExceeded):
		return true, s.enqueue(l, e)
	}
	return false, err
}

// sessionCheck is taskops.SessionCheck for l (a session without a validity
// check counts as valid).
func (s *Service) sessionCheck(l *live) func(context.Context) error {
	valid := l.Valid
	if valid == nil {
		valid = func() bool { return true }
	}
	return taskops.SessionCheck(valid, l.Renew)
}

// refused words a rule or validation refusal.
func refused(err error) error {
	if strings.HasPrefix(err.Error(), "not signed in") {
		return err
	}
	return errors.New(describe(err))
}

// ---- add_task -------------------------------------------------------------

type repeatIn struct {
	Freq     string   `json:"freq" jsonschema:"daily, weekly or monthly"`
	Interval *int     `json:"interval,omitempty" jsonschema:"every N days, weeks or months, 1 to 366 (default 1)"`
	Weekdays []string `json:"weekdays,omitempty" jsonschema:"for weekly: MO, TU, WE, TH, FR, SA, SU (or mon, tue, ...)"`
	Rotate   []string `json:"rotate,omitempty" jsonschema:"members who take turns, in order (names or ids); the first starts"`
}

type addTaskIn struct {
	Title  string    `json:"title" jsonschema:"what to do"`
	For    []string  `json:"for,omitempty" jsonschema:"members (names or ids); omit for yourself, [] for the unclaimed inbox, several for a shared task"`
	Date   string    `json:"date,omitempty" jsonschema:"yyyy-MM-dd, today or tomorrow; omit for no date"`
	Time   string    `json:"time,omitempty" jsonschema:"HH:MM; needs a date; omit for anytime"`
	Notes  string    `json:"notes,omitempty" jsonschema:"longer text (markdown is fine)"`
	Repeat *repeatIn `json:"repeat,omitempty" jsonschema:"make this a repeating chore"`
}

var weekdayCodes = map[string]string{
	"mo": "MO", "mon": "MO", "monday": "MO", "tu": "TU", "tue": "TU", "tues": "TU", "tuesday": "TU",
	"we": "WE", "wed": "WE", "wednesday": "WE", "th": "TH", "thu": "TH", "thur": "TH", "thurs": "TH", "thursday": "TH",
	"fr": "FR", "fri": "FR", "friday": "FR", "sa": "SA", "sat": "SA", "saturday": "SA", "su": "SU", "sun": "SU", "sunday": "SU",
}

func (r *repeatIn) toDomain(members []domain.Member) (*domain.Repeat, []domain.MemberID, error) {
	var freq domain.Freq
	switch strings.ToLower(strings.TrimSpace(r.Freq)) {
	case "daily":
		freq = domain.FreqDaily
	case "weekly":
		freq = domain.FreqWeekly
	case "monthly":
		freq = domain.FreqMonthly
	default:
		return nil, nil, userError("repeat.freq must be daily, weekly or monthly, not %q", r.Freq)
	}
	interval := 1
	if r.Interval != nil {
		if *r.Interval < 1 || *r.Interval > 366 {
			return nil, nil, errors.New("repeat.interval must be between 1 and 366")
		}
		interval = *r.Interval
	}
	out := &domain.Repeat{Freq: freq, Interval: interval}
	if len(r.Weekdays) > 0 && freq != domain.FreqWeekly {
		return nil, nil, errors.New("repeat.weekdays only applies to weekly repeats")
	}
	for _, w := range r.Weekdays {
		code, ok := weekdayCodes[strings.ToLower(strings.TrimSpace(w))]
		if !ok {
			return nil, nil, userError("unknown weekday %q; use MO TU WE TH FR SA SU", w)
		}
		if !slices.Contains(out.ByDay, code) {
			out.ByDay = append(out.ByDay, code)
		}
	}
	rot, err := resolveMembers(members, r.Rotate)
	if err != nil {
		return nil, nil, err
	}
	var ids []domain.MemberID
	for _, m := range rot {
		ids = append(ids, m.ID)
	}
	return out, ids, nil
}

// addTaskInput turns the arguments into the quick-add input.
func (s *Service) addTaskInput(d *data, l *live, in addTaskIn) (domain.QuickAddInput, error) {
	var qa domain.QuickAddInput
	qa.Title = strings.TrimSpace(domain.SanitizeText(in.Title))
	if qa.Title == "" {
		return qa, errors.New("title required")
	}
	switch {
	case in.For == nil:
		qa.Assignee = []domain.MemberID{l.Me.ID}
	case len(in.For) == 1 && strings.EqualFold(strings.TrimSpace(in.For[0]), "inbox") && !hasMember(d.Members, in.For[0]):
		qa.Assignee = []domain.MemberID{}
	default:
		ms, err := resolveMembers(d.Members, in.For)
		if err != nil {
			return qa, err
		}
		qa.Assignee = []domain.MemberID{}
		for _, m := range ms {
			qa.Assignee = append(qa.Assignee, m.ID)
		}
	}
	now := s.cfg.Now()
	when, date, err := dayArg(in.Date, now, d.tz)
	if err != nil {
		return qa, err
	}
	qa.When, qa.Date = when, date
	if c := strings.TrimSpace(in.Time); c != "" {
		if date == "" {
			return qa, errors.New("time needs a date")
		}
		clock, ok := domain.ParseClock(c)
		if !ok {
			return qa, userError("invalid time %q: use HH:MM", in.Time)
		}
		qa.Clock = clock
	}
	if in.Repeat != nil {
		if date == "" {
			return qa, errors.New("a repeating chore needs a date")
		}
		if len(qa.Assignee) > 1 {
			return qa, errors.New("a repeating chore has one assignee; use repeat.rotate for turns")
		}
		r, rot, err := in.Repeat.toDomain(d.Members)
		if err != nil {
			return qa, err
		}
		qa.Repeat, qa.Rotation = r, rot
	}
	return qa, nil
}

func hasMember(ms []domain.Member, ref string) bool {
	_, err := resolveMember(ms, ref)
	return err == nil
}

func (s *Service) addTask(ctx context.Context, l *live, in addTaskIn) (WriteResult, error) {
	d, err := s.loadMeta(ctx, l)
	if err != nil {
		return WriteResult{}, err
	}
	qa, err := s.addTaskInput(d, l, in)
	if err != nil {
		return WriteResult{}, err
	}
	payload, err := domain.QuickAddPayload(qa, d.tz, s.cfg.Now())
	if err != nil {
		return WriteResult{}, err
	}
	id := s.cfg.NewID()
	payload["id"] = id // the client picks the id: a create whose answer is lost is never made twice
	if notes := strings.TrimSpace(domain.SanitizeText(in.Notes)); notes != "" {
		payload["notes"] = notes
	}
	mine := d.view(l, l.Me.ID, s.cfg.Now())

	var created domain.Task
	queued, err := s.sendOrQueue(ctx, l, func(c context.Context) error {
		var e error
		created, e = l.Client.CreateTask(c, payload)
		if e == nil && created.ID == "" {
			e = errors.New("the server returned no record")
		}
		return e
	}, writequeue.Entry{Action: writequeue.Create, TempID: id, Data: payload, Title: qa.Title})
	if err != nil {
		return WriteResult{}, refused(err)
	}
	res := WriteResult{Status: "done", Message: "created"}
	if queued {
		res.Status, res.Message = "queued", queuedMsg
		created = domain.NewTaskFromPayload(id, d.Household.ID, l.Me.ID, payload)
	}
	tv := mine.task(domain.SanitizeTask(created), true)
	res.Task = &tv
	if qa.Repeat != nil {
		res.NextOccurrences = occurrences(d, mine, qa, 3)
	}
	return s.finish(l, res), nil
}

// occurrences is the preview of a repeat: the hook's own sequence of dates
// (domain.HookSequence, what the server will really create) and the turns.
func occurrences(d *data, v viewCtx, qa domain.QuickAddInput, n int) []Occurrence {
	start, err := domain.FloatingDtstart(qa.Date, qa.Clock)
	if err != nil {
		return nil
	}
	dates := domain.HookSequence(*qa.Repeat, start, n)
	turns := domain.TurnsFor(qa.Rotation, domain.SeriesAssignee(qa.Rotation, qa.Assignee), len(dates))
	out := make([]Occurrence, 0, len(dates))
	for i, dt := range dates {
		o := Occurrence{Date: dt.Format("2006-01-02"), Weekday: dt.Weekday().String(), Time: qa.Clock}
		if turns[i] != "" {
			r := v.ref(turns[i])
			o.Assignee = &r
		}
		out = append(out, o)
	}
	return out
}

// ---- complete -------------------------------------------------------------

type completeIn struct {
	ID   string `json:"id" jsonschema:"the task id"`
	Done *bool  `json:"done,omitempty" jsonschema:"true (default) marks it done, false marks it not done"`
}

func (s *Service) complete(ctx context.Context, l *live, in completeIn) (WriteResult, error) {
	done := in.Done == nil || *in.Done
	t, cached, err := s.fetchTask(ctx, l, in.ID)
	if err != nil {
		return WriteResult{}, err
	}
	me := l.Me.ID
	if len(t.Assignee) > 0 && !slices.Contains(t.Assignee, me) {
		return WriteResult{}, errors.New("this task is assigned to someone else; only they can complete it")
	}
	d, err := s.loadMeta(ctx, l)
	if err != nil {
		return WriteResult{}, err
	}
	v := d.view(l, me, s.cfg.Now())
	if !cached && domain.IsTaskDoneFor(t, me) == done {
		tv := v.task(t, false)
		return s.finish(l, WriteResult{Status: "unchanged", Message: map[bool]string{true: "already done", false: "already not done"}[done], Task: &tv}), nil
	}
	now := s.cfg.Now()
	// For a shared task the patch is built from the server's copy as it is
	// now (the GET above), so another member's completion is kept.
	patch := domain.ToggleDoneForPatch(t, me, done, now)
	e := writequeue.Entry{Action: writequeue.Update, RecordID: t.ID, Data: patch, Title: t.Title,
		Undo: domain.RestorePatch(t, patch)}
	if len(t.Assignee) > 1 {
		e.Intent = &writequeue.Intent{Kind: writequeue.IntentToggle, Member: me, Done: done, At: domain.ISOUTC(now)}
	}
	var saved domain.Task
	queued, err := s.sendOrQueue(ctx, l, func(c context.Context) error {
		var e error
		saved, e = l.Client.UpdateTask(c, t.ID, patch)
		return e
	}, e)
	if err != nil {
		return WriteResult{}, refused(err)
	}
	return s.updated(l, v, t, patch, saved, queued, map[bool]string{true: "marked done", false: "marked not done"}[done]), nil
}

// updated builds the result of a write that changed task `before` by patch.
func (s *Service) updated(l *live, v viewCtx, before domain.Task, patch map[string]any, saved domain.Task, queued bool, msg string) WriteResult {
	res := WriteResult{Status: "done", Message: msg}
	after := domain.SanitizeTask(saved)
	if queued {
		res.Status, res.Message = "queued", queuedMsg
		after = domain.ApplyPatch(before, patch)
	}
	tv := v.task(after, true)
	res.Task = &tv
	return s.finish(l, res)
}

// ---- claim ----------------------------------------------------------------

type claimIn struct {
	ID string `json:"id" jsonschema:"the task id"`
}

func (s *Service) claim(ctx context.Context, l *live, in claimIn) (WriteResult, error) {
	t, _, err := s.fetchTask(ctx, l, in.ID)
	if err != nil {
		return WriteResult{}, err
	}
	d, err := s.loadMeta(ctx, l)
	if err != nil {
		return WriteResult{}, err
	}
	me := l.Me.ID
	v := d.view(l, me, s.cfg.Now())
	if len(t.Assignee) == 1 && t.Assignee[0] == me {
		tv := v.task(t, false)
		return s.finish(l, WriteResult{Status: "unchanged", Message: "already yours", Task: &tv}), nil
	}
	if len(t.Assignee) > 0 {
		return WriteResult{}, userError("already claimed by %s", joinNames(v.refs(t.Assignee)))
	}
	patch := domain.ClaimPatch(me)
	e := writequeue.Entry{Action: writequeue.Update, RecordID: t.ID, Data: patch, Title: t.Title,
		Undo: domain.RestorePatch(t, patch), Intent: &writequeue.Intent{Kind: writequeue.IntentClaim, Member: me, At: domain.ISOUTC(s.cfg.Now())}}
	var saved domain.Task
	queued, err := s.sendOrQueue(ctx, l, func(c context.Context) error {
		var e error
		saved, e = l.Client.UpdateTask(c, t.ID, patch)
		return e
	}, e)
	if err != nil {
		return WriteResult{}, refused(err)
	}
	return s.updated(l, v, t, patch, saved, queued, "claimed"), nil
}

func joinNames(rs []MemberRef) string {
	var names []string
	for _, r := range rs {
		names = append(names, r.Name)
	}
	return strings.Join(names, " and ")
}

// ---- edit_task ------------------------------------------------------------

type editTaskIn struct {
	ID    string    `json:"id" jsonschema:"the task id"`
	Title *string   `json:"title,omitempty" jsonschema:"new title"`
	For   *[]string `json:"for,omitempty" jsonschema:"members (names or ids); [] makes it unclaimed"`
	Date  *string   `json:"date,omitempty" jsonschema:"yyyy-MM-dd, today, tomorrow, or none to clear the date"`
	Time  *string   `json:"time,omitempty" jsonschema:"HH:MM, or an empty string for anytime"`
	Notes *string   `json:"notes,omitempty" jsonschema:"new notes; an empty string clears them"`
}

func (s *Service) editTask(ctx context.Context, l *live, in editTaskIn) (WriteResult, error) {
	if in.Title == nil && in.For == nil && in.Date == nil && in.Time == nil && in.Notes == nil {
		return WriteResult{}, errors.New("nothing to change: pass at least one of title, for, date, time, notes")
	}
	t, _, err := s.fetchTask(ctx, l, in.ID)
	if err != nil {
		return WriteResult{}, err
	}
	d, err := s.loadMeta(ctx, l)
	if err != nil {
		return WriteResult{}, err
	}
	patch, err := s.editPatch(d, t, in)
	if err != nil {
		return WriteResult{}, err
	}
	v := d.view(l, l.Me.ID, s.cfg.Now())
	if len(patch) == 0 {
		tv := v.task(t, true)
		return s.finish(l, WriteResult{Status: "unchanged", Message: "nothing differs from the current task", Task: &tv}), nil
	}
	e := writequeue.Entry{Action: writequeue.Update, RecordID: t.ID, Data: patch, Title: t.Title, Undo: domain.RestorePatch(t, patch)}
	var saved domain.Task
	queued, err := s.sendOrQueue(ctx, l, func(c context.Context) error {
		var e error
		saved, e = l.Client.UpdateTask(c, t.ID, patch)
		return e
	}, e)
	if err != nil {
		return WriteResult{}, refused(err)
	}
	return s.updated(l, v, t, patch, saved, queued, "updated"), nil
}

// editPatch is the PATCH body for the fields that differ from task t, built
// as the TUI's edit screen does (domain.TaskEditPatch).
func (s *Service) editPatch(d *data, t domain.Task, in editTaskIn) (map[string]any, error) {
	var ed domain.TaskEditInput
	if in.Title != nil {
		title := strings.TrimSpace(domain.SanitizeText(*in.Title))
		if title == "" {
			return nil, errors.New("title must not be empty")
		}
		if title != strings.TrimSpace(t.Title) {
			ed.Title = &title
		}
	}
	if in.Notes != nil {
		notes := strings.TrimSpace(domain.SanitizeText(*in.Notes))
		if notes != strings.TrimSpace(t.Notes) {
			ed.Notes = &notes
		}
	}
	if in.For != nil {
		var ids []domain.MemberID
		if !(len(*in.For) == 1 && strings.EqualFold(strings.TrimSpace((*in.For)[0]), "inbox") && !hasMember(d.Members, (*in.For)[0])) {
			ms, err := resolveMembers(d.Members, *in.For)
			if err != nil {
				return nil, err
			}
			for _, m := range ms {
				ids = append(ids, m.ID)
			}
		}
		if ids == nil {
			ids = []domain.MemberID{}
		}
		if t.Recurrence != "" && len(ids) > 1 {
			return nil, errors.New("a repeating chore has one assignee")
		}
		if !sameSet(ids, t.Assignee) {
			ed.Assignee = &ids
		}
	}
	if in.Date != nil || in.Time != nil {
		now := s.cfg.Now()
		origDate, origClock := "", ""
		if t.Due != "" {
			if k, ok := domain.TaskDayKey(t, t.Due, d.loc); ok {
				origDate = k
				if !t.AllDay {
					origClock = domain.FormatTaskTime(t.Due, d.tz)
				}
			}
		}
		date, clock := origDate, origClock
		if in.Date != nil {
			switch strings.ToLower(strings.TrimSpace(*in.Date)) {
			case "", "none":
				date, clock = "", ""
			default:
				_, dk, err := dayArg(*in.Date, now, d.tz)
				if err != nil {
					return nil, err
				}
				date = dk
			}
		}
		if in.Time != nil {
			c := strings.TrimSpace(*in.Time)
			switch {
			case c == "" || strings.EqualFold(c, "none"):
				clock = ""
			default:
				cc, ok := domain.ParseClock(c)
				if !ok {
					return nil, userError("invalid time %q: use HH:MM", c)
				}
				clock = cc
			}
		}
		if date == "" && clock != "" {
			return nil, errors.New("time needs a date")
		}
		if date != origDate || clock != origClock {
			if date == "" {
				var none *string // due: null; all_day is left alone, as in the TUI
				ed.Due = &none
			} else {
				inst, err := domain.ZonedInstant(date, clock, d.loc)
				if err != nil {
					return nil, err
				}
				str := domain.ISOUTC(inst)
				p := &str
				ed.Due = &p
				if allDay := clock == ""; allDay != t.AllDay {
					ed.AllDay = &allDay
				}
			}
		}
	}
	return domain.TaskEditPatch(ed), nil
}

func sameSet(a, b []domain.MemberID) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// ---- delete_task ----------------------------------------------------------

type deleteTaskIn struct {
	ID string `json:"id" jsonschema:"the task id"`
}

func (s *Service) deleteTask(ctx context.Context, l *live, in deleteTaskIn) (WriteResult, error) {
	t, _, err := s.fetchTask(ctx, l, in.ID)
	known := err == nil
	if err != nil {
		if !errors.Is(err, errUnreachable) {
			return WriteResult{}, err
		}
		t = domain.Task{ID: in.ID} // offline and not cached: queue the delete by id
	}
	e := writequeue.Entry{Action: writequeue.Delete, RecordID: in.ID, Title: t.Title}
	if known {
		prior := t
		e.Prior = &prior
	}
	queued, err := s.sendOrQueue(ctx, l, func(c context.Context) error {
		derr := l.Client.DeleteTask(c, in.ID)
		var ae *pbapi.APIError
		if errors.As(derr, &ae) && ae.Status == 404 {
			// Already gone is what was asked for, but an expired token is
			// anonymous to PocketBase and answers 404 too: only believe it
			// when the session is known to be good.
			if out, bad := taskops.NotSure(c, s.sessionCheck(l)); bad {
				return out.Err // a 401: the caller turns it into not-signed-in
			}
			return nil
		}
		return derr
	}, e)
	if err != nil {
		return WriteResult{}, refused(err)
	}
	res := WriteResult{Status: "done", Message: "deleted"}
	if queued {
		res.Status, res.Message = "queued", queuedMsg
	}
	if known {
		if d, merr := s.loadMeta(ctx, l); merr == nil {
			tv := d.view(l, l.Me.ID, s.cfg.Now()).task(t, false)
			res.Task = &tv
		}
	}
	return s.finish(l, res), nil
}
