import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ClientResponseError } from 'pocketbase';
import type { QueueEntry } from './writeQueue';

const col = vi.hoisted(() => ({
  create: vi.fn(),
  update: vi.fn(),
  delete: vi.fn(),
  getOne: vi.fn(),
}));
const auth = vi.hoisted(() => ({ isValid: true }));

vi.mock('../pb', () => ({ tasksCollection: col, pb: { authStore: auth } }));
vi.mock('./writeQueue', async () => (await import('./queueTestkit')).memoryQueue);

import { BACKOFF_MS, STUCK_AFTER_MS, discardEntry, drainQueue, now, resumeDrain, setClock } from './drain';
import { claim, deleteTask, toggleTaskDoneFor, updateTask } from './mutations';
import { list } from './writeQueue';
import { memoryQueue, resetMemoryQueue } from './queueTestkit';
import { isNetworkFailure, isRetryableFailure } from './networkError';
import { applyPendingOps } from './sharedToggle';
import { SERIALISE_TIMEOUT_MS, createTask } from './mutations';
import { ClaimConflictError, claimConflictMessage } from './claim';
import { compareEntries } from './queueOrder';
import type { Task } from '../types';
import { setActiveHousehold } from './queueScope';

const err = (status: number, message = 'nope') =>
  new ClientResponseError({ status, response: { message } });

const entry = (over: Partial<QueueEntry>): QueueEntry => ({
  id: 'x',
  action: 'update',
  recordId: 'r1',
  data: { title: 'new' },
  queuedAt: 1,
  label: 'Bins out',
  ...over,
});

function hooks() {
  return { onRefused: vi.fn(), onAuthLost: vi.fn() };
}

beforeEach(() => {
  vi.resetAllMocks();
  auth.isValid = true;
  resetMemoryQueue();
  resumeDrain();
  setActiveHousehold('hhhhhhhhhhhhhh0'); // writes need a household (queueScope.ts)
});

describe('error classification', () => {
  it('keeps network/abort semantics and adds HTTP statuses', () => {
    expect(isNetworkFailure(err(0))).toBe(true);
    expect(isNetworkFailure(err(503))).toBe(false);
    for (const s of [0, 408, 429, 500, 502, 503]) expect(isRetryableFailure(err(s))).toBe(true);
    for (const s of [400, 401, 403, 404, 409, 422]) expect(isRetryableFailure(err(s))).toBe(false);
    expect(isRetryableFailure(new ClientResponseError({ status: 0, isAbort: true }))).toBe(true);
  });
});

describe('drain: refusals', () => {
  it.each([400, 404, 409, 422, 403])('%i drops the entry and reports it', async (status) => {
    resetMemoryQueue([entry({ id: 'a' }), entry({ id: 'b', queuedAt: 2 })]);
    col.update.mockRejectedValueOnce(err(status, 'bad'));
    col.update.mockResolvedValue({});
    const h = hooks();
    await drainQueue(h);
    expect(h.onRefused).toHaveBeenCalledTimes(1);
    expect(h.onRefused.mock.calls[0][0].id).toBe('a');
    // the drain carried on past the refusal
    expect(col.update).toHaveBeenCalledTimes(2);
    expect(await list()).toEqual([]);
  });

  it('a delete of an already-deleted record is success, not a refusal', async () => {
    resetMemoryQueue([entry({ action: 'delete', data: {} })]);
    col.delete.mockRejectedValue(err(404));
    const h = hooks();
    await drainQueue(h);
    expect(h.onRefused).not.toHaveBeenCalled();
    expect(await list()).toEqual([]);
  });
});

describe('drain: auth', () => {
  it('401 keeps everything, stops, blocks later drains until resume', async () => {
    resetMemoryQueue([entry({ id: 'a' }), entry({ id: 'b', queuedAt: 2 })]);
    col.update.mockRejectedValue(err(401));
    const h = hooks();
    await drainQueue(h);
    expect(h.onAuthLost).toHaveBeenCalledWith(2);
    expect(h.onRefused).not.toHaveBeenCalled();
    expect((await list()).length).toBe(2);
    expect(col.update).toHaveBeenCalledTimes(1);

    await drainQueue(h); // blocked
    expect(col.update).toHaveBeenCalledTimes(1);

    col.update.mockResolvedValue({});
    resumeDrain();
    await drainQueue(h);
    expect(await list()).toEqual([]);
  });

  it('403 with an invalid session is an auth problem, with a valid one a refusal', async () => {
    resetMemoryQueue([entry({})]);
    col.update.mockRejectedValue(err(403));
    auth.isValid = false;
    const h = hooks();
    await drainQueue(h);
    expect(h.onAuthLost).toHaveBeenCalledWith(1);
    expect((await list()).length).toBe(1);
  });
});

