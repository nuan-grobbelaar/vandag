import { useEffect, useState } from 'react';
import { membersCollection } from '../pb';
import type { Member } from '../types';

/**
 * Realtime members list (§5.2). Seeded via getFullList(), reconciled on
 * create/update/delete. No household filter here — the list/view rule
 * (§4.4) already scopes both the initial fetch and the realtime feed to
 * the caller's household.
 */
export function useMembers(): { members: Member[]; loading: boolean } {
  const [members, setMembers] = useState<Member[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let cancelled = false;
    let unsubscribe: (() => void) | undefined;

    async function resync() {
      const list = await membersCollection.getFullList({ sort: 'sort' });
      if (!cancelled) setMembers(list);
    }

    async function start() {
      await resync();
      if (cancelled) return;
      setLoading(false);

      unsubscribe = await membersCollection.subscribe('*', (e) => {
        setMembers((prev) => {
          if (e.action === 'create' && !prev.some((m) => m.id === e.record.id)) {
            return [...prev, e.record].sort((a, b) => (a.sort ?? 0) - (b.sort ?? 0));
          }
          if (e.action === 'update') {
            return prev.map((m) => (m.id === e.record.id ? e.record : m));
          }
          if (e.action === 'delete') {
            return prev.filter((m) => m.id !== e.record.id);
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

  return { members, loading };
}
