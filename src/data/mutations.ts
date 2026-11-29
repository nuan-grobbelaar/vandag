// createTask, assign/claim, toggleDone (§3.4 flows). Wired in M1.
// A create carries the active household (queueScope.ts): stamp.pb.js requires it when the account
// has several memberships and checks it always (docs/tui-design.md §11.9.1).
import { tasksCollection } from '../pb';
import { enqueue, hasPendingFor, type QueueEntry } from './writeQueue';
import { writeScope } from './queueScope';
import { newTaskId } from './taskId';
import { buildTogglePatch, type ClaimIntent, type ToggleIntent } from './sharedToggle';
import { judgeClaim } from './claim';
import { isAlreadyExists, isNetworkFailure } from './networkError';
import type { MemberId, NewTaskInput, Task, TaskId } from '../types';

/** Fields editable from the task detail page. */
export type TaskEditInput = Partial<
  Pick<Task, 'title' | 'notes' | 'assignee' | 'due' | 'all_day'>
>;

// M5: a network failure specifically (see isNetworkFailure) gets queued
// instead of thrown; any other failure still throws exactly as before M5,
// so it keeps surfacing through the existing retry toast (ToastContext)
// unchanged for every existing caller.

type SendResult<T> = { queued: true } | { queued: false; value: T };

// Writes to one record run one at a time, in call order. Without this, a
// write that is still in flight (not queued yet, so invisible to
// hasPendingFor) can be overtaken by a later one, then fail offline and be
// queued *behind* it — replay would then put the older change over the newer.
const chains = new Map<string, Promise<unknown>>();

/** A write that hasn't settled after this long stops holding up later writes to its record. */
export const SERIALISE_TIMEOUT_MS = 30_000;

/**
 * `fn` gets `timedOut`: true when the earlier write was still unsettled after
 * SERIALISE_TIMEOUT_MS (a hung fetch). It can't be known to be finished, so
 * the caller queues instead of sending live.
 */
function serialise<T>(key: string, fn: (timedOut: boolean) => Promise<T>): Promise<T> {
  const prev = chains.get(key);
  let timedOut = false;
  let wait: Promise<unknown> = Promise.resolve();
  if (prev) {
    wait = new Promise((resolve) => {
      const timer = setTimeout(() => {
        timedOut = true;
        resolve(undefined);
      }, SERIALISE_TIMEOUT_MS);
      void prev.then(() => {
        clearTimeout(timer);
        resolve(undefined);
      });
    });
  }
  const run = wait.then(() => fn(timedOut));
  const tail = run.then(
    () => undefined,
    () => undefined,
  );
  chains.set(key, tail);
  void tail.then(() => {
    if (chains.get(key) === tail) chains.delete(key);
  });
  return run;
}

/**
 * Run a write live, or queue it. Two reasons to queue: the network is down
 * (isNetworkFailure), or the record already has an older queued write — a
 * direct write would reach the server first and the queued patch would then
 * overwrite it when the queue drains, so it goes in behind it instead.
 * Per-record serialisation (above) makes that check see every earlier write.
 */
async function sendOrQueue<T>(
  entry: Omit<QueueEntry, 'id' | 'queuedAt'>,
  live: () => Promise<T>,
): Promise<SendResult<T>> {
  // Read once, now: the household may be switched while this write waits or is
  // in flight, and it must be queued for the one it was made in. Refuses
  // (NoHouseholdError) when none is known, so no entry exists without one.
  const scope = writeScope();
  const run = async (timedOut = false): Promise<SendResult<T>> => {
    if (entry.recordId && (timedOut || (await hasPendingFor(entry.recordId)))) {
      await enqueueHere(entry, scope);
      return { queued: true };
    }
    try {
      return { queued: false, value: await live() };
    } catch (err) {
      if (!isNetworkFailure(err)) throw err;
      await enqueueHere(entry, scope);
      return { queued: true };
    }
  };
  return entry.recordId ? serialise(entry.recordId, run) : run();
}

/** Queue an entry, marked with the household and user it was made for. */
const enqueueHere = (entry: Omit<QueueEntry, 'id' | 'queuedAt'>, scope: { household: string; owner: string | null }) =>
  enqueue({ ...entry, household: scope.household, ...(scope.owner ? { owner: scope.owner } : {}) });

const orNull = <T>(r: SendResult<T>): T | null => (r.queued ? null : r.value);

/**
 * Returns the saved Task, or null if it was queued for later instead (offline).
 *
 * `id` is the client-chosen record id. A caller that may retry the same create
 * (the new-task form after a 5xx) passes the same id every time: if an earlier
 * attempt actually committed, the retry is answered "id not unique" and the
 * existing record is returned instead of a duplicate being made.
 */
