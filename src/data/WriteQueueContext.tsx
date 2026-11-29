import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { pb } from '../pb';
import { useAuth } from '../auth/AuthContext';
import { useData } from './DataContext';
import { useToast } from './ToastContext';
import { failureReason } from './networkError';
import { ClaimConflictError, claimConflictMessage } from './claim';
import { discardEntry, drainQueue, isDrainBlocked, now as queueNow, resumeDrain, type DrainHooks } from './drain';
import { adoptLegacyEntries, list, QUEUE_CHANGED_EVENT, type QueueEntry } from './writeQueue';
import { entriesFor } from './queueScope';

interface WriteQueueContextValue {
  /** recordIds with a queued-but-not-yet-synced write, for the "will sync" badge. */
  pendingRecordIds: Set<string>;
  /**
   * recordId -> its queued 'update' entries, oldest first. useTasks() lays
   * these over the last-synced record (applyPendingOps) so the UI reflects a
   * queued write immediately instead of only once it reaches the server — a
   * later queued edit overrides an earlier one on the same field, and a
   * shared-toggle intent is applied to the task as it is *now*, so another
   * member's completion stays visible.
   */
  pendingOps: Map<string, QueueEntry[]>;
  /** recordIds with a queued 'delete' — useTasks() hides these locally rather than waiting for the delete to actually reach the server. */
  pendingDeletes: Set<string>;
  /** recordIds whose queued write is stuck (server keeps erroring): the Task page offers to discard it. */
  stuckRecordIds: Set<string>;
  /**
   * recordId -> its queued 'create' entry. useTasks() shows these as tasks
   * (built from the create payload, which carries the client-chosen id) so an
   * offline-created task is visible straight away.
   */
  pendingCreates: Map<string, QueueEntry>;
}

const QUEUE_DRAIN_DEBOUNCE_MS = 300;
/** While entries are waiting and the tab is visible, try to drain this often (like the TUI's tick). */
export const QUEUE_RETRY_INTERVAL_MS = 60_000;

const WriteQueueContext = createContext<WriteQueueContextValue | undefined>(undefined);

/**
 * Drains the IndexedDB write queue (writeQueue.ts) on reconnect — same
 * online/visibilitychange trigger pattern already used in DataContext.tsx.
 * Foreground-only by design (no Background Sync — iOS doesn't support it,
 * per the design doc's M5 entry), so this only ever runs while the app is
 * actually open.
 */
