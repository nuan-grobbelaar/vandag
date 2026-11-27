// Generates rrule_expected_test.go: expected values for domain/rrule.go, produced
// by the web app's own libraries (rrule, date-fns-tz) and by pb_hooks/recurrence.pb.js.
// MUST be run with TZ=UTC (date-fns-tz's offsets near a DST change depend on the host zone).
// Run from the repo root:  TZ=UTC node tui/internal/domain/testdata/gen_rrule.cjs > tui/internal/domain/rrule_expected_test.go
const fs = require('fs');
const path = require('path');
const root = path.resolve(__dirname, '../../../..');
const { RRule } = require(path.join(root, 'node_modules/rrule'));
const { fromZonedTime, getTimezoneOffset, formatInTimeZone } = require(path.join(root, 'node_modules/date-fns-tz'));

const WD = { MO: RRule.MO, TU: RRule.TU, WE: RRule.WE, TH: RRule.TH, FR: RRule.FR, SA: RRule.SA, SU: RRule.SU };
const FREQ = { DAILY: RRule.DAILY, WEEKLY: RRule.WEEKLY, MONTHLY: RRule.MONTHLY };
const AMS = 'Europe/Amsterdam';

// --- the NewTaskPage.tsx logic, verbatim -------------------------------
function web(c) {
  const { date, time = '', tz, freq, interval = 1, byday = [] } = c;
  const hasTime = date && time;
  const due = fromZonedTime(`${date}T${hasTime ? time : '00:00'}`, tz);
  const [y, m, d] = date.split('-').map(Number);
  const [hh, mm] = (time || '00:00').split(':').map(Number);
  const floating = new Date(Date.UTC(y, m - 1, d, hh, mm));
  let rule = `FREQ=${freq}`;
  if (interval > 1) rule += `;INTERVAL=${interval}`;
  if (freq === 'WEEKLY' && byday.length > 0) rule += `;BYDAY=${byday.join(',')}`;
  if (freq === 'MONTHLY') rule += `;BYMONTHDAY=${floating.getUTCDate()}`;
  rule += `;TZOFFSET=${Math.round(getTimezoneOffset(tz, due) / 60000)}`;
  const preview = (n) => {
    const r = new RRule({
      freq: FREQ[freq], interval,
      byweekday: freq === 'WEEKLY' ? byday.map((c) => WD[c]) : undefined,
      bymonthday: freq === 'MONTHLY' ? floating.getUTCDate() : undefined,
      dtstart: floating,
    });
    return r.all((_, i) => i < n).map((x) => x.toISOString().slice(0, 16) + 'Z');
  };
  return { due: due.toISOString(), floating, rule, preview };
}

// --- the hook's own arithmetic, taken out of the file -------------------
const hookSrc = fs.readFileSync(path.join(root, 'pb_hooks/recurrence.pb.js'), 'utf8');
const start = hookSrc.indexOf('const WEEKDAY_CODES');
const end = hookSrc.indexOf('function nextAssigneeFor');
const hook = new Function(hookSrc.slice(start, end) + '\nreturn { parseRRule, computeNextDueMs };')();
function hookNext(rrule, dueISO) {
  const { freq, interval, byday, bymonthday, tzOffsetMin } = hook.parseRRule(rrule);
  const off = tzOffsetMin * 60000;
  const cur = new Date(dueISO).getTime();
  const next = hook.computeNextDueMs(cur + off, freq, interval, byday, bymonthday) - off;
  return new Date(next).toISOString().slice(0, 16) + 'Z';
}
// the successive occurrences the hook creates as each one is completed
function hookChain(rrule, dueISO, n) {
  const out = [];
  let cur = dueISO;
  for (let i = 0; i < n; i++) { cur = hookNext(rrule, cur); out.push(cur); }
  return out;
}

const q = (s) => JSON.stringify(s);
const list = (a) => '[]string{' + a.map(q).join(', ') + '}';

