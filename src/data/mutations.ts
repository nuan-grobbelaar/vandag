// createTask, assign/claim, toggleDone (§3.4 flows). Wired in M1.
// Client never sends `household` on create — stamp.pb.js sets it server-side (§4.4).
import { tasksCollection } from '../pb';
import { enqueue } from './writeQueue';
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

/** Returns the saved Task, or null if it was queued for later instead (offline). */
export async function createTask(input: NewTaskInput): Promise<Task | null> {
  const data = { ...input, status: 'open' as const };
  try {
    return await tasksCollection.create(data);
  } catch (err) {
    if (!isNetworkFailure(err)) throw err;
    await enqueue({ action: 'create', data });
    return null;
  }
}

export async function claim(taskId: TaskId, memberId: MemberId): Promise<Task | null> {
  const data = { assignee: [memberId] };
  try {
    return await tasksCollection.update(taskId, data);
  } catch (err) {
    if (!isNetworkFailure(err)) throw err;
    await enqueue({ action: 'update', recordId: taskId, data });
    return null;
  }
}

export async function toggleDone(taskId: TaskId, done: boolean): Promise<Task | null> {
  const data = {
    status: done ? 'done' : 'open',
    done_at: done ? new Date().toISOString() : null,
  };
  try {
    return await tasksCollection.update(taskId, data);
  } catch (err) {
    if (!isNetworkFailure(err)) throw err;
    await enqueue({ action: 'update', recordId: taskId, data });
    return null;
  }
}

/**
 * Toggles done for one specific assignee of a multi-assign task
 * (`task.assignee.length > 1`) — or falls back to the plain `toggleDone`
 * unchanged for a single-assignee task, so every existing call site works
 * for both without branching itself. `status`/`done_at` on the task are
 * kept as a derived "done by everyone" flag: PATCHed alongside
 * `completed_by` here, not by a server-side hook — see docs/HANDOFF.md.
 */
export async function toggleTaskDoneFor(task: Task, memberId: MemberId, done: boolean): Promise<Task | null> {
  if (task.assignee.length <= 1) {
    return toggleDone(task.id, done);
  }

  const completedBy = (task.completed_by ?? []).filter((c) => c.member !== memberId);
  if (done) completedBy.push({ member: memberId, done_at: new Date().toISOString() });
  const allDone = task.assignee.every((id) => completedBy.some((c) => c.member === id));

  const data = {
    completed_by: completedBy,
    status: allDone ? ('done' as const) : ('open' as const),
    done_at: allDone ? new Date().toISOString() : null,
  };
  try {
    return await tasksCollection.update(task.id, data);
  } catch (err) {
    if (!isNetworkFailure(err)) throw err;
    await enqueue({ action: 'update', recordId: task.id, data });
    return null;
  }
}

/** Returns the saved Task, or null if it was queued for later instead (offline). */
export async function updateTask(taskId: TaskId, input: TaskEditInput): Promise<Task | null> {
  try {
    return await tasksCollection.update(taskId, input);
  } catch (err) {
    if (!isNetworkFailure(err)) throw err;
    await enqueue({ action: 'update', recordId: taskId, data: input });
    return null;
  }
}

/** Returns true if deleted immediately, false if queued for later instead (offline). */
export async function deleteTask(taskId: TaskId): Promise<boolean> {
  try {
    await tasksCollection.delete(taskId);
    return true;
  } catch (err) {
    if (!isNetworkFailure(err)) throw err;
    await enqueue({ action: 'delete', recordId: taskId, data: {} });
    return false;
  }
}
