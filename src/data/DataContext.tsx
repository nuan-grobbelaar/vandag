import { createContext, useContext, useEffect, useState, type ReactNode } from 'react';
import { membersCollection, tasksCollection } from '../pb';
import { useAuth } from '../auth/AuthContext';
import type { Member, Task } from '../types';

/**
 * Single source of truth for the realtime members + tasks lists (§5.2).
 *
 * One subscription and one getFullList per collection for the whole app,
 * held here and shared via context — components must NOT each open their own
 * (that produced N WebSocket subscriptions and inconsistent copies, e.g. the
 * shell's member list lagging the tab bar's). No household filter anywhere:
 * the list/view rules (§4.4) scope both the seed fetch and the realtime feed.
 */
interface DataContextValue {
  members: Member[];
  tasks: Task[];
  loadingMembers: boolean;
  loadingTasks: boolean;
}

const DataContext = createContext<DataContextValue | undefined>(undefined);

export function DataProvider({ children }: { children: ReactNode }) {
  const { isAuthenticated } = useAuth();
  const [members, setMembers] = useState<Member[]>([]);
  const [tasks, setTasks] = useState<Task[]>([]);
  const [loadingMembers, setLoadingMembers] = useState(true);
  const [loadingTasks, setLoadingTasks] = useState(true);

  useEffect(() => {
    // Subscriptions require auth (the rules reference @request.auth); don't
    // fetch/subscribe until logged in, and reset on logout.
    if (!isAuthenticated) {
      setMembers([]);
      setTasks([]);
      setLoadingMembers(true);
      setLoadingTasks(true);
      return;
    }

    let cancelled = false;
    let unsubMembers: (() => void) | undefined;
    let unsubTasks: (() => void) | undefined;

    async function resync() {
      const [memberList, taskList] = await Promise.all([
        membersCollection.getFullList({ sort: 'sort' }),
        tasksCollection.getFullList(),
      ]);
      if (cancelled) return;
      setMembers(memberList);
      setTasks(taskList);
    }

    async function start() {
      await resync();
      if (cancelled) return;
      setLoadingMembers(false);
      setLoadingTasks(false);

      unsubMembers = await membersCollection.subscribe('*', (e) => {
        setMembers((prev) => reconcile(prev, e.action, e.record).sort((a, b) => (a.sort ?? 0) - (b.sort ?? 0)));
      });
      unsubTasks = await tasksCollection.subscribe('*', (e) => {
        setTasks((prev) => reconcile(prev, e.action, e.record));
      });
    }

    function onVisible() {
      if (document.visibilityState === 'visible') resync();
    }

    start();
    window.addEventListener('online', resync);
    document.addEventListener('visibilitychange', onVisible);

    return () => {
      cancelled = true;
      unsubMembers?.();
      unsubTasks?.();
      window.removeEventListener('online', resync);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [isAuthenticated]);

  return (
    <DataContext.Provider value={{ members, tasks, loadingMembers, loadingTasks }}>
      {children}
    </DataContext.Provider>
  );
}

/** Apply a realtime create/update/delete event to an in-memory list. */
function reconcile<T extends { id: string }>(prev: T[], action: string, record: T): T[] {
  if (action === 'create' && !prev.some((r) => r.id === record.id)) return [...prev, record];
  if (action === 'update') return prev.map((r) => (r.id === record.id ? record : r));
  if (action === 'delete') return prev.filter((r) => r.id !== record.id);
  return prev;
}

export function useData(): DataContextValue {
  const ctx = useContext(DataContext);
  if (!ctx) throw new Error('useData must be used within DataProvider');
  return ctx;
}
