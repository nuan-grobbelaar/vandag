import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render, waitFor } from '@testing-library/react';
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

vi.mock('../pb', () => ({ tasksCollection: col, pb: { authStore: auth } }));
vi.mock('./writeQueue', async () => (await import('./queueTestkit')).memoryQueue);
vi.mock('../auth/AuthContext', () => ({ useAuth: () => ({ isAuthenticated: ui.isAuthenticated }) }));
vi.mock('./DataContext', () => ({ useData: () => ({ tasks: [] }) }));
vi.mock('./ToastContext', () => ({ useToast: () => ({ notify: ui.notify }) }));

import { WriteQueueProvider } from './WriteQueueContext';
import { resumeDrain } from './drain';
import { list } from './writeQueue';
import { memoryQueue, resetMemoryQueue } from './queueTestkit';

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
});