describe('drain: transient failures keep the entry and stop', () => {
  it.each([0, 408, 429, 500, 503])('%i', async (status) => {
    resetMemoryQueue([entry({ id: 'a' }), entry({ id: 'b', queuedAt: 2 })]);
    col.update.mockRejectedValue(err(status));
    const h = hooks();
    await drainQueue(h);
    expect(h.onRefused).not.toHaveBeenCalled();
    expect(h.onAuthLost).not.toHaveBeenCalled();
    expect((await list()).length).toBe(2);
    expect(col.update).toHaveBeenCalledTimes(1);
  });
});

describe('drain: overlap', () => {
  it('concurrent drains share one run and replay each entry once', async () => {
    resetMemoryQueue([entry({ id: 'a' })]);
    let release!: () => void;
    col.update.mockReturnValue(new Promise((r) => (release = () => r({}))));
    const h = hooks();
    const p1 = drainQueue(h);
    const p2 = drainQueue(h);
    await vi.waitFor(() => expect(col.update).toHaveBeenCalledTimes(1));
    release();
    await Promise.all([p1, p2]);
    expect(col.update).toHaveBeenCalledTimes(1);
    expect(await list()).toEqual([]);
  });
});

const sharedTask = (over: Partial<Task> = {}): Task =>
  ({
    id: 'r1',
    title: 'Bins out',
    assignee: ['a', 'b'],
    status: 'open',
    completed_by: [],
    ...over,
  }) as Task;

describe('shared toggle', () => {
  it('live path GETs the record first and builds the patch from it', async () => {
    col.getOne.mockResolvedValue(
      sharedTask({ completed_by: [{ member: 'b', done_at: 't0' }] }),
    );
    col.update.mockResolvedValue({});
    // local copy is stale: knows nothing of b's completion
    await toggleTaskDoneFor(sharedTask(), 'a', true);
    expect(col.getOne).toHaveBeenCalledWith('r1');
    const patch = col.update.mock.calls[0][1];
    expect(patch.completed_by.map((c: { member: string }) => c.member).sort()).toEqual(['a', 'b']);
    expect(patch.status).toBe('done');
  });

  it('queues an intent when offline, and replay keeps another member’s completion', async () => {
    col.getOne.mockRejectedValue(err(0));
    expect(await toggleTaskDoneFor(sharedTask(), 'a', true)).toBeNull();
    const [queued] = await list();
    expect(queued.intent).toMatchObject({ kind: 'toggle', member: 'a', done: true });

    // server copy gained b's completion while we were offline
    col.getOne.mockReset();
    col.getOne.mockResolvedValue(sharedTask({ completed_by: [{ member: 'b', done_at: 't0' }] }));
    col.update.mockResolvedValue({});
    await drainQueue(hooks());
    const patch = col.update.mock.calls[0][1];
    expect(patch.completed_by).toEqual(
      expect.arrayContaining([
        { member: 'b', done_at: 't0' },
        expect.objectContaining({ member: 'a' }),
      ]),
    );
    expect(await list()).toEqual([]);
  });

  it('replays an old-shape entry (no intent) without wiping other members', async () => {
    resetMemoryQueue([
      entry({ data: { completed_by: [{ member: 'a', done_at: 't' }], status: 'open', done_at: null } }),
    ]);
    // the server gained b's completion; the stale stored list doesn't know it
    col.getOne.mockResolvedValue(sharedTask({ completed_by: [{ member: 'b', done_at: 't0' }] }));
    col.update.mockResolvedValue({});
    await drainQueue(hooks());
    const patch = col.update.mock.calls[0][1];
    expect(patch.completed_by.map((c: { member: string }) => c.member).sort()).toEqual(['a', 'b']);
    expect(patch.status).toBe('done');
  });

  it('replays an old-shape non-shared entry verbatim', async () => {
    resetMemoryQueue([entry({ data: { status: 'done' } })]);
    col.update.mockResolvedValue({});
    await drainQueue(hooks());
    expect(col.update).toHaveBeenCalledWith('r1', { status: 'done' });
  });

  it('overlay applies an intent to the current task, keeping others', () => {
    const t = sharedTask({ completed_by: [{ member: 'b', done_at: 't0' }] });
    const out = applyPendingOps(t, [
      entry({ intent: { kind: 'toggle', member: 'a', done: true, at: 't1' }, data: { completed_by: [] } }),
    ]);
    expect(out.completed_by?.map((c) => c.member).sort()).toEqual(['a', 'b']);
  });
});

