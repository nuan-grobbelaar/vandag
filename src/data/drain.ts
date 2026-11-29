import { ClientResponseError } from 'pocketbase';
import { pb, tasksCollection } from '../pb';
import { classifyReplayFailure, isAlreadyExists } from './networkError';
import { judgeClaim } from './claim';
import { mergeLegacyCompletions, buildTogglePatch } from './sharedToggle';
import { list, recordFailure, remove, type QueueEntry } from './writeQueue';
import { entriesFor } from './queueScope';

/**
 * Backoff after consecutive server errors (5xx/429/408) on one entry. Once
 * these are used up (or after STUCK_AFTER_MS of continuous failure) the entry
 * is "stuck": the user is told once and can discard it, and the drain steps
 * over it instead of stopping. The wait caps at the last value.
 */
export const BACKOFF_MS = [5_000, 15_000, 60_000, 300_000, 900_000];
export const STUCK_AFTER_MS = 30 * 60_000;

const realNow = () => Date.now(); // looked up at call time, so fake timers apply
let clock: () => number = realNow;
/** Tests only: swap the clock (pass nothing to restore). */
export function setClock(fn?: () => number): void {
  clock = fn ?? realNow;
}

/** The queue's current time (overridable with setClock): backoff, the retry timers and the tick all use this one source. */
export function now(): number {
  return clock();
}

export interface DrainHooks {
  /** The server refused this entry; it has been dropped (and so its optimistic effect is gone). */
  onRefused: (entry: QueueEntry, err: unknown) => void;
  /** No valid session / 401: entries kept, draining blocked until `resumeDrain`. */
  onAuthLost: (keptCount: number) => void;
  /** An entry's backoff ran out: kept, reported once, and stepped over. */
  onStuck?: (entry: QueueEntry, err: unknown) => void;
  /** Checked between entries; true aborts the drain (the caller unmounted). */
  shouldStop?: () => boolean;
}

interface Run {
  promise: Promise<void>;
  hooks: DrainHooks;
  /** Set when this run ended on an auth problem, so a caller that joined it still hears about it. */
  authLost: number | null;
  /** Owners already told about the auth loss (each at most once). */
  notified: Set<DrainHooks>;
}

// Module-level so that every caller (several triggers, StrictMode double
// mounts) shares one drain: an overlapping second replay would send the same
// entry twice, or get its request auto-cancelled by PocketBase (see
// isRetryableFailure) — the HANDOFF landmine.
let current: Run | null = null;
let authBlocked = false;

/** Call after the user signs in again: lets drains run once more. */
export function resumeDrain(): void {
  authBlocked = false;
}

/** Give up on a stuck entry: remove it and every other queued entry for its record (they were waiting behind it). */
export async function discardEntry(entry: QueueEntry): Promise<void> {
  const ids = entry.recordId
    ? (await list()).filter((e) => e.recordId === entry.recordId).map((e) => e.id)
    : [entry.id];
  for (const id of ids) await remove(id);
}

export async function discardRecord(recordId: string): Promise<void> {
  for (const e of await list()) if (e.recordId === recordId) await remove(e.id);
}

export function isDrainBlocked(): boolean {
  return authBlocked;
}

/**
 * An old-shape claim: no intent, and `data` is exactly `{ assignee: [x] }`
 * (what `claim()` queued before intents). Entries from the detail page's edit
 * form are flagged `plainEdit` and are deliberate reassignments, not claims.
 */
function isLegacyClaim(entry: QueueEntry): boolean {
  const keys = Object.keys(entry.data);
  return (
    entry.action === 'update' &&
    !entry.intent &&
    !entry.plainEdit &&
    keys.length === 1 &&
    keys[0] === 'assignee' &&
    Array.isArray(entry.data.assignee) &&
    entry.data.assignee.length === 1 &&
    typeof entry.data.assignee[0] === 'string'
  );
}

async function replay(entry: QueueEntry, sentValid: boolean): Promise<void> {
  if (entry.action === 'create') {
    try {
      // A create queued before entries carried a household has none in its body:
      // it belongs to the household that adopted it (writeQueue.adoptLegacyEntries).
      const body = entry.household && !entry.data.household ? { ...entry.data, household: entry.household } : entry.data;
      await tasksCollection.create(body);
    } catch (err) {
      // A previous attempt reached the server but its answer was lost: the
      // client-chosen id is taken, so adopt that record instead of duplicating.
      const id = entry.data.id;
      if (!isAlreadyExists(err) || typeof id !== 'string') throw err;
      await tasksCollection.getOne(id);
    }
  } else if (entry.action === 'delete') {
    try {
      await tasksCollection.delete(entry.recordId!);
    } catch (err) {
      // Already gone (someone else deleted it): the goal is met. Only with a
      // valid session — an expired one gets 404 for everything.
      if (!(err instanceof ClientResponseError && err.status === 404 && sentValid && pb.authStore.isValid)) throw err;
    }
  } else if (entry.intent?.kind === 'claim') {
    // Claim: only if the task is still unassigned. Someone else's claim throws
    // ClaimConflictError (a refusal: dropped, reverted, reported); mine already
    // is done.
    const fresh = await tasksCollection.getOne(entry.recordId!);
    if (judgeClaim(fresh, entry.intent.member) === 'claim') {
      await tasksCollection.update(entry.recordId!, { assignee: [entry.intent.member] });
    }
  } else if (isLegacyClaim(entry)) {
    // Old-shape claim (queued before claim intents existed): same check.
    const me = (entry.data.assignee as string[])[0];
    const fresh = await tasksCollection.getOne(entry.recordId!);
    if (judgeClaim(fresh, me) === 'claim') await tasksCollection.update(entry.recordId!, { assignee: [me] });
  } else if (entry.intent) {
    // Shared toggle: rebuild from the server's current copy so another
    // member's completion made meanwhile is kept.
    const fresh = await tasksCollection.getOne(entry.recordId!);
    await tasksCollection.update(entry.recordId!, buildTogglePatch(fresh, entry.intent));
  } else if (Array.isArray(entry.data.completed_by)) {
    // Old-shape shared toggle (queued before intents existed).
    const fresh = await tasksCollection.getOne(entry.recordId!);
    await tasksCollection.update(
      entry.recordId!,
      mergeLegacyCompletions(fresh, entry.data.completed_by as { member: string; done_at: string }[]),
    );
  } else {
    await tasksCollection.update(entry.recordId!, entry.data);
  }
}