const buildCases = [
  { name: 'daily all-day', tz: AMS, date: '2026-11-29', freq: 'DAILY' },
  { name: 'daily every 3 with time', tz: AMS, date: '2026-11-29', time: '08:30', freq: 'DAILY', interval: 3 },
  { name: 'weekly no weekday', tz: AMS, date: '2026-11-29', time: '20:00', freq: 'WEEKLY' },
  { name: 'weekly sunday', tz: AMS, date: '2026-11-29', time: '20:00', freq: 'WEEKLY', byday: ['SU'] },
  { name: 'weekly toggle order kept', tz: AMS, date: '2026-11-25', freq: 'WEEKLY', byday: ['SA', 'MO', 'WE'] },
  { name: 'weekly every 2 mo th', tz: AMS, date: '2026-11-26', time: '07:15', freq: 'WEEKLY', interval: 2, byday: ['MO', 'TH'] },
  { name: 'weekly all seven days', tz: AMS, date: '2026-11-25', freq: 'WEEKLY', byday: ['MO', 'TU', 'WE', 'TH', 'FR', 'SA', 'SU'] },
  { name: 'monthly on the 31st', tz: AMS, date: '2026-01-31', freq: 'MONTHLY' },
  { name: 'monthly every 2 on the 15th with time', tz: AMS, date: '2026-03-15', time: '09:00', freq: 'MONTHLY', interval: 2 },
  { name: 'monthly on the 1st summer', tz: AMS, date: '2026-07-01', time: '12:00', freq: 'MONTHLY' },
  { name: 'weekly 09:00 on the spring-forward day', tz: AMS, date: '2026-03-29', time: '09:00', freq: 'WEEKLY', byday: ['SU'] },
  { name: 'daily midnight on the spring-forward day', tz: AMS, date: '2026-03-29', freq: 'DAILY' },
  // Left out on purpose: 03:00 on 2026-03-29 is the instant 01:00Z. date-fns-tz's
  // getTimezoneOffset reads an instant's fields as a wall clock, so for the hour
  // after a change it answers with the OLD offset (60 here, real is 120), and the
  // answer depends on the browser's own zone. TestBuildRRuleTransitionHour pins the
  // correct offset instead.
  { name: 'weekly 02:30 in the spring-forward gap', tz: AMS, date: '2026-03-29', time: '02:30', freq: 'WEEKLY' },
  { name: 'weekly 01:59 just before the gap', tz: AMS, date: '2026-03-29', time: '01:59', freq: 'WEEKLY' },
  { name: 'weekly 09:00 on the fall-back day', tz: AMS, date: '2026-10-25', time: '09:00', freq: 'WEEKLY', byday: ['SU'] },
  { name: 'daily midnight on the fall-back day', tz: AMS, date: '2026-10-25', freq: 'DAILY' },
  // Also left out: 'weekly 03:00 after the fall-back' (02:00Z) depends on the host zone the same way
  // (TZOFFSET 120 under TZ=America/Los_Angeles). TestBuildRRuleTransitionHour pins it.
  { name: 'weekly 09:00 the Saturday before spring forward', tz: AMS, date: '2026-03-28', time: '09:00', freq: 'WEEKLY', byday: ['SA'] },
  { name: 'new york weekly', tz: 'America/New_York', date: '2026-11-25', time: '18:00', freq: 'WEEKLY', byday: ['WE'] },
  { name: 'kolkata daily', tz: 'Asia/Kolkata', date: '2026-11-25', time: '06:45', freq: 'DAILY' },
  { name: 'utc monthly', tz: 'UTC', date: '2026-02-28', freq: 'MONTHLY' },
  { name: 'auckland daily all-day', tz: 'Pacific/Auckland', date: '2026-12-25', freq: 'DAILY' },
];

console.log('// Code generated by testdata/gen_rrule.cjs from the web app\'s rrule + date-fns-tz and');
console.log('// pb_hooks/recurrence.pb.js. DO NOT EDIT; regenerate with the command in that file.');
console.log('package domain\n');

console.log('type builtCase struct {');
console.log('\tname, tz, date, clock string');
console.log('\tfreq                  string');
console.log('\tinterval              int');
console.log('\tbyday                 []string');
console.log('\twantRule, wantDue     string');
console.log('}\n');
console.log('var builtCases = []builtCase{');
for (const c of buildCases) {
  const w = web(c);
  console.log(`\t{${q(c.name)}, ${q(c.tz)}, ${q(c.date)}, ${q(c.time || '')}, ${q(c.freq)}, ${c.interval || 1}, ${c.byday ? list(c.byday) : 'nil'}, ${q(w.rule)}, ${q(w.due)}},`);
}
console.log('}\n');

