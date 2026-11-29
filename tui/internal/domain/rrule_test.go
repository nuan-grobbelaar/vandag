package domain

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

const floatLayout = "2006-01-02T15:04Z"

func fmtTimes(ts []time.Time) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.UTC().Format(floatLayout))
	}
	return out
}

// The expected values in rrule_expected_test.go come from the web's own
// code (see testdata/gen_rrule.cjs).
func TestBuildRRuleMatchesTheWeb(t *testing.T) {
	for _, c := range builtCases {
		t.Run(c.name, func(t *testing.T) {
			loc := mustLoc(c.tz)
			got, err := BuildRRule(Repeat{Freq: Freq(c.freq), Interval: c.interval, ByDay: c.byday}, c.date, c.clock, loc)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.wantRule {
				t.Errorf("rule\n got %s\nwant %s", got, c.wantRule)
			}
			// the due instant the rule is computed at must be the web's too
			due, err := ZonedInstant(c.date, c.clock, loc)
			if err != nil {
				t.Fatal(err)
			}
			if g := isoUTC(due); g != c.wantDue {
				t.Errorf("due\n got %s\nwant %s", g, c.wantDue)
			}
		})
	}
}

func TestBuildRRuleErrors(t *testing.T) {
	loc := mustLoc("Europe/Amsterdam")
	if _, err := BuildRRule(Repeat{Freq: FreqDaily}, "", "", loc); err == nil {
		t.Error("no date should be an error")
	}
	if _, err := BuildRRule(Repeat{Freq: FreqDaily}, "2026-11-29", "25:00", loc); err == nil {
		t.Error("bad time should be an error")
	}
	if _, err := BuildRRule(Repeat{Freq: "YEARLY"}, "2026-11-29", "", loc); err == nil {
		t.Error("YEARLY is not offered")
	}
	// a weekday that is not picked, weekly only: BYDAY is ignored for other frequencies
	got, _ := BuildRRule(Repeat{Freq: FreqDaily, ByDay: []string{"MO"}}, "2026-11-29", "", loc)
	if strings.Contains(got, "BYDAY") {
		t.Errorf("daily must not carry BYDAY: %s", got)
	}
	// interval below 1 behaves as 1 (max(1, ...))
	got, _ = BuildRRule(Repeat{Freq: FreqDaily, Interval: -4}, "2026-11-29", "", loc)
	if strings.Contains(got, "INTERVAL") {
		t.Errorf("interval -4 should be left out: %s", got)
	}
}

func TestRRuleOccurrencesMatchTheWebPreview(t *testing.T) {
	for _, c := range occCases {
		t.Run(c.name, func(t *testing.T) {
			dt, err := FloatingDtstart(c.date, c.clock)
			if err != nil {
				t.Fatal(err)
			}
			got := fmtTimes(RRuleOccurrences(Repeat{Freq: Freq(c.freq), Interval: c.interval, ByDay: c.byday}, dt, len(c.want)))
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("\n got %v\nwant %v", got, c.want)
			}
		})
	}
}

func TestHookNextDueMatchesTheHook(t *testing.T) {
	for _, c := range hookCases {
		t.Run(c.name, func(t *testing.T) {
			cur, err := time.Parse(floatLayout, c.due)
			if err != nil {
				t.Fatal(err)
			}
			var got []time.Time
			for range c.want {
				cur, err = HookNextDue(c.rule, cur)
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, cur)
			}
			if g := fmtTimes(got); !reflect.DeepEqual(g, c.want) {
				t.Errorf("\n got %v\nwant %v", g, c.want)
			}
		})
	}
	if _, err := HookNextDue("FREQ=YEARLY", time.Now()); err == nil {
		t.Error("the hook rejects other frequencies")
	}
}

