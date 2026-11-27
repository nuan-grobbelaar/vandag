import type { MemberId, Task } from '../types';
import type { QueueEntry } from './writeQueue';

/**
 * A "toggle done for one member" of a multi-assign task, recorded as what the
 * user *meant* rather than as the resulting `completed_by` list. A queued
 * entry that stored the list would, on replay, overwrite whatever other
 * members completed in the meantime; the intent is re-applied to a fresh copy
 * of the record instead.
 */
export interface ToggleIntent {
  kind: 'toggle';
  member: MemberId;
  done: boolean;
  /** ISO time of the user's tap; becomes this member's (and, if all are done, the task's) done_at. */
  at: string;
}

/**
 * A claim of an unassigned task, recorded as intent: at replay the task is
 * fetched first and the claim only goes through if nobody else took it.
 */
export interface ClaimIntent {
  kind: 'claim';
  member: MemberId;
}

export type QueueIntent = ToggleIntent | ClaimIntent;

/** The fields of a task PATCH produced by a shared toggle. */
export function buildTogglePatch(
  record: Pick<Task, 'assignee' | 'completed_by'>,
  intent: ToggleIntent,
) {
  const completedBy = (record.completed_by ?? []).filter((c) => c.member !== intent.member);
  if (intent.done) completedBy.push({ member: intent.member, done_at: intent.at });
  const allDone = record.assignee.every((id) => completedBy.some((c) => c.member === id));
  return {
    completed_by: completedBy,
    status: allDone ? ('done' as const) : ('open' as const),
    done_at: allDone ? intent.at : null,
  };
}

/**
 * Old-shape queued toggle (no intent, `data.completed_by` built from local
 * state). The toggled member isn't recorded, so rather than send the stale
 * list, add only the stored completions the server doesn't have yet to the
 * server's current list. Known limit: an un-toggle in an old entry can't be
 * recognised and is not replayed.
 */
export function mergeLegacyCompletions(
  fresh: Pick<Task, 'assignee' | 'completed_by' | 'done_at' | 'status'>,
  stored: { member: MemberId; done_at: string }[],
) {
  let rec: Pick<Task, 'assignee' | 'completed_by'> = fresh;
  let patch: ReturnType<typeof buildTogglePatch> | null = null;
  for (const c of stored) {
    if ((rec.completed_by ?? []).some((x) => x.member === c.member)) continue;
    patch = buildTogglePatch(rec, { kind: 'toggle', member: c.member, done: true, at: c.done_at });
    rec = { ...rec, completed_by: patch.completed_by };
  }
  return (
    patch ?? {
      completed_by: fresh.completed_by ?? [],
      status: fresh.status,
      done_at: fresh.done_at ?? null,
    }
  );
}

/** A task with its queued, not-yet-synced updates laid over it, oldest first. Intents are applied to the task as it is now. */
export function applyPendingOps(task: Task, ops: QueueEntry[]): Task {
  let t = task;
  for (const op of ops) {
    if (op.intent?.kind === 'toggle') t = { ...t, ...buildTogglePatch(t, op.intent) };
    else t = { ...t, ...op.data } as Task; // a claim's data is { assignee: [member] }
  }
  return t;
}
