import { useData } from './DataContext';
import type { Task } from '../types';

/**
 * Realtime tasks list (§5.2), read from the shared DataProvider store —
 * see DataContext.tsx for the single subscription behind this. Per-member
 * and inbox selectors are applied by callers (dayBucketing.ts, InboxView).
 */
export function useTasks(): { tasks: Task[]; loading: boolean; offline: boolean } {
  const { tasks, loadingTasks, offline } = useData();
  return { tasks, loading: loadingTasks, offline };
}
