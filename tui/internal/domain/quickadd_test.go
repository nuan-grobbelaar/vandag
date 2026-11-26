package domain

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

// Expected instants below were produced by running the web app's own
// `fromZonedTime(`${date}T${time || '00:00'}`, tz).toISOString()` (date-fns-tz
// 3.2.0, node 22) for each input.
func TestZonedInstantMatchesFromZonedTime(t *testing.T) {
	cases := []struct {
		name, date, clock, tz, want string
	}{
		{"all-day winter Amsterdam", "2025-11-26", "", "Europe/Amsterdam", "2025-11-25T23:00:00.000Z"},
		{"timed winter", "2025-11-26", "14:30", "Europe/Amsterdam", "2025-11-26T13:30:00.000Z"},
		{"timed summer", "2025-07-01", "14:30", "Europe/Amsterdam", "2025-07-01T12:30:00.000Z"},
		{"spring forward, before the gap", "2025-03-30", "01:59", "Europe/Amsterdam", "2025-03-30T00:59:00.000Z"},
		{"spring forward, inside the gap", "2025-03-30", "02:30", "Europe/Amsterdam", "2025-03-30T00:30:00.000Z"},
		{"spring forward, after the gap", "2025-03-30", "03:00", "Europe/Amsterdam", "2025-03-30T01:00:00.000Z"},
		{"spring forward day, all-day", "2025-03-30", "", "Europe/Amsterdam", "2025-03-29T23:00:00.000Z"},
		{"spring forward 2026 all-day", "2026-03-29", "", "Europe/Amsterdam", "2026-03-28T23:00:00.000Z"},
		{"spring forward 2026 gap", "2026-03-29", "02:30", "Europe/Amsterdam", "2026-03-29T00:30:00.000Z"},
		{"fall back day, all-day", "2025-10-26", "", "Europe/Amsterdam", "2025-10-25T22:00:00.000Z"},
		// Repeated hour: TS depends on the browser zone; we take the first occurrence.
		{"fall back, repeated hour", "2025-10-26", "02:30", "Europe/Amsterdam", "2025-10-26T00:30:00.000Z"},
		{"New York gap", "2025-03-09", "02:30", "America/New_York", "2025-03-09T06:30:00.000Z"},
		{"New York repeated hour", "2025-11-02", "01:30", "America/New_York", "2025-11-02T05:30:00.000Z"},
		{"New York all-day", "2025-11-26", "", "America/New_York", "2025-11-26T05:00:00.000Z"},
		{"New York timed", "2025-11-26", "09:05", "America/New_York", "2025-11-26T14:05:00.000Z"},
		{"UTC", "2025-11-26", "14:30", "UTC", "2025-11-26T14:30:00.000Z"},
		{"Auckland", "2025-11-26", "23:59", "Pacific/Auckland", "2025-11-26T10:59:00.000Z"},
		{"Kolkata (half hour)", "2025-11-26", "00:00", "Asia/Kolkata", "2025-11-25T18:30:00.000Z"},
		{"Lord Howe (30 min DST zone)", "2025-09-28", "", "Australia/Lord_Howe", "2025-09-27T13:30:00.000Z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ZonedInstant(c.date, c.clock, mustLoc(c.tz))
			if err != nil {
				t.Fatal(err)
			}
			if s := isoUTC(got); s != c.want {
				t.Errorf("ZonedInstant(%s %q %s) = %s, want %s", c.date, c.clock, c.tz, s, c.want)
			}
		})
	}
	if _, err := ZonedInstant("nope", "", time.UTC); err == nil {
		t.Error("bad date should fail")
	}
	if _, err := ZonedInstant("2025-01-01", "25:00", time.UTC); err == nil {
		t.Error("bad clock should fail")
	}
}

func TestParseClock(t *testing.T) {
	ok := map[string]string{
		"14:30": "14:30", "9:05": "09:05", "09:05": "09:05", "0905": "09:05", "905": "09:05",
		"1430": "14:30", "14:30:00": "14:30", "9:05:59": "09:05", "00:00": "00:00", "23:59": "23:59", " 7:00 ": "07:00",
	}
	for in, want := range ok {
		if got, good := ParseClock(in); !good || got != want {
			t.Errorf("ParseClock(%q) = %q, %v; want %q", in, got, good, want)
		}
	}
	for _, in := range []string{"", "24:00", "12:60", "1:5", "1", "14", "12345", "ab:cd", "14:3", ":30", "1:2:3", "14:30:60", "14:30:5", "14:30:", "14:30:ab", "-1:30", "14.30", "٣:30"} {
		if got, good := ParseClock(in); good {
			t.Errorf("ParseClock(%q) = %q, want invalid", in, got)
		}
	}
}

// 2025-11-26 11:00 in Amsterdam.
var qaNow = time.Date(2025, 11, 26, 10, 0, 0, 0, time.UTC)

