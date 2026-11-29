import { useMemo, useRef, useState, type FormEvent } from 'react';
import { useNavigate } from 'react-router-dom';
import { ClientResponseError } from 'pocketbase';
import { fromZonedTime, formatInTimeZone, getTimezoneOffset } from 'date-fns-tz';
import { RRule, type Frequency } from 'rrule';
import Markdown from 'markdown-to-jsx';
import { useAuth } from '../auth/AuthContext';
import { useMembers } from '../data/useMembers';
import { createTask } from '../data/mutations';
import { newTaskId } from '../data/taskId';
import { useToast } from '../data/ToastContext';
import { NoHouseholdError } from '../data/queueScope';
import { MARKDOWN_OPTIONS } from './markdownOptions';

function describeError(err: ClientResponseError): string {
  const fieldErrors = Object.entries(err.response?.data ?? {}) as [string, { message?: string }][];
  if (fieldErrors.length > 0) {
    return fieldErrors.map(([field, e]) => `${field}: ${e.message ?? 'invalid'}`).join(', ');
  }
  return err.message || 'Could not add the task.';
}

const WEEKDAYS = [
  { code: 'MO', label: 'Mo', rrule: RRule.MO },
  { code: 'TU', label: 'Tu', rrule: RRule.TU },
  { code: 'WE', label: 'We', rrule: RRule.WE },
  { code: 'TH', label: 'Th', rrule: RRule.TH },
  { code: 'FR', label: 'Fr', rrule: RRule.FR },
  { code: 'SA', label: 'Sa', rrule: RRule.SA },
  { code: 'SU', label: 'Su', rrule: RRule.SU },
] as const;

type FreqOption = 'DAILY' | 'WEEKLY' | 'MONTHLY';
const RRULE_FREQ: Record<FreqOption, Frequency> = {
  DAILY: RRule.DAILY,
  WEEKLY: RRule.WEEKLY,
  MONTHLY: RRule.MONTHLY,
};