// HookSequence (what `next` shows) is the hook's chain on the floating axis.
// Every hook case that carries a floating-time start must agree with the
// node-extracted chain when TZOFFSET is 0.
func TestHookSequenceEqualsTheChainOfTheHook(t *testing.T) {
	for _, c := range hookCases {
		t.Run(c.name, func(t *testing.T) {
			h := parseHookRule(c.rule)
			if h.tzOffset != 0 {
				// shift the instants into floating space ourselves
				start, _ := time.Parse(floatLayout, c.due)
				fl := start.Add(time.Duration(h.tzOffset) * time.Minute)
				r := Repeat{Freq: Freq(h.freq), Interval: h.interval, ByDay: h.byday}
				got := HookSequence(r, fl, 6)
				// fl is the start; each following one is the hook's, shifted
				for i, g := range got[1:] {
					want, _ := time.Parse(floatLayout, c.want[i])
					if w := want.Add(time.Duration(h.tzOffset) * time.Minute); !g.Equal(w) {
						t.Errorf("step %d: got %s want %s", i+1, g.Format(floatLayout), w.Format(floatLayout))
					}
				}
			}
		})
	}
}

// Where the sequence the server really produces and the web's rrule preview
// agree, and where they do not (all of it documented on HookSequence).
func TestHookSequenceVersusRRulePreview(t *testing.T) {
	cases := []struct {
		name      string
		r         Repeat
		date      string
		agree     bool
		wantFirst []string // the first three the hook sequence gives
	}{
		{"daily", Repeat{Freq: FreqDaily}, "2026-11-29", true, []string{"2026-11-29T00:00Z", "2026-11-30T00:00Z", "2026-12-01T00:00Z"}},
		{"weekly sunday", Repeat{Freq: FreqWeekly, ByDay: []string{"SU"}}, "2026-11-29", true, []string{"2026-11-29T00:00Z", "2026-12-06T00:00Z", "2026-12-13T00:00Z"}},
		{"weekly, weekday of the start picked among several", Repeat{Freq: FreqWeekly, ByDay: []string{"FR", "MO"}}, "2026-11-27", true, []string{"2026-11-27T00:00Z", "2026-11-30T00:00Z", "2026-12-04T00:00Z"}},
		{"monthly 31st", Repeat{Freq: FreqMonthly}, "2026-01-31", true, []string{"2026-01-31T00:00Z", "2026-03-31T00:00Z", "2026-05-31T00:00Z"}},
		// disagreements: the web preview is wrong about what the hook will do
		{"weekly, start day not among the picked days", Repeat{Freq: FreqWeekly, ByDay: []string{"SA", "MO"}}, "2026-11-25", false, []string{"2026-11-25T00:00Z", "2026-11-28T00:00Z", "2026-11-30T00:00Z"}},
		{"weekly, no weekday picked (rrule: every day)", Repeat{Freq: FreqWeekly}, "2026-11-29", false, []string{"2026-11-29T00:00Z", "2026-12-06T00:00Z", "2026-12-13T00:00Z"}},
		{"weekly every 2, su+mo", Repeat{Freq: FreqWeekly, Interval: 2, ByDay: []string{"SU", "MO"}}, "2026-11-29", false, []string{"2026-11-29T00:00Z", "2026-11-30T00:00Z", "2026-12-13T00:00Z"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dt, _ := FloatingDtstart(c.date, "")
			seq := fmtTimes(HookSequence(c.r, dt, 3))
			if !reflect.DeepEqual(seq, c.wantFirst) {
				t.Errorf("hook sequence\n got %v\nwant %v", seq, c.wantFirst)
			}
			web := fmtTimes(RRuleOccurrences(c.r, dt, 3))
			if got := reflect.DeepEqual(seq, web); got != c.agree {
				t.Errorf("agree=%v, want %v\nhook %v\nweb  %v", got, c.agree, seq, web)
			}
		})
	}
}

