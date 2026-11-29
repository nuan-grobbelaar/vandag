import { useEffect, useState } from 'react';
import { list, QUEUE_CHANGED_EVENT } from './writeQueue';
import { entriesFor } from './queueScope';

/**
 * How many writes are waiting in the offline queue: `active` for the active
 * household (what the app is showing and draining), `total` for all of them
 * (what signing out would throw away). Kept fresh from the queue's own event.
 */
export function usePendingCounts(): { active: number; total: number } {
  const [counts, setCounts] = useState({ active: 0, total: 0 });

  useEffect(() => {
    let cancelled = false;
    const refresh = () => {
      void list()
        .then((all) => {
          if (!cancelled) setCounts({ active: entriesFor(all).length, total: all.length });
        })
        .catch(() => {});
    };
    refresh();
    window.addEventListener(QUEUE_CHANGED_EVENT, refresh);
    return () => {
      cancelled = true;
      window.removeEventListener(QUEUE_CHANGED_EVENT, refresh);
    };
  }, []);

  return counts;
}
