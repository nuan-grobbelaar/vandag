/**
 * TS types mirroring §4 of docs/family-day-planner-design.md.
 * Collection names match the owner-created PocketBase schema (`vandag_*`).
 * If the owner's schema differs, only this file and src/data/ should need touching.
 */

export type HouseholdId = string;
export type MemberId = string;
export type TaskId = string;
export type UserId = string;

/**
 * §4.0 vandag_households. The UI calls this a "space"; the database keeps its
 * original names (collection `vandag_households`, field `household` on tasks and members).
 */
export interface Household {
  id: HouseholdId;
  name: string;
  /** IANA tz, e.g. "Europe/Amsterdam". Day bucketing uses this, not device tz. */
  timezone: string;
  created: string;
  updated: string;
}

/** §4.0b users (auth collection) — fields relevant to the client. */
export interface AuthUser {
  id: UserId;
  email: string;
  /** From the original design; the live schema links a user to a space through vandag_members.household, not here. */
  household: HouseholdId;
  created: string;
  updated: string;
}

export type MemberRole = 'adult' | 'child';

/** §4.1 vandag_members */
export interface Member {
  id: MemberId;
  household: HouseholdId;
  name: string;
  /** hex color, drives avatar/accent */
  color?: string;
  /** 1-2 chars for avatar fallback */
  initial?: string;
  role?: MemberRole;
  /** nullable; links a member to a login. Null = profile with no own login (young child). */
  user?: UserId | null;
  /** avatar row order */
  sort?: number;
  created: string;
  updated: string;
}

export type TaskType = 'task' | 'chore' | 'event';
export type TaskStatus = 'open' | 'done';
export type TaskSource = 'manual' | 'calendar';

/** §4.2 vandag_tasks */
export interface Task {
  id: TaskId;
  /** Sent by the client on create (stamp.pb.js checks the caller is a member of it; docs/tui-design.md §11.9). */
  household: HouseholdId;
  title: string;
  notes?: string;
  /**
   * Multi-relation (widened from a single relation — see docs/HANDOFF.md).
   * Empty array means it's in the inbox pool. `length > 1` is a
   * multi-assign task: each assignee completes their own part
   * (`completed_by`), and `status`/`done_at` become a derived "done by
   * everyone" flag rather than something toggled directly — see
   * `dayBucketing.ts`'s `isTaskDoneFor`/`isRelevantToMember`.
   */
  assignee: MemberId[];
  /** set server-side by stamp.pb.js on create */
  created_by?: MemberId | null;
  /** nullable. Null = no date (backlog); dated but all_day = untimed "anytime". */
  due?: string | null;
  /** true = show in "anytime today", false = timed slot */
  all_day?: boolean;
  type?: TaskType;
  /** For a multi-assign task (`assignee.length > 1`), true only once every assignee has completed it. */
  status: TaskStatus;
  done_at?: string | null;
  /** Multi-assign only: who (of `assignee`) has completed this task instance, and when. */
  completed_by?: { member: MemberId; done_at: string }[] | null;
  /** RRULE string, nullable */
  recurrence?: string | null;
  /** groups occurrences of one recurring series, nullable */
  series_id?: string | null;
  /** ordered array of member.id for rotating chores, nullable */
  rotation?: MemberId[] | null;
  source?: TaskSource;
  created: string;
  updated: string;
}

/** Shape the client sends on create. `household` is added by createTask (the active one); `created_by` is stamped server-side. */
export type NewTaskInput = Pick<Task, 'title'> &
  Partial<Pick<Task, 'notes' | 'assignee' | 'due' | 'all_day' | 'type' | 'recurrence' | 'series_id' | 'rotation' | 'source'>>;