// occurrences: the web's preview (rrule npm), 6 of them
const occCases = [
  { name: 'daily', date: '2026-11-29', time: '20:00', freq: 'DAILY' },
  { name: 'daily every 3', date: '2026-12-30', time: '08:30', freq: 'DAILY', interval: 3 },
  { name: 'weekly no weekday', date: '2026-11-29', time: '20:00', freq: 'WEEKLY' },
  { name: 'weekly sunday', date: '2026-11-29', time: '20:00', freq: 'WEEKLY', byday: ['SU'] },
  { name: 'weekly start day is not a chosen day', date: '2026-11-25', freq: 'WEEKLY', byday: ['SA', 'MO'] },
  { name: 'weekly every 2, mo th, from a wednesday', date: '2026-11-25', freq: 'WEEKLY', interval: 2, byday: ['MO', 'TH'] },
  { name: 'weekly every 2, su mo, from a sunday', date: '2026-11-29', freq: 'WEEKLY', interval: 2, byday: ['SU', 'MO'] },
  { name: 'weekly every 60, mo, from a wednesday', date: '2026-11-25', time: '20:00', freq: 'WEEKLY', interval: 60, byday: ['MO'] },
  { name: 'weekly every 3 no weekday', date: '2026-11-29', freq: 'WEEKLY', interval: 3 },
  { name: 'weekdays across New Year', date: '2026-12-29', freq: 'WEEKLY', byday: ['MO', 'TU', 'WE', 'TH', 'FR'] },
  { name: 'monthly on the 31st skips short months', date: '2026-01-31', freq: 'MONTHLY' },
  { name: 'monthly on the 29th meets a leap year', date: '2027-01-29', freq: 'MONTHLY' },
  { name: 'monthly every 2 on the 15th', date: '2026-11-15', freq: 'MONTHLY', interval: 2 },
  { name: 'monthly every 5 on the 30th', date: '2026-10-30', freq: 'MONTHLY', interval: 5 },
  { name: 'weekly 09:00 across the DST change', date: '2026-03-22', time: '09:00', freq: 'WEEKLY', byday: ['SU'] },
  { name: 'weekly mo,we,fr from a friday', date: '2026-11-27', freq: 'WEEKLY', byday: ['FR', 'MO', 'WE'] },
];
console.log('type occCase struct {');
console.log('\tname, date, clock string');
console.log('\tfreq              string');
console.log('\tinterval          int');
console.log('\tbyday             []string');
console.log('\twant              []string // floating wall clock, as UTC, "2006-01-02T15:04Z"');
console.log('}\n');
console.log('var occCases = []occCase{');
for (const c of occCases) {
  const w = web({ tz: 'UTC', ...c });
  console.log(`\t{${q(c.name)}, ${q(c.date)}, ${q(c.time || '')}, ${q(c.freq)}, ${c.interval || 1}, ${c.byday ? list(c.byday) : 'nil'}, ${list(w.preview(6))}},`);
  // sanity: the formatted preview strings the web would show
}
console.log('}\n');

// the hook: successive due dates for a recurrence string (the real stored instants)
const hookCases = [
  { name: 'daily', rule: 'FREQ=DAILY;TZOFFSET=60', due: '2026-11-29T19:00:00.000Z' },
  { name: 'daily every 3', rule: 'FREQ=DAILY;INTERVAL=3;TZOFFSET=60', due: '2026-11-29T07:30:00.000Z' },
  { name: 'weekly no byday', rule: 'FREQ=WEEKLY;TZOFFSET=60', due: '2026-11-29T19:00:00.000Z' },
  { name: 'weekly every 2 no byday', rule: 'FREQ=WEEKLY;INTERVAL=2;TZOFFSET=60', due: '2026-11-29T19:00:00.000Z' },
  { name: 'weekly sunday', rule: 'FREQ=WEEKLY;BYDAY=SU;TZOFFSET=60', due: '2026-11-29T19:00:00.000Z' },
  { name: 'weekly sa,mo from a wednesday', rule: 'FREQ=WEEKLY;BYDAY=SA,MO;TZOFFSET=60', due: '2026-11-24T23:00:00.000Z' },
  { name: 'weekly every 2 su,mo from a sunday (hook differs from rrule)', rule: 'FREQ=WEEKLY;INTERVAL=2;BYDAY=SU,MO;TZOFFSET=60', due: '2026-11-28T23:00:00.000Z' },
  { name: 'weekly every 2 mo,th from a thursday', rule: 'FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,TH;TZOFFSET=60', due: '2026-11-26T06:15:00.000Z' },
  { name: 'monthly 31st', rule: 'FREQ=MONTHLY;BYMONTHDAY=31;TZOFFSET=60', due: '2026-01-30T23:00:00.000Z' },
  { name: 'monthly every 2 on the 15th', rule: 'FREQ=MONTHLY;INTERVAL=2;BYMONTHDAY=15;TZOFFSET=60', due: '2026-03-15T08:00:00.000Z' },
  { name: 'weekly 09:00 across spring forward: the fixed TZOFFSET makes it drift', rule: 'FREQ=WEEKLY;BYDAY=SU;TZOFFSET=60', due: '2026-03-22T08:00:00.000Z' },
  { name: 'daily across fall back: drifts the other way', rule: 'FREQ=DAILY;TZOFFSET=120', due: '2026-10-23T07:00:00.000Z' },
  { name: 'weekly in new york', rule: 'FREQ=WEEKLY;BYDAY=WE;TZOFFSET=-300', due: '2026-11-25T23:00:00.000Z' },
];
console.log('type hookCase struct {');
console.log('\tname, rule, due string');
console.log('\twant            []string // the next 5 due instants, "2006-01-02T15:04Z"');
console.log('}\n');
console.log('var hookCases = []hookCase{');
for (const c of hookCases) {
  console.log(`\t{${q(c.name)}, ${q(c.rule)}, ${q(c.due.slice(0, 16) + 'Z')}, ${list(hookChain(c.rule, c.due, 5))}},`);
}
console.log('}');
