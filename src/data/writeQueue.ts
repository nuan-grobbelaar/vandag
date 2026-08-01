// M5 write queue: IndexedDB-backed, so it survives the app being fully
// closed (not just a reload — that's the read cache in DataContext.tsx,
// which uses localStorage since it only needs to survive a reload). Hand-
// rolled rather than a dependency (small dependency surface, per the
// design doc) — the API surface needed here is tiny.

export interface QueueEntry {
  id: string;
  action: 'create' | 'update' | 'delete';
  /** Only set for 'update'/'delete' — the existing task's id. */
  recordId?: string;
  data: Record<string, unknown>;
  queuedAt: number;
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

export async function enqueue(entry: Omit<QueueEntry, 'id' | 'queuedAt'>): Promise<QueueEntry> {
  const full: QueueEntry = { ...entry, id: crypto.randomUUID(), queuedAt: Date.now() };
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
    return result.sort((a, b) => a.queuedAt - b.queuedAt);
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
