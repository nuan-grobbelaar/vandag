// createTask, assign/claim, toggleDone (§3.4 flows). Wired in M1.
// Client never sends `household` on create — stamp.pb.js sets it server-side (§4.4).
import { tasksCollection } from '../pb';
import type { MemberId, NewTaskInput, TaskId } from '../types';

export async function createTask(input: NewTaskInput) {
  return tasksCollection.create({ ...input, status: 'open' });
}

export async function claim(taskId: TaskId, memberId: MemberId) {
  return tasksCollection.update(taskId, { assignee: memberId });
}

export async function toggleDone(taskId: TaskId, done: boolean) {
  return tasksCollection.update(taskId, {
    status: done ? 'done' : 'open',
    done_at: done ? new Date().toISOString() : null,
  });
}
