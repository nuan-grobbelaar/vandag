import { createContext, useContext, useEffect, useState, type ReactNode } from 'react';
import { tasksCollection } from '../pb';
import { useAuth } from '../auth/AuthContext';
import { isRetryableFailure } from './networkError';
import { list, remove, QUEUE_CHANGED_EVENT, type QueueEntry } from './writeQueue';

interface WriteQueueContextValue {
  /** recordIds with a queued-but-not-yet-synced write, for the "will sync" badge. */
  pendingRecordIds: Set<string>;
}

const WriteQueueContext = createContext<WriteQueueContextValue | undefined>(undefined);

/**
 * Drains the IndexedDB write queue (writeQueue.ts) on reconnect — same
 * online/visibilitychange trigger pattern already used in DataContext.tsx.
 * Foreground-only by design (no Background Sync — iOS doesn't support it,
 * per the design doc's M5 entry), so this only ever runs while the app is
 * actually open.
 */
export function WriteQueueProvider({ children }: { children: ReactNode }) {
  const { isAuthenticated } = useAuth();
  const [pendingRecordIds, setPendingRecordIds] = useState<Set<string>>(new Set());

  useEffect(() => {
    if (!isAuthenticated) {
      setPendingRecordIds(new Set());
      return;
    }

    let cancelled = false;
    let draining = false;

    async function refreshPending() {
      const entries = await list();
      if (cancelled) return;
      setPendingRecordIds(new Set(entries.filter((e): e is QueueEntry & { recordId: string } => !!e.recordId).map((e) => e.recordId)));
    }

    async function drain() {
      // Cheap guard against overlapping drains (online + visibilitychange +
      // the initial call can fire close together) — isRetryableFailure
      // above already makes an overlap harmless (nothing gets dropped), but
      // avoiding the redundant replay attempts in the first place is free.
      if (draining) return;
      draining = true;
      try {
        await drainOnce();
      } finally {
        draining = false;
      }
    }

    async function drainOnce() {
      const entries = await list();
      for (const entry of entries) {
        if (cancelled) return;
        try {
          if (entry.action === 'create') {
            await tasksCollection.create(entry.data);
          } else if (entry.action === 'delete') {
            await tasksCollection.delete(entry.recordId!);
          } else {
            await tasksCollection.update(entry.recordId!, entry.data);
          }
          await remove(entry.id);
        } catch (err) {
          if (isRetryableFailure(err)) {
            // Still offline, or this attempt got auto-cancelled by an
            // overlapping drain() call (PocketBase's own request
            // deduplication) — either way, try again next trigger, don't
            // drop a write that isn't actually broken.
            break;
          }
          // Permanently unreplayable (e.g. the record was deleted by
          // someone else meanwhile) — drop it rather than retry forever.
          console.warn('writeQueue: dropping unreplayable entry', entry, err);
          await remove(entry.id);
        }
      }
      if (!cancelled) await refreshPending();
    }

    function onVisible() {
      if (document.visibilityState === 'visible') drain();
    }

    refreshPending();
    drain();
    window.addEventListener('online', drain);
    document.addEventListener('visibilitychange', onVisible);
    // A write can get queued by mutations.ts at any time, from anywhere in
    // the app — this is what actually updates the badge when that happens
    // (found missing by testing: without it, a fresh queue entry sat in
    // IndexedDB correctly but no badge ever appeared, since nothing told
    // this context to re-read the queue outside its own triggers above).
    window.addEventListener(QUEUE_CHANGED_EVENT, refreshPending);

    return () => {
      cancelled = true;
      window.removeEventListener('online', drain);
      document.removeEventListener('visibilitychange', onVisible);
      window.removeEventListener(QUEUE_CHANGED_EVENT, refreshPending);
    };
  }, [isAuthenticated]);

  return <WriteQueueContext.Provider value={{ pendingRecordIds }}>{children}</WriteQueueContext.Provider>;
}

export function usePendingWrites(): Set<string> {
  const ctx = useContext(WriteQueueContext);
  if (!ctx) throw new Error('usePendingWrites must be used within WriteQueueProvider');
  return ctx.pendingRecordIds;
}
