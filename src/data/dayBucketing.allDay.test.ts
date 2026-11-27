import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  bucketAssignedTasksForTomorrow,
  bucketTasksForDay,
  daysOverdue,
  daysOverdueFor,
  formatTaskDueDateTime,
  taskDayKey,
  taskProgressFor,
} from './dayBucketing';
import type { Task } from '../types';

afterEach(() => {
  vi.useRealTimers();
});

function task(over: Partial<Task>): Task {
  return {
    id: 't1',
    household: 'h1',
    title: 'Task',
    assignee: ['a'],
    status: 'open',
    created: '',
    updated: '',
    ...over,
  };
}

// An all-day task on `label` (the household day), as stored by the current
// writers (household-local midnight) and by older data (UTC midnight).
// `noon` is local noon of that day, as a UTC instant.
const cases = [
  { name: 'New York', tz: 'America/New_York', label: '31 Jul', utcMid: '2025-07-31T00:00:00.000Z', localMid: '2025-07-31T04:00:00.000Z', noon: '2025-07-31T16:00:00.000Z' },
  { name: 'Amsterdam', tz: 'Europe/Amsterdam', label: '31 Jul', utcMid: '2025-07-31T00:00:00.000Z', localMid: '2025-07-30T22:00:00.000Z', noon: '2025-07-31T10:00:00.000Z' },
  { name: 'UTC', tz: 'UTC', label: '31 Jul', utcMid: '2025-07-31T00:00:00.000Z', localMid: '2025-07-31T00:00:00.000Z', noon: '2025-07-31T12:00:00.000Z' },
  { name: 'Auckland', tz: 'Pacific/Auckland', label: '31 Jul', utcMid: '2025-07-31T00:00:00.000Z', localMid: '2025-07-30T12:00:00.000Z', noon: '2025-07-31T00:00:00.000Z' },
  { name: 'New York, spring-forward day', tz: 'America/New_York', label: '9 Mar', utcMid: '2025-03-09T00:00:00.000Z', localMid: '2025-03-09T05:00:00.000Z', noon: '2025-03-09T16:00:00.000Z' },
  { name: 'New York, fall-back day', tz: 'America/New_York', label: '2 Nov', utcMid: '2025-11-02T00:00:00.000Z', localMid: '2025-11-02T04:00:00.000Z', noon: '2025-11-02T17:00:00.000Z' },
  { name: 'Amsterdam, spring-forward day', tz: 'Europe/Amsterdam', label: '30 Mar', utcMid: '2025-03-30T00:00:00.000Z', localMid: '2025-03-29T23:00:00.000Z', noon: '2025-03-30T10:00:00.000Z' },
  { name: 'Amsterdam, fall-back day', tz: 'Europe/Amsterdam', label: '26 Oct', utcMid: '2025-10-26T00:00:00.000Z', localMid: '2025-10-25T22:00:00.000Z', noon: '2025-10-26T11:00:00.000Z' },
  { name: 'Auckland, spring-forward day', tz: 'Pacific/Auckland', label: '28 Sep', utcMid: '2025-09-28T00:00:00.000Z', localMid: '2025-09-27T12:00:00.000Z', noon: '2025-09-27T23:00:00.000Z' },
  { name: 'Auckland, fall-back day', tz: 'Pacific/Auckland', label: '6 Apr', utcMid: '2025-04-06T00:00:00.000Z', localMid: '2025-04-05T11:00:00.000Z', noon: '2025-04-06T00:00:00.000Z' },
];
const DAY = 24 * 60 * 60 * 1000;

describe.each(cases)('all-day task on $label in $name', (c) => {
  it.each([
    ['UTC-midnight storage', c.utcMid],
    ['local-midnight storage', c.localMid],
  ])('%s: same date everywhere', (_n, due) => {
    const t = task({ due, all_day: true });
    expect(formatTaskDueDateTime(t, c.tz)).toBe(c.label);

    // Today at local noon: in the Anytime bucket, not overdue.
    vi.useFakeTimers();
    vi.setSystemTime(new Date(c.noon));
    expect(bucketTasksForDay([t], 'a', c.tz).anytime).toHaveLength(1);
    expect(daysOverdueFor(t, c.tz)).toBe(0);

    // The day before: not in today's bucket, but in tomorrow's.
    vi.setSystemTime(new Date(Date.parse(c.noon) - DAY));
    expect(bucketTasksForDay([t], 'a', c.tz).anytime).toHaveLength(0);
    expect(bucketAssignedTasksForTomorrow([t], 'a', c.tz).anytime).toHaveLength(1);

    // The day after: rolled over, one day overdue.
    vi.setSystemTime(new Date(Date.parse(c.noon) + DAY));
    expect(bucketTasksForDay([t], 'a', c.tz).anytime).toHaveLength(1);
    expect(daysOverdueFor(t, c.tz)).toBe(1);
    expect(bucketAssignedTasksForTomorrow([t], 'a', c.tz).anytime).toHaveLength(0);
  });
});

describe('UTC-midnight rule scope', () => {
  const NY = 'America/New_York';

  it('the 2025-07-31 00:00Z example no longer shows a day early in New York', () => {
    expect(formatTaskDueDateTime(task({ due: '2025-07-31 00:00:00.000Z', all_day: true }), NY)).toBe('31 Jul');
  });

  it('a timed task at UTC midnight still uses the household-local date', () => {
    expect(formatTaskDueDateTime(task({ due: '2025-07-31 00:00:00.000Z' }), NY)).toBe('30 Jul, 20:00');
  });

  it('an all-day task a millisecond past UTC midnight uses the local date', () => {
    const t = task({ due: '2025-07-31T00:00:00.001Z', all_day: true });
    expect(taskDayKey(t, t.due!, NY)).toBe('2025-07-30');
  });

  it('daysOverdue takes the all-day flag', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2025-08-02T16:00:00.000Z'));
    expect(daysOverdue('2025-07-31T00:00:00.000Z', NY)).toBe(3);
    expect(daysOverdue('2025-07-31T00:00:00.000Z', NY, true)).toBe(2);
  });

  it('done_at is a real instant even on an all-day task', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2025-08-01T16:00:00.000Z'));
    const t = task({ due: '2025-07-31T00:00:00.000Z', all_day: true, status: 'done', done_at: '2025-08-01 14:00:00.000Z' });
    expect(bucketTasksForDay([t], 'a', NY).anytime).toHaveLength(1);
  });
});

describe('taskProgressFor counts only current assignees', () => {
  const c = (member: string) => ({ member, done_at: '2025-07-31 10:00:00.000Z' });

  it('does not show more done than assigned', () => {
    const t = task({ created_by: 'a', assignee: ['a', 'b'], completed_by: [c('a'), c('x'), c('y')] });
    expect(taskProgressFor(t, 'a')).toBe('1/2');
  });

  it('counts a member once', () => {
    const t = task({ created_by: 'a', assignee: ['a', 'b'], completed_by: [c('a'), c('a')] });
    expect(taskProgressFor(t, 'a')).toBe('1/2');
  });

  it('still counts assigned members and handles null', () => {
    expect(taskProgressFor(task({ created_by: 'a', assignee: ['a', 'b'], completed_by: [c('a'), c('b')] }), 'a')).toBe('2/2');
    expect(taskProgressFor(task({ created_by: 'a', assignee: ['a', 'b'], completed_by: null }), 'a')).toBe('0/2');
    expect(taskProgressFor(task({ created_by: 'a', assignee: ['a', 'b'] }), 'b')).toBeUndefined();
  });
});
