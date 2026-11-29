package domain

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Recurrence (§5.7 repeating quick add): the RRULE string, the preview of
// the next dates, and the server hook's own arithmetic. Pure; the TS it is
// ported from is src/views/NewTaskPage.tsx (builder and preview) and
// pb_hooks/recurrence.pb.js (what actually happens when a task is done).
//
// "Floating" below is NewTaskPage's floatingDtstart: the household-local
// wall clock numbers carried in a UTC time, NOT converted through the
// household zone. RRule and the hook both do weekday and day-of-month maths
// with UTC getters, so a household ahead of UTC would otherwise see its
// local midnight land on the previous UTC day.

// Freq is a frequency the UI offers (the web's Day / Week / Month select).
type Freq string

const (
	FreqDaily   Freq = "DAILY"
	FreqWeekly  Freq = "WEEKLY"
	FreqMonthly Freq = "MONTHLY"
)

// Freqs is the web's option list, in its order.
var Freqs = []Freq{FreqDaily, FreqWeekly, FreqMonthly}

// WeekdayCodes is NewTaskPage's WEEKDAYS, Monday first.
var WeekdayCodes = []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}

// Repeat is what the repeat rows collect (NewTaskPage's freq, interval, byday).
type Repeat struct {
	Freq Freq
	// Interval is "every N"; below 1 means 1 (the web clamps with max(1, ...)).
	Interval int
	// ByDay is the picked weekday codes in the order they were toggled (the
	// web joins them in click order). Only WEEKLY uses it.
	ByDay []string
}

func (r Repeat) interval() int { return max(r.Interval, 1) }

// FloatingDtstart is NewTaskPage's floatingDtstart for a yyyy-MM-dd date and
// an optional clock ("" = 00:00): that wall clock as a UTC time.
func FloatingDtstart(date, clock string) (time.Time, error) {
	d, err := time.Parse(dayKeyLayout, date)
	if err != nil {
		return time.Time{}, errors.New("invalid date " + date)
	}
	hh, mm := 0, 0
	if c := strings.TrimSpace(clock); c != "" {
		n, ok := ParseClock(c)
		if !ok {
			return time.Time{}, errors.New("invalid time " + clock)
		}
		hh, _ = atoiDigits(n[:2])
		mm, _ = atoiDigits(n[3:])
	}
	return time.Date(d.Year(), d.Month(), d.Day(), hh, mm, 0, 0, time.UTC), nil
}

// BuildRRule is NewTaskPage's recurrenceString:
//
//	FREQ=x[;INTERVAL=n (n>1)][;BYDAY=a,b (weekly, any picked)][;BYMONTHDAY=d (monthly)];TZOFFSET=m
//
// TZOFFSET is the household's UTC offset in minutes at the due instant
// (Math.round(getTimezoneOffset(tz, due) / 60000)), fixed at creation: the
// hook has no Intl and so cannot follow DST afterwards.
func BuildRRule(r Repeat, date, clock string, loc *time.Location) (string, error) {
	due, err := ZonedInstant(date, strings.TrimSpace(clock), loc)
	if err != nil {
		return "", err
	}
	fl, err := FloatingDtstart(date, clock)
	if err != nil {
		return "", err
	}
	if !validFreq(r.Freq) {
		return "", errors.New("unsupported FREQ: " + string(r.Freq))
	}
	rule := "FREQ=" + string(r.Freq)
	if n := r.interval(); n > 1 {
		rule += ";INTERVAL=" + strconv.Itoa(n)
	}
	if r.Freq == FreqWeekly && len(r.ByDay) > 0 {
		rule += ";BYDAY=" + strings.Join(r.ByDay, ",")
	}
	if r.Freq == FreqMonthly {
		rule += ";BYMONTHDAY=" + strconv.Itoa(fl.Day())
	}
	_, off := due.In(loc).Zone()
	rule += ";TZOFFSET=" + strconv.Itoa(roundDiv(off, 60))
	return rule, nil
}

func validFreq(f Freq) bool { return f == FreqDaily || f == FreqWeekly || f == FreqMonthly }

