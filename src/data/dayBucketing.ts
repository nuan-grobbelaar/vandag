import { formatInTimeZone } from 'date-fns-tz';
import type { Member, Task } from '../types';

export interface DayBuckets {
  /** due != null && all_day == false, sorted by due ascending (§4.2). */
  timed: Task[];
  /** due != null && all_day == true (§4.2). */
  anytime: Task[];
}

/**
 * The instant a task is "on", for display/grouping purposes — its `due`
 * normally, but a completed task uses `done_at` instead once it has one.
 * Without this, a task finished days after it was due would either vanish
 * from every day view once its due day passed (only open tasks roll
 * forward) or sit buried under a long-past date in the all-tasks list,
 * instead of showing up where it was actually checked off.
 */
export function effectiveDue(task: Task): string | null {
  if (task.status === 'done' && task.done_at) return task.done_at;
  return task.due ?? null;
}

const MS_PER_DAY = 24 * 60 * 60 * 1000;

/** Whether `iso` is exactly 00:00:00.000 UTC (false for an unparseable value). */
function isUtcMidnight(iso: string): boolean {
  const ms = new Date(iso).getTime();
  return Number.isFinite(ms) && ms % MS_PER_DAY === 0;
}

/**
 * The `yyyy-MM-dd` day an instant falls on for `task`. An all-day task has no
 * time of day, so its date is a floating calendar date. Current writers store
 * it at household-local midnight (the household-local date is then right), but
 * older data and other writers hold UTC midnight, which would read a day early
 * in zones behind UTC. So: an all-day task's `due` that is exactly
 * 00:00:00.000 UTC takes its date from the UTC date; everything else uses the
 * household-local date. Safe for zones ahead of UTC (local midnight there is
 * the previous day's 2x:00Z, never 00:00Z) and for UTC+0 (both agree).
 * Only `task.due` is treated this way — `done_at` etc. are real instants.
 */
export function taskDayKey(task: Pick<Task, 'due' | 'all_day'>, instant: string, householdTimezone: string): string {
  if (task.all_day && instant === task.due && isUtcMidnight(instant)) {
    return new Date(instant).toISOString().slice(0, 10);
  }
  return formatInTimeZone(new Date(instant), householdTimezone, 'yyyy-MM-dd');
}

/**
 * A task's due as an edit form's date/time inputs hold it: the household day
 * key (UTC-midnight rule for all-day tasks) and 'HH:mm' unless all-day.
 */
export function taskDateParts(task: Task, householdTimezone: string): { date: string; time: string } {
  if (!task.due) return { date: '', time: '' };
  return {
    date: taskDayKey(task, task.due, householdTimezone),
    time: task.all_day ? '' : formatInTimeZone(new Date(task.due), householdTimezone, 'HH:mm'),
  };
}

/**
 * `effectiveDue` from `memberId`'s own point of view. For a multi-assign
 * task where they've finished their part, that's their own `completed_by`
 * time — the task itself stays `open` until everyone's done, so plain
 * `effectiveDue` would still say `due`, and their done row would vanish
 * from every day view once the due day passed instead of sitting on the
 * day they actually checked it off.
 */
export function effectiveDueFor(task: Task, memberId: string): string | null {
  if (task.assignee.length > 1 && task.assignee.includes(memberId)) {
    const mine = (task.completed_by ?? []).find((c) => c.member === memberId);
    if (mine?.done_at) return mine.done_at;
  }
  return effectiveDue(task);
}

/**
 * Shift a `yyyy-MM-dd` household day key by whole calendar days. Done on
 * the date itself, never as `now ± 24h`: on a DST-change day (23h/25h) the
 * 24h shift lands on the wrong day near midnight.
 */
export function addDaysToKey(dayKey: string, days: number): string {
  const ms = Date.parse(`${dayKey}T12:00:00Z`) + days * 24 * 60 * 60 * 1000;
  return new Date(ms).toISOString().slice(0, 10);
}

