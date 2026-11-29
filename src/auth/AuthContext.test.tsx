// Active-household selection, switching and creating (docs/tui-design.md §11.10.1).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';

const s = vi.hoisted(() => {
  const listeners: Array<() => void> = [];
  return {
    listeners,
    record: { id: 'u1', email: 'alex@example.com' } as { id: string; email: string } | null,
    members: [] as Array<{ id: string; household: string; user: string; name: string }>,
    households: [] as Array<{ id: string; name: string; timezone?: string }>,
    memberCalls: [] as Array<{ filter?: string }>,
    failMembers: false,
    holds: null as null | Array<() => void>,
    send: vi.fn(),
  };
});

vi.mock('../pb', () => ({
  pb: {
    authStore: {
      get isValid() {
        return s.record !== null;
      },
      get record() {
        return s.record;
      },
      onChange: (cb: () => void) => {
        s.listeners.push(cb);
        return () => s.listeners.splice(s.listeners.indexOf(cb), 1);
      },
      clear: vi.fn(),
    },
    filter: (q: string, p: Record<string, string>) => q.replace(/\{:(\w+)\}/g, (_m, k) => `"${p[k]}"`),
    send: s.send,
    collection: () => ({ authWithPassword: vi.fn() }),
  },
  membersCollection: {
    getFullList: vi.fn(async (o: { filter?: string }) => {
      s.memberCalls.push(o);
      if (s.failMembers) throw new Error('offline');
      if (s.holds) {
        const snapshot = s.members;
        return new Promise((resolve) => s.holds!.push(() => resolve(snapshot)));
      }
      return s.members;
    }),
  },
  householdsCollection: { getFullList: vi.fn(async () => s.households) },
}));

import { AuthProvider, useAuth } from './AuthContext';
import { getActiveHousehold, getActiveUser, setActiveHousehold } from '../data/queueScope';

const wrapper = ({ children }: { children: ReactNode }) => <AuthProvider>{children}</AuthProvider>;

const HOME = { id: 'hhhhhhhhhhhhhh1', name: 'Home', timezone: 'Europe/London' };
const WORK = { id: 'hhhhhhhhhhhhhh2', name: 'Work', timezone: 'UTC' };
const meIn = (h: { id: string }, name = 'Alex') => ({ id: `m-${h.id}`, household: h.id, user: 'u1', name });

beforeEach(() => {
  s.record = { id: 'u1', email: 'alex@example.com' };
  s.members = [];
  s.households = [];
  s.memberCalls = [];
  s.failMembers = false;
  s.holds = null;
  s.listeners.length = 0;
  s.send.mockReset();
  localStorage.clear();
  setActiveHousehold(null);
});
afterEach(cleanup);

async function ready() {
  const view = renderHook(() => useAuth(), { wrapper });
  await waitFor(() => expect(view.result.current.ready).toBe(true));
  return view;
}

