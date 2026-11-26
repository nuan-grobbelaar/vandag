import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  addDaysToKey,
  bucketAssignedTasksForTomorrow,
  bucketTasksForDay,
  effectiveDueFor,
} from './dayBucketing';
import type { Task } from '../types';

const TZ = 'Europe/Amsterdam';

function task(over: Partial<Task>): Task {
  return {
    id: 't1',
    household: 'h1',
    title: 'Task',
    assignee: ['alex'],
    status: 'open',
    created: '',
    updated: '',
    ...over,
  };
}

afterEach(() => {
  vi.useRealTimers();
});

describe('addDaysToKey', () => {
  it.each([
    ['2025-03-29', 1, '2025-03-30'],
    ['2025-03-30', 1, '2025-03-31'],
    ['2025-10-26', -1, '2025-10-25'],
    ['2025-12-31', 1, '2026-01-01'],
    ['2024-02-28', 1, '2024-02-29'],
  ])('%s %+d -> %s', (key, n, want) => {
    expect(addDaysToKey(key, n)).toBe(want);
  });
});

describe('bucketAssignedTasksForTomorrow across DST', () => {
  it('23:30 the night clocks go forward: tomorrow is the 30th, not the 31st', () => {
    vi.useFakeTimers();
    // 2025-03-29 23:30 CET = 22:30Z. now+24h would be 31 Mar 00:30 CEST.
    vi.setSystemTime(new Date('2025-03-29T22:30:00Z'));
    const on30 = task({ id: 'a', due: '2025-03-30 08:00:00.000Z' });
    const on31 = task({ id: 'b', due: '2025-03-31 08:00:00.000Z' });
    const got = bucketAssignedTasksForTomorrow([on30, on31], 'alex', TZ);
    expect(got.timed.map((t) => t.id)).toEqual(['a']);
  });

  it('23:30 the night clocks go back: tomorrow is the 26th', () => {
    vi.useFakeTimers();
    // 2025-10-25 23:30 CEST = 21:30Z.
    vi.setSystemTime(new Date('2025-10-25T21:30:00Z'));
    const on26 = task({ id: 'a', due: '2025-10-26 10:00:00.000Z' });
    const got = bucketAssignedTasksForTomorrow([on26], 'alex', TZ);
    expect(got.timed.map((t) => t.id)).toEqual(['a']);
  });
});

describe('shared task done by one assignee', () => {
  const shared = task({
    id: 's',
    assignee: ['alex', 'kimberly'],
    created_by: 'kimberly',
    due: '2025-09-24 08:00:00.000Z',
    status: 'open',
    completed_by: [{ member: 'alex', done_at: '2025-09-27 09:00:00.000Z' }],
  });

  it('effectiveDueFor uses the member’s own completion time', () => {
    expect(effectiveDueFor(shared, 'alex')).toBe('2025-09-27 09:00:00.000Z');
    expect(effectiveDueFor(shared, 'kimberly')).toBe('2025-09-24 08:00:00.000Z');
  });

  it('shows on the day the member finished, after the due day has passed', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2025-09-27T12:00:00Z'));
    const got = bucketTasksForDay([shared], 'alex', TZ);
    expect(got.timed.map((t) => t.id)).toEqual(['s']);
  });

  it('is gone from the member’s view the day after they finished', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2025-09-28T12:00:00Z'));
    expect(bucketTasksForDay([shared], 'alex', TZ).timed).toEqual([]);
  });

  it('still rolls forward for the assignee who has not finished', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2025-09-28T12:00:00Z'));
    expect(bucketTasksForDay([shared], 'kimberly', TZ).timed.map((t) => t.id)).toEqual(['s']);
  });
});
