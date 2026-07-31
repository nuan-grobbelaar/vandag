// Realtime tasks + filtered selectors (§5.2). Wired in M1: subscribe('*') on
// vandag_tasks, seed via getFullList(), reconcile on create/update/delete.
// No household filter here — server rules + realtime scoping handle that (§4.4).
import type { Task } from '../types';

export function useTasks(): { tasks: Task[]; loading: boolean } {
  return { tasks: [], loading: true };
}