// A 09:00 weekly task keeps 09:00 on the wall clock across both Amsterdam
// changes when each occurrence is turned into an instant on its own date;
// the hook's fixed TZOFFSET does not (and is ported as it is).
func TestDSTWallClockStaysAndHookDrifts(t *testing.T) {
	ams := mustLoc("Europe/Amsterdam")
	r := Repeat{Freq: FreqWeekly, ByDay: []string{"SU"}}
	for _, c := range []struct{ start string }{{"2026-03-22"}, {"2026-10-18"}} {
		dt, _ := FloatingDtstart(c.start, "09:00")
		for i, fl := range HookSequence(r, dt, 4) {
			day := fl.Format(dayKeyLayout)
			inst, err := ZonedInstant(day, "09:00", ams)
			if err != nil {
				t.Fatal(err)
			}
			if got := inst.In(ams).Format("15:04"); got != "09:00" {
				t.Errorf("%s occurrence %d (%s) is at %s local, want 09:00", c.start, i, day, got)
			}
			if fl.Format("15:04") != "09:00" {
				t.Errorf("floating time moved: %s", fl.Format(floatLayout))
			}
		}
	}
	// The hook: created 2026-03-22 09:00 CET (TZOFFSET=60), completed, next is
	// 03-29 at 08:00Z = 10:00 CEST. One hour late.
	rule, _ := BuildRRule(r, "2026-03-22", "09:00", ams)
	due, _ := ZonedInstant("2026-03-22", "09:00", ams)
	next, err := HookNextDue(rule, due)
	if err != nil {
		t.Fatal(err)
	}
	if got := next.In(ams).Format("2006-01-02 15:04"); got != "2026-03-29 10:00" {
		t.Errorf("hook next = %s, expected the known 1h drift (2026-03-29 10:00)", got)
	}
}

func TestNextAssignee(t *testing.T) {
	rot := []MemberID{"a", "b", "c"}
	for _, c := range []struct {
		rot  []MemberID
		cur  MemberID
		want MemberID
	}{
		{rot, "a", "b"}, {rot, "b", "c"}, {rot, "c", "a"}, {rot, "zz", "a"}, {rot, "", "a"},
		{nil, "x", "x"}, {[]MemberID{"a"}, "a", "a"}, {[]MemberID{}, "", ""},
	} {
		if got := NextAssignee(c.rot, c.cur); got != c.want {
			t.Errorf("NextAssignee(%v,%q) = %q, want %q", c.rot, c.cur, got, c.want)
		}
	}
	if got := TurnsFor([]MemberID{"n", "m"}, "n", 5); !reflect.DeepEqual(got, []MemberID{"n", "m", "n", "m", "n"}) {
		t.Errorf("TurnsFor = %v", got)
	}
	if got := TurnsFor(nil, "n", 3); !reflect.DeepEqual(got, []MemberID{"n", "n", "n"}) {
		t.Errorf("no rotation: %v", got)
	}
	if got := TurnsFor(nil, "", 2); !reflect.DeepEqual(got, []MemberID{"", ""}) {
		t.Errorf("nobody: %v", got)
	}
	if SeriesAssignee([]MemberID{"r1", "r2"}, []MemberID{"p"}) != "r1" || SeriesAssignee(nil, []MemberID{"p", "q"}) != "p" || SeriesAssignee(nil, nil) != "" {
		t.Error("SeriesAssignee")
	}
}

func TestNewSeriesIDIsAUUIDv4(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		id := NewSeriesID()
		if !re.MatchString(id) || seen[id] {
			t.Fatalf("bad or repeated id %q", id)
		}
		seen[id] = true
	}
}

func TestFloatingDtstart(t *testing.T) {
	got, err := FloatingDtstart("2026-03-29", "9:05")
	if err != nil || got.Format(floatLayout) != "2026-03-29T09:05Z" {
		t.Errorf("got %v, %v", got, err)
	}
	got, _ = FloatingDtstart("2026-03-29", "")
	if got.Format(floatLayout) != "2026-03-29T00:00Z" {
		t.Errorf("all-day floats at 00:00, got %v", got)
	}
	if _, err := FloatingDtstart("nope", ""); err == nil {
		t.Error("bad date")
	}
}

// ---- payload -------------------------------------------------------------

