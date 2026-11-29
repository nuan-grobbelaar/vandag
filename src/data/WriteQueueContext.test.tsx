import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render, waitFor } from '@testing-library/react';
import { ClientResponseError } from 'pocketbase';

const col = vi.hoisted(() => ({ create: vi.fn(), update: vi.fn(), delete: vi.fn(), getOne: vi.fn() }));
const auth = vi.hoisted(() => {
  const listeners: (() => void)[] = [];
  return {
    isValid: true,
    listeners,
    onChange(cb: () => void) {
      listeners.push(cb);
      return () => listeners.splice(listeners.indexOf(cb), 1);
    },
    fire() {
      [...listeners].forEach((l) => l());
    },
  };
});
const ui = vi.hoisted(() => ({ isAuthenticated: true, notify: vi.fn() }));
const drainSpy = vi.hoisted(() => vi.fn());

vi.mock('../pb', () => ({ tasksCollection: col, pb: { authStore: auth } }));
vi.mock('./writeQueue', async () => (await import('./queueTestkit')).memoryQueue);
vi.mock('../auth/AuthContext', () => ({ useAuth: () => ({ isAuthenticated: ui.isAuthenticated, ready: true, householdId: null }) }));
vi.mock('./DataContext', () => ({ useData: () => ({ tasks: [] }) }));
vi.mock('./drain', async (orig) => {
  const real = await orig<typeof import('./drain')>();
  return {
    ...real,
    drainQueue: (...args: Parameters<typeof real.drainQueue>) => {
      drainSpy();
      return real.drainQueue(...args);
    },
  };
});
vi.mock('./ToastContext', () => ({ useToast: () => ({ notify: ui.notify }) }));

import { QUEUE_RETRY_INTERVAL_MS, WriteQueueProvider } from './WriteQueueContext';
import { isDrainBlocked, resumeDrain } from './drain';
import { list } from './writeQueue';
import { memoryQueue, resetMemoryQueue } from './queueTestkit';

afterEach(cleanup); // no test globals, so Testing Library doesn't unmount for us

beforeEach(() => {
  vi.resetAllMocks();
  auth.isValid = true;
  auth.listeners.length = 0;
  ui.isAuthenticated = true;
  resetMemoryQueue();
  resumeDrain();
});

const e401 = () => new ClientResponseError({ status: 401, response: { message: 'auth' } });

describe('WriteQueueProvider', () => {
  it('401 blocks; logout then login drains the queue', async () => {
    await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: { a: 1 }, label: 'Bins out' });
    col.update.mockRejectedValue(e401());

    const view = render(<WriteQueueProvider>x</WriteQueueProvider>);
    await waitFor(() => expect(ui.notify).toHaveBeenCalledWith(expect.stringContaining('Signed out')));
    expect(ui.notify.mock.calls[0][0]).toContain('1 queued change is kept');
    expect(await list()).toHaveLength(1);

    // logout
    auth.isValid = false;
    ui.isAuthenticated = false;
    act(() => auth.fire());
    view.rerender(<WriteQueueProvider>x</WriteQueueProvider>);

    // login
    col.update.mockReset();
    col.update.mockResolvedValue({});
    auth.isValid = true;
    ui.isAuthenticated = true;
    act(() => auth.fire());
    view.rerender(<WriteQueueProvider>x</WriteQueueProvider>);

    await waitFor(() => expect(col.update).toHaveBeenCalledTimes(1));
    await waitFor(async () => expect(await list()).toHaveLength(0));
  });

  it('a write queued after the drain finished is drained by the queue-changed listener', async () => {
    col.update.mockResolvedValue({});
    render(<WriteQueueProvider>x</WriteQueueProvider>);
    await Promise.resolve();
    await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: {} });
    await waitFor(() => expect(col.update).toHaveBeenCalledTimes(1), { timeout: 2000 });
    await waitFor(async () => expect(await list()).toHaveLength(0));
  });

  describe('periodic drain', () => {
    const setVisibility = (v: 'visible' | 'hidden') =>
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => v });

    beforeEach(() => {
      vi.useFakeTimers();
      setVisibility('visible');
    });
    afterEach(() => {
      vi.useRealTimers();
      setVisibility('visible');
    });

    async function mountAndSettle() {
      const view = render(<WriteQueueProvider>x</WriteQueueProvider>);
      await vi.advanceTimersByTimeAsync(0); // the mount drain
      drainSpy.mockClear();
      return view;
    }
    const tick = () => vi.advanceTimersByTimeAsync(QUEUE_RETRY_INTERVAL_MS);

    it('fires every 60 s while an entry is waiting and the tab is visible', async () => {
      await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: {} });
      col.update.mockRejectedValue(new ClientResponseError({ status: 0, response: {} })); // stays offline
      await mountAndSettle();
      await tick();
      expect(drainSpy).toHaveBeenCalledTimes(1);
      await tick();
      expect(drainSpy).toHaveBeenCalledTimes(2);
      expect(col.update.mock.calls.length).toBeGreaterThanOrEqual(3); // mount + two ticks
    });

    it('does not fire with an empty queue', async () => {
      await mountAndSettle();
      await tick();
      await tick();
      expect(drainSpy).not.toHaveBeenCalled();
    });

    it('does not fire while the tab is hidden, and resumes when visible', async () => {
      await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: {} });
      col.update.mockRejectedValue(new ClientResponseError({ status: 0, response: {} }));
      await mountAndSettle();
      setVisibility('hidden');
      await tick();
      expect(drainSpy).not.toHaveBeenCalled();
      setVisibility('visible');
      await tick();
      expect(drainSpy).toHaveBeenCalledTimes(1);
    });

    it('does not fire while auth-blocked', async () => {
      await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: {} });
      col.update.mockRejectedValue(e401());
      await mountAndSettle(); // the mount drain hits 401 and blocks
      expect(isDrainBlocked()).toBe(true);
      await tick();
      expect(drainSpy).not.toHaveBeenCalled();
    });

    it('does not fire for an entry still in backoff', async () => {
      await memoryQueue.enqueue({
        action: 'update',
        recordId: 'r1',
        data: {},
        attempts: 1,
        nextAttemptAt: Date.now() + 10 * QUEUE_RETRY_INTERVAL_MS,
      });
      await mountAndSettle();
      await tick();
      expect(drainSpy).not.toHaveBeenCalled();
      expect(col.update).not.toHaveBeenCalled();
    });

    it('stops on unmount (and a StrictMode-style remount leaves one timer)', async () => {
      await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: {} });
      col.update.mockRejectedValue(new ClientResponseError({ status: 0, response: {} }));
      const first = render(<WriteQueueProvider>x</WriteQueueProvider>);
      first.unmount();
      const second = render(<WriteQueueProvider>x</WriteQueueProvider>);
      await vi.advanceTimersByTimeAsync(0);
      drainSpy.mockClear();
      await tick();
      expect(drainSpy).toHaveBeenCalledTimes(1); // not two
      second.unmount();
      drainSpy.mockClear();
      await tick();
      expect(drainSpy).not.toHaveBeenCalled();
      expect(vi.getTimerCount()).toBe(0);
    });
  });
});