// Full-page add form (reached via the footer's "+ Quick add" link) — title,
// optional due/time, optional assignee, notes, optional recurrence +
// rotation (§2.2, §2.7). recurrence.pb.js generates occurrences
// server-side; `rrule` here is display-only preview (§4.3). Styled to match
// TaskPage's edit mode rather than as a popup/modal.
export function NewTaskPage() {
  const navigate = useNavigate();
  const { householdTimezone } = useAuth();
  const { members } = useMembers();
  const { notify } = useToast();
  const [title, setTitle] = useState('');
  const [notes, setNotes] = useState('');
  const [assignee, setAssignee] = useState<string[]>([]);
  const [date, setDate] = useState('');
  const [time, setTime] = useState('');

  const [recurring, setRecurring] = useState(false);
  const [freq, setFreq] = useState<FreqOption>('DAILY');
  const [interval, setInterval] = useState(1);
  const [byday, setByday] = useState<string[]>([]);
  const [rotation, setRotation] = useState<string[]>([]);

  const [notesPreview, setNotesPreview] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // The record id for this form's create. Kept for the life of the form and
  // across retries: if an attempt failed with a 5xx that actually committed,
  // the retry gets "id not unique" and adopts the saved record instead of
  // making a duplicate. Dropped (a fresh one next time) only after a create
  // succeeded or was queued.
  const taskIdRef = useRef<string | null>(null);

  const tz = householdTimezone ?? 'UTC';

  const due = useMemo(() => {
    if (!date) return null;
    const hasTime = date && time;
    return fromZonedTime(`${date}T${hasTime ? time : '00:00'}`, tz);
  }, [date, time, tz]);

  // A "floating" version of the picked date/time — the household-local wall
  // clock numbers encoded via UTC methods, NOT converted through `tz`. RRule
  // (and recurrence.pb.js, which has no Intl/timezone support at all — goja
  // doesn't implement Intl) do weekday/day-of-month math on whatever Date
  // they're given using UTC getters. If we fed them the real `due` instant,
  // a household ahead of UTC would see its local-midnight due date land on
  // the PREVIOUS UTC calendar day, silently shifting which weekday BYDAY
  // matches against — reproduced this exactly: TH selected + UTC+2 household
  // produced Friday occurrences, not Thursday. Computing on the floating
  // date keeps weekday/day-of-month checks aligned with what the user
  // actually clicked, regardless of household tz.
  const floatingDtstart = useMemo(() => {
    if (!date) return null;
    const [y, m, d] = date.split('-').map(Number);
    const [hh, mm] = (time || '00:00').split(':').map(Number);
    return new Date(Date.UTC(y, m - 1, d, hh, mm));
  }, [date, time]);

  const recurrenceString = useMemo(() => {
    if (!recurring || !due || !floatingDtstart) return null;
    let rule = `FREQ=${freq}`;
    if (interval > 1) rule += `;INTERVAL=${interval}`;
    if (freq === 'WEEKLY' && byday.length > 0) rule += `;BYDAY=${byday.join(',')}`;
    // Anchor the day-of-month (in household-local terms, via the floating
    // date) once at creation so recurrence.pb.js can bounce back to it in
    // longer months instead of permanently drifting after a short month
    // (e.g. 31st -> Feb 28th -> stuck on the 28th forever).
    if (freq === 'MONTHLY') rule += `;BYMONTHDAY=${floatingDtstart.getUTCDate()}`;
    // recurrence.pb.js can't resolve `tz` itself (no Intl in goja) — hand it
    // the household's UTC offset in minutes so it can do the same floating-
    // date trick server-side. Fixed at creation; doesn't track DST changes
    // after the fact, which matches this hook's stated "pragmatic subset"
    // scope (§4.3) rather than a full RFC 5545 engine.
    rule += `;TZOFFSET=${Math.round(getTimezoneOffset(tz, due) / 60000)}`;
    return rule;
  }, [recurring, due, floatingDtstart, freq, interval, byday, tz]);

  const preview = useMemo(() => {
    if (!recurring || !floatingDtstart) return [];
    try {
      const rule = new RRule({
        freq: RRULE_FREQ[freq],
        interval,
        byweekday: freq === 'WEEKLY' ? byday.map((c) => WEEKDAYS.find((w) => w.code === c)!.rrule) : undefined,
        bymonthday: freq === 'MONTHLY' ? floatingDtstart.getUTCDate() : undefined,
        dtstart: floatingDtstart,
      });
      // Format in "UTC" — the dates are already floating household-local
      // values, so no further tz conversion should be applied.
      return rule.all((_, i) => i < 4).map((d) => formatInTimeZone(d, 'UTC', 'EEE d MMM, HH:mm'));
    } catch {
      return [];
    }
  }, [recurring, floatingDtstart, freq, interval, byday]);

  function toggleByday(code: string) {
    setByday((prev) => (prev.includes(code) ? prev.filter((c) => c !== code) : [...prev, code]));
  }

  function toggleRotation(memberId: string) {
    setRotation((prev) => (prev.includes(memberId) ? prev.filter((id) => id !== memberId) : [...prev, memberId]));
  }

  function toggleAssignee(memberId: string) {
    setAssignee((prev) => (prev.includes(memberId) ? prev.filter((id) => id !== memberId) : [...prev, memberId]));
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (!title.trim()) return;

    setSubmitting(true);
    setError(null);
    try {
      taskIdRef.current ??= newTaskId();
      const result = await createTask(
        {
          title: title.trim(),
          notes: notes.trim() || undefined,
          // Recurring tasks stay single-assignee — rotation.pb.js advances
          // one person at a time, so multi-assign and recurrence never
          // combine (the "Repeats" toggle and the assignee tags already
          // disable each other above). Falls back to whatever single
          // assignee was picked before "Repeats" got turned on, same as
          // rotation[0] falling back to the plain assignee pick before.
          assignee: recurring ? [rotation[0] ?? assignee[0]].filter((id): id is string => !!id) : assignee,
          due: due ? due.toISOString() : null,
          all_day: date ? !time : undefined,
          type: recurring ? 'chore' : 'task',
          recurrence: recurrenceString,
          series_id: recurring ? crypto.randomUUID() : null,
          rotation: recurring && rotation.length > 0 ? rotation : null,
          source: 'manual',
        },
        taskIdRef.current,
      );
      taskIdRef.current = null; // saved or queued: the next create is a new task
      // M5: null means createTask queued it instead of throwing (offline).
      // The task shows up straight away (useTasks lays queued creates over
      // the list, with the SYNC badge); this confirms it will be added.
      if (result === null) notify('Will add once back online');
      navigate(-1);
    } catch (err) {
      setError(err instanceof ClientResponseError ? describeError(err) : err instanceof NoHouseholdError ? `${err.message}.` : 'Could not add the task.');
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <form onSubmit={handleSubmit} className="flex flex-col gap-4 p-[18px]">
      <label className="flex flex-col gap-1">
        <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Title</span>
        <input
          autoFocus
          required
          value={title}
          onChange={(e) => setTitle(e.target.value)}
          className="border-2 border-ink bg-paper px-3 py-2 text-[15px] font-bold text-ink outline-none"
        />
      </label>

      <div className="flex gap-3">
        <label className="flex flex-1 flex-col gap-1">
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Date</span>
          <input
            type="date"
            value={date}
            onChange={(e) => setDate(e.target.value)}
            className="border-2 border-ink bg-paper px-3 py-2 font-mono text-base text-ink outline-none"
          />
        </label>
        <label className="flex flex-1 flex-col gap-1">
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            Time (optional)
          </span>
          <input
            type="time"
            value={time}
            disabled={!date}
            onChange={(e) => setTime(e.target.value)}
            className="border-2 border-ink bg-paper px-3 py-2 font-mono text-base text-ink outline-none disabled:opacity-40"
          />
        </label>
      </div>

      {!recurring && (
        <div className="flex flex-col gap-1">
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            Assign to (tap to toggle, none = inbox)
          </span>
          <div className="flex flex-wrap gap-1">
            {members.map((m) => {
              const selected = assignee.includes(m.id);
              return (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => toggleAssignee(m.id)}
                  className={`border-2 border-ink px-2 py-1 text-[11px] font-extrabold uppercase ${
                    selected ? 'bg-ink text-white' : 'bg-paper text-ink'
                  }`}
                >
                  {m.name}
                </button>
              );
            })}
          </div>
        </div>
      )}

      <button
        type="button"
        disabled={!date || assignee.length > 1}
        onClick={() => setRecurring((prev) => !prev)}
        className="flex items-center gap-2 disabled:opacity-40"
      >
        {recurring ? (
          <span className="flex h-5 w-5 shrink-0 items-center justify-center bg-ink text-xs font-bold text-white">
            X
          </span>
        ) : (
          <span className="h-5 w-5 shrink-0 border-2 border-ink" />
        )}
        <span className="text-[13px] font-extrabold uppercase tracking-wide text-ink">
          Repeats{' '}
          {!date && <span className="normal-case text-ink/40">(pick a date first)</span>}
          {date && assignee.length > 1 && (
            <span className="normal-case text-ink/40">(single assignee only)</span>
          )}
        </span>
      </button>

      {recurring && (
        <div className="flex flex-col gap-3 border-2 border-ink p-3">
          <div className="flex gap-3">
            <label className="flex flex-1 flex-col gap-1">
              <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Every</span>
              <select
                value={freq}
                onChange={(e) => setFreq(e.target.value as FreqOption)}
                className="h-11 border-2 border-ink bg-paper px-3 text-[15px] font-bold text-ink outline-none"
              >
                <option value="DAILY">Day</option>
                <option value="WEEKLY">Week</option>
                <option value="MONTHLY">Month</option>
              </select>
            </label>
            <label className="flex w-20 flex-col gap-1">
              <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Interval</span>
              <input
                type="number"
                min={1}
                value={interval}
                onChange={(e) => setInterval(Math.max(1, parseInt(e.target.value, 10) || 1))}
                className="h-11 border-2 border-ink bg-paper px-3 font-mono text-base text-ink outline-none"
              />
            </label>
          </div>

          {freq === 'WEEKLY' && (
            <div className="flex flex-col gap-1">
              <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">On</span>
              <div className="flex gap-1">
                {WEEKDAYS.map((w) => (
                  <button
                    key={w.code}
                    type="button"
                    onClick={() => toggleByday(w.code)}
                    className={`flex-1 border-2 border-ink py-1 text-[11px] font-extrabold uppercase ${
                      byday.includes(w.code) ? 'bg-ink text-white' : 'bg-paper text-ink'
                    }`}
                  >
                    {w.label}
                  </button>
                ))}
              </div>
            </div>
          )}

          <div className="flex flex-col gap-1">
            <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
              Rotate between (tap in order)
            </span>
            <div className="flex flex-wrap gap-1">
              {members.map((m) => {
                const pos = rotation.indexOf(m.id);
                return (
                  <button
                    key={m.id}
                    type="button"
                    onClick={() => toggleRotation(m.id)}
                    className={`border-2 border-ink px-2 py-1 text-[11px] font-extrabold uppercase ${
                      pos !== -1 ? 'bg-ink text-white' : 'bg-paper text-ink'
                    }`}
                  >
                    {pos !== -1 ? `${pos + 1}. ` : ''}
                    {m.name}
                  </button>
                );
              })}
            </div>
          </div>

          {preview.length > 0 && (
            <div className="flex flex-col gap-0.5">
              <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Next up</span>
              <span className="font-mono text-xs text-ink/70">{preview.join(' · ')}</span>
            </div>
          )}
        </div>
      )}

      <div className="flex flex-col gap-1">
        <div className="flex items-center justify-between">
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            Notes (optional, markdown)
          </span>
          <div className="flex gap-1">
            <button
              type="button"
              onClick={() => setNotesPreview(false)}
              className={`border-2 border-ink px-2 py-0.5 text-[11px] font-extrabold uppercase ${
                notesPreview ? 'bg-paper text-ink' : 'bg-ink text-white'
              }`}
            >
              Write
            </button>
            <button
              type="button"
              onClick={() => setNotesPreview(true)}
              className={`border-2 border-ink px-2 py-0.5 text-[11px] font-extrabold uppercase ${
                notesPreview ? 'bg-ink text-white' : 'bg-paper text-ink'
              }`}
            >
              Preview
            </button>
          </div>
        </div>
        {notesPreview ? (
          <div className="min-h-[72px] border-2 border-ink bg-paper px-3 py-2 text-[15px] text-ink">
            {notes.trim() ? (
              <Markdown options={MARKDOWN_OPTIONS}>{notes}</Markdown>
            ) : (
              <span className="text-ink/40">Nothing here yet.</span>
            )}
          </div>
        ) : (
          <textarea
            value={notes}
            onChange={(e) => setNotes(e.target.value)}
            rows={2}
            className="border-2 border-ink bg-paper px-3 py-2 text-[15px] font-bold text-ink outline-none"
          />
        )}
      </div>

      {error && <p className="text-[13px] font-bold text-danger">{error}</p>}

      <div className="flex gap-3">
        <button
          type="submit"
          disabled={submitting || !title.trim()}
          className="flex-1 border-2 border-ink bg-ink py-3 text-[15px] font-extrabold uppercase tracking-wide text-accent disabled:opacity-50"
        >
          {submitting ? 'Adding…' : 'Add task'}
        </button>
        <button
          type="button"
          disabled={submitting}
          onClick={() => navigate(-1)}
          className="flex-1 border-2 border-ink bg-paper py-3 text-[15px] font-extrabold uppercase tracking-wide text-ink disabled:opacity-50"
        >
          Cancel
        </button>
      </div>
    </form>
  );
}