/**
 * Whether `task` is done from `memberId`'s own point of view:
 * - Not multi-assign (`assignee.length <= 1`): the task's own `status` —
 *   unchanged for every pre-existing single-assignee task.
 * - Multi-assign, `memberId` is one of the assignees: their own entry in
 *   `completed_by`, independent of whether anyone else has finished theirs
 *   — this is what makes the task disappear from just their view once
 *   they've done their part, per-person, not for the whole household at
 *   once.
 * - Multi-assign, `memberId` is only the creator (not an assignee — see
 *   `isRelevantToMember`): done once EVERYONE has finished (`task.status`)
 *   — the creator has no personal part of their own to complete.
 */
export function isTaskDoneFor(task: Task, memberId: string): boolean {
  if (task.assignee.length <= 1) return task.status === 'done';
  if (task.assignee.includes(memberId)) {
    return (task.completed_by ?? []).some((c) => c.member === memberId);
  }
  return task.status === 'done';
}

/**
 * Whether `task` should appear at all on `memberId`'s day/all-tasks view —
 * either they're an assignee, or they created it (assigned to someone
 * else entirely, several people, or still unclaimed in the inbox) and get
 * to watch over it, even without doing any part of it themselves.
 */
export function isRelevantToMember(task: Task, memberId: string): boolean {
  return task.assignee.includes(memberId) || task.created_by === memberId;
}

/**
 * Whether the viewer has nothing personally toggleable on this row — they
 * created the task but aren't one of the assignees. Drives whether
 * `TaskRow`/`AnytimeRow`/`AllTasksView` show a real checkbox at all;
 * doesn't apply once the creator is also an assignee themselves — they get
 * their own normal checkbox then, same as any other assignee.
 */
export function isObserverRow(task: Task, memberId: string): boolean {
  return task.created_by === memberId && !task.assignee.includes(memberId);
}

/**
 * What to show in an observer row's checkbox slot instead: the single
 * assignee's name, or "Inbox" if it's still unclaimed. Multi-assign
 * returns `''` (no name — the "x/y" progress badge, `taskProgressFor`,
 * covers that case in the badge cluster instead, not here).
 */
export function observerLabelFor(task: Task, members: Member[]): string {
  if (task.assignee.length > 1) return '';
  return task.assignee.length === 1 ? (members.find((m) => m.id === task.assignee[0])?.name ?? '?') : 'Inbox';
}

/**
 * "x/y" completed count for a multi-assign task, shown to whoever created
 * it — independent of `isObserverRow`, so it's still visible on the
 * creator's own row even when they're also one of the assignees (with a
 * normal, working checkbox alongside it). An assignee who isn't the
 * creator never sees this, matching the same who's-done-who-isn't privacy
 * rule as `TaskPage`'s completion breakdown.
 */
export function taskProgressFor(task: Task, memberId: string): string | undefined {
  if (task.created_by !== memberId || task.assignee.length <= 1) return undefined;
  // Only members still assigned count: someone since removed from `assignee`
  // must not push the numerator past the denominator (3/2).
  const doneCount = new Set(
    (task.completed_by ?? []).map((c) => c.member).filter((m) => task.assignee.includes(m)),
  ).size;
  return `${doneCount}/${task.assignee.length}`;
}

/**
 * A task's "day" is decided by the household's IANA timezone, not the
 * device's — a phone abroad must still show the household's day correctly
 * (design doc §6 constraints). Backlog tasks (`due == null`) are hidden
 * from day views until they have a due date (§6 open questions default).
 *
 * An incomplete task from an earlier day rolls forward onto today (and every
 * day after, still showing its original due date/time) until it's done — no
 * midnight job moving due dates around, just this filter. A completed task
 * shows on the day it was actually finished (`effectiveDue`), not its
 * original due day — so checking off a days-late task moves it to today
 * instead of making it disappear.
 */