describe('write ordering', () => {
  it('a new write for a record with a queued entry is queued behind it, final state correct', async () => {
    // older write queued while offline
    col.update.mockRejectedValueOnce(err(0));
    expect(await updateTask('r1', { title: 'old' })).toBeNull();

    // now "online" again, but the queue hasn't drained: new write must not go direct
    col.update.mockResolvedValue({});
    expect(await updateTask('r1', { title: 'new' })).toBeNull();
    expect(col.update).toHaveBeenCalledTimes(1); // only the first, failed attempt
    expect((await list()).map((e) => e.data.title)).toEqual(['old', 'new']);

    const server: Record<string, unknown> = {};
    col.update.mockImplementation(async (_id: string, d: object) => Object.assign(server, d));
    await drainQueue(hooks());
    expect(server.title).toBe('new');
  });

  it('other records are unaffected and still go straight through', async () => {
    resetMemoryQueue([entry({ recordId: 'other' })]);
    col.getOne.mockResolvedValue({ id: 'r1', assignee: [] });
    col.update.mockResolvedValue({ id: 'r1' });
    expect(await claim('r1', 'm')).toEqual({ id: 'r1' });
    expect(col.update).toHaveBeenCalledTimes(1);
  });

  it('delete queues behind a pending write too', async () => {
    await memoryQueue.enqueue({ action: 'update', recordId: 'r1', data: {} });
    expect(await deleteTask('r1')).toBe(false);
    expect(col.delete).not.toHaveBeenCalled();
  });
});

describe('expired session', () => {
  it.each(['update', 'delete'] as const)('404 on %s with an invalid session blocks, never drops', async (action) => {
    resetMemoryQueue([entry({ action, data: {} })]);
    const fail = () => {
      auth.isValid = false; // token expired: PocketBase treats us as anonymous
      return Promise.reject(err(404));
    };
    col.update.mockImplementation(fail);
    col.delete.mockImplementation(fail);
    const h = hooks();
    await drainQueue(h);
    expect(h.onAuthLost).toHaveBeenCalledWith(1);
    expect(h.onRefused).not.toHaveBeenCalled();
    expect((await list()).length).toBe(1);
  });

  it('does not attempt replays at all when the session is already invalid', async () => {
    resetMemoryQueue([entry({}), entry({ id: 'y', queuedAt: 2 })]);
    auth.isValid = false;
    const h = hooks();
    await drainQueue(h);
    expect(col.update).not.toHaveBeenCalled();
    expect(h.onAuthLost).toHaveBeenCalledWith(2);
  });

  it('404 with a valid session is still a refusal', async () => {
    resetMemoryQueue([entry({})]);
    col.update.mockRejectedValue(err(404));
    const h = hooks();
    await drainQueue(h);
    expect(h.onRefused).toHaveBeenCalledTimes(1);
  });
});

describe('in-flight writes keep order', () => {
  it('done (slow, fails offline) then undo (concurrent): replay order is done, undo', async () => {
    let failDone!: () => void;
    col.update.mockImplementationOnce(() => new Promise((_, rej) => (failDone = () => rej(err(0)))));
    col.update.mockResolvedValue({});
    const done = updateTask('r1', { notes: 'done' });
    const undo = updateTask('r1', { notes: 'undo' });
    await vi.waitFor(() => expect(col.update).toHaveBeenCalledTimes(1));
    failDone();
    await Promise.all([done, undo]);
    expect(col.update).toHaveBeenCalledTimes(1); // undo never went live
    expect((await list()).map((e) => e.data.notes)).toEqual(['done', 'undo']);
  });

  it('two concurrent failing writes queue in call order', async () => {
    col.update.mockRejectedValue(err(0));
    await Promise.all([updateTask('r1', { notes: '1' }), updateTask('r1', { notes: '2' })]);
    expect((await list()).map((e) => e.data.notes)).toEqual(['1', '2']);
  });
});

