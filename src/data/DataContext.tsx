import { createContext, useContext, useEffect, useState, type ReactNode } from 'react';
import { membersCollection, tasksCollection } from '../pb';
import { useAuth } from '../auth/AuthContext';
import type { Member, Task } from '../types';

// M5 read cache: last-synced members/tasks persisted to localStorage so a
// cold reload with no connectivity shows *something* instead of the M3
// "no data yet" placeholder. Dataset is tiny (§5.2), so localStorage is
// plenty — no need for IndexedDB just for this half (that's reserved for
// the write queue in mutations.ts, which needs to survive being closed
// entirely, not just a single reload).
const MEMBERS_CACHE_KEY = 'vandag_cache_members';
const TASKS_CACHE_KEY = 'vandag_cache_tasks';

function loadCache<T>(key: string): T[] {
  try {
    const raw = localStorage.getItem(key);
    return raw ? (JSON.parse(raw) as T[]) : [];
  } catch {
    return [];
  }
}

function saveCache<T>(key: string, value: T[]): void {
  try {
    localStorage.setItem(key, JSON.stringify(value));
  } catch {
    // Safari private browsing, quota exceeded, etc. — cache is a nicety,
    // not load-bearing, so just skip persisting this time.
  }
}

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
  /** The last resync attempt failed (e.g. no connectivity) — data shown may be stale/empty (§5.3). */
  offline: boolean;
}

const DataContext = createContext<DataContextValue | undefined>(undefined);

export function DataProvider({ children }: { children: ReactNode }) {
  const { isAuthenticated } = useAuth();
  // Hydrate from the last-synced cache immediately (M5) — App.tsx already
  // gates rendering behind isAuthenticated/ready, so there's no risk of
  // flashing another household's cached data before auth resolves.
  const [members, setMembers] = useState<Member[]>(() => loadCache<Member>(MEMBERS_CACHE_KEY));
  const [tasks, setTasks] = useState<Task[]>(() => loadCache<Task>(TASKS_CACHE_KEY));
  const [loadingMembers, setLoadingMembers] = useState(true);
  const [loadingTasks, setLoadingTasks] = useState(true);
  const [offline, setOffline] = useState(false);

  useEffect(() => {
    // Subscriptions require auth (the rules reference @request.auth); don't
    // fetch/subscribe until logged in, and reset on logout. Also clear the
    // cache on logout — a different household could log in next on the same
    // device, and shouldn't see the previous one's cached data even briefly.
    if (!isAuthenticated) {
      setMembers([]);
      setTasks([]);
      setLoadingMembers(true);
      setLoadingTasks(true);
      saveCache(MEMBERS_CACHE_KEY, []);
      saveCache(TASKS_CACHE_KEY, []);
      return;
    }

    let cancelled = false;
    let unsubMembers: (() => void) | undefined;
    let unsubTasks: (() => void) | undefined;

    async function resync() {
      try {
        const [memberList, taskList] = await Promise.all([
          membersCollection.getFullList({ sort: 'sort' }),
          tasksCollection.getFullList(),
        ]);
        if (cancelled) return;
        setMembers(memberList);
        setTasks(taskList);
        setOffline(false);
        saveCache(MEMBERS_CACHE_KEY, memberList);
        saveCache(TASKS_CACHE_KEY, taskList);
      } catch {
        // §5.3, updated for M5: last-synced data still shows (from the
        // cache-hydrated initial state, or whatever's already in memory) —
        // this just flags it as possibly stale, it doesn't blank the screen.
        if (!cancelled) setOffline(true);
      }
    }

    async function start() {
      // resync() never throws — even if the very first fetch fails (cold
      // start offline), loading still clears and, critically, the realtime
      // subscriptions below still get established so updates work as soon
      // as connectivity returns (previously a failed first fetch skipped
      // subscribing entirely, silently killing realtime for the session).
      await resync();
      if (cancelled) return;
      setLoadingMembers(false);
      setLoadingTasks(false);

      unsubMembers = await membersCollection.subscribe('*', (e) => {
        setOffline(false);
        setMembers((prev) => reconcile(prev, e.action, e.record).sort((a, b) => (a.sort ?? 0) - (b.sort ?? 0)));
      });
      unsubTasks = await tasksCollection.subscribe('*', (e) => {
        setOffline(false);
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
    <DataContext.Provider value={{ members, tasks, loadingMembers, loadingTasks, offline }}>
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