describe('AuthProvider: choosing the active household', () => {
  it('lists the caller’s member rows (filtered on the user) and takes the only household', async () => {
    s.members = [meIn(HOME)];
    s.households = [HOME];
    const { result } = await ready();
    expect(s.memberCalls[0].filter).toBe('user = "u1"');
    expect(result.current.householdId).toBe(HOME.id);
    expect(result.current.me?.id).toBe(`m-${HOME.id}`);
    expect(result.current.householdTimezone).toBe('Europe/London');
    expect(result.current.households).toEqual([HOME]);
    expect(result.current.needsHouseholdChoice).toBe(false);
    expect(result.current.email).toBe('alex@example.com');
    expect(getActiveHousehold()).toBe(HOME.id);
    expect(localStorage.getItem('vandag_household_u1')).toBeNull(); // nothing chosen, nothing saved
    expect(result.current.userId).toBe('u1');
  });

  it('uses the saved choice when it is still valid', async () => {
    s.members = [meIn(HOME), meIn(WORK)];
    s.households = [HOME, WORK];
    localStorage.setItem('vandag_household_u1', WORK.id);
    const { result } = await ready();
    expect(result.current.householdId).toBe(WORK.id);
    expect(result.current.householdTimezone).toBe('UTC');
    expect(result.current.needsHouseholdChoice).toBe(false);
    expect(getActiveHousehold()).toBe(WORK.id);
  });

  it('several and nothing saved: the first by name, and the choice is flagged', async () => {
    s.members = [meIn(WORK), meIn(HOME)];
    s.households = [WORK, HOME];
    const { result } = await ready();
    expect(result.current.householdId).toBe(HOME.id); // "Home" < "Work"
    expect(result.current.households.map((h) => h.name)).toEqual(['Home', 'Work']);
    expect(result.current.needsHouseholdChoice).toBe(true);
  });

  it('a saved choice for a household the account has left is ignored', async () => {
    s.members = [meIn(WORK), meIn(HOME)];
    s.households = [WORK, HOME];
    localStorage.setItem('vandag_household_u1', 'hhhhhhhhhhhhhh9');
    const { result } = await ready();
    expect(result.current.householdId).toBe(HOME.id);
    expect(result.current.needsHouseholdChoice).toBe(true);
  });

  it('the saved choice is per user', async () => {
    s.members = [meIn(WORK), meIn(HOME)];
    s.households = [WORK, HOME];
    localStorage.setItem('vandag_household_u2', WORK.id);
    const { result } = await ready();
    expect(result.current.householdId).toBe(HOME.id);
  });

  it('an unreadable household record falls back to the device timezone', async () => {
    s.members = [meIn(HOME)];
    s.households = [{ id: HOME.id, name: 'Home' }]; // no timezone
    const { result } = await ready();
    expect(result.current.householdTimezone).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC');
  });

  it('offline with a saved choice: that household stays active, "me" is unknown', async () => {
    s.failMembers = true;
    localStorage.setItem('vandag_household_u1', WORK.id);
    const { result } = await ready();
    expect(result.current.householdId).toBe(WORK.id);
    expect(result.current.me).toBeNull();
    expect(result.current.households).toEqual([]);
  });

  it('offline with no saved choice but a last-used household keeps that one (so writes can still queue)', async () => {
    s.members = [meIn(HOME)];
    s.households = [HOME];
    await ready();
    cleanup();
    s.failMembers = true;
    const { result } = await ready();
    expect(result.current.householdId).toBe(HOME.id);
    expect(getActiveUser()).toBe('u1');
  });

  it('no member at all: no household, as before', async () => {
    const { result } = await ready();
    expect(result.current.householdId).toBeNull();
    expect(result.current.me).toBeNull();
    expect(getActiveHousehold()).toBeNull();
  });
});