export async function createTask(input: NewTaskInput, id: string = newTaskId()): Promise<Task | null> {
  const scope = writeScope(); // once, before any await (see sendOrQueue)
  const data = { ...input, id, status: 'open' as const, household: scope.household };
  const queue = async () => {
    await enqueueHere({ action: 'create', recordId: id, data, label: input.title }, scope);
    return null;
  };
  try {
    return await tasksCollection.create(data);
  } catch (err) {
    if (isNetworkFailure(err)) return queue();
    if (!isAlreadyExists(err)) throw err;
    // An earlier attempt with this id reached the server: adopt that record.
    try {
      return await adoptWithEdits(await tasksCollection.getOne(id), data);
    } catch (getErr) {
      if (isNetworkFailure(getErr)) return queue(); // replay will adopt it
      throw getErr;
    }
  }
}

/** Treat null, '', [] and undefined alike: PocketBase returns '' / [] for fields the client sent as null. */
const emptyToNull = (v: unknown) => (v === undefined || v === '' || (Array.isArray(v) && v.length === 0) ? null : v);

function sameValue(key: string, a: unknown, b: unknown): boolean {
  a = emptyToNull(a);
  b = emptyToNull(b);
  // PocketBase stores dates as "2026-01-01 10:00:00.000Z"; the client sends ISO.
  if (key === 'due' && typeof a === 'string' && typeof b === 'string') return Date.parse(a) === Date.parse(b);
  return JSON.stringify(a) === JSON.stringify(b);
}

/**
 * The record already existed (an earlier attempt committed). If the form was
 * edited before this retry, the saved copy is stale: PATCH the differing
 * fields on, through the normal update path (queued if offline).
 */
async function adoptWithEdits(saved: Task, sent: Record<string, unknown>): Promise<Task> {
  const patch: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(sent)) {
    if (key === 'id' || key === 'household' || value === undefined) continue; // a household is never patched on
    if (!sameValue(key, (saved as unknown as Record<string, unknown>)[key], value)) patch[key] = value;
  }
  if (Object.keys(patch).length === 0) return saved;
  const updated = await updateTask(saved.id, patch as TaskEditInput, saved.title);
  return updated ?? ({ ...saved, ...patch } as Task); // queued: it will sync; show what was asked for
}

/**
 * Claim an unassigned task. The live path GETs the task first and throws
 * ClaimConflictError if another member holds it (already mine: returns it
 * untouched). Queued, it is stored as a claim intent and checked again at
 * replay against the server's copy then.
 */
export async function claim(taskId: TaskId, memberId: MemberId, title?: string): Promise<Task | null> {
  const data = { assignee: [memberId] };
  const intent: ClaimIntent = { kind: 'claim', member: memberId };
  return orNull(
    await sendOrQueue({ action: 'update', recordId: taskId, data, intent, label: title }, async () => {
      const fresh = await tasksCollection.getOne(taskId);
      if (judgeClaim(fresh, memberId) === 'mine') return fresh;
      return tasksCollection.update(taskId, data);
    }),
  );
}

export async function toggleDone(taskId: TaskId, done: boolean, title?: string): Promise<Task | null> {
  const data = {
    status: done ? 'done' : 'open',
    done_at: done ? new Date().toISOString() : null,
  };
  return orNull(
    await sendOrQueue({ action: 'update', recordId: taskId, data, label: title }, () =>
      tasksCollection.update(taskId, data),
    ),
  );
}

/**
 * Toggles done for one specific assignee of a multi-assign task
 * (`task.assignee.length > 1`) — or falls back to the plain `toggleDone`
 * unchanged for a single-assignee task, so every existing call site works
 * for both without branching itself. `status`/`done_at` on the task are
 * kept as a derived "done by everyone" flag: PATCHed alongside
 * `completed_by` here, not by a server-side hook — see docs/HANDOFF.md.
 *
 * The patch is built from the server's current record (a fresh GET), never
 * from local state, so it can't wipe another member's completion. Queued, it
 * is stored as an intent and rebuilt from a fresh GET at replay time too;
 * the `data` stored beside it only feeds the optimistic overlay.
 */
export async function toggleTaskDoneFor(task: Task, memberId: MemberId, done: boolean): Promise<Task | null> {
  if (task.assignee.length <= 1) {
    return toggleDone(task.id, done, task.title);
  }

  const intent: ToggleIntent = { kind: 'toggle', member: memberId, done, at: new Date().toISOString() };
  return orNull(
    await sendOrQueue(
      {
        action: 'update',
        recordId: task.id,
        data: buildTogglePatch(task, intent),
        intent,
        label: task.title,
      },
      async () => {
        const fresh = await tasksCollection.getOne(task.id);
        return tasksCollection.update(task.id, buildTogglePatch(fresh, intent));
      },
    ),
  );
}

/** Returns the saved Task, or null if it was queued for later instead (offline). */
export async function updateTask(taskId: TaskId, input: TaskEditInput, title?: string): Promise<Task | null> {
  return orNull(
    await sendOrQueue({ action: 'update', recordId: taskId, data: input, plainEdit: true, label: title ?? input.title }, () =>
      tasksCollection.update(taskId, input),
    ),
  );
}

/** Returns true if deleted immediately, false if queued for later instead (offline). */
export async function deleteTask(taskId: TaskId, title?: string): Promise<boolean> {
  const r = await sendOrQueue({ action: 'delete', recordId: taskId, data: {}, label: title }, () =>
    tasksCollection.delete(taskId),
  );
  return !r.queued;
}
