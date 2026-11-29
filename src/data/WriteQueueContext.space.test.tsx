// WriteQueueProvider with several spaces (docs/tui-design.md §11.10.3).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, renderHook, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';

const col = vi.hoisted(() => ({ create: vi.fn(), update: vi.fn(), delete: vi.fn(), getOne: vi.fn() }));
const ui = vi.hoisted(() => ({ spaceId: 'hhhhhhhhhhhhhh1' as string | null }));
const authStore = vi.hoisted(() => ({ isValid: true }));

vi.mock('../pb', () => ({ tasksCollection: col, pb: { authStore: { get isValid() { return authStore.isValid; }, onChange: () => () => {} } } }));
vi.mock('./writeQueue', async () => (await import('./queueTestkit')).memoryQueue);
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ isAuthenticated: true, ready: true, spaceId: ui.spaceId }),
}));
vi.mock('./DataContext', () => ({ useData: () => ({ tasks: [], members: [] }) }));
const notify = vi.hoisted(() => vi.fn());
vi.mock('./ToastContext', () => ({ useToast: () => ({ notify }) }));

import { WriteQueueProvider, usePendingWrites } from './WriteQueueContext';
import { resumeDrain } from './drain';
import { list } from './writeQueue';
import { memoryQueue, resetMemoryQueue } from './queueTestkit';
import { setActiveSpace } from './queueScope';

const A = 'hhhhhhhhhhhhhh1';
const B = 'hhhhhhhhhhhhhh2';
const wrapper = ({ children }: { children: ReactNode }) => <WriteQueueProvider>{children}</WriteQueueProvider>;

beforeEach(() => {
  vi.resetAllMocks();
  resetMemoryQueue();
  resumeDrain();
  ui.spaceId = A;
  setActiveSpace(A);
  col.update.mockResolvedValue({});
});
afterEach(cleanup);

describe('WriteQueueProvider with spaces', () => {
  it('drains only the active space and shows only its pending ids', async () => {
    col.update.mockImplementation(async (id: string) => {
      if (id === 'rb') throw new Error('B must not be replayed');
      return {};
    });
    await memoryQueue.enqueue({ action: 'update', recordId: 'ra', data: {}, household: A });
    await memoryQueue.enqueue({ action: 'update', recordId: 'rb', data: {}, household: B });
    renderHook(() => usePendingWrites(), { wrapper });
    await waitFor(() => expect(col.update).toHaveBeenCalledWith('ra', expect.anything()));
    await waitFor(async () => expect((await list()).map((e) => e.recordId)).toEqual(['rb']));
    expect(col.update).not.toHaveBeenCalledWith('rb', expect.anything());
  });

  it('shows the other space’s writes only while it is active', async () => {
    const { ClientResponseError } = await import('pocketbase'); // offline: entries stay queued
    col.update.mockRejectedValue(new ClientResponseError({ status: 0, response: {} }));
    await memoryQueue.enqueue({ action: 'update', recordId: 'ra', data: {}, household: A });
    await memoryQueue.enqueue({ action: 'update', recordId: 'rb', data: {}, household: B });
    const view = renderHook(() => usePendingWrites(), { wrapper });
    await waitFor(() => expect([...view.result.current]).toEqual(['ra']));
    ui.spaceId = B;
    setActiveSpace(B);
    view.rerender();
    await waitFor(() => expect([...view.result.current]).toEqual(['rb']));
  });

  it('adopts old entries (no space) for the active space, once, then replays them', async () => {
    const { ClientResponseError } = await import('pocketbase');
    col.update.mockRejectedValue(new ClientResponseError({ status: 0, response: {} })); // stay queued
    await memoryQueue.enqueue({ action: 'update', recordId: 'old', data: {} });
    const view = renderHook(() => usePendingWrites(), { wrapper });
    await waitFor(async () => expect((await list())[0].household).toBe(A));
    await waitFor(() => expect([...view.result.current]).toEqual(['old']));

    // switching to B: the adopted entry is A's now and is not B's to send or show
    ui.spaceId = B;
    setActiveSpace(B);
    view.rerender();
    await waitFor(() => expect([...view.result.current]).toEqual([]));
    expect((await list())[0].household).toBe(A);
  });
});

describe('the "signed out" toast', () => {
  const e401 = async () => {
    const { ClientResponseError } = await import('pocketbase');
    return new ClientResponseError({ status: 401, response: {} });
  };

  it('says nothing when a sign-out has already emptied the queue', async () => {
    await memoryQueue.enqueue({ action: 'update', recordId: 'ra', data: {}, household: A });
    const err = await e401();
    col.update.mockImplementation(async () => {
      resetMemoryQueue(); // the account page cleared the queue mid-drain
      throw err;
    });
    renderHook(() => usePendingWrites(), { wrapper });
    await waitFor(() => expect(col.update).toHaveBeenCalled());
    await new Promise((r) => setTimeout(r, 50));
    expect(notify).not.toHaveBeenCalled();
  });

  it('says nothing when the provider is torn down by the sign-out', async () => {
    await memoryQueue.enqueue({ action: 'update', recordId: 'ra', data: {}, household: A });
    const err = await e401();
    let release!: () => void;
    col.update.mockImplementation(() => new Promise((_r, rej) => (release = () => rej(err))));
    const view = renderHook(() => usePendingWrites(), { wrapper });
    await waitFor(() => expect(col.update).toHaveBeenCalled());
    view.unmount();
    release();
    await new Promise((r) => setTimeout(r, 50));
    expect(notify).not.toHaveBeenCalled();
  });

  it('still says it for a real expiry with changes waiting', async () => {
    await memoryQueue.enqueue({ action: 'update', recordId: 'ra', data: {}, household: A });
    col.update.mockRejectedValue(await e401());
    renderHook(() => usePendingWrites(), { wrapper });
    await waitFor(() => expect(notify).toHaveBeenCalledWith(expect.stringContaining('1 queued change is kept')));
  });
});