// roundDiv is Math.round(a / b) for the whole-minute offsets seen here.
func roundDiv(a, b int) int {
	if a >= 0 {
		return (a + b/2) / b
	}
	return -((-a + b/2) / b)
}

func daysIn(y int, m time.Month) int { return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day() }

func mondayIdx(d time.Weekday) int { return (int(d) + 6) % 7 }

func codeIndex(code string) int {
	for i, c := range WeekdayCodes {
		if c == code {
			return i
		}
	}
	return -1
}

// RRuleOccurrences is the web's own preview: the first n occurrences that
// `new RRule({freq, interval, byweekday, bymonthday, dtstart}).all()` gives
// for a floating dtstart (rrule 2.8: week starts Monday; the time of day is
// dtstart's). Only what the UI can produce is implemented.
//
// Faithful quirks, kept on purpose:
//   - WEEKLY with no weekday picked passes `byweekday: []` in the web, which
//     rrule reads as "every weekday of the week", so the preview lists every
//     day. The stored rule (no BYDAY) and the hook step weekly. See
//     TestRRuleOccurrences ("weekly no weekday").
//   - dtstart itself is only an occurrence if it matches (a BYDAY that does
//     not include dtstart's weekday starts later).
//   - INTERVAL > 1 with BYDAY counts weeks from the Monday-based week of
//     dtstart; the hook counts from the Sunday-based week of the completed
//     task, so the two can disagree (see HookSequence).
func RRuleOccurrences(r Repeat, dtstart time.Time, n int) []time.Time {
	var out []time.Time
	if n <= 0 || !validFreq(r.Freq) {
		return out
	}
	iv := r.interval()
	switch r.Freq {
	case FreqDaily:
		for k := 0; k < n; k++ {
			out = append(out, dtstart.AddDate(0, 0, k*iv))
		}
	case FreqWeekly:
		set := make([]bool, 7)
		any := false
		for _, c := range r.ByDay {
			if i := codeIndex(c); i >= 0 {
				set[i], any = true, true
			}
		}
		if !any { // byweekday: [] means every day (see above)
			for i := range set {
				set[i] = true
			}
		}
		weekStart := dtstart.AddDate(0, 0, -mondayIdx(dtstart.Weekday()))
		for k := 0; len(out) < n && k < 5000; k++ {
			ws := weekStart.AddDate(0, 0, 7*iv*k)
			for i := 0; i < 7 && len(out) < n; i++ {
				if c := ws.AddDate(0, 0, i); set[i] && !c.Before(dtstart) {
					out = append(out, c)
				}
			}
		}
	case FreqMonthly:
		day := dtstart.Day() // BYMONTHDAY, always the start day
		base := dtstart.Year()*12 + int(dtstart.Month()) - 1
		for k := 0; len(out) < n && k < 5000; k++ {
			total := base + k*iv
			y, m := total/12, time.Month(total%12+1)
			if day <= daysIn(y, m) {
				out = append(out, time.Date(y, m, day, dtstart.Hour(), dtstart.Minute(), 0, 0, time.UTC))
			}
		}
	}
	return out
}

// ---- the hook ---------------------------------------------------------------

const dayMs = int64(24 * 60 * 60 * 1000)

type hookRule struct {
	freq       string
	interval   int
	byday      []string
	bymonthday int // 0 = none
	tzOffset   int // minutes
}

// jsParseInt is parseInt(s, 10): optional sign, leading digits, rest ignored;
// ok is false for NaN.
func jsParseInt(s string) (int, bool) {
	s = strings.TrimSpace(s)
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	j := i
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	if j == i {
		return 0, false
	}
	n, err := strconv.Atoi(s[:j])
	return n, err == nil
}

// hookParts splits a rule into its upper-cased KEY=value pairs, as the hook does.
func hookParts(rrule string) map[string]string {
	parts := map[string]string{}
	for _, pair := range strings.Split(rrule, ";") {
		eq := strings.Index(pair, "=")
		if eq == -1 {
			continue
		}
		parts[strings.ToUpper(strings.TrimSpace(pair[:eq]))] = strings.TrimSpace(pair[eq+1:])
	}
	return parts
}

