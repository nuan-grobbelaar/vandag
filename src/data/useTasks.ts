import { useMemo } from 'react';
import { useData } from './DataContext';
import { usePendingTaskPatches } from './WriteQueueContext';
import type { Task } from '../types';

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
  const { patches, deletes } = usePendingTaskPatches();

  const merged = useMemo(() => {
    if (patches.size === 0 && deletes.size === 0) return tasks;
    return tasks
      .filter((t) => !deletes.has(t.id))
      .map((t) => {
        const patch = patches.get(t.id);
        return patch ? ({ ...t, ...patch } as Task) : t;
      });
  }, [tasks, patches, deletes]);

  return { tasks: merged, loading: loadingTasks, offline };
}