// What NewTaskPage.tsx sends for: title "Bins out", date 2026-11-29, time
// 20:00, Repeats on, Week, Interval 1, On Su, rotate alex then kimberly
// (ids m1, m2), household Europe/Amsterdam. Derived by hand from the TS:
// assignee = [rotation[0]], due = fromZonedTime(...).toISOString(),
// all_day = !time, type chore, recurrence from recurrenceString, series_id
// randomUUID(), rotation = the list, source manual, plus createTask's status.
const wantWeeklyRotating = `{
  "all_day": false,
  "assignee": ["m1"],
  "due": "2026-11-29T19:00:00.000Z",
  "recurrence": "FREQ=WEEKLY;BYDAY=SU;TZOFFSET=60",
  "rotation": ["m1", "m2"],
  "series_id": "11111111-2222-4333-8444-555555555555",
  "source": "manual",
  "status": "open",
  "title": "Bins out",
  "type": "chore"
}`

func jsonOf(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	_ = json.Unmarshal(b, &back)
	b, _ = json.MarshalIndent(back, "", "  ") // sorted keys
	return string(b)
}

func normJSON(t *testing.T, s string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	return string(b)
}

func TestQuickAddPayloadWeeklyRotatingChore(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	in := QuickAddInput{
		Title: "  Bins out ", Assignee: []MemberID{"m2"}, When: WhenDate, Date: "2026-11-29", Clock: "20:00",
		Repeat:   &Repeat{Freq: FreqWeekly, Interval: 1, ByDay: []string{"SU"}},
		Rotation: []MemberID{"m1", "m2"}, SeriesID: "11111111-2222-4333-8444-555555555555",
	}
	m, err := QuickAddPayload(in, "Europe/Amsterdam", now)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := jsonOf(t, m), normJSON(t, wantWeeklyRotating); got != want {
		t.Errorf("payload\n got %s\nwant %s", got, want)
	}
}

func TestQuickAddPayloadRepeatVariants(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	base := func() QuickAddInput {
		return QuickAddInput{Title: "t", When: WhenDate, Date: "2026-11-29", Repeat: &Repeat{Freq: FreqDaily}, SeriesID: "sid"}
	}
	// no rotation, one plain assignee: stays assignee, rotation null, all_day true
	in := base()
	in.Assignee = []MemberID{"m2"}
	m, _ := QuickAddPayload(in, "Europe/Amsterdam", now)
	if !reflect.DeepEqual(m["assignee"], []string{"m2"}) || m["rotation"] != nil || m["all_day"] != true || m["type"] != TypeChore {
		t.Errorf("%v", m)
	}
	if m["due"] != "2026-11-28T23:00:00.000Z" || m["recurrence"] != "FREQ=DAILY;TZOFFSET=60" {
		t.Errorf("%v", m)
	}
	// no rotation, inbox: assignee [] (the web filters the undefined out)
	in = base()
	m, _ = QuickAddPayload(in, "Europe/Amsterdam", now)
	if !reflect.DeepEqual(m["assignee"], []string{}) {
		t.Errorf("assignee = %#v", m["assignee"])
	}
	// the rotation's first member wins over the plain pick
	in = base()
	in.Assignee = []MemberID{"m9"}
	in.Rotation = []MemberID{"m2", "m1"}
	m, _ = QuickAddPayload(in, "Europe/Amsterdam", now)
	if !reflect.DeepEqual(m["assignee"], []string{"m2"}) || !reflect.DeepEqual(m["rotation"], []string{"m2", "m1"}) {
		t.Errorf("%v", m)
	}
	// repeat without a date is refused (the web disables the toggle)
	in = base()
	in.When = WhenNone
	if _, err := QuickAddPayload(in, "Europe/Amsterdam", now); err == nil {
		t.Error("repeat with no date must fail")
	}
	// today / tomorrow resolve in the household zone, and a fresh id is drawn when none is given
	in = base()
	in.When, in.SeriesID = WhenTomorrow, ""
	m, _ = QuickAddPayload(in, "Europe/Amsterdam", now)
	if sid, _ := m["series_id"].(string); len(sid) != 36 {
		t.Errorf("series_id = %v", m["series_id"])
	}
	if m["due"] != "2026-11-25T23:00:00.000Z" {
		t.Errorf("due = %v", m["due"])
	}
}

