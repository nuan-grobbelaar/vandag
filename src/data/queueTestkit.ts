// Test-only: an in-memory stand-in for writeQueue.ts (IndexedDB), same API.
import type { QueueEntry } from './writeQueue';
import { compareEntries } from './queueOrder';

let rows: QueueEntry[] = [];
let n = 0;

const notify = () => window.dispatchEvent(new Event('vandag:queue-changed'));

export const memoryQueue = {
  QUEUE_CHANGED_EVENT: 'vandag:queue-changed',
  async enqueue(entry: Omit<QueueEntry, 'id' | 'queuedAt'>): Promise<QueueEntry> {
    const full = { ...entry, id: `e${++n}`, queuedAt: n };
    rows.push(full);
    notify();
    return full;
  },
  async list(): Promise<QueueEntry[]> {
    return [...rows].sort(compareEntries);
  },
  async remove(id: string): Promise<void> {
    rows = rows.filter((r) => r.id !== id);
    notify();
  },
  async recordFailure(id: string, decide: (row: QueueEntry) => Partial<QueueEntry>) {
    const i = rows.findIndex((r) => r.id === id);
    if (i < 0) return undefined;
    const before = rows[i];
    rows[i] = { ...before, ...decide(before) };
    return { before, after: rows[i] };
  },
  async adoptLegacyEntries(household: string, owner: string | null): Promise<number> {
    let n = 0;
    rows = rows.map((r) => {
      if (r.owner || (r.household && !owner)) return r;
      n++;
      return { ...r, household: r.household ?? household, ...(owner ? { owner } : {}) };
    });
    if (n > 0) notify();
    return n;
  },
  async clearQueue(): Promise<void> {
    rows = [];
    notify();
  },
  async hasPendingFor(recordId: string): Promise<boolean> {
    return rows.some((r) => r.recordId === recordId);
  },
};

export function resetMemoryQueue(seed: QueueEntry[] = []): void {
  rows = [...seed];
  n = seed.length;
}
