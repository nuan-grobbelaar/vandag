// M5 write queue: IndexedDB-backed, so it survives the app being fully
// closed (not just a reload — that's the read cache in DataContext.tsx,
// which uses localStorage since it only needs to survive a reload). Hand-
// rolled rather than a dependency (small dependency surface, per the
// design doc) — the API surface needed here is tiny.

import type { QueueIntent } from './sharedToggle';
import { compareEntries } from './queueOrder';

export interface QueueEntry {
  id: string;
  action: 'create' | 'update' | 'delete';
  /** Only set for 'update'/'delete' — the existing task's id. */
  recordId?: string;
  data: Record<string, unknown>;
  queuedAt: number;
  /**
   * Optional (absent on entries queued before this field existed — those
   * replay exactly as before). A shared-task toggle or a claim: replay GETs
   * the record and decides from it (rebuild the patch / check nobody else
   * claimed it) instead of sending `data` verbatim; `data` is then only the
   * optimistic overlay.
   */
  intent?: QueueIntent;
  /**
   * Optional: a plain field edit from the task page (updateTask). Marks an
   * `{ assignee }`-only patch as a deliberate reassignment, so replay doesn't
   * mistake it for an old-shape claim and check it.
   */
  plainEdit?: boolean;
  /**
   * Optional: the household the change was made in (set by mutations.ts).
   * Only the active household's entries are replayed or shown. Absent on
   * entries queued before several households existed (see queueScope.ts).
   */
  household?: string;
  /** Optional: the user (id) who made it; only that user's session replays or shows it. Absent on old entries. */
  owner?: string;
  /** Optional task title, for the "Couldn't sync “…”" toast. */
  label?: string;
  /** Optional: consecutive server-error (5xx/429/408) replay failures. */
  attempts?: number;
  /** Optional: when the first of those failures happened (ms); the stuck rule uses it. */
  firstFailedAt?: number;
  /** Optional: don't replay before this time (ms): backoff after a server error. */
  nextAttemptAt?: number;
  /** Optional: backoff exhausted (or ~30 min of continuous failure); the user was told and can discard it. */
  stuck?: boolean;
}

const DB_NAME = 'vandag_write_queue';
const DB_VERSION = 1;
const STORE_NAME = 'pending_writes';

/**
 * Fired whenever the queue's contents change. WriteQueueContext.tsx listens
 * for this to refresh its `pendingRecordIds` — this module doesn't import
 * React at all, so a plain DOM event is the cleanest way to notify it,
 * consistent with the online/visibilitychange listeners it already has.
 * (Found by testing, not designed in up front: without this, a badge never
 * appeared after enqueueing — the context only refreshed on its own
 * mount/drain/reconnect triggers, never on a write queued elsewhere.)
 */
export const QUEUE_CHANGED_EVENT = 'vandag:queue-changed';

function notifyChanged(): void {
  window.dispatchEvent(new Event(QUEUE_CHANGED_EVENT));
}

function openDb(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const req = indexedDB.open(DB_NAME, DB_VERSION);
    req.onupgradeneeded = () => {
      req.result.createObjectStore(STORE_NAME, { keyPath: 'id' });
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
}

// queuedAt is the replay order, and IndexedDB hands rows back in key (UUID)
// order, so two writes in the same millisecond must not tie: keep it strictly
// increasing within this tab. (Across tabs a tie is still possible; list()
// breaks it by id, see queueOrder.ts.)
let lastQueuedAt = 0;

/** The next strictly increasing queuedAt, given the clock. Exported for tests. */
export function nextQueuedAt(now: number): number {
  lastQueuedAt = Math.max(now, lastQueuedAt + 1);
  return lastQueuedAt;
}

export async function enqueue(entry: Omit<QueueEntry, 'id' | 'queuedAt'>): Promise<QueueEntry> {
  const full: QueueEntry = { ...entry, id: crypto.randomUUID(), queuedAt: nextQueuedAt(Date.now()) };
  const db = await openDb();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, 'readwrite');
      tx.objectStore(STORE_NAME).put(full);
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
  } finally {
    db.close();
  }
  notifyChanged();
  return full;
}

/** All queued entries, oldest first (replay order). */
export async function list(): Promise<QueueEntry[]> {
  const db = await openDb();
  try {
    const result = await new Promise<QueueEntry[]>((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, 'readonly');
      const req = tx.objectStore(STORE_NAME).getAll();
      req.onsuccess = () => resolve(req.result as QueueEntry[]);
      req.onerror = () => reject(req.error);
    });
    return result.sort(compareEntries);
  } finally {
    db.close();
  }
}

export async function remove(id: string): Promise<void> {
  const db = await openDb();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, 'readwrite');
      tx.objectStore(STORE_NAME).delete(id);
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
  } finally {
    db.close();
  }
  notifyChanged();
}

/** Does this record have a queued write waiting? New writes to it must queue behind it. */
export async function hasPendingFor(recordId: string): Promise<boolean> {
  return (await list()).some((e) => e.recordId === recordId);
}

/**
 * Record a server-error replay failure on an entry. `decide` gets the stored
 * row and returns the fields to merge in (attempts, backoff, stuck). Returns
 * the row before and after. Doesn't fire QUEUE_CHANGED_EVENT (that would
 * re-trigger a drain).
 */
export async function recordFailure(
  id: string,
  decide: (row: QueueEntry) => Partial<QueueEntry>,
): Promise<{ before: QueueEntry; after: QueueEntry } | undefined> {
  const db = await openDb();
  try {
    return await new Promise<{ before: QueueEntry; after: QueueEntry } | undefined>((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, 'readwrite');
      const store = tx.objectStore(STORE_NAME);
      let result: { before: QueueEntry; after: QueueEntry } | undefined;
      const get = store.get(id);
      get.onsuccess = () => {
        const before = get.result as QueueEntry | undefined;
        if (!before) return;
        const after = { ...before, ...decide(before) };
        store.put(after);
        result = { before, after };
      };
      tx.oncomplete = () => resolve(result);
      tx.onerror = () => reject(tx.error);
    });
  } finally {
    db.close();
  }
}

/**
 * Give every entry that predates `household`/`owner` to this user and household
 * (see queueScope.ts: the first user to open the app after the upgrade). An
 * entry that has an owner is never touched, so a second user cannot take it.
 * Returns how many it changed.
 */
export async function adoptLegacyEntries(household: string, owner: string | null): Promise<number> {
  const db = await openDb();
  let changed = 0;
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, 'readwrite');
      const store = tx.objectStore(STORE_NAME);
      const all = store.getAll();
      all.onsuccess = () => {
        for (const row of all.result as QueueEntry[]) {
          if (row.owner || (row.household && !owner)) continue;
          store.put({ ...row, household: row.household ?? household, ...(owner ? { owner } : {}) });
          changed++;
        }
      };
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
  } finally {
    db.close();
  }
  if (changed > 0) notifyChanged();
  return changed;
}

/** Delete every queued entry (signing out on purpose, with the user's say-so). */
export async function clearQueue(): Promise<void> {
  const db = await openDb();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, 'readwrite');
      tx.objectStore(STORE_NAME).clear();
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
  } finally {
    db.close();
  }
  notifyChanged();
}