describe('drain loop', () => {
  it('drains an entry queued while the drain was running', async () => {
    resetMemoryQueue([entry({ id: 'a' })]);
    col.update.mockImplementationOnce(async () => {
      await memoryQueue.enqueue({ action: 'update', recordId: 'r2', data: { n: 2 } });
      return {};
    });
    col.update.mockResolvedValue({});
    await drainQueue(hooks());
    expect(col.update).toHaveBeenCalledTimes(2);
    expect(await list()).toEqual([]);
  });

  it('a late caller joining a run that hit 401 still hears about it', async () => {
    resetMemoryQueue([entry({})]);
    let reject!: () => void;
    col.update.mockReturnValue(new Promise((_, rej) => (reject = () => rej(err(401)))));
    const h1 = hooks();
    const h2 = hooks();
    const p1 = drainQueue(h1);
    const p2 = drainQueue(h2);
    await vi.waitFor(() => expect(col.update).toHaveBeenCalled());
    reject();
    await Promise.all([p1, p2]);
    expect(h1.onAuthLost).toHaveBeenCalledTimes(1);
    expect(h2.onAuthLost).toHaveBeenCalledTimes(1);
  });

  it('joiners sharing one owner object are notified at most once', async () => {
    resetMemoryQueue([entry({})]);
    let reject!: () => void;
    col.update.mockReturnValue(new Promise((_, rej) => (reject = () => rej(err(401)))));
    const h = hooks();
    const ps = [drainQueue(h), drainQueue(h), drainQueue(h)];
    await vi.waitFor(() => expect(col.update).toHaveBeenCalled());
    reject();
    await Promise.all(ps);
    expect(h.onAuthLost).toHaveBeenCalledTimes(1);
  });

  it('does not join a run whose owner was cancelled; starts a fresh one', async () => {
    resetMemoryQueue([entry({})]);
    let cancelled = false;
    let release!: () => void;
    col.update.mockReturnValueOnce(new Promise((r) => (release = () => r({}))));
    col.update.mockResolvedValue({});
    const old = { ...hooks(), shouldStop: () => cancelled };
    const p1 = drainQueue(old);
    await vi.waitFor(() => expect(col.update).toHaveBeenCalledTimes(1));
    // sign-out/sign-in: old owner cancelled, new owner drains
    cancelled = true;
    await memoryQueue.enqueue({ action: 'update', recordId: 'r2', data: {} });
    const p2 = drainQueue(hooks());
    release();
    await Promise.all([p1, p2]);
    expect(col.update).toHaveBeenCalledTimes(2); // r2 replayed by the fresh run
    expect(await list()).toEqual([]);
  });

  it('a failing remove after a successful replay is not a refusal', async () => {
    resetMemoryQueue([entry({})]);
    col.update.mockResolvedValue({});
    const spy = vi.spyOn(memoryQueue, 'remove').mockRejectedValueOnce(new Error('idb'));
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    const h = hooks();
    await drainQueue(h);
    expect(h.onRefused).not.toHaveBeenCalled();
    expect((await list()).length).toBe(1);
    spy.mockRestore();
  });
});

