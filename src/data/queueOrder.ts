/**
 * Replay order of queued entries: oldest `queuedAt` first. `queuedAt` is
 * strictly increasing within one tab (writeQueue.ts), but two tabs can stamp
 * the same millisecond; IndexedDB would then hand those rows back in key
 * (random UUID) order, which differs from run to run. Ties are broken by
 * entry id, so the order is always the same whatever order rows come back in.
 * Writes from separate tabs at the same instant have no causal order anyway,
 * so a stable one is all that is needed.
 */
export function compareEntries(a: { queuedAt: number; id: string }, b: { queuedAt: number; id: string }): number {
  if (a.queuedAt !== b.queuedAt) return a.queuedAt - b.queuedAt;
  return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
}