// A non-repeating payload is exactly what it was before: explicit nulls.
func TestQuickAddPayloadNonRepeatKeepsNulls(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	m, err := QuickAddPayload(QuickAddInput{Title: "x", Assignee: []MemberID{"m1", "m2"}, When: WhenToday, Rotation: []MemberID{"m1"}}, "Europe/Amsterdam", now)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"recurrence", "series_id", "rotation"} {
		if v, ok := m[k]; !ok || v != nil {
			t.Errorf("%s = %#v (present %v), want an explicit null", k, v, ok)
		}
	}
	if m["type"] != TypeTask || !reflect.DeepEqual(m["assignee"], []string{"m1", "m2"}) {
		t.Errorf("%v", m)
	}
}

func TestNewTaskFromPayloadCarriesRecurrence(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	m, _ := QuickAddPayload(QuickAddInput{
		Title: "Bins out", When: WhenDate, Date: "2026-11-29", Clock: "20:00", SeriesID: "sid",
		Repeat: &Repeat{Freq: FreqWeekly, ByDay: []string{"SU"}}, Rotation: []MemberID{"m1", "m2"},
	}, "Europe/Amsterdam", now)
	tk := NewTaskFromPayload("tmp-1", "h1", "m1", m)
	if tk.Recurrence != "FREQ=WEEKLY;BYDAY=SU;TZOFFSET=60" || tk.SeriesID != "sid" || tk.Type != TypeChore ||
		!reflect.DeepEqual(tk.Rotation, []MemberID{"m1", "m2"}) || !reflect.DeepEqual(tk.Assignee, []MemberID{"m1"}) {
		t.Errorf("%+v", tk)
	}
	// a plain task has none of them
	m, _ = QuickAddPayload(QuickAddInput{Title: "x"}, "Europe/Amsterdam", now)
	tk = NewTaskFromPayload("tmp-2", "h1", "m1", m)
	if tk.Recurrence != "" || tk.SeriesID != "" || len(tk.Rotation) != 0 {
		t.Errorf("%+v", tk)
	}
}

// The one place the port deliberately does not copy the TS. For a due in the
// hour right after a change (03:00 on 2026-03-29 in Amsterdam is 01:00Z, the
// transition instant), date-fns-tz's getTimezoneOffset answers with the old
// offset (60) because it reads the instant's fields as a wall clock, and the
// answer varies with the browser's own zone. The hook needs the offset that is
// really in force (120), which is what is pinned here.
func TestBuildRRuleTransitionHour(t *testing.T) {
	ams := mustLoc("Europe/Amsterdam")
	got, err := BuildRRule(Repeat{Freq: FreqWeekly}, "2026-03-29", "03:00", ams)
	if err != nil || got != "FREQ=WEEKLY;TZOFFSET=120" {
		t.Errorf("got %q, %v", got, err)
	}
	got, _ = BuildRRule(Repeat{Freq: FreqWeekly}, "2026-10-25", "03:00", ams) // 02:00Z, a full hour after the change back
	if got != "FREQ=WEEKLY;TZOFFSET=60" {
		t.Errorf("got %q", got)
	}
}

func TestHookRuleUsable(t *testing.T) {
	for rule, want := range map[string]bool{
		"FREQ=DAILY": true, "FREQ=WEEKLY;INTERVAL=366;BYDAY=MO": true, "FREQ=WEEKLY;INTERVAL=367": false,
		"FREQ=DAILY;INTERVAL=0": true, "FREQ=DAILY;INTERVAL=x": true, "FREQ=DAILY;INTERVAL=-1": false,
		"FREQ=DAILY;INTERVAL=1000000000": false, "FREQ=DAILY;INTERVAL=99999999999999999999999": false,
		"FREQ=MONTHLY;BYMONTHDAY=31": true, "FREQ=MONTHLY;BYMONTHDAY=32": false, "FREQ=MONTHLY;BYMONTHDAY=-5": false,
		"FREQ=MONTHLY": true, "FREQ=WEEKLY;BYMONTHDAY=40": true,
	} {
		if got := HookRuleUsable(rule); got != want {
			t.Errorf("HookRuleUsable(%q) = %v, want %v", rule, got, want)
		}
	}
}
