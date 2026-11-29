import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { pb, membersCollection, householdsCollection } from '../pb';
import { setActiveSpace, setActiveUser } from '../data/queueScope';
import type { Member } from '../types';

/**
 * An account can be a member of several spaces (docs/tui-design.md §11.9, §11.10).
 * This context lists the caller's member rows, picks the active space
 * (a saved choice, else the only one, else the first by name) and resolves
 * "who am I" and the space's IANA timezone (§6: day bucketing uses the
 * space tz, not the device tz) for it. Everything else (members, tasks,
 * realtime, the write queue) is scoped to `spaceId`.
 */
export interface SpaceInfo {
  id: string;
  name: string;
  timezone: string;
}

export interface NewSpaceInput {
  name: string;
  member_name: string;
  timezone: string;
}

interface AuthContextValue {
  /** The logged-in person's Member profile in the active space. Null in kiosk mode or while unresolved. */
  me: Member | null;
  /** True when running as the wall tablet (§5.1a): no "me", cycles everyone. */
  isKiosk: boolean;
  /** True once the initial auth/member resolution attempt has finished (and again after a different user signs in). */
  ready: boolean;
  /** True while a valid PocketBase auth session exists. */
  isAuthenticated: boolean;
  /** The signed-in user's id (scopes the read cache and the write queue). */
  userId: string | null;
  /** The signed-in user's email, for the account page. */
  email: string | null;
  /** The active space's IANA timezone (e.g. "Europe/Amsterdam"). Null until resolved. */
  spaceTimezone: string | null;
  /** The active space's id; null when none could be resolved (not linked yet, or offline on a first load). */
  spaceId: string | null;
  /** The active space. */
  space: SpaceInfo | null;
  /** Every space the account has a member in, sorted by name. */
  spaces: SpaceInfo[];
  /** Several spaces and no valid saved choice yet: the app shows the switcher prominently. */
  needsSpaceChoice: boolean;
  /** Make `id` the active space (remembered for this user on this device). */
  switchSpace: (id: string) => Promise<void>;
  /** POST /api/vandag/spaces, then switch to the new space. Throws the server's refusal. */
  createSpace: (input: NewSpaceInput) => Promise<void>;
  login: (email: string, password: string) => Promise<void>;
  logout: () => void;
}

const AuthContext = createContext<AuthContextValue | undefined>(undefined);

const KIOSK_STORAGE_KEY = 'vandag_kiosk';

/**
 * Installing a PWA to the home screen launches it via the manifest's fixed
 * `start_url` on relaunch, NOT whatever URL was open at install time — so a
 * bare `?kiosk=1` query param never survives past the very first install
 * (confirmed: this is exactly why kiosk mode stopped working after adding
 * the app to an iPhone's home screen). Persist the decision in localStorage
 * the first time the param is seen, in the SAME browser session used to
 * install, so the installed icon's bare-URL launches still read it back.
 * `?kiosk=0` is an explicit escape hatch to turn it back off on that device.
 */
function detectKiosk(): boolean {
  const param = new URLSearchParams(window.location.search).get('kiosk');
  if (param === '1') {
    localStorage.setItem(KIOSK_STORAGE_KEY, '1');
    return true;
  }
  if (param === '0') {
    localStorage.removeItem(KIOSK_STORAGE_KEY);
    return false;
  }
  return localStorage.getItem(KIOSK_STORAGE_KEY) === '1';
}

/**
 * The saved space choice is per user, so two people on one browser do not share it.
 * The storage keys keep their old `household` wording on purpose: renaming them
 * would lose every saved choice.
 */
const savedKey = (userId: string) => `vandag_household_${userId}`;

function readSaved(userId: string): string | null {
  try {
    return localStorage.getItem(savedKey(userId));
  } catch {
    return null;
  }
}

// The space last resolved, whether or not the user chose it. Used only to
// keep working offline on a cold start (never to decide "needs a choice").
const lastKey = (userId: string) => `vandag_household_last_${userId}`;

function readLast(userId: string): string | null {
  try {
    return localStorage.getItem(lastKey(userId));
  } catch {
    return null;
  }
}

function writeLast(userId: string, spaceId: string): void {
  try {
    localStorage.setItem(lastKey(userId), spaceId);
  } catch {
    // Not load-bearing.
  }
}

function writeSaved(userId: string, spaceId: string): void {
  try {
    localStorage.setItem(savedKey(userId), spaceId);
  } catch {
    // Private browsing etc.: the choice just lasts until the next load.
  }
}

interface Resolved {
  members: Map<string, Member>; // by space id
  spaces: SpaceInfo[];
  activeId: string | null;
  needsChoice: boolean;
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [resolved, setResolved] = useState<Resolved>({ members: new Map(), spaces: [], activeId: null, needsChoice: false });
  const [ready, setReady] = useState(false);
  const [isAuthenticated, setIsAuthenticated] = useState(pb.authStore.isValid);
  const isKiosk = detectKiosk();
  // Who the current resolution is for, and a counter so a slow older
  // resolution never overwrites a newer one (a quick switch, a re-login).
  const resolvedFor = useRef<string | null>(null);
  const generation = useRef(0);
  const current = useRef(resolved);
  current.current = resolved;

