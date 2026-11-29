import { useMemo } from 'react';
import { useData } from './DataContext';
import { usePendingTaskOps } from './WriteQueueContext';
import { applyPendingOps } from './sharedToggle';
import type { Task } from '../types';
import type { QueueEntry } from './writeQueue';

/**
 * Realtime tasks list (§5.2), read from the shared DataProvider store —
 * see DataContext.tsx for the single subscription behind this. Per-member
 * and inbox selectors are applied by callers (dayBucketing.ts, InboxView).
 *
 * Queued-but-not-yet-synced writes (WriteQueueContext) are merged in here
 * so the UI reflects them immediately rather than only once they actually
 * reach the server — offline, a task marked done previously stayed looking
 * untouched (just a SYNC badge) until reconnecting, which read as the
 * checkbox having silently stopped working. This settles back to the real
 * server record on its own once the write syncs (the realtime event
 * updates `tasks`, and the matching queue entry disappears).
 */
export function useTasks(): { tasks: Task[]; loading: boolean; offline: boolean } {
  const { tasks, loadingTasks, offline } = useData();
  const { ops, deletes, creates } = usePendingTaskOps();

  const merged = useMemo(() => {
    if (ops.size === 0 && deletes.size === 0 && creates.size === 0) return tasks;
    const known = new Set(tasks.map((t) => t.id));
    // Queued creates whose record isn't in `tasks` yet. Once it is (the
    // realtime event or the next load brings the synced copy), the entry is
    // skipped here, so it never shows twice.
    const queued = [...creates.values()]
      .filter((e) => !known.has(e.recordId!))
      .map((e) => taskFromCreate(e));
    return [...tasks, ...queued]
      .filter((t) => !deletes.has(t.id))
      .map((t) => {
        const taskOps = ops.get(t.id);
        return taskOps ? applyPendingOps(t, taskOps) : t;
      });
  }, [tasks, ops, deletes, creates]);

  return { tasks: merged, loading: loadingTasks, offline };
}

/**
 * A Task as it will look once a queued create syncs, built from the create
 * payload (which carries the client-chosen id). Server-stamped fields get
 * stand-ins: `household` is the one the entry was queued in (empty for an old entry),
 * `created_by` is left unset so it isn't mistaken for another member's task
 * in the Updates feed, and created/updated are the time it was queued.
 */
function taskFromCreate(entry: QueueEntry): Task {
  const at = new Date(entry.queuedAt).toISOString();
  return {
    household: entry.household ?? '',
    assignee: [],
    status: 'open',
    created: at,
    updated: at,
    ...entry.data,
    id: entry.recordId!,
  } as Task;
}
