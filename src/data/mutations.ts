// createTask, assign/claim, toggleDone (§3.4 flows). Wired in M1.
// Client never sends `household` on create — stamp.pb.js sets it server-side (§4.4).
import { tasksCollection } from '../pb';
import { enqueue, hasPendingFor, type QueueEntry } from './writeQueue';
import { newTaskId } from './taskId';
import { buildTogglePatch, type ToggleIntent } from './sharedToggle';
import { isNetworkFailure } from './networkError';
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
function sendOrQueue<T>(
  entry: Omit<QueueEntry, 'id' | 'queuedAt'>,
  live: () => Promise<T>,
): Promise<SendResult<T>> {
  const run = async (timedOut = false): Promise<SendResult<T>> => {
    if (entry.recordId && (timedOut || (await hasPendingFor(entry.recordId)))) {
      await enqueue(entry);
      return { queued: true };
    }
    try {
      return { queued: false, value: await live() };
    } catch (err) {
      if (!isNetworkFailure(err)) throw err;
      await enqueue(entry);
      return { queued: true };
    }
  };
  return entry.recordId ? serialise(entry.recordId, run) : run();
}

const orNull = <T>(r: SendResult<T>): T | null => (r.queued ? null : r.value);

/** Returns the saved Task, or null if it was queued for later instead (offline). */
export async function createTask(input: NewTaskInput): Promise<Task | null> {
  // Client-chosen id: makes a replayed create idempotent (see taskId.ts).
  const id = newTaskId();
  const data = { ...input, id, status: 'open' as const };
  try {
    return await tasksCollection.create(data);
  } catch (err) {
    if (!isNetworkFailure(err)) throw err;
    await enqueue({ action: 'create', recordId: id, data, label: input.title });
    return null;
  }
}

export async function claim(taskId: TaskId, memberId: MemberId, title?: string): Promise<Task | null> {
  const data = { assignee: [memberId] };
  return orNull(
    await sendOrQueue({ action: 'update', recordId: taskId, data, label: title }, () =>
      tasksCollection.update(taskId, data),
    ),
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
    await sendOrQueue({ action: 'update', recordId: taskId, data: input, label: title ?? input.title }, () =>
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