describe('server-error backoff', () => {
  let t = 1_000_000;
  beforeEach(() => {
    t = 1_000_000;
    setClock(() => t);
  });
  afterEach(() => setClock());

  it('retries forever on status 0 without counting or delaying', async () => {
    resetMemoryQueue([entry({})]);
    col.update.mockRejectedValue(err(0));
    for (let i = 0; i < 8; i++) await drainQueue(hooks());
    const [e] = await list();
    expect(e.attempts).toBeUndefined();
    expect(e.nextAttemptAt).toBeUndefined();
    expect(col.update).toHaveBeenCalledTimes(8);
  });

  it('a 503 backs the entry off by time, not by drain runs', async () => {
    resetMemoryQueue([entry({})]);
    col.update.mockRejectedValue(err(503));
    await drainQueue(hooks());
    for (let i = 0; i < 10; i++) await drainQueue(hooks()); // same instant: skipped
    expect(col.update).toHaveBeenCalledTimes(1);
    expect((await list())[0]).toMatchObject({ attempts: 1, nextAttemptAt: t + BACKOFF_MS[0] });
    t += BACKOFF_MS[0] + 1;
    await drainQueue(hooks());
    expect(col.update).toHaveBeenCalledTimes(2);
    expect((await list())[0].attempts).toBe(2);
  });

  it('backoff exhausted by attempts: sixth failure reports once and steps over; same-record entries wait', async () => {
    resetMemoryQueue([
      entry({ id: 'a', recordId: 'r1', queuedAt: 1, attempts: BACKOFF_MS.length, firstFailedAt: t }),
      entry({ id: 'b', recordId: 'r1', queuedAt: 2 }),
      entry({ id: 'c', recordId: 'r2', queuedAt: 3 }),
    ]);
    col.update.mockImplementation(async (id: string) => {
      if (id === 'r1') throw err(500);
      return {};
    });
    const h = { ...hooks(), onStuck: vi.fn() };
    await drainQueue(h);
    expect(h.onStuck).toHaveBeenCalledTimes(1);
    expect(col.update.mock.calls.map((c) => c[0])).toEqual(['r1', 'r2']); // b (r1) waited
    expect((await list()).map((e) => e.id)).toEqual(['a', 'b']);
    t += 60 * 60_000;
    await drainQueue(h);
    expect(h.onStuck).toHaveBeenCalledTimes(1); // once only
  });

  it('about 30 minutes of continuous failure also makes it stuck', async () => {
    resetMemoryQueue([entry({ attempts: 1, firstFailedAt: t - STUCK_AFTER_MS - 1, nextAttemptAt: t - 1 })]);
    col.update.mockRejectedValue(err(502));
    const h = { ...hooks(), onStuck: vi.fn() };
    await drainQueue(h);
    expect(h.onStuck).toHaveBeenCalledTimes(1);
  });

  it('discarding a stuck entry removes the record’s entries; the next live write goes straight through', async () => {
    resetMemoryQueue([
      entry({ id: 'a', recordId: 'r1', queuedAt: 1, stuck: true }),
      entry({ id: 'b', recordId: 'r1', queuedAt: 2 }),
      entry({ id: 'c', recordId: 'r2', queuedAt: 3 }),
    ]);
    col.update.mockResolvedValue({ id: 'r1' });
    await updateTask('r1', { title: 'x' }); // queued behind the stuck entry, not sent
    expect(col.update).not.toHaveBeenCalled();
    await discardEntry((await list())[0]);
    const left = await list();
    expect(left.every((e) => e.recordId !== 'r1')).toBe(true);
    expect(left.some((e) => e.recordId === 'r2')).toBe(true);
    await updateTask('r1', { title: 'y' });
    expect(col.update).toHaveBeenCalledWith('r1', { title: 'y' });
  });
});

describe('idempotent creates', () => {
  it('a normal create sends a valid client id, live', async () => {
    col.create.mockResolvedValue({ id: 'x' });
    await createTask({ title: 'T' });
    expect(col.create.mock.calls[0][0].id).toMatch(/^[a-z0-9]{15}$/);
  });

  it('queues the same id when offline', async () => {
    col.create.mockRejectedValue(err(0));
    expect(await createTask({ title: 'T' })).toBeNull();
    const [q] = await list();
    expect(q.data.id).toMatch(/^[a-z0-9]{15}$/);
    expect(q.recordId).toBe(q.data.id);
  });

  it('commit then 504 then replay gives exactly one record', async () => {
    const server = new Map<string, unknown>();
    let first = true;
    col.create.mockImplementation(async (d: { id: string }) => {
      if (server.has(d.id)) {
        throw new ClientResponseError({
          status: 400,
          response: { message: 'x', data: { id: { code: 'validation_not_unique' } } },
        });
      }
      server.set(d.id, d);
      if (first) {
        first = false;
        throw err(504); // committed, but the answer was lost
      }
      return d;
    });
    col.getOne.mockImplementation(async (id: string) => server.get(id));
    resetMemoryQueue([entry({ action: 'create', recordId: 'abc123abc123abc', data: { id: 'abc123abc123abc', title: 'T' } })]);
    let t = 5_000_000;
    setClock(() => t);
    await drainQueue(hooks()); // 504: kept, backing off
    expect((await list()).length).toBe(1);
    t += BACKOFF_MS[0] + 1;
    const h = hooks();
    await drainQueue(h); // not unique: adopted
    expect(col.getOne).toHaveBeenCalledWith('abc123abc123abc');
    expect(h.onRefused).not.toHaveBeenCalled();
    expect(server.size).toBe(1);
    expect(await list()).toEqual([]);
    setClock();
  });
});