func TestQuickAddPayload(t *testing.T) {
	const tz = "Europe/Amsterdam"
	base := func(extra map[string]any) map[string]any {
		m := map[string]any{
			"title": "Buy lightbulbs", "status": "open", "type": TypeTask, "source": SourceManual,
			"assignee": []string{"m1"}, "due": nil,
			"recurrence": nil, "series_id": nil, "rotation": nil,
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	cases := []struct {
		name string
		in   QuickAddInput
		want map[string]any
	}{
		{"no date: due null, no all_day",
			QuickAddInput{Title: "Buy lightbulbs", Assignee: []string{"m1"}},
			base(nil)},
		{"inbox: assignee []",
			QuickAddInput{Title: "Buy lightbulbs", When: WhenToday},
			base(map[string]any{"assignee": []string{}, "due": "2025-11-25T23:00:00.000Z", "all_day": true})},
		{"today anytime = local midnight, all_day",
			QuickAddInput{Title: "Buy lightbulbs", Assignee: []string{"m1"}, When: WhenToday},
			base(map[string]any{"due": "2025-11-25T23:00:00.000Z", "all_day": true})},
		{"today 14:30",
			QuickAddInput{Title: "Buy lightbulbs", Assignee: []string{"m1"}, When: WhenToday, Clock: "14:30"},
			base(map[string]any{"due": "2025-11-26T13:30:00.000Z", "all_day": false})},
		{"tomorrow, H:MM clock",
			QuickAddInput{Title: "Buy lightbulbs", Assignee: []string{"m1"}, When: WhenTomorrow, Clock: "9:05"},
			base(map[string]any{"due": "2025-11-27T08:05:00.000Z", "all_day": false})},
		{"custom date (summer time)",
			QuickAddInput{Title: "Buy lightbulbs", Assignee: []string{"m1"}, When: WhenDate, Date: "2026-07-01", Clock: "1430"},
			base(map[string]any{"due": "2026-07-01T12:30:00.000Z", "all_day": false})},
		{"shared",
			QuickAddInput{Title: "Buy lightbulbs", Assignee: []string{"m1", "m2"}, When: WhenToday},
			base(map[string]any{"assignee": []string{"m1", "m2"}, "due": "2025-11-25T23:00:00.000Z", "all_day": true})},
		{"clock ignored without a date",
			QuickAddInput{Title: "  Buy lightbulbs  ", Assignee: []string{"m1"}, Clock: "14:30"},
			base(nil)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := QuickAddPayload(c.in, tz, qaNow)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("payload\n got  %#v\n want %#v", got, c.want)
			}
			for _, k := range []string{"household", "created_by"} {
				if _, has := got[k]; has {
					t.Errorf("client must not send %s", k)
				}
			}
		})
	}
}

func TestQuickAddPayloadErrors(t *testing.T) {
	for _, in := range []QuickAddInput{
		{Title: ""}, {Title: "   "},
		{Title: "x", When: WhenToday, Clock: "99:99"},
		{Title: "x", When: WhenDate, Date: "garbage"},
	} {
		if _, err := QuickAddPayload(in, "UTC", qaNow); err == nil {
			t.Errorf("%+v should fail", in)
		}
	}
}

// "Today" and "tomorrow" follow the household zone, not the clock's zone,
// and tomorrow is a calendar step across a DST change.
func TestDateKey(t *testing.T) {
	late := time.Date(2025, 11, 26, 23, 30, 0, 0, time.UTC) // 00:30 on the 27th in Amsterdam
	if got := DateKey(WhenToday, "", late, "Europe/Amsterdam"); got != "2025-11-27" {
		t.Errorf("today = %s", got)
	}
	if got := DateKey(WhenToday, "", late, "America/New_York"); got != "2025-11-26" {
		t.Errorf("today NY = %s", got)
	}
	sat := time.Date(2025, 3, 29, 12, 0, 0, 0, time.UTC)
	if got := DateKey(WhenTomorrow, "", sat, "Europe/Amsterdam"); got != "2025-03-30" {
		t.Errorf("tomorrow = %s", got)
	}
	if got := DateKey(WhenNone, "2025-01-01", sat, "UTC"); got != "" {
		t.Errorf("none = %q", got)
	}
	if got := DateKey(WhenDate, "2025-12-24", sat, "UTC"); got != "2025-12-24" {
		t.Errorf("date = %q", got)
	}
}

func TestNewTaskFromPayload(t *testing.T) {
	p, _ := QuickAddPayload(QuickAddInput{Title: "A", Assignee: []string{"m1", "m2"}, When: WhenToday, Clock: "14:30"}, "Europe/Amsterdam", qaNow)
	got := NewTaskFromPayload("tmp-1", "h1", "m1", p)
	want := Task{ID: "tmp-1", Household: "h1", CreatedBy: "m1", Title: "A", Assignee: []string{"m1", "m2"},
		Due: "2025-11-26T13:30:00.000Z", Status: StatusOpen, Type: TypeTask, Source: SourceManual}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	p, _ = QuickAddPayload(QuickAddInput{Title: "B"}, "UTC", qaNow)
	if got := NewTaskFromPayload("x", "h1", "m1", p); got.Assignee == nil || len(got.Assignee) != 0 || got.Due != "" {
		t.Errorf("inbox task: %+v", got)
	}
}

// What goes over the wire: the same keys and nulls as NewTaskPage.tsx.
func TestQuickAddPayloadJSON(t *testing.T) {
	enc := func(in QuickAddInput) string {
		p, err := QuickAddPayload(in, "Europe/Amsterdam", qaNow)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got, w := enc(QuickAddInput{Title: "Buy milk", Assignee: []string{"m1"}, When: WhenToday}),
		`{"all_day":true,"assignee":["m1"],"due":"2025-11-25T23:00:00.000Z","recurrence":null,"rotation":null,"series_id":null,"source":"manual","status":"open","title":"Buy milk","type":"task"}`; got != w {
		t.Errorf("\n got  %s\n want %s", got, w)
	}
	if got, w := enc(QuickAddInput{Title: "Buy milk"}),
		`{"assignee":[],"due":null,"recurrence":null,"rotation":null,"series_id":null,"source":"manual","status":"open","title":"Buy milk","type":"task"}`; got != w {
		t.Errorf("\n got  %s\n want %s", got, w)
	}
}