// parseHookRule is recurrence.pb.js's parseRRule.
func parseHookRule(rrule string) hookRule {
	parts := hookParts(rrule)
	h := hookRule{freq: parts["FREQ"], interval: 1}
	if v, ok := parts["INTERVAL"]; ok {
		if n, ok := jsParseInt(v); ok && n != 0 {
			h.interval = n
		}
	}
	if v, ok := parts["BYDAY"]; ok && v != "" {
		for _, s := range strings.Split(v, ",") {
			h.byday = append(h.byday, strings.ToUpper(strings.TrimSpace(s)))
		}
	}
	if v, ok := parts["BYMONTHDAY"]; ok && v != "" {
		if n, ok := jsParseInt(v); ok {
			h.bymonthday = n
		}
	}
	if v, ok := parts["TZOFFSET"]; ok {
		if n, ok := jsParseInt(v); ok {
			h.tzOffset = n
		}
	}
	return h
}

// Limits of a rule the local port will advance. The app itself writes
// INTERVAL 1..366 (the MCP server caps it there) and BYMONTHDAY 1..31; a
// hand-edited rule outside them would make the hook's BYDAY scan loop for
// ~7*interval iterations, or overflow the date arithmetic.
const (
	maxHookInterval   = 366
	maxHookMonthDay   = 31
	maxIntervalDigits = 9
)

// HookRuleUsable says whether the local port may advance rrule: its INTERVAL
// (as the hook reads it: absent, 0 or not a number means 1) is within
// 1..366, and for a MONTHLY rule its BYMONTHDAY (0 or absent means "the due's
// own day") is within 1..31. A rule that is not usable spawns nothing.
func HookRuleUsable(rrule string) bool {
	parts := hookParts(rrule)
	if v, ok := parts["INTERVAL"]; ok && !intervalUsable(v) {
		return false
	}
	h := parseHookRule(rrule)
	if h.freq == "MONTHLY" && (h.bymonthday < 0 || h.bymonthday > maxHookMonthDay) {
		return false
	}
	return true
}

