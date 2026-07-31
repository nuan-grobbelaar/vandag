import { useEffect, useState } from 'react';
import { tasksCollection } from '../pb';
import type { Task } from '../types';

/**
 * Realtime tasks (§5.2). Seeded via getFullList(), reconciled on
 * create/update/delete. No household filter here — the list/view rule
 * (§4.4) already scopes both the initial fetch and the realtime feed to
 * the caller's household; per-member/inbox selectors are applied by callers
 * (dayBucketing.ts, InboxView).
 */
export function useTasks(): { tasks: Task[]; loading: boolean } {
  const [tasks, setTasks] = useState<Task[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let cancelled = false;
    let unsubscribe: (() => void) | undefined;

    async function resync() {
      const list = await tasksCollection.getFullList();
      if (!cancelled) setTasks(list);
    }

    async function start() {
      await resync();
      if (cancelled) return;
      setLoading(false);

      unsubscribe = await tasksCollection.subscribe('*', (e) => {
        setTasks((prev) => {
          if (e.action === 'create' && !prev.some((t) => t.id === e.record.id)) {
            return [...prev, e.record];
          }
          if (e.action === 'update') {
            return prev.map((t) => (t.id === e.record.id ? e.record : t));
          }
          if (e.action === 'delete') {
            return prev.filter((t) => t.id !== e.record.id);
          }
          return prev;
        });
      });
    }

    function onVisible() {
      // Heals any events missed while the tab/device was asleep or offline (§5.2).
      if (document.visibilityState === 'visible') resync();
    }

    start();
    window.addEventListener('online', resync);
    document.addEventListener('visibilitychange', onVisible);

    return () => {
      cancelled = true;
      unsubscribe?.();
      window.removeEventListener('online', resync);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, []);

  return { tasks, loading };
}
