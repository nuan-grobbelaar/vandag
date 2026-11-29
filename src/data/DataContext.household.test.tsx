// DataProvider scoped to the active household (docs/tui-design.md §11.10.3).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';

const f = vi.hoisted(() => ({
  taskListeners: [] as Array<(e: unknown) => void>,
  memberListeners: [] as Array<(e: unknown) => void>,
  taskCalls: [] as Array<{ filter?: string }>,
  memberCalls: [] as Array<{ filter?: string }>,
  // what the server sends: everything, whatever the filter says (it sends all of an account's households' events)
  tasks: [] as Array<{ id: string; household: string; title: string }>,
  members: [] as Array<{ id: string; household: string; name: string; sort: number }>,
  auth: { ready: true, householdId: 'h1' as string | null, userId: 'u1' as string | null },
  failFetch: false,
}));

vi.mock('../pb', () => {
  const rt = {
    onDisconnect: undefined as unknown,
    subscribe: vi.fn(async () => async () => {}),
    unsubscribe: vi.fn(async () => {}),
  };
  const tasksCollection = {
    getFullList: vi.fn(async (o: { filter?: string }) => {
      f.taskCalls.push(o);
      if (f.failFetch) throw new Error('offline');
      return f.tasks;
    }),
    subscribe: vi.fn(async (_t: string, cb: (e: unknown) => void) => {
      f.taskListeners.push(cb);
      return async () => {
        f.taskListeners = f.taskListeners.filter((l) => l !== cb);
      };
    }),
    unsubscribe: vi.fn(async () => {}),
  };
  const membersCollection = {
    getFullList: vi.fn(async (o: { filter?: string }) => {
      f.memberCalls.push(o);
      if (f.failFetch) throw new Error('offline');
      return f.members;
    }),
    subscribe: vi.fn(async (_t: string, cb: (e: unknown) => void) => {
      f.memberListeners.push(cb);
      return async () => {
        f.memberListeners = f.memberListeners.filter((l) => l !== cb);
      };
    }),
    unsubscribe: vi.fn(async () => {}),
  };
  const filter = (q: string, p: Record<string, string>) => q.replace(/\{:(\w+)\}/g, (_m, k) => `"${p[k]}"`);
  return { pb: { realtime: rt, filter, authStore: { isValid: true, onChange: () => () => {} } }, tasksCollection, membersCollection };
});
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ isAuthenticated: true, ready: f.auth.ready, householdId: f.auth.householdId, userId: f.auth.userId }),
}));

import { DataProvider, useData } from './DataContext';

const wrapper = ({ children }: { children: ReactNode }) => <DataProvider>{children}</DataProvider>;

beforeEach(() => {
  f.taskListeners = [];
  f.memberListeners = [];
  f.taskCalls = [];
  f.memberCalls = [];
  f.auth = { ready: true, householdId: 'h1', userId: 'u1' };
  f.failFetch = false;
  f.tasks = [
    { id: 't1', household: 'h1', title: 'Mine' },
    { id: 't2', household: 'h2', title: 'Other household' },
  ];
  f.members = [
    { id: 'm1', household: 'h1', name: 'Alex', sort: 1 },
    { id: 'm2', household: 'h2', name: 'Alex at work', sort: 1 },
  ];
  localStorage.clear();
});
afterEach(cleanup);