export function WriteQueueProvider({ children }: { children: ReactNode }) {
  const { isAuthenticated, ready, householdId, userId } = useAuth();
  const { notify } = useToast();
  const { tasks, members } = useData();
  const drainRef = useRef<(() => Promise<void>) | null>(null);
  const tasksRef = useRef(tasks);
  tasksRef.current = tasks;
  const membersRef = useRef(members);
  membersRef.current = members;
  const [pendingRecordIds, setPendingRecordIds] = useState<Set<string>>(new Set());
  const [pendingOps, setPendingOps] = useState<Map<string, QueueEntry[]>>(new Map());
  const [pendingDeletes, setPendingDeletes] = useState<Set<string>>(new Set());
  const [stuckRecordIds, setStuckRecordIds] = useState<Set<string>>(new Set());
  const [pendingCreates, setPendingCreates] = useState<Map<string, QueueEntry>>(new Map());

  useEffect(() => {
    // Only the active household's entries are shown and drained; the others wait
    // for their household. Not before it is known (see AuthContext).
    if (!isAuthenticated || !ready) {
      setPendingRecordIds(new Set());
      setPendingOps(new Map());
      setPendingDeletes(new Set());
      setStuckRecordIds(new Set());
      setPendingCreates(new Map());
      return;
    }

    let cancelled = false;

    async function refreshPending() {
      const entries = entriesFor(await list());
      if (cancelled) return;
      setPendingRecordIds(new Set(entries.filter((e): e is QueueEntry & { recordId: string } => !!e.recordId).map((e) => e.recordId)));

      // entries is oldest-first (writeQueue.ts's list()).
      const ops = new Map<string, QueueEntry[]>();
      const deletes = new Set<string>();
      const creates = new Map<string, QueueEntry>();
      for (const entry of entries) {
        if (!entry.recordId) continue;
        if (entry.action === 'create') {
          creates.set(entry.recordId, entry); // not a patch: useTasks() shows it as a task of its own
          continue;
        }
        if (entry.action === 'delete') {
          deletes.add(entry.recordId);
          ops.delete(entry.recordId);
        } else {
          ops.set(entry.recordId, [...(ops.get(entry.recordId) ?? []), entry]);
        }
      }
      setPendingOps(ops);
      setPendingCreates(creates);
      setStuckRecordIds(new Set(entries.filter((e) => e.stuck && e.recordId).map((e) => e.recordId!)));
      scheduleRetry(entries);
      setPendingDeletes(deletes);
    }

    // One hooks object for the whole effect: a drain run tells each distinct
    // owner about a sign-out once, so every drain() call must pass the same one.
    const hooks: DrainHooks = {
      shouldStop: () => cancelled,
      onRefused: (entry, err) => {
        if (err instanceof ClaimConflictError) {
          notify(claimConflictMessage(err, membersRef.current ?? []));
          return;
        }
        notify(`Couldn’t sync “${titleOf(entry)}”: ${failureReason(err)}`);
      },
      onStuck: (entry) => {
        notify(`Still can’t sync “${titleOf(entry)}” — server error`, {
          label: 'Discard',
          onClick: () => void discardEntry(entry),
        });
      },
      onAuthLost: (kept) => {
        // A deliberate sign-out (the effect is being torn down, or nothing was left): nothing to say.
        if (cancelled || kept === 0) return;
        notify(`Signed out — sign in again; ${kept} queued ${kept === 1 ? 'change is' : 'changes are'} kept`);
      },
    };

    function drain(): Promise<void> {
      return drainQueue(hooks)
        .then(() => {
          if (!cancelled) return refreshPending();
        })
        .catch((err) => console.warn('writeQueue: drain failed', err));
    }
    drainRef.current = drain;

    // Wake up when the earliest backoff ends (the periodic tick below is the slower fallback).
    let retryTimer: ReturnType<typeof setTimeout> | undefined;
    function scheduleRetry(entries: QueueEntry[]) {
      clearTimeout(retryTimer);
      const now = queueNow();
      const due = entries.map((e) => e.nextAttemptAt ?? 0).filter((t) => t > now);
      if (due.length === 0 || cancelled) return;
      retryTimer = setTimeout(drain, Math.min(...due) - now + 50);
    }

    function titleOf(entry: QueueEntry): string {
      return (
        entry.label ??
        (entry.recordId ? tasksRef.current.find((t) => t.id === entry.recordId)?.title : undefined) ??
        (typeof entry.data.title === 'string' ? entry.data.title : undefined) ??
        'a task'
      );
    }

    function onVisible() {
      if (document.visibilityState === 'visible') drain();
    }

    // A write can get queued by mutations.ts at any time, from anywhere in
    // the app — this is what updates the badge when that happens (found
    // missing by testing). It also drains: a write queued while the drain
    // already passed (or while online) would otherwise wait for an unrelated
    // trigger. Debounced, and not while offline or signed out.
    let drainTimer: ReturnType<typeof setTimeout> | undefined;
    function onQueueChanged() {
      refreshPending();
      if (!navigator.onLine || isDrainBlocked()) return;
      clearTimeout(drainTimer);
      drainTimer = setTimeout(drain, QUEUE_DRAIN_DEBOUNCE_MS);
    }

    // A flaky connection may never fire `online`, so also try on a timer: only
    // with something waiting, the tab in view and no sign-in block. An entry
    // still in backoff doesn't count (the drain would skip it anyway).
    // Cleared on unmount, so a StrictMode remount doesn't leave two running.
    const tick = setInterval(() => {
      if (cancelled || document.visibilityState !== 'visible' || isDrainBlocked()) return;
      void list()
        .then((all) => {
          const entries = entriesFor(all);
          const now = queueNow();
          if (!cancelled && entries.some((e) => !(e.nextAttemptAt && e.nextAttemptAt > now))) drain();
        })
        .catch(() => {});
    }, QUEUE_RETRY_INTERVAL_MS);

    const start = () => {
      if (cancelled) return;
      refreshPending();
      drain();
    };
    if (householdId) {
      // Entries from before they carried a household belong to the one active
      // now. Written down first, so switching households later cannot hand them on.
      void adoptLegacyEntries(householdId, userId ?? null)
        .catch((err) => console.warn('writeQueue: could not adopt old entries', err))
        .then(start);
    } else {
      start();
    }
    window.addEventListener('online', drain);
    document.addEventListener('visibilitychange', onVisible);
    window.addEventListener(QUEUE_CHANGED_EVENT, onQueueChanged);

    return () => {
      cancelled = true;
      drainRef.current = null;
      clearTimeout(drainTimer);
      clearTimeout(retryTimer);
      clearInterval(tick);
      window.removeEventListener('online', drain);
      document.removeEventListener('visibilitychange', onVisible);
      window.removeEventListener(QUEUE_CHANGED_EVENT, onQueueChanged);
    };
  }, [isAuthenticated, ready, householdId, userId, notify]);

  // Always mounted — deliberately not inside the effect above, which doesn't
  // run while signed out. A new sign-in lifts a 401 block; without this a
  // logout -> login never resumed draining. (On login the effect above then
  // remounts and drains; if it is still mounted, drain right away.)
  useEffect(() => {
    return pb.authStore.onChange(() => {
      if (!pb.authStore.isValid) return;
      resumeDrain();
      drainRef.current?.();
    });
  }, []);

  return (
    <WriteQueueContext.Provider value={{ pendingRecordIds, pendingOps, pendingDeletes, stuckRecordIds, pendingCreates }}>
      {children}
    </WriteQueueContext.Provider>
  );
}

export function usePendingWrites(): Set<string> {
  const ctx = useContext(WriteQueueContext);
  if (!ctx) throw new Error('usePendingWrites must be used within WriteQueueProvider');
  return ctx.pendingRecordIds;
}

/** The queued-but-unsynced changes to lay over the last-synced tasks (useTasks.ts), plus records whose queued write is stuck (TaskPage.tsx). */
export function usePendingTaskOps(): {
  ops: Map<string, QueueEntry[]>;
  deletes: Set<string>;
  stuck: Set<string>;
  creates: Map<string, QueueEntry>;
} {
  const ctx = useContext(WriteQueueContext);
  if (!ctx) throw new Error('usePendingTaskOps must be used within WriteQueueProvider');
  return { ops: ctx.pendingOps, deletes: ctx.pendingDeletes, stuck: ctx.stuckRecordIds, creates: ctx.pendingCreates };
}
