import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from 'react';
import type { RecordModel } from 'pocketbase';
import { membersCollection, pb, tasksCollection } from '../pb';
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
// Whose cache it is: `<user>:<household>`. Hydrating needs the same scope the
// cache was saved with, so a different user or household never sees it.
const CACHE_SCOPE_KEY = 'vandag_cache_scope';

function cacheScope(userId: string | null | undefined, householdId: string | null | undefined): string {
  return `${userId ?? ''}:${householdId ?? ''}`;
}

/** The cached list, but only when it is this user's, for this household. With no household known nothing is shown. */
function loadScopedCache<T>(key: string, scope: string, householdId: string | null): T[] {
  if (!householdId) return [];
  try {
    if (localStorage.getItem(CACHE_SCOPE_KEY) !== scope) return [];
  } catch {
    return [];
  }
  return loadCache<T>(key);
}

/** Safety-net full resync while the tab is visible (half-open streams raise no error). */
const RESYNC_INTERVAL_MS = 5 * 60 * 1000;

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
 * shell's member list lagging the tab bar's). An account can be in several
 * households, so everything here is scoped to the active one
 * (docs/tui-design.md §11.10): the list calls filter on `household`, and
 * records and realtime events of another household are dropped client-side
 * (the server sends an account the events of all its households).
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
  const { isAuthenticated, ready, householdId, userId } = useAuth();
  const scope = cacheScope(userId, householdId);
  // Hydrated from the last-synced cache (M5) once the household is known (see
  // the effect below), so another household's cached data is never shown.
  const [members, setMembers] = useState<Member[]>([]);
  const [tasks, setTasks] = useState<Task[]>([]);
  const [loadingMembers, setLoadingMembers] = useState(true);
  const [loadingTasks, setLoadingTasks] = useState(true);
  const [offline, setOffline] = useState(false);
  // The household the lists were last loaded for: until it is the active one, we are loading.
  const [loadedFor, setLoadedFor] = useState<string | null | undefined>(undefined);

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
      setLoadedFor(undefined);
      return;
    }
    // Signed in, but which household is not known yet: wait, never fetch unscoped.
    if (!ready) return;

    // `householdId` null = none could be resolved (an account with no member,
    // or offline on a very first load): behaves as before several households.
    const inHousehold = <T extends { household?: string }>(r: T) => !householdId || r.household === householdId;
    const filter = householdId ? pb.filter('household = {:id}', { id: householdId }) : undefined;
    // A different household (or first start): drop what the old one left in memory.
    setMembers(loadScopedCache<Member>(MEMBERS_CACHE_KEY, scope, householdId).filter(inHousehold));
    setTasks(loadScopedCache<Task>(TASKS_CACHE_KEY, scope, householdId).filter(inHousehold));
    setLoadedFor(undefined);
    setLoadingMembers(true);
    setLoadingTasks(true);

    let cancelled = false;
    const unsubs: Array<() => void | Promise<void>> = [];
    const timers = new Set<ReturnType<typeof setTimeout>>();

    // ---- resync ---------------------------------------------------------
    // A full reload replaces the base lists. The offline write queue is NOT
    // part of them: useTasks overlays pending ops on top at read time, so a
    // replacement here can't drop or overwrite queued work.
    //
    // Realtime events can land while a reload is in flight; the reload's
    // snapshot may predate them. Ids touched by an event during the fetch
    // keep the event's outcome (the copy we hold, or deletion) instead.
    type Touch = 'present' | 'deleted';
    let fetching = false;
    let touchedMembers = new Map<string, Touch>();
    let touchedTasks = new Map<string, Touch>();
    let running = false;
    let rerun = false;
    let resyncTimer: ReturnType<typeof setTimeout> | undefined;

    async function resync() {
      if (running) {
        rerun = true; // one more pass after the current one, never in parallel
        return;
      }
      running = true;
      try {
        do {
          rerun = false;
          fetching = true;
          touchedMembers = new Map();
          touchedTasks = new Map();
          try {
            const [memberList, taskList] = await Promise.all([
              membersCollection.getFullList({ sort: 'sort', filter }),
              tasksCollection.getFullList({ filter }),
            ]);
            fetching = false;
            if (cancelled) return;
            const tm = touchedMembers;
            const tt = touchedTasks;
            setMembers((prev) => sortMembers(mergeResync(prev, memberList.filter(inHousehold), tm)));
            setTasks((prev) => mergeResync(prev, taskList.filter(inHousehold), tt));
            setOffline(false);
          } catch {
            fetching = false;
            // §5.3, updated for M5: last-synced data still shows (from the
            // cache-hydrated initial state, or whatever's already in memory) —
            // this just flags it as possibly stale, it doesn't blank the screen.
            if (!cancelled) setOffline(true);
          }
        } while (rerun && !cancelled);
      } finally {
        running = false;
        fetching = false;
      }
    }

    /** Debounced resync: bursts (reconnect + visibility + online) become one reload. */
    function requestResync(delayMs = 500) {
      if (cancelled || resyncTimer !== undefined) return;
      resyncTimer = setTimeout(() => {
        resyncTimer = undefined;
        void resync();
      }, delayMs);
      timers.add(resyncTimer);
    }

    // ---- realtime -------------------------------------------------------
    // The SDK only auto-reconnects after a first successful connect; a first
    // connect that fails rejects subscribe() and leaves the stream down. So
    // the setup is retried with backoff until it works, and every successful
    // (re)connect after the first reloads, since events were missed while it
    // was down. `PB_CONNECT` fires after each successful (re)connect once the
    // subscriptions are re-sent.
    const rt = pb.realtime;
    let connects = 0;
    let everFailed = false;
    let wakeRetry: (() => void) | undefined;

    function onConnect() {
      if (cancelled) return;
      connects++;
      // The very first connect follows a fresh load, so nothing was missed —
      // unless earlier attempts failed, in which case the gap is real.
      if (connects > 1 || everFailed) requestResync();
    }

    function onMemberEvent(e: { action: string; record: Member & RecordModel }) {
      if (cancelled || !inHousehold(e.record)) return;
      if (fetching) touchedMembers.set(e.record.id, e.action === 'delete' ? 'deleted' : 'present');
      setOffline(false);
      setMembers((prev) => sortMembers(reconcile(prev, e.action, e.record)));
    }

    function onTaskEvent(e: { action: string; record: Task & RecordModel }) {
      if (cancelled || !inHousehold(e.record)) return;
      if (fetching) touchedTasks.set(e.record.id, e.action === 'delete' ? 'deleted' : 'present');
      setOffline(false);
      setTasks((prev) => reconcile(prev, e.action, e.record));
    }

    async function connectRealtime() {
      let delay = 1000;
      while (!cancelled) {
        try {
          unsubs.push(await rt.subscribe('PB_CONNECT', onConnect));
          unsubs.push(await membersCollection.subscribe('*', onMemberEvent));
          unsubs.push(await tasksCollection.subscribe('*', onTaskEvent));
          // If the SDK was already connected (it reconnected on its own between
          // our attempts), subscribe() doesn't fire PB_CONNECT, so cover the gap.
          if (everFailed) requestResync();
          return; // if cancelled meanwhile, start() unsubscribes what was pushed
        } catch {
          if (cancelled) return;
          everFailed = true;
          // A failed subscribe leaves its listener registered in the SDK;
          // clear this app's topics (DataProvider is their only user) so the
          // retry doesn't stack duplicates.
          await Promise.allSettled([
            rt.unsubscribe('PB_CONNECT'),
            membersCollection.unsubscribe('*'),
            tasksCollection.unsubscribe('*'),
          ]);
          unsubs.length = 0;
          await new Promise<void>((resolve) => {
            const t = setTimeout(done, delay);
            timers.add(t);
            wakeRetry = done;
            function done() {
              clearTimeout(t);
              timers.delete(t);
              wakeRetry = undefined;
              resolve();
            }
          });
          delay = Math.min(delay * 2, 30_000);
        }
      }
    }

    // A dropped stream the SDK is reconnecting: probe the server now so the
    // offline marker comes on promptly (the reload on reconnect is separate).
    // `activeSubscriptions.length === 0` means we unsubscribed on purpose.
    const previousOnDisconnect = rt.onDisconnect;
    const ourOnDisconnect = (active: string[]) => {
      if (active.length > 0) requestResync(1000);
    };
    rt.onDisconnect = ourOnDisconnect;

    // ---- start ----------------------------------------------------------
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
      setLoadedFor(householdId);
      await connectRealtime();
      // StrictMode / fast unmount: cleanup may have run while subscribing.
      if (cancelled) await Promise.allSettled(unsubs.splice(0).map((u) => u()));
    }

    // ---- safety nets (half-open streams, missed events) ------------------
    // An EventSource can sit "open" on a dead connection with no error ever
    // raised, so also reload when the tab comes back and every 5 minutes
    // while it's visible.
    function onVisible() {
      if (document.visibilityState === 'visible') requestResync(300);
    }
    function onOnline() {
      requestResync(300);
      wakeRetry?.(); // connectivity is back: retry a failed realtime setup now
    }
    const periodic = setInterval(() => {
      if (document.visibilityState === 'visible') requestResync(0);
    }, RESYNC_INTERVAL_MS);

    void start();
    window.addEventListener('online', onOnline);
    document.addEventListener('visibilitychange', onVisible);

    return () => {
      cancelled = true;
      for (const t of timers) clearTimeout(t);
      timers.clear();
      clearInterval(periodic);
      window.removeEventListener('online', onOnline);
      document.removeEventListener('visibilitychange', onVisible);
      if (rt.onDisconnect === ourOnDisconnect) rt.onDisconnect = previousOnDisconnect;
      wakeRetry?.();
      void Promise.allSettled(unsubs.splice(0).map((u) => u()));
    };
  }, [isAuthenticated, ready, householdId, scope]);

  // Persist what's on screen (M5 read cache). Not while logged out / still
  // loading, so the cache is never overwritten with the empty initial state.
  useEffect(() => {
    if (!isAuthenticated || loadingMembers || loadingTasks) return;
    if (loadedFor !== householdId) return; // the lists still belong to the household we left
    try {
      localStorage.setItem(CACHE_SCOPE_KEY, scope);
    } catch {
      // see saveCache
    }
    saveCache(MEMBERS_CACHE_KEY, members);
    saveCache(TASKS_CACHE_KEY, tasks);
  }, [isAuthenticated, loadingMembers, loadingTasks, loadedFor, householdId, scope, members, tasks]);

  // For the one commit between a switch and the effect that clears the lists,
  // the old household's records must not show: filter at render too.
  const shownMembers = useMemo(() => (householdId ? members.filter((m) => m.household === householdId) : members), [members, householdId]);
  const shownTasks = useMemo(() => (householdId ? tasks.filter((t) => t.household === householdId) : tasks), [tasks, householdId]);
  const switching = loadedFor !== householdId;

  return (
    <DataContext.Provider
      value={{ members: shownMembers, tasks: shownTasks, loadingMembers: loadingMembers || switching, loadingTasks: loadingTasks || switching, offline }}
    >
      {children}
    </DataContext.Provider>
  );
}

function sortMembers(list: Member[]): Member[] {
  return [...list].sort((a, b) => (a.sort ?? 0) - (b.sort ?? 0));
}

/**
 * Replace the base list with a full reload, except for ids a realtime event
 * touched while the reload was in flight: the snapshot may predate that
 * event, so the event's outcome (our current copy, or deletion) wins.
 */
function mergeResync<T extends { id: string }>(prev: T[], fetched: T[], touched: Map<string, 'present' | 'deleted'>): T[] {
  if (touched.size === 0) return fetched;
  const held = new Map(prev.map((r) => [r.id, r]));
  const out: T[] = [];
  const seen = new Set<string>();
  for (const r of fetched) {
    seen.add(r.id);
    const t = touched.get(r.id);
    if (t === 'deleted') continue;
    out.push(t === 'present' ? (held.get(r.id) ?? r) : r);
  }
  for (const [id, t] of touched) {
    if (t === 'present' && !seen.has(id) && held.has(id)) out.push(held.get(id)!); // created during the fetch
  }
  return out;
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