func intervalUsable(v string) bool {
	digits := strings.TrimLeft(strings.TrimSpace(v), "+-")
	end := 0
	for end < len(digits) && digits[end] >= '0' && digits[end] <= '9' {
		end++
	}
	if end == 0 {
		return true // NaN: the hook takes 1
	}
	if end > maxIntervalDigits {
		return false // too big for any int, never mind 366
	}
	n, ok := jsParseInt(v)
	return !ok || n == 0 || (n >= 1 && n <= maxHookInterval)
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

// hookNextMs is computeNextDueMs, in milliseconds on the floating axis.
func hookNextMs(cur int64, freq string, interval int, byday []string, bymonthday int) int64 {
	switch freq {
	case "DAILY":
		return cur + int64(interval)*dayMs
	case "MONTHLY":
		c := time.UnixMilli(cur).UTC()
		target := bymonthday
		if target == 0 {
			target = c.Day()
		}
		total := c.Year()*12 + int(c.Month()) - 1 + interval
		for guard := 0; guard < 60; guard++ {
			y, m := total/12, total%12 // JS floor / %: same for positive totals
			if target <= daysIn(y, time.Month(m+1)) {
				return time.Date(y, time.Month(m+1), target, c.Hour(), c.Minute(), c.Second(), c.Nanosecond(), time.UTC).UnixMilli()
			}
			total += interval
		}
		return cur
	}
	// WEEKLY. Codes are Sunday-based here (SU: 0).
	jsDay := map[string]int{"SU": 0, "MO": 1, "TU": 2, "WE": 3, "TH": 4, "FR": 5, "SA": 6}
	var target []int
	for _, c := range byday {
		if d, ok := jsDay[c]; ok {
			target = append(target, d)
		}
	}
	if len(target) == 0 {
		return cur + int64(interval)*7*dayMs
	}
	anchor := cur - int64(time.UnixMilli(cur).UTC().Weekday())*dayMs
	scanDays := 7*int64(max(interval, -interval)) + 7
	for i := int64(1); i <= scanDays; i++ {
		cand := cur + i*dayMs
		weeks := floorDiv(cand-anchor, 7*dayMs)
		if weeks%int64(interval) == 0 {
			wd := int(time.UnixMilli(cand).UTC().Weekday())
			for _, t := range target {
				if t == wd {
					return cand
				}
			}
		}
	}
	return cur + int64(interval)*7*dayMs
}

// HookNextDue is what recurrence.pb.js does to a completed task's due
// instant: shift by the rule's fixed TZOFFSET into floating space, advance,
// shift back. It errors for a FREQ the hook rejects.
//
// Note the fixed offset: a due created in winter (TZOFFSET=60) lands one
// local hour later after the spring change. HookNextDue reproduces that
// (the web has the same limitation, "doesn't track DST changes after the
// fact").
func HookNextDue(rrule string, due time.Time) (time.Time, error) {
	h := parseHookRule(rrule)
	if h.freq != "DAILY" && h.freq != "WEEKLY" && h.freq != "MONTHLY" {
		return time.Time{}, errors.New("unsupported FREQ: " + h.freq)
	}
	off := int64(h.tzOffset) * 60 * 1000
	next := hookNextMs(due.UnixMilli()+off, h.freq, h.interval, h.byday, h.bymonthday) - off
	return time.UnixMilli(next).UTC(), nil
}

// HookSequence is the n dates a repeating task will really have, as the
// household wall clock (floating): the task itself on dtstart, then what the
// hook generates each time the previous one is completed. It is what the
// `next` row shows, since that is what will happen.
//
// It equals RRuleOccurrences (the web's preview) except where the web's
// preview is wrong for what the server does: a BYDAY that does not include
// the start day (the task itself is due on dtstart; rrule skips it), WEEKLY
// without a weekday (see RRuleOccurrences), and INTERVAL > 1 with BYDAY (the
// hook's week arithmetic differs from rrule's).
func HookSequence(r Repeat, dtstart time.Time, n int) []time.Time {
	var out []time.Time
	if n <= 0 || !validFreq(r.Freq) {
		return out
	}
	byday := []string(nil)
	if r.Freq == FreqWeekly {
		byday = r.ByDay
	}
	bymd := 0
	if r.Freq == FreqMonthly {
		bymd = dtstart.Day()
	}
	cur := dtstart.UnixMilli()
	out = append(out, dtstart)
	for len(out) < n {
		cur = hookNextMs(cur, string(r.Freq), r.interval(), byday, bymd)
		out = append(out, time.UnixMilli(cur).UTC())
	}
	return out
}

// NextAssignee is nextAssigneeFor from the hook: who gets the next
// occurrence. With no rotation the assignee stays; someone not in the
// rotation (or nobody) starts it at the first member.
func NextAssignee(rotation []MemberID, current MemberID) MemberID {
	if len(rotation) == 0 {
		return current
	}
	for i, id := range rotation {
		if id == current {
			return rotation[(i+1)%len(rotation)]
		}
	}
	return rotation[0]
}

// SeriesAssignee is the assignee a new recurring task is created with
// (NewTaskPage: `[rotation[0] ?? assignee[0]]`): the first rotation member,
// else the first plain assignee, else nobody ("").
func SeriesAssignee(rotation, assignee []MemberID) MemberID {
	if len(rotation) > 0 {
		return rotation[0]
	}
	if len(assignee) > 0 {
		return assignee[0]
	}
	return ""
}

// TurnsFor lists who holds each of n occurrences: first for the task itself,
// then the hook's rotation. A "" entry means unassigned.
func TurnsFor(rotation []MemberID, first MemberID, n int) []MemberID {
	out := make([]MemberID, 0, max(n, 0))
	cur := first
	for i := 0; i < n; i++ {
		out = append(out, cur)
		cur = NextAssignee(rotation, cur)
	}
	return out
}

// NewSeriesID is crypto.randomUUID(): a random (version 4) UUID.
func NewSeriesID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
