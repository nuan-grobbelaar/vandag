import { formatInTimeZone } from 'date-fns-tz';
import type { Task } from '../types';

export interface DayBuckets {
  /** due != null && all_day == false, sorted by due ascending (§4.2). */
  timed: Task[];
  /** due != null && all_day == true (§4.2). */
  anytime: Task[];
}

/**
 * A task's "day" is decided by the household's IANA timezone, not the
 * device's — a phone abroad must still show the household's day correctly
 * (design doc §6 constraints). Backlog tasks (`due == null`) are hidden
 * from day views until they have a due date (§6 open questions default).
 *
 * An incomplete task from an earlier day rolls forward onto today (and every
 * day after, still showing its original due date/time) until it's done —
 * no midnight job moving due dates around, just this filter. A done task
 * only shows on its actual due day, same as before.
 */
export function bucketTasksForDay(tasks: Task[], memberId: string, householdTimezone: string): DayBuckets {
  const todayKey = formatInTimeZone(new Date(), householdTimezone, 'yyyy-MM-dd');

  const relevantTasks = tasks.filter((t) => {
    if (t.assignee !== memberId) return false;
    if (!t.due) return false;
    const dueKey = formatInTimeZone(new Date(t.due), householdTimezone, 'yyyy-MM-dd');
    if (dueKey === todayKey) return true;
    return dueKey < todayKey && t.status === 'open';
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
export function daysOverdue(due: string, householdTimezone: string): number {
  const todayKey = formatInTimeZone(new Date(), householdTimezone, 'yyyy-MM-dd');
  const dueKey = formatInTimeZone(new Date(due), householdTimezone, 'yyyy-MM-dd');
  if (dueKey >= todayKey) return 0;
  const msPerDay = 24 * 60 * 60 * 1000;
  return Math.round((Date.parse(`${todayKey}T00:00:00Z`) - Date.parse(`${dueKey}T00:00:00Z`)) / msPerDay);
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
  const datePart = formatInTimeZone(new Date(task.due), householdTimezone, 'd MMM');
  if (task.all_day) return datePart;
  return `${datePart}, ${formatTaskTime(task.due, householdTimezone)}`;
}
