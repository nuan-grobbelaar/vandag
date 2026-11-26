import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from 'react';
import { useAuth } from '../auth/AuthContext';
import { useTasks } from './useTasks';
import type { Task } from '../types';

const LAST_SEEN_KEY = 'vandag_updates_last_seen';

interface UpdatesContextValue {
  /** Tasks someone else added, assigned to you or sitting in the inbox, since you last opened /updates. */
  newTasks: Task[];
  /** Marks everything currently new as seen — stamps `lastSeen` to now. */
  markSeen: () => void;
}

const UpdatesContext = createContext<UpdatesContextValue | undefined>(undefined);

/**
 * Drives the header's shaking "Update" link and the /updates feed. `me` is
 * null in kiosk mode — there's no single "you" to compute updates for
 * there, so newTasks stays empty rather than guessing.
 */
export function UpdatesProvider({ children }: { children: ReactNode }) {
  const { me } = useAuth();
  const { tasks } = useTasks();
  const [lastSeen, setLastSeen] = useState(() => Number(localStorage.getItem(LAST_SEEN_KEY)) || 0);

  const newTasks = useMemo(() => {
    if (!me) return [];
    return tasks.filter(
      (t) =>
        t.created_by &&
        t.created_by !== me.id &&
        (t.assignee.includes(me.id) || t.assignee.length === 0) &&
        new Date(t.created).getTime() > lastSeen,
    );
  }, [tasks, me, lastSeen]);

  const markSeen = useCallback(() => {
    const now = Date.now();
    localStorage.setItem(LAST_SEEN_KEY, String(now));
    setLastSeen(now);
  }, []);

  return <UpdatesContext.Provider value={{ newTasks, markSeen }}>{children}</UpdatesContext.Provider>;
}

export function useUpdates(): UpdatesContextValue {
  const ctx = useContext(UpdatesContext);
  if (!ctx) throw new Error('useUpdates must be used within UpdatesProvider');
  return ctx;
}