  /** List the caller's memberships and choose the active space: `prefer` (an explicit choice), else saved, else the only one, else the first by name. */
  /** Resolves true when this was the latest resolution (a superseded one must not mark the app ready). */
  const resolve = useCallback(async (prefer?: string): Promise<boolean> => {
    const gen = ++generation.current;
    const authRecord = pb.authStore.record;
    if (!authRecord) {
      setActiveSpace(null);
      setActiveUser(null);
      setResolved({ members: new Map(), spaces: [], activeId: null, needsChoice: false });
      return true;
    }
    const userId = authRecord.id;
    const saved = readSaved(userId);
    const last = readLast(userId);

    let memberList: Member[] = [];
    let memberError = false;
    try {
      // Every space the account is in (the list rule scopes it to those).
      memberList = await membersCollection.getFullList({ filter: pb.filter('user = {:id}', { id: userId }) });
    } catch {
      // Offline or no linked member yet: "me" stays null. With a saved choice
      // the data layer still knows which space's cache to show.
      memberError = true;
    }
    if (gen !== generation.current) return false;
    // A refresh that fails (offline) must not forget what is already known.
    if (memberError && current.current.spaces.length > 0 && resolvedFor.current === userId) return true;

    // Names and timezones. If the spaces can't be read (misconfigured
    // rule) or one has no tz set, fall back to the device tz so the day view
    // still renders instead of hanging (§6) — a wrong-tz day beats no day.
    const deviceTz = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
    const records = new Map<string, { name?: string; timezone?: string }>();
    if (memberList.length > 0) {
      try {
        for (const h of await householdsCollection.getFullList()) records.set(h.id, h);
      } catch (err) {
        console.warn('AuthContext: could not read spaces (check their view rule); using device tz', err);
      }
      if (gen !== generation.current) return false;
    }
    const members = new Map<string, Member>();
    for (const m of memberList) if (m.household && !members.has(m.household)) members.set(m.household, m);
    const spaces: SpaceInfo[] = [...members.keys()]
      .map((id) => {
        const r = records.get(id);
        if (r && !r.timezone) console.warn('AuthContext: space has no timezone set; using device tz', deviceTz);
        return { id, name: r?.name || id, timezone: r?.timezone || deviceTz };
      })
      .sort((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));

    let activeId: string | null = null;
    let needsChoice = false;
    if (spaces.length > 0) {
      const valid = (id: string | null | undefined): id is string => !!id && members.has(id);
      if (valid(prefer)) activeId = prefer;
      else if (valid(saved)) activeId = saved;
      else {
        activeId = spaces[0].id;
        needsChoice = spaces.length > 1;
      }
    } else if (memberError && (saved ?? last)) {
      activeId = saved ?? last; // offline: the last space's cache is still the right one to show
    }
    if (activeId && spaces.length > 0) writeLast(userId, activeId);
    if (prefer && activeId === prefer) writeSaved(userId, prefer);

    // Module state first (see queueScope.ts), then React state.
    setActiveSpace(activeId);
    setActiveUser(userId);
    resolvedFor.current = userId;
    setResolved({ members, spaces, activeId, needsChoice });
    return true;
  }, []);

  useEffect(() => {
    void resolve().then((latest) => latest && setReady(true));

    const unsubscribe = pb.authStore.onChange(() => {
      setIsAuthenticated(pb.authStore.isValid);
      const next = pb.authStore.record?.id ?? null;
      if (next && next !== resolvedFor.current) {
        // Someone new signed in: nothing may load for them until their
        // space is known, or it would be fetched unscoped.
        setReady(false);
        void resolve().then((latest) => latest && setReady(true));
      } else {
        void resolve();
      }
      if (!next) resolvedFor.current = null;
    });
    return () => unsubscribe();
  }, [resolve]);

  const login = useCallback(async (email: string, password: string) => {
    await pb.collection('users').authWithPassword(email, password);
  }, []);

  const logout = useCallback(() => {
    pb.authStore.clear();
  }, []);

  const switchSpace = useCallback(
    async (id: string) => {
      const known = current.current;
      const userId = pb.authStore.record?.id;
      if (userId && known.members.has(id) && resolvedFor.current === userId) {
        // No network needed: the memberships are already listed.
        writeSaved(userId, id);
        writeLast(userId, id);
        setActiveSpace(id);
        generation.current++;
        setResolved({ ...known, activeId: id, needsChoice: false });
        return;
      }
      await resolve(id);
    },
    [resolve],
  );

  const createSpace = useCallback(
    async (input: NewSpaceInput) => {
      const res = await pb.send<{ space: { id: string } }>('/api/vandag/spaces', { method: 'POST', body: input });
      await resolve(res.space.id);
    },
    [resolve],
  );

  const active = resolved.spaces.find((h) => h.id === resolved.activeId) ?? null;
  const me = (resolved.activeId && resolved.members.get(resolved.activeId)) || null;

  return (
    <AuthContext.Provider
      value={{
        me,
        isKiosk,
        ready,
        isAuthenticated,
        userId: pb.authStore.record?.id ?? null,
        email: (pb.authStore.record?.email as string | undefined) ?? null,
        spaceTimezone: active?.timezone ?? (isAuthenticated && ready ? Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC' : null),
        spaceId: resolved.activeId,
        space: active,
        spaces: resolved.spaces,
        needsSpaceChoice: resolved.needsChoice,
        switchSpace,
        createSpace,
        login,
        logout,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error('useAuth must be used within AuthProvider');
  return ctx;
}
