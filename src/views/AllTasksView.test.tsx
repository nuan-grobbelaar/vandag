import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import type { Task } from '../types';

const m = vi.hoisted(() => ({ tasks: [] as unknown[] }));

vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ householdTimezone: 'America/New_York', me: { id: 'a' } }),
}));
vi.mock('../data/useMembers', () => ({
  useMembers: () => ({ members: [{ id: 'a', name: 'Anna', sort: 0 }] }),
}));
vi.mock('../data/useTasks', () => ({
  useTasks: () => ({ tasks: m.tasks, loading: false, offline: false }),
}));
vi.mock('../data/mutations', () => ({ toggleTaskDoneFor: vi.fn() }));
vi.mock('../data/ToastContext', () => ({ useToast: () => ({ attempt: vi.fn(), notify: vi.fn() }) }));
vi.mock('../data/WriteQueueContext', () => ({
  usePendingWrites: () => ({ pendingIds: new Set(), stuckIds: new Set(), has: () => false }),
}));

import { AllTasksView } from './AllTasksView';

afterEach(cleanup);

describe('AllTasksView grouping of all-day tasks', () => {
  it('groups UTC-midnight and local-midnight all-day tasks under the same, correct day (New York)', () => {
    Element.prototype.scrollIntoView = vi.fn();
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date('2025-07-20T16:00:00.000Z'));
    const mk = (id: string, due: string): Task =>
      ({ id, household: 'h', title: id, assignee: ['a'], created_by: 'a', status: 'open', all_day: true, due, created: '', updated: '' }) as Task;
    m.tasks = [mk('utcMid', '2025-07-31T00:00:00.000Z'), mk('localMid', '2025-07-31T04:00:00.000Z')];
    render(
      <MemoryRouter initialEntries={['/all/a']}>
        <Routes>
          <Route path="/all/:memberId" element={<AllTasksView />} />
        </Routes>
      </MemoryRouter>,
    );
    expect(screen.getAllByText('Thu 31 Jul')).toHaveLength(1);
    expect(screen.queryByText('Wed 30 Jul')).toBeNull();
    vi.useRealTimers();
  });
});