/**
 * Replay the queue oldest-first until it is empty (entries queued mid-drain
 * included) or something says stop. One drain at a time; a call during a
 * drain joins it, unless that drain's owner has been cancelled — then a fresh
 * one starts once it settles.
 */
export function drainQueue(hooks: DrainHooks): Promise<void> {
  if (authBlocked) return Promise.resolve();
  const running = current;
  if (running) {
    if (running.hooks.shouldStop?.()) return running.promise.then(() => drainQueue(hooks));
    return running.promise.then(() => {
      if (running.authLost !== null && !running.notified.has(hooks)) {
        running.notified.add(hooks);
        hooks.onAuthLost(running.authLost);
      }
    });
  }
  const run: Run = { hooks, authLost: null, notified: new Set(), promise: Promise.resolve() };
  run.promise = drainLoop(hooks, run).finally(() => {
    if (current === run) current = null;
  });
  current = run;
  return run.promise;
}

async function loseAuth(hooks: DrainHooks, run: Run): Promise<void> {
  authBlocked = true;
  run.authLost = entriesFor(await list()).length;
  run.notified.add(hooks);
  hooks.onAuthLost(run.authLost);
}

async function drainLoop(hooks: DrainHooks, run: Run): Promise<void> {
  // Entries stepped over this run (stuck on a server error), and the records
  // they target: later entries for those records must keep waiting behind them.
  const skipped = new Set<string>();
  const blocked = new Set<string>();

  for (;;) {
    // Only the active household's entries: the others wait until it is active again.
    const entries = entriesFor(await list()).filter(
      (e) => !skipped.has(e.id) && !(e.recordId && blocked.has(e.recordId)),
    );
    if (entries.length === 0) return;

    for (const entry of entries) {
      if (hooks.shouldStop?.()) return;
      if (entry.recordId && blocked.has(entry.recordId)) continue;
      if (entry.nextAttemptAt && entry.nextAttemptAt > clock()) {
        // In backoff: leave it, and everything behind it for the same record.
        skipped.add(entry.id);
        if (entry.recordId) blocked.add(entry.recordId);
        continue;
      }
      if (!pb.authStore.isValid) return loseAuth(hooks, run);

      // Was this request sent with a valid session? One sent anonymously and
      // answered after a login must not be judged as if it had been signed.
      const sentValid = pb.authStore.isValid;
      let failure: unknown;
      let failed = false;
      try {
        await replay(entry, sentValid);
      } catch (err) {
        failed = true;
        failure = err;
      }

      if (!failed) {
        try {
          await remove(entry.id);
        } catch (err) {
          // It reached the server; failing to forget it isn't a refusal. Stop
          // and let the next drain try (updates and creates are idempotent).
          console.warn('writeQueue: could not remove a replayed entry', err);
          return;
        }
        continue;
      }

      const verdict = classifyReplayFailure(failure, sentValid && pb.authStore.isValid);
      if (verdict === 'auth') return loseAuth(hooks, run);

      if (verdict === 'retry') {
        const serverError = failure instanceof ClientResponseError && failure.status !== 0 && !failure.isAbort;
        // Offline / aborted: retry forever, later. A server error gets a limit.
        if (!serverError) return;
        const now = clock();
        let recorded;
        try {
          recorded = await recordFailure(entry.id, (row) => {
            const attempts = (row.attempts ?? 0) + 1;
            const firstFailedAt = row.firstFailedAt ?? now;
            return {
              attempts,
              firstFailedAt,
              nextAttemptAt: now + BACKOFF_MS[Math.min(attempts, BACKOFF_MS.length) - 1],
              stuck: row.stuck || attempts > BACKOFF_MS.length || now - firstFailedAt >= STUCK_AFTER_MS,
            };
          });
        } catch {
          return;
        }
        if (!recorded?.after.stuck) return; // backing off: stop, try again later
        if (!recorded.before.stuck) hooks.onStuck?.(recorded.after, failure);
        skipped.add(entry.id);
        if (entry.recordId) blocked.add(entry.recordId);
        continue;
      }

      try {
        await remove(entry.id);
      } catch (err) {
        console.warn('writeQueue: could not remove a refused entry', err);
        return;
      }
      hooks.onRefused(entry, failure);
    }
  }
}