describe('auth snapshot', () => {
  it('a 404 for a request sent anonymously but answered after login is not dropped', async () => {
    resetMemoryQueue([entry({})]);
    // reads: loop pre-check (valid), send-time snapshot (anonymous), valid afterwards
    let reads = 0;
    Object.defineProperty(auth, 'isValid', { configurable: true, get: () => ++reads !== 2 });
    col.update.mockRejectedValue(err(404));
    const h = hooks();
    await drainQueue(h);
    Object.defineProperty(auth, 'isValid', { configurable: true, writable: true, value: true });
    expect(h.onRefused).not.toHaveBeenCalled();
    expect(h.onAuthLost).toHaveBeenCalled();
    expect((await list()).length).toBe(1);
  });
});

describe('serialise safety timeout', () => {
  it('a hung write stops blocking its record after 30 s; the next write queues instead of going live', async () => {
    vi.useFakeTimers();
    try {
      col.update.mockReturnValueOnce(new Promise(() => {})); // hangs
      col.update.mockResolvedValue({});
      void updateTask('r1', { notes: 'hung' });
      const second = updateTask('r1', { notes: 'next' });
      await vi.advanceTimersByTimeAsync(SERIALISE_TIMEOUT_MS + 1);
      expect(await second).toBeNull();
      expect(col.update).toHaveBeenCalledTimes(1);
      expect((await list()).map((e) => e.data.notes)).toEqual(['next']);
    } finally {
      vi.useRealTimers();
    }
  });
});

const notUnique = () =>
  new ClientResponseError({
    status: 400,
    response: { message: 'x', data: { id: { code: 'validation_not_unique' } } },
  });

describe('replay order tiebreak', () => {
  const rows = [
    entry({ id: 'c', queuedAt: 5 }),
    entry({ id: 'a', queuedAt: 5 }),
    entry({ id: 'b', queuedAt: 5 }),
    entry({ id: 'z', queuedAt: 4 }),
    entry({ id: 'y', queuedAt: 6 }),
  ];

  it('orders by queuedAt, then id, whatever order the rows arrive in', () => {
    const want = ['z', 'a', 'b', 'c', 'y'];
    for (const shuffled of [rows, [...rows].reverse(), [rows[3], rows[2], rows[4], rows[0], rows[1]]]) {
      expect([...shuffled].sort(compareEntries).map((e) => e.id)).toEqual(want);
    }
  });

  it('list() and so the drain replay tied entries in that stable order', async () => {
    resetMemoryQueue([...rows].reverse().map((e) => ({ ...e, recordId: `r-${e.id}` })));
    expect((await list()).map((e) => e.id)).toEqual(['z', 'a', 'b', 'c', 'y']);
    col.update.mockResolvedValue({});
    await drainQueue(hooks());
    expect(col.update.mock.calls.map((c) => c[0])).toEqual(['r-z', 'r-a', 'r-b', 'r-c', 'r-y']);
  });
});

describe('create retried from the form', () => {
  it('a 5xx that actually committed, retried with the same id, gives one record', async () => {
    const server = new Map<string, unknown>();
    let first = true;
    col.create.mockImplementation(async (d: { id: string }) => {
      if (server.has(d.id)) throw notUnique();
      server.set(d.id, d);
      if (first) {
        first = false;
        throw err(502); // committed, answer lost
      }
      return d;
    });
    col.getOne.mockImplementation(async (id: string) => server.get(id));

    const id = 'form123form123x';
    await expect(createTask({ title: 'T' }, id)).rejects.toMatchObject({ status: 502 });
    const saved = await createTask({ title: 'T' }, id); // the retry
    expect(saved).toMatchObject({ id, title: 'T' });
    expect(server.size).toBe(1);
    expect(await list()).toEqual([]);
  });

  it('uses the given id, and a fresh one per call when none is given', async () => {
    col.create.mockImplementation(async (d: object) => d);
    await createTask({ title: 'T' }, 'given1given1giv');
    await createTask({ title: 'T' });
    await createTask({ title: 'T' });
    const ids = col.create.mock.calls.map((c) => c[0].id);
    expect(ids[0]).toBe('given1given1giv');
    expect(new Set(ids).size).toBe(3);
  });

  it('a live validation_not_unique on its own id is success: GET and return it', async () => {
    col.create.mockRejectedValue(notUnique());
    col.getOne.mockResolvedValue({ id: 'x1', title: 'T', status: 'open' });
    expect(await createTask({ title: 'T' }, 'x1')).toEqual({ id: 'x1', title: 'T', status: 'open' });
    expect(col.update).not.toHaveBeenCalled(); // nothing differed
    expect(col.getOne).toHaveBeenCalledWith('x1');
    expect(await list()).toEqual([]);
  });

  it('other 4xx still throw, and the adopt GET going offline queues the create', async () => {
    col.create.mockRejectedValueOnce(err(400, 'bad'));
    await expect(createTask({ title: 'T' }, 'x1')).rejects.toMatchObject({ status: 400 });
    expect(await list()).toEqual([]);

    col.create.mockRejectedValueOnce(notUnique());
    col.getOne.mockRejectedValueOnce(err(0));
    expect(await createTask({ title: 'T' }, 'x2')).toBeNull();
    expect((await list())[0]).toMatchObject({ action: 'create', recordId: 'x2' });
  });
});

