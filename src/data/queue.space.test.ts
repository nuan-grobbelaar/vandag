// The write queue with several spaces (docs/tui-design.md §11.10.3):
// creates and queue entries carry the space, a drain only replays the
// active space's entries, and old entries (no space) belong to the
// space active when they are first looked at.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ClientResponseError } from 'pocketbase';
import type { QueueEntry } from './writeQueue';

const col = vi.hoisted(() => ({ create: vi.fn(), update: vi.fn(), delete: vi.fn(), getOne: vi.fn() }));
const auth = vi.hoisted(() => ({ isValid: true }));

vi.mock('../pb', () => ({ tasksCollection: col, pb: { authStore: auth } }));
vi.mock('./writeQueue', async () => (await import('./queueTestkit')).memoryQueue);

import { drainQueue, resumeDrain } from './drain';
import { createTask, toggleDone, updateTask } from './mutations';
import { adoptLegacyEntries, list } from './writeQueue';
import { resetMemoryQueue } from './queueTestkit';
import { NoSpaceError, entriesFor, setActiveSpace, setActiveUser } from './queueScope';

const offline = () => new ClientResponseError({ status: 0, response: {} });
const entry = (over: Partial<QueueEntry>): QueueEntry => ({
  id: 'x',
  action: 'update',
  recordId: 'r1',
  data: { title: 'new' },
  queuedAt: 1,
  ...over,
});
const hooks = () => ({ onRefused: vi.fn(), onAuthLost: vi.fn() });

beforeEach(() => {
  vi.resetAllMocks();
  auth.isValid = true;
  resetMemoryQueue();
  resumeDrain();
  setActiveSpace('hhhhhhhhhhhhhh1');
  setActiveUser('u1');
});

describe('creates carry the space', () => {
  it('a live create sends it', async () => {
    col.create.mockImplementation(async (d: object) => d);
    await createTask({ title: 'T' }, 'given1given1giv');
    expect(col.create).toHaveBeenCalledWith(expect.objectContaining({ id: 'given1given1giv', household: 'hhhhhhhhhhhhhh1' }));
  });

  it('a queued create has it in its body and on the entry', async () => {
    col.create.mockRejectedValue(offline());
    expect(await createTask({ title: 'T' })).toBeNull();
    const [q] = await list();
    expect(q.household).toBe('hhhhhhhhhhhhhh1');
    expect(q.data.household).toBe('hhhhhhhhhhhhhh1');
  });

  it('refuses to send or queue anything while no space is known', async () => {
    setActiveSpace(null);
    col.create.mockRejectedValue(offline());
    col.update.mockRejectedValue(offline());
    await expect(createTask({ title: 'T' }, 'given1given1giv')).rejects.toBeInstanceOf(NoSpaceError);
    await expect(updateTask('r1', { title: 'x' })).rejects.toBeInstanceOf(NoSpaceError);
    await expect(toggleDone('r1', true)).rejects.toBeInstanceOf(NoSpaceError);
    expect(col.create).not.toHaveBeenCalled();
    expect(col.update).not.toHaveBeenCalled();
    expect(await list()).toEqual([]);
  });
});

describe('the space is read when the write starts', () => {
  it('a switch while a write is in flight does not move it to the other space', async () => {
    let fail!: (e: unknown) => void;
    col.update.mockImplementation(() => new Promise((_res, rej) => (fail = rej)));
    const p = updateTask('r1', { title: 'x' }); // made in space 1
    await new Promise((r) => setTimeout(r, 0));
    setActiveSpace('hhhhhhhhhhhhhh2'); // switched while it was in flight
    fail(offline());
    await p;
    expect((await list())[0].household).toBe('hhhhhhhhhhhhhh1');
  });

  it('same for a create that goes offline', async () => {
    let fail!: (e: unknown) => void;
    col.create.mockImplementation(() => new Promise((_res, rej) => (fail = rej)));
    const p = createTask({ title: 'T' }, 'given1given1giv');
    await new Promise((r) => setTimeout(r, 0));
    setActiveSpace('hhhhhhhhhhhhhh2');
    fail(offline());
    await p;
    const [q] = await list();
    expect(q.household).toBe('hhhhhhhhhhhhhh1');
    expect(q.data.household).toBe('hhhhhhhhhhhhhh1');
  });
});

