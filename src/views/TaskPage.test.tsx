import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import type { Task } from '../types';

const m = vi.hoisted(() => ({ updateTask: vi.fn(async () => ({})), task: null as unknown }));

vi.mock('../data/mutations', () => ({
  updateTask: m.updateTask,
  deleteTask: vi.fn(),
  toggleTaskDoneFor: vi.fn(),
}));
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ householdTimezone: 'America/New_York', me: { id: 'a' } }),
}));
vi.mock('../data/useMembers', () => ({
  useMembers: () => ({ members: [{ id: 'a', name: 'Anna', sort: 0 }] }),
}));
vi.mock('../data/useTasks', () => ({
  useTasks: () => ({ tasks: [m.task], loading: false, offline: false }),
}));
vi.mock('../data/ToastContext', () => ({
  useToast: () => ({ attempt: vi.fn(), notify: vi.fn() }),
}));
vi.mock('../data/WriteQueueContext', () => ({
  usePendingTaskOps: () => ({ stuck: new Set() }),
}));
vi.mock('../data/drain', () => ({ discardRecord: vi.fn() }));

import { TaskPage } from './TaskPage';

function base(over: Partial<Task>): Task {
  return { id: 't1', household: 'h', title: 'Bins', assignee: ['a'], created_by: 'a', status: 'open', created: '', updated: '', ...over } as Task;
}

async function openEdit(task: Task) {
  m.task = task;
  render(
    <MemoryRouter initialEntries={['/task/t1']}>
      <Routes>
        <Route path="/task/:taskId" element={<TaskPage />} />
      </Routes>
    </MemoryRouter>,
  );
  fireEvent.click(await screen.findByText(/edit task/i));
}

afterEach(() => {
  cleanup();
  m.updateTask.mockClear();
});

describe('TaskPage edit of an all-day task stored at UTC midnight (New York)', () => {
  it('prefills the UTC date, and a title-only edit sends no due', async () => {
    await openEdit(base({ due: '2025-07-31 00:00:00.000Z', all_day: true }));
    const dateInput = document.querySelector('input[type="date"]') as HTMLInputElement;
    expect(dateInput.value).toBe('2025-07-31');
    const title = screen.getByDisplayValue('Bins');
    fireEvent.change(title, { target: { value: 'Bins out' } });
    fireEvent.submit(title.closest('form')!);
    await waitFor(() => expect(m.updateTask).toHaveBeenCalled());
    const input = (m.updateTask.mock.calls[0] as unknown[])[1] as Record<string, unknown>;
    expect(input.title).toBe('Bins out');
    expect('due' in input).toBe(false);
    expect('all_day' in input).toBe(false);
  });

  it('sends due and all_day when the date is changed', async () => {
    await openEdit(base({ due: '2025-07-31 00:00:00.000Z', all_day: true }));
    const dateInput = document.querySelector('input[type="date"]') as HTMLInputElement;
    fireEvent.change(dateInput, { target: { value: '2025-08-02' } });
    fireEvent.submit(dateInput.closest('form')!);
    await waitFor(() => expect(m.updateTask).toHaveBeenCalled());
    const input = (m.updateTask.mock.calls[0] as unknown[])[1] as Record<string, unknown>;
    expect(input.due).toBe('2025-08-02T04:00:00.000Z');
    expect(input.all_day).toBe(true);
  });
});