describe('claim', () => {
  const free = { id: 'r1', assignee: [] as string[] };

  it('live: GETs first, and claims an unassigned task', async () => {
    col.getOne.mockResolvedValue(free);
    col.update.mockResolvedValue({ id: 'r1', assignee: ['me'] });
    expect(await claim('r1', 'me')).toEqual({ id: 'r1', assignee: ['me'] });
    expect(col.update).toHaveBeenCalledWith('r1', { assignee: ['me'] });
  });

  it('live: another member already holds it -> ClaimConflictError, nothing sent', async () => {
    col.getOne.mockResolvedValue({ id: 'r1', assignee: ['sam'] });
    const e = await claim('r1', 'me').catch((x) => x);
    expect(e).toBeInstanceOf(ClaimConflictError);
    expect(e.by).toEqual(['sam']);
    expect(col.update).not.toHaveBeenCalled();
    expect(claimConflictMessage(e, [{ id: 'sam', name: 'Sam' }])).toBe('Already claimed by Sam');
    expect(await list()).toEqual([]);
  });

  it('live: already mine counts as done, nothing sent', async () => {
    col.getOne.mockResolvedValue({ id: 'r1', assignee: ['me'] });
    expect(await claim('r1', 'me')).toMatchObject({ id: 'r1' });
    expect(col.update).not.toHaveBeenCalled();
  });

  it('offline: queues a claim intent (and the overlay applies it)', async () => {
    col.getOne.mockRejectedValue(err(0));
    expect(await claim('r1', 'me', 'Bins')).toBeNull();
    const [q] = await list();
    expect(q.intent).toEqual({ kind: 'claim', member: 'me' });
    expect(q.data).toEqual({ assignee: ['me'] });
    expect(applyPendingOps(sharedTask({ assignee: [] }), [q]).assignee).toEqual(['me']);
  });

  const queuedClaim = (over: Partial<QueueEntry> = {}) =>
    entry({ data: { assignee: ['me'] }, intent: { kind: 'claim', member: 'me' }, ...over });

  it('replay: still unassigned -> claims', async () => {
    resetMemoryQueue([queuedClaim()]);
    col.getOne.mockResolvedValue(free);
    col.update.mockResolvedValue({});
    const h = hooks();
    await drainQueue(h);
    expect(col.update).toHaveBeenCalledWith('r1', { assignee: ['me'] });
    expect(h.onRefused).not.toHaveBeenCalled();
    expect(await list()).toEqual([]);
  });

  it('replay: someone else claimed meanwhile -> dropped, reported, nothing overwritten, drain carries on', async () => {
    resetMemoryQueue([queuedClaim({ id: 'a' }), entry({ id: 'b', recordId: 'r2', queuedAt: 2 })]);
    col.getOne.mockResolvedValue({ id: 'r1', assignee: ['sam'] });
    col.update.mockResolvedValue({});
    const h = hooks();
    await drainQueue(h);
    expect(h.onRefused).toHaveBeenCalledTimes(1);
    const [refused, why] = h.onRefused.mock.calls[0];
    expect(refused.id).toBe('a');
    expect(why).toBeInstanceOf(ClaimConflictError);
    expect(col.update.mock.calls.map((c) => c[0])).toEqual(['r2']);
    expect(await list()).toEqual([]);
  });

  it('replay: already mine counts as done, no write, no report', async () => {
    resetMemoryQueue([queuedClaim()]);
    col.getOne.mockResolvedValue({ id: 'r1', assignee: ['me'] });
    const h = hooks();
    await drainQueue(h);
    expect(col.update).not.toHaveBeenCalled();
    expect(h.onRefused).not.toHaveBeenCalled();
    expect(await list()).toEqual([]);
  });

  it('replay: the GET failing offline keeps the claim for later', async () => {
    resetMemoryQueue([queuedClaim()]);
    col.getOne.mockRejectedValue(err(0));
    await drainQueue(hooks());
    expect((await list()).length).toBe(1);
  });

  it('an old-shape claim (no intent, data exactly {assignee:[x]}) is checked like a claim intent', async () => {
    resetMemoryQueue([entry({ id: 'a', data: { assignee: ['me'] } }), entry({ id: 'b', recordId: 'r2', queuedAt: 2, data: { assignee: ['me'] } })]);
    col.getOne.mockImplementation(async (id: string) => ({ id, assignee: id === 'r1' ? ['sam'] : [] }));
    col.update.mockResolvedValue({});
    const h = hooks();
    await drainQueue(h);
    expect(col.getOne).toHaveBeenCalledTimes(2);
    expect(h.onRefused.mock.calls[0][1]).toBeInstanceOf(ClaimConflictError); // r1 was Sam's: not overwritten
    expect(col.update.mock.calls).toEqual([['r2', { assignee: ['me'] }]]);
    expect(await list()).toEqual([]);
  });

  it('an old-shape claim already mine is done without a write', async () => {
    resetMemoryQueue([entry({ data: { assignee: ['me'] } })]);
    col.getOne.mockResolvedValue({ id: 'r1', assignee: ['me'] });
    await drainQueue(hooks());
    expect(col.update).not.toHaveBeenCalled();
  });

  it('an assignee-only edit from the task page is a deliberate reassignment, replayed verbatim', async () => {
    col.update.mockRejectedValueOnce(err(0));
    await updateTask('r1', { assignee: ['sam'] });
    const [q] = await list();
    expect(q.plainEdit).toBe(true);
    col.update.mockResolvedValue({});
    await drainQueue(hooks());
    expect(col.getOne).not.toHaveBeenCalled();
    expect(col.update).toHaveBeenLastCalledWith('r1', { assignee: ['sam'] });
  });
});