describe('entries belong to the user who made them', () => {
  it('queued entries carry the owner, and another user neither sees nor replays them', async () => {
    col.update.mockRejectedValue(offline());
    await updateTask('r1', { title: 'x' });
    const [q] = await list();
    expect(q.owner).toBe('u1');

    setActiveUser('u2'); // someone else signs in on this browser, same space
    expect(entriesFor(await list())).toEqual([]);
    col.update.mockReset();
    col.update.mockResolvedValue({});
    await drainQueue(hooks());
    expect(col.update).not.toHaveBeenCalled();
    expect(await list()).toHaveLength(1);

    setActiveUser('u1');
    await drainQueue(hooks());
    expect(col.update).toHaveBeenCalledTimes(1);
  });

  it('old entries (no owner, no space) go to the first user to adopt them, and only to that one', async () => {
    resetMemoryQueue([entry({ id: 'old' })]);
    expect(await adoptLegacyEntries('hhhhhhhhhhhhhh1', 'u1')).toBe(1);
    expect(await adoptLegacyEntries('hhhhhhhhhhhhhh2', 'u2')).toBe(0); // already u1's
    const [row] = await list();
    expect(row).toMatchObject({ owner: 'u1', household: 'hhhhhhhhhhhhhh1' });
  });
});

describe('queued updates carry the space', () => {
  it('offline update and toggle entries are marked', async () => {
    col.update.mockRejectedValue(offline());
    await updateTask('r1', { title: 'x' });
    await toggleDone('r2', true);
    const entries = await list();
    expect(entries).toHaveLength(2);
    expect(entries.every((e) => e.household === 'hhhhhhhhhhhhhh1')).toBe(true);
  });
});

describe('drain only replays the active space', () => {
  const A = 'hhhhhhhhhhhhhh1';
  const B = 'hhhhhhhhhhhhhh2';

  it('leaves the other space entries queued, untouched', async () => {
    resetMemoryQueue([
      entry({ id: 'a', recordId: 'ra', household: A }),
      entry({ id: 'b', recordId: 'rb', household: B, queuedAt: 2 }),
    ]);
    col.update.mockResolvedValue({});
    await drainQueue(hooks());
    expect(col.update).toHaveBeenCalledTimes(1);
    expect(col.update).toHaveBeenCalledWith('ra', expect.anything());
    expect((await list()).map((e) => e.id)).toEqual(['b']);

    // once B is active, it goes
    setActiveSpace(B);
    await drainQueue(hooks());
    expect(col.update).toHaveBeenCalledWith('rb', expect.anything());
    expect(await list()).toEqual([]);
  });

  it('with no space known, entries that carry one wait', async () => {
    setActiveSpace(null);
    resetMemoryQueue([entry({ id: 'a', household: A }), entry({ id: 'old', recordId: 'r2', queuedAt: 2 })]);
    col.update.mockResolvedValue({});
    await drainQueue(hooks());
    expect(col.update).toHaveBeenCalledTimes(1);
    expect(col.update).toHaveBeenCalledWith('r2', expect.anything());
  });

  it('an old entry with no space is replayed by the active one, and an old create gets its space', async () => {
    resetMemoryQueue([
      entry({ id: 'old', recordId: 'r1' }),
      entry({ id: 'oldc', action: 'create', recordId: 'newrecordnewrec', data: { id: 'newrecordnewrec', title: 'T' }, queuedAt: 2 }),
    ]);
    col.update.mockResolvedValue({});
    col.create.mockResolvedValue({});
    await adoptLegacyEntries(A, 'u1');
    await drainQueue(hooks());
    expect(col.create).toHaveBeenCalledWith({ id: 'newrecordnewrec', title: 'T', household: A });
    expect(col.update).toHaveBeenCalledTimes(1);
  });

  it('adoption writes the space down, so a later switch cannot take the entries', async () => {
    resetMemoryQueue([entry({ id: 'old' }), entry({ id: 'mine', household: B, queuedAt: 2 })]);
    expect(await adoptLegacyEntries(A, 'u1')).toBe(2); // both lack an owner; only the first also lacks a space
    const rows = await list();
    expect(rows.find((e) => e.id === 'old')?.household).toBe(A);
    expect(rows.find((e) => e.id === 'mine')?.household).toBe(B);
    setActiveSpace(B);
    expect(entriesFor(rows).map((e) => e.id)).toEqual(['mine']);
  });
});