describe('AuthProvider: switching and creating', () => {
  it('switching changes me, timezone and the scope, and is remembered, without asking the server', async () => {
    s.members = [meIn(HOME), meIn(WORK, 'Alex W')];
    s.households = [HOME, WORK];
    const { result } = await ready();
    const calls = s.memberCalls.length;
    await act(async () => {
      await result.current.switchHousehold(WORK.id);
    });
    expect(result.current.householdId).toBe(WORK.id);
    expect(result.current.me?.name).toBe('Alex W');
    expect(result.current.householdTimezone).toBe('UTC');
    expect(result.current.needsHouseholdChoice).toBe(false);
    expect(getActiveHousehold()).toBe(WORK.id);
    expect(localStorage.getItem('vandag_household_u1')).toBe(WORK.id);
    expect(s.memberCalls.length).toBe(calls);
  });

  it('choosing the household that is shown while a choice is pending settles it', async () => {
    s.members = [meIn(HOME), meIn(WORK)];
    s.households = [HOME, WORK];
    const { result } = await ready();
    expect(result.current.needsHouseholdChoice).toBe(true);
    await act(async () => {
      await result.current.switchHousehold(HOME.id);
    });
    expect(result.current.needsHouseholdChoice).toBe(false);
    expect(localStorage.getItem('vandag_household_u1')).toBe(HOME.id);
  });

  it('creating posts to the route, then switches to the new household', async () => {
    s.members = [meIn(HOME)];
    s.households = [HOME];
    const { result } = await ready();
    const NEW = { id: 'hhhhhhhhhhhhhh3', name: 'Cabin', timezone: 'Europe/Paris' };
    s.send.mockImplementation(async () => {
      s.members = [meIn(HOME), meIn(NEW, 'Al')];
      s.households = [HOME, NEW];
      return { household: NEW, member: meIn(NEW, 'Al') };
    });
    await act(async () => {
      await result.current.createHousehold({ name: 'Cabin', member_name: 'Al', timezone: 'Europe/Paris' });
    });
    expect(s.send).toHaveBeenCalledWith('/api/vandag/households', {
      method: 'POST',
      body: { name: 'Cabin', member_name: 'Al', timezone: 'Europe/Paris' },
    });
    expect(result.current.householdId).toBe(NEW.id);
    expect(result.current.households.map((h) => h.name)).toEqual(['Cabin', 'Home']);
    expect(result.current.householdTimezone).toBe('Europe/Paris');
    expect(localStorage.getItem('vandag_household_u1')).toBe(NEW.id);
  });

  it('a refused create throws and changes nothing', async () => {
    s.members = [meIn(HOME)];
    s.households = [HOME];
    const { result } = await ready();
    s.send.mockRejectedValue(new Error('refused'));
    await expect(result.current.createHousehold({ name: 'x', member_name: 'y', timezone: 'UTC' })).rejects.toThrow('refused');
    expect(result.current.householdId).toBe(HOME.id);
  });

  it('a failed refresh (offline) keeps what is already known', async () => {
    s.members = [meIn(HOME), meIn(WORK)];
    s.households = [HOME, WORK];
    localStorage.setItem('vandag_household_u1', WORK.id);
    const { result } = await ready();
    s.failMembers = true;
    await act(async () => {
      s.listeners.forEach((l) => l()); // the auth store changed (token refresh)
    });
    await waitFor(() => expect(s.memberCalls.length).toBeGreaterThan(1));
    expect(result.current.households).toHaveLength(2);
    expect(result.current.householdId).toBe(WORK.id);
  });
});

describe('AuthProvider: signing in and out', () => {
  it('signing out clears the household and the scope; another user signing in is resolved before ready', async () => {
    s.members = [meIn(HOME)];
    s.households = [HOME];
    const { result } = await ready();
    s.record = null;
    await act(async () => {
      s.listeners.forEach((l) => l());
    });
    await waitFor(() => expect(result.current.householdId).toBeNull());
    expect(getActiveHousehold()).toBeNull();
    expect(result.current.isAuthenticated).toBe(false);

    s.record = { id: 'u2', email: 'kim@example.com' };
    s.members = [{ id: 'mk', household: WORK.id, user: 'u2', name: 'Kim' }];
    s.households = [WORK];
    await act(async () => {
      s.listeners.forEach((l) => l());
    });
    await waitFor(() => expect(result.current.householdId).toBe(WORK.id));
    expect(result.current.ready).toBe(true);
    expect(result.current.me?.name).toBe('Kim');
  });
});

describe('AuthProvider: a superseded resolution', () => {
  it('does not mark the app ready; only the latest one does', async () => {
    s.members = [meIn(HOME)];
    s.households = [HOME];
    s.holds = [];
    const view = renderHook(() => useAuth(), { wrapper }); // resolution 1 is held
    await waitFor(() => expect(s.holds!.length).toBe(1));
    s.record = { id: 'u2', email: 'kim@example.com' }; // someone else signs in meanwhile
    s.members = [{ id: 'mk', household: WORK.id, user: 'u2', name: 'Kim' }];
    s.households = [WORK];
    await act(async () => {
      s.listeners.forEach((l) => l()); // resolution 2, also held
    });
    await waitFor(() => expect(s.holds!.length).toBe(2));
    await act(async () => {
      s.holds![0](); // the stale one finishes first
    });
    expect(view.result.current.ready).toBe(false);
    await act(async () => {
      s.holds![1]();
    });
    await waitFor(() => expect(view.result.current.ready).toBe(true));
    expect(view.result.current.householdId).toBe(WORK.id);
  });
});
