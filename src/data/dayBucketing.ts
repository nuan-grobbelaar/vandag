// Split a member's tasks into timed[] + anytime[] using the household's IANA
// timezone (§4.2, §6 M1). Full implementation lands in M1 alongside DayView.
import type { Task } from '../types';

export interface DayBuckets {
  timed: Task[];
  anytime: Task[];
}

export function bucketTasksForDay(_tasks: Task[], _householdTimezone: string): DayBuckets {
  return { timed: [], anytime: [] };
}