export function bucketTasksForDay(tasks: Task[], memberId: string, householdTimezone: string): DayBuckets {
  const todayKey = formatInTimeZone(new Date(), householdTimezone, 'yyyy-MM-dd');

  const relevantTasks = tasks.filter((t) => {
    if (!isRelevantToMember(t, memberId)) return false;
    if (!t.due) return false;

    if (isTaskDoneFor(t, memberId)) {
      const completedKey = taskDayKey(t, effectiveDueFor(t, memberId)!, householdTimezone);
      return completedKey === todayKey;
    }

    return taskDayKey(t, t.due, householdTimezone) <= todayKey;
  });

  const timed = relevantTasks
    .filter((t) => !t.all_day)
    .sort(
      (a, b) =>
        new Date(effectiveDueFor(a, memberId)!).getTime() - new Date(effectiveDueFor(b, memberId)!).getTime(),
    );

  const anytime = relevantTasks.filter((t) => t.all_day);

  return { timed, anytime };
}

/**
 * Tasks actually assigned to `memberId` (not creator-observed ones — see
 * `isRelevantToMember`) due on the household-local day right after today.
 * Unlike `bucketTasksForDay`, there's no rollover logic here: tomorrow is
 * a fixed day, not "today or overdue", so a task either falls on it or it
 * doesn't.
 */
export function bucketAssignedTasksForTomorrow(tasks: Task[], memberId: string, householdTimezone: string): DayBuckets {
  const tomorrowKey = addDaysToKey(formatInTimeZone(new Date(), householdTimezone, 'yyyy-MM-dd'), 1);

  const relevantTasks = tasks.filter((t) => {
    if (!t.assignee.includes(memberId) || !t.due) return false;
    return taskDayKey(t, t.due, householdTimezone) === tomorrowKey;
  });

  const timed = relevantTasks
    .filter((t) => !t.all_day)
    .sort((a, b) => new Date(a.due!).getTime() - new Date(b.due!).getTime());

  const anytime = relevantTasks.filter((t) => t.all_day);

  return { timed, anytime };
}

/**
 * Whole household-calendar days between a task's due day and today — 0 if
 * due today or in the future. Used to badge tasks that rolled over from an
 * earlier day (e.g. "3D"), separate from the same-day coral overdue text.
 */
export function daysOverdue(due: string, householdTimezone: string, allDay = false): number {
  const todayKey = formatInTimeZone(new Date(), householdTimezone, 'yyyy-MM-dd');
  const dueKey = taskDayKey({ due, all_day: allDay }, due, householdTimezone);
  if (dueKey >= todayKey) return 0;
  return Math.round((Date.parse(`${todayKey}T00:00:00Z`) - Date.parse(`${dueKey}T00:00:00Z`)) / MS_PER_DAY);
}

/** `daysOverdue` for a task: applies the all-day UTC-midnight rule. 0 without a due. */
export function daysOverdueFor(task: Task, householdTimezone: string): number {
  return task.due ? daysOverdue(task.due, householdTimezone, !!task.all_day) : 0;
}

/** Format a task's `due` in the household's timezone, e.g. "08:00". */
export function formatTaskTime(due: string, householdTimezone: string): string {
  return formatInTimeZone(new Date(due), householdTimezone, 'HH:mm');
}

/**
 * Format a task's `due` for contexts not already scoped to "today" (e.g. the
 * inbox), so the date isn't ambiguous. "31 Jul, 13:00" for a timed task,
 * "31 Jul" for an all-day one.
 */
export function formatTaskDueDateTime(task: Task, householdTimezone: string): string {
  if (!task.due) return '';
  if (task.all_day) {
    // Format the (floating) day key itself, so the UTC-midnight rule holds.
    return formatInTimeZone(new Date(`${taskDayKey(task, task.due, householdTimezone)}T12:00:00Z`), 'UTC', 'd MMM');
  }
  const datePart = formatInTimeZone(new Date(task.due), householdTimezone, 'd MMM');
  return `${datePart}, ${formatTaskTime(task.due, householdTimezone)}`;
}
