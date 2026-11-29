import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, renderHook, waitFor, act } from '@testing-library/react';
import type { ReactNode } from 'react';

// A fake PocketBase realtime client modelled on node_modules/pocketbase 0.27 realtime:
// - subscribe('PB_CONNECT') on a disconnected client connects and then fires PB_CONNECT listeners
// - unsubscribe('PB_CONNECT') removes every PB_CONNECT listener (topic-wide)
// - a collection subscribe can be made to reject once (simulates a network blip mid-setup)
const f = vi.hoisted(() => ({
  connected: false,
  connectListeners: [] as Array<(d: unknown) => void>,
  taskListeners: [] as Array<(e: unknown) => void>,
  memberListeners: [] as Array<(e: unknown) => void>,
  failMemberSubOnce: false,
  memberSubCalls: 0,
  taskFetchCalls: 0,
  taskFetchQueue: [] as Array<{ resolve: (v: unknown[]) => void }>,
  taskSnapshot: [] as unknown[],
  deferTaskFetch: false,
}));

vi.mock('../pb', () => {
  const rt = {
    onDisconnect: undefined as unknown,
    subscribe: vi.fn(async (topic: string, cb: (d: unknown) => void) => {
      if (topic === 'PB_CONNECT') {
        f.connectListeners.push(cb);
        if (!f.connected) {
          f.connected = true;
          setTimeout(() => f.connectListeners.forEach((l) => l({})), 0);
        }
        return async () => {
          f.connectListeners = f.connectListeners.filter((l) => l !== cb);
        };
      }
      return async () => {};
    }),
    unsubscribe: vi.fn(async (topic: string) => {
      if (topic === 'PB_CONNECT') f.connectListeners = [];
    }),
  };
  const tasksCollection = {
    getFullList: vi.fn(async () => {
      f.taskFetchCalls++;
      if (f.deferTaskFetch) {
        return new Promise<unknown[]>((resolve) => f.taskFetchQueue.push({ resolve }));
      }
      return f.taskSnapshot;
    }),
    subscribe: vi.fn(async (_t: string, cb: (e: unknown) => void) => {
      f.taskListeners.push(cb);
      return async () => {};
    }),
    unsubscribe: vi.fn(async () => {
      f.taskListeners = [];
    }),
  };
  const membersCollection = {
    getFullList: vi.fn(async () => []),
    subscribe: vi.fn(async (_t: string, cb: (e: unknown) => void) => {
      f.memberSubCalls++;
      if (f.failMemberSubOnce) {
        f.failMemberSubOnce = false;
        throw new Error('network blip');
      }
      f.memberListeners.push(cb);
      return async () => {};
    }),
    unsubscribe: vi.fn(async () => {
      f.memberListeners = [];
    }),
  };
  return { pb: { realtime: rt, authStore: { isValid: true, onChange: () => () => {} } }, tasksCollection, membersCollection };
});
vi.mock('../auth/AuthContext', () => ({ useAuth: () => ({ isAuthenticated: true, ready: true, householdId: null }) }));

import { DataProvider, useData } from './DataContext';

const wrapper = ({ children }: { children: ReactNode }) => <DataProvider>{children}</DataProvider>;

beforeEach(() => {
  f.connected = false;
  f.connectListeners = [];
  f.taskListeners = [];
  f.memberListeners = [];
  f.failMemberSubOnce = false;
  f.memberSubCalls = 0;
  f.taskFetchCalls = 0;
  f.taskFetchQueue = [];
  f.taskSnapshot = [];
  f.deferTaskFetch = false;
  localStorage.clear();
});
afterEach(cleanup);

describe('DataContext realtime', () => {
  it('a failed first setup followed by a successful retry reloads to cover the gap', async () => {
    f.failMemberSubOnce = true; // the members subscribe rejects once (network blip during setup)
    const { result } = renderHook(() => useData(), { wrapper });
    await waitFor(() => expect(result.current.loadingTasks).toBe(false));
    // wait for the retry loop to finish: members subscribed on the 2nd attempt, tasks subscribed
    await waitFor(() => expect(f.memberSubCalls).toBeGreaterThanOrEqual(2), { timeout: 4000 });
    await waitFor(() => expect(f.taskListeners.length).toBe(1), { timeout: 4000 });
    await new Promise((r) => setTimeout(r, 700)); // let any requested resync (500 ms debounce) run
    // getFullList ran once at start; the SDK was already connected on the retry so it fires no
    // PB_CONNECT, hence the reload must be requested directly.
    expect(f.taskFetchCalls).toBeGreaterThan(1);
  });

  it('stale snapshot: an update and a delete that land during a reload survive the old snapshot', async () => {
    f.taskSnapshot = [
      { id: 'A', title: 'A v1', assignee: [], status: 'open' },
      { id: 'B', title: 'B v1', assignee: [], status: 'open' },
    ];
    const { result } = renderHook(() => useData(), { wrapper });
    await waitFor(() => expect(result.current.tasks).toHaveLength(2));
    await waitFor(() => expect(f.taskListeners.length).toBe(1));

    // Start a reload (visibility change) and hold its fetch open.
    f.deferTaskFetch = true;
    act(() => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await waitFor(() => expect(f.taskFetchQueue.length).toBe(1));

    // Realtime events arrive while the reload is in flight.
    act(() => {
      f.taskListeners[0]({ action: 'update', record: { id: 'A', title: 'A v2', assignee: [], status: 'open' } });
      f.taskListeners[0]({ action: 'delete', record: { id: 'B', title: 'B v1', assignee: [], status: 'open' } });
    });
    // The reload's snapshot predates both events.
    await act(async () => {
      f.taskFetchQueue[0].resolve([
        { id: 'A', title: 'A v1', assignee: [], status: 'open' },
        { id: 'B', title: 'B v1', assignee: [], status: 'open' },
      ]);
    });
    await waitFor(() => expect(result.current.tasks.map((t) => t.id)).toEqual(['A']));
    expect(result.current.tasks[0].title).toBe('A v2');
  });

  it('cache: saved list holds only the server snapshot, not any optimistic overlay', async () => {
    f.taskSnapshot = [{ id: 'A', title: 'A', assignee: [], status: 'open' }];
    const { result } = renderHook(() => useData(), { wrapper });
    await waitFor(() => expect(result.current.tasks).toHaveLength(1));
    const saved = JSON.parse(localStorage.getItem('vandag_cache_tasks') ?? '[]');
    expect(saved.map((t: { id: string }) => t.id)).toEqual(['A']);
    await waitFor(() => expect(f.taskListeners.length).toBe(1));

    // A realtime update is cached as the server's record; nothing the UI
    // overlays on top (the write queue lives in useTasks, not here) is.
    act(() => {
      f.taskListeners[0]({ action: 'update', record: { id: 'A', title: 'A server v2', assignee: [], status: 'open' } });
    });
    await waitFor(() => {
      const again = JSON.parse(localStorage.getItem('vandag_cache_tasks') ?? '[]');
      expect(again[0].title).toBe('A server v2');
    });
  });
});