describe('create retry after the form was edited', () => {
  const saved = (over: object = {}) => ({
    id: 'x1', title: 'First', status: 'open', notes: '', assignee: [], due: '2030-01-01 10:00:00.000Z', recurrence: '', rotation: [], ...over,
  });
  const dupe = () => new ClientResponseError({ status: 400, response: { message: 'x', data: { id: { code: 'validation_not_unique' } } } });

  it('PATCHes only the differing fields onto the adopted record', async () => {
    col.create.mockRejectedValue(dupe());
    col.getOne.mockResolvedValue(saved());
    col.update.mockResolvedValue(saved({ title: 'Edited', notes: 'more' }));
    const out = await createTask(
      { title: 'Edited', notes: 'more', assignee: [], due: '2030-01-01T10:00:00.000Z', recurrence: null, rotation: null },
      'x1',
    );
    expect(col.update).toHaveBeenCalledTimes(1);
    expect(col.update).toHaveBeenCalledWith('x1', { title: 'Edited', notes: 'more' });
    expect(out).toMatchObject({ title: 'Edited' });
  });

  it('no PATCH when only the stored formats differ (date format, null vs empty)', async () => {
    col.create.mockRejectedValue(dupe());
    col.getOne.mockResolvedValue(saved());
    await createTask({ title: 'First', due: '2030-01-01T10:00:00.000Z', recurrence: null, rotation: null }, 'x1');
    expect(col.update).not.toHaveBeenCalled();
  });

  it('offline: the PATCH is queued, and the adopted record is returned', async () => {
    col.create.mockRejectedValue(dupe());
    col.getOne.mockResolvedValue(saved());
    col.update.mockRejectedValue(err(0));
    const out = await createTask({ title: 'Edited' }, 'x1');
    expect(out).toMatchObject({ id: 'x1', title: 'Edited' });
    const [q] = await list();
    expect(q).toMatchObject({ action: 'update', recordId: 'x1', data: { title: 'Edited' } });
  });
});

describe('one clock', () => {
  it('now() follows setClock', () => {
    setClock(() => 42);
    expect(now()).toBe(42);
    setClock();
    expect(now()).toBeGreaterThan(1_000_000);
  });
});
