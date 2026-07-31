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
 */
export function bucketTasksForDay(tasks: Task[], memberId: string, householdTimezone: string): DayBuckets {
  const todayKey = formatInTimeZone(new Date(), householdTimezone, 'yyyy-MM-dd');

  const todaysTasks = tasks.filter((t) => {
    if (t.assignee !== memberId) return false;
    if (!t.due) return false;
    return formatInTimeZone(new Date(t.due), householdTimezone, 'yyyy-MM-dd') === todayKey;
  });

  const timed = todaysTasks
    .filter((t) => !t.all_day)
    .sort((a, b) => new Date(a.due!).getTime() - new Date(b.due!).getTime());

  const anytime = todaysTasks.filter((t) => t.all_day);

  return { timed, anytime };
}

/** Format a task's `due` in the household's timezone, e.g. "08:00". */
export function formatTaskTime(due: string, householdTimezone: string): string {
  return formatInTimeZone(new Date(due), householdTimezone, 'HH:mm');
}
