import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import type { Task } from '../types';

const col = vi.hoisted(() => ({ create: vi.fn(), update: vi.fn(), delete: vi.fn(), getOne: vi.fn() }));
const data = vi.hoisted(() => ({ tasks: [] as unknown[] }));
const notify = vi.hoisted(() => vi.fn());

vi.mock('../pb', () => ({ tasksCollection: col, pb: { authStore: { isValid: true, onChange: () => () => {} } } }));
vi.mock('./writeQueue', async () => (await import('./queueTestkit')).memoryQueue);
vi.mock('../auth/AuthContext', () => ({ useAuth: () => ({ isAuthenticated: true, ready: true, householdId: null }) }));
vi.mock('./DataContext', () => ({
  useData: () => ({ tasks: data.tasks, members: [], loadingTasks: false, offline: true }),
}));
vi.mock('./ToastContext', () => ({ useToast: () => ({ notify }) }));

import { WriteQueueProvider, usePendingWrites } from './WriteQueueContext';
import { useTasks } from './useTasks';
import { resumeDrain } from './drain';
import { memoryQueue, resetMemoryQueue } from './queueTestkit';
import { ClientResponseError } from 'pocketbase';

const wrapper = ({ children }: { children: ReactNode }) => <WriteQueueProvider>{children}</WriteQueueProvider>;
const render = () =>
  renderHook(() => ({ ...useTasks(), pending: usePendingWrites() }), { wrapper });

const createData = { id: 'new1new1new1new', title: 'Offline task', assignee: ['me'], status: 'open', due: null };

afterEach(cleanup);

beforeEach(() => {
  vi.resetAllMocks();
  data.tasks = [];
  resetMemoryQueue();
  resumeDrain();
  // stay offline: the drain keeps every entry
  const off = () => Promise.reject(new ClientResponseError({ status: 0, response: {} }));
  col.create.mockImplementation(off);
  col.update.mockImplementation(off);
  col.delete.mockImplementation(off);
  col.getOne.mockImplementation(off);
});

describe('useTasks with queued creates', () => {
  it('shows a queued create straight away, badged as pending', async () => {
    const { result } = render();
    await act(async () => {
      await memoryQueue.enqueue({ action: 'create', recordId: createData.id, data: createData, label: 'Offline task' });
    });
    await waitFor(() => expect(result.current.tasks).toHaveLength(1));
    expect(result.current.tasks[0]).toMatchObject({ id: createData.id, title: 'Offline task', assignee: ['me'], status: 'open' });
    expect(result.current.pending.has(createData.id)).toBe(true);
  });

  it('does not show it twice once the synced copy is in the task list', async () => {
    const { result, rerender } = render();
    await act(async () => {
      await memoryQueue.enqueue({ action: 'create', recordId: createData.id, data: createData });
    });
    await waitFor(() => expect(result.current.tasks).toHaveLength(1));

    // the realtime create / next load brings the server record before the entry is gone
    data.tasks = [{ ...createData, title: 'Server copy', household: 'h1', created: 't', updated: 't' }];
    rerender();
    expect(result.current.tasks).toHaveLength(1);
    expect(result.current.tasks[0].title).toBe('Server copy');
  });

  it('applies a queued update and a queued delete on top of a queued create', async () => {
    const { result } = render();
    await act(async () => {
      await memoryQueue.enqueue({ action: 'create', recordId: createData.id, data: createData });
      await memoryQueue.enqueue({ action: 'update', recordId: createData.id, data: { title: 'Renamed' } });
    });
    await waitFor(() => expect(result.current.tasks[0]?.title).toBe('Renamed'));
    expect(result.current.tasks).toHaveLength(1);

    await act(async () => {
      await memoryQueue.enqueue({ action: 'delete', recordId: createData.id, data: {} });
    });
    await waitFor(() => expect(result.current.tasks).toHaveLength(0));
  });

  it('a queued claim shows on a queued create too, and other tasks are untouched', async () => {
    data.tasks = [{ id: 'old', title: 'Old', assignee: [], status: 'open' } as Task];
    const { result } = render();
    await act(async () => {
      await memoryQueue.enqueue({ action: 'create', recordId: createData.id, data: { ...createData, assignee: [] } });
      await memoryQueue.enqueue({
        action: 'update',
        recordId: createData.id,
        data: { assignee: ['me'] },
        intent: { kind: 'claim', member: 'me' },
      });
    });
    await waitFor(() => expect(result.current.tasks).toHaveLength(2));
    expect(result.current.tasks.find((t) => t.id === createData.id)?.assignee).toEqual(['me']);
    expect(result.current.tasks.find((t) => t.id === 'old')?.assignee).toEqual([]);
  });
});