describe('DataProvider with a household', () => {
  it('filters both list calls on the household and drops other households records', async () => {
    const { result } = renderHook(() => useData(), { wrapper });
    await waitFor(() => expect(result.current.loadingTasks).toBe(false));
    expect(f.taskCalls[0].filter).toBe('household = "h1"');
    expect(f.memberCalls[0].filter).toBe('household = "h1"');
    expect(result.current.tasks.map((t) => t.id)).toEqual(['t1']);
    expect(result.current.members.map((m) => m.id)).toEqual(['m1']);
  });

  it('ignores realtime events of another household (create, update and delete)', async () => {
    const { result } = renderHook(() => useData(), { wrapper });
    await waitFor(() => expect(f.taskListeners.length).toBe(1));
    await waitFor(() => expect(f.memberListeners.length).toBe(1));
    act(() => {
      f.taskListeners[0]({ action: 'create', record: { id: 't9', household: 'h2', title: 'Elsewhere' } });
      f.taskListeners[0]({ action: 'delete', record: { id: 't1', household: 'h2', title: 'x' } }); // same id, wrong household
      f.memberListeners[0]({ action: 'create', record: { id: 'm9', household: 'h2', name: 'Stranger', sort: 2 } });
    });
    expect(result.current.tasks.map((t) => t.id)).toEqual(['t1']);
    expect(result.current.members.map((m) => m.id)).toEqual(['m1']);
    act(() => {
      f.taskListeners[0]({ action: 'create', record: { id: 't3', household: 'h1', title: 'Added here' } });
      f.memberListeners[0]({ action: 'create', record: { id: 'm3', household: 'h1', name: 'Kim', sort: 2 } });
    });
    expect(result.current.tasks.map((t) => t.id)).toEqual(['t1', 't3']);
    expect(result.current.members.map((m) => m.id)).toEqual(['m1', 'm3']);
  });

  it('switching clears the old household, refetches scoped to the new one, and resubscribes', async () => {
    const { result, rerender } = renderHook(() => useData(), { wrapper });
    await waitFor(() => expect(result.current.tasks.map((t) => t.id)).toEqual(['t1']));
    await waitFor(() => expect(f.taskListeners.length).toBe(1));
    const oldListener = f.taskListeners[0];

    f.auth = { ready: true, householdId: 'h2', userId: 'u1' };
    rerender();
    await waitFor(() => expect(result.current.tasks.map((t) => t.id)).toEqual(['t2']));
    expect(result.current.members.map((m) => m.id)).toEqual(['m2']);
    expect(f.taskCalls.at(-1)?.filter).toBe('household = "h2"');
    await waitFor(() => expect(f.taskListeners.length).toBe(1));
    expect(f.taskListeners[0]).not.toBe(oldListener); // the old subscription was dropped

    // an event for the household we left no longer reaches the lists
    act(() => oldListener({ action: 'create', record: { id: 't7', household: 'h1', title: 'Late' } }));
    expect(result.current.tasks.map((t) => t.id)).toEqual(['t2']);

    // the cache now holds the new household's records only
    await waitFor(() => expect(JSON.parse(localStorage.getItem('vandag_cache_tasks') ?? '[]').map((t: { id: string }) => t.id)).toEqual(['t2']));
  });

  const seedCache = (scope: string) => {
    localStorage.setItem('vandag_cache_tasks', JSON.stringify([f.tasks[0], f.tasks[1]]));
    localStorage.setItem('vandag_cache_members', JSON.stringify(f.members));
    localStorage.setItem('vandag_cache_scope', scope);
  };

  it('hydrates from a cache of this user and household only, never another household', async () => {
    seedCache('u1:h2');
    f.auth = { ready: true, householdId: 'h2', userId: 'u1' };
    f.failFetch = true; // offline: what shows is the cache
    const { result } = renderHook(() => useData(), { wrapper });
    await waitFor(() => expect(result.current.offline).toBe(true));
    expect(result.current.tasks.map((t) => t.id)).toEqual(['t2']);
    expect(result.current.members.map((m) => m.id)).toEqual(['m2']);
  });

  it('never hydrates another user’s cache, even for the same household id', async () => {
    seedCache('u1:h1');
    f.auth = { ready: true, householdId: 'h1', userId: 'u2' }; // a direct re-login by someone else
    f.failFetch = true;
    const { result } = renderHook(() => useData(), { wrapper });
    await waitFor(() => expect(result.current.offline).toBe(true));
    expect(result.current.tasks).toEqual([]);
    expect(result.current.members).toEqual([]);
  });

  it('with no household known the cache shows nothing', async () => {
    seedCache('u1:');
    f.auth = { ready: true, householdId: null, userId: 'u1' };
    f.failFetch = true;
    const { result } = renderHook(() => useData(), { wrapper });
    await waitFor(() => expect(result.current.offline).toBe(true));
    expect(result.current.tasks).toEqual([]);
  });

  it('no render after a switch ever shows the old household’s records, and it counts as loading', async () => {
    const seen: Array<{ ids: string[]; loading: boolean }> = [];
    const { result, rerender } = renderHook(
      () => {
        const d = useData();
        seen.push({ ids: d.tasks.map((t) => t.id), loading: d.loadingTasks });
        return d;
      },
      { wrapper },
    );
    await waitFor(() => expect(result.current.tasks.map((t) => t.id)).toEqual(['t1']));
    seen.length = 0;
    f.auth = { ready: true, householdId: 'h2', userId: 'u1' };
    rerender();
    await waitFor(() => expect(result.current.tasks.map((t) => t.id)).toEqual(['t2']));
    expect(seen[0]).toEqual({ ids: [], loading: true }); // the very first frame after the switch
    expect(seen.some((r) => r.ids.includes('t1'))).toBe(false);
  });

  it('waits for the household before fetching anything', async () => {
    f.auth = { ready: false, householdId: null, userId: 'u1' };
    const { result, rerender } = renderHook(() => useData(), { wrapper });
    await new Promise((r) => setTimeout(r, 50));
    expect(f.taskCalls).toHaveLength(0);
    expect(result.current.loadingTasks).toBe(true);
    f.auth = { ready: true, householdId: 'h1', userId: 'u1' };
    rerender();
    await waitFor(() => expect(f.taskCalls).toHaveLength(1));
    expect(f.taskCalls[0].filter).toBe('household = "h1"');
  });
});
