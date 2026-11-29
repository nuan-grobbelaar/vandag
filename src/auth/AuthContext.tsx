import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { pb, membersCollection, householdsCollection } from '../pb';
import { setActiveHousehold, setActiveUser } from '../data/queueScope';
import type { Member } from '../types';

/**
 * An account can be a member of several households (docs/tui-design.md §11.9, §11.10).
 * This context lists the caller's member rows, picks the active household
 * (a saved choice, else the only one, else the first by name) and resolves
 * "who am I" and the household's IANA timezone (§6: day bucketing uses the
 * household tz, not the device tz) for it. Everything else (members, tasks,
 * realtime, the write queue) is scoped to `householdId`.
 */
export interface HouseholdInfo {
  id: string;
  name: string;
  timezone: string;
}

export interface NewHouseholdInput {
  name: string;
  member_name: string;
  timezone: string;
}

interface AuthContextValue {
  /** The logged-in person's Member profile in the active household. Null in kiosk mode or while unresolved. */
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
  /** The active household's IANA timezone (e.g. "Europe/Amsterdam"). Null until resolved. */
  householdTimezone: string | null;
  /** The active household's id; null when none could be resolved (not linked yet, or offline on a first load). */
  householdId: string | null;
  /** The active household. */
  household: HouseholdInfo | null;
  /** Every household the account has a member in, sorted by name. */
  households: HouseholdInfo[];
  /** Several households and no valid saved choice yet: the app shows the switcher prominently. */
  needsHouseholdChoice: boolean;
  /** Make `id` the active household (remembered for this user on this device). */
  switchHousehold: (id: string) => Promise<void>;
  /** POST /api/vandag/households, then switch to the new household. Throws the server's refusal. */
  createHousehold: (input: NewHouseholdInput) => Promise<void>;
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

/** The saved household choice is per user, so two people on one browser do not share it. */
const savedKey = (userId: string) => `vandag_household_${userId}`;

function readSaved(userId: string): string | null {
  try {
    return localStorage.getItem(savedKey(userId));
  } catch {
    return null;
  }
}

// The household last resolved, whether or not the user chose it. Used only to
// keep working offline on a cold start (never to decide "needs a choice").
const lastKey = (userId: string) => `vandag_household_last_${userId}`;

function readLast(userId: string): string | null {
  try {
    return localStorage.getItem(lastKey(userId));
  } catch {
    return null;
  }
}

function writeLast(userId: string, householdId: string): void {
  try {
    localStorage.setItem(lastKey(userId), householdId);
  } catch {
    // Not load-bearing.
  }
}

function writeSaved(userId: string, householdId: string): void {
  try {
    localStorage.setItem(savedKey(userId), householdId);
  } catch {
    // Private browsing etc.: the choice just lasts until the next load.
  }
}

interface Resolved {
  members: Map<string, Member>; // by household id
  households: HouseholdInfo[];
  activeId: string | null;
  needsChoice: boolean;
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [resolved, setResolved] = useState<Resolved>({ members: new Map(), households: [], activeId: null, needsChoice: false });
  const [ready, setReady] = useState(false);
  const [isAuthenticated, setIsAuthenticated] = useState(pb.authStore.isValid);
  const isKiosk = detectKiosk();
  // Who the current resolution is for, and a counter so a slow older
  // resolution never overwrites a newer one (a quick switch, a re-login).
  const resolvedFor = useRef<string | null>(null);
  const generation = useRef(0);
  const current = useRef(resolved);
  current.current = resolved;

  /** List the caller's memberships and choose the active household: `prefer` (an explicit choice), else saved, else the only one, else the first by name. */
  /** Resolves true when this was the latest resolution (a superseded one must not mark the app ready). */
  const resolve = useCallback(async (prefer?: string): Promise<boolean> => {
    const gen = ++generation.current;
    const authRecord = pb.authStore.record;
    if (!authRecord) {
      setActiveHousehold(null);
      setActiveUser(null);
      setResolved({ members: new Map(), households: [], activeId: null, needsChoice: false });
      return true;
    }
    const userId = authRecord.id;
    const saved = readSaved(userId);
    const last = readLast(userId);

    let memberList: Member[] = [];
    let memberError = false;
    try {
      // Every household the account is in (the list rule scopes it to those).
      memberList = await membersCollection.getFullList({ filter: pb.filter('user = {:id}', { id: userId }) });
    } catch {
      // Offline or no linked member yet: "me" stays null. With a saved choice
      // the data layer still knows which household's cache to show.
      memberError = true;
    }
    if (gen !== generation.current) return false;
    // A refresh that fails (offline) must not forget what is already known.
    if (memberError && current.current.households.length > 0 && resolvedFor.current === userId) return true;

    // Names and timezones. If the households can't be read (misconfigured
    // rule) or one has no tz set, fall back to the device tz so the day view
    // still renders instead of hanging (§6) — a wrong-tz day beats no day.
    const deviceTz = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
    const records = new Map<string, { name?: string; timezone?: string }>();
    if (memberList.length > 0) {
      try {
        for (const h of await householdsCollection.getFullList()) records.set(h.id, h);
      } catch (err) {
        console.warn('AuthContext: could not read households (check their view rule); using device tz', err);
      }
      if (gen !== generation.current) return false;
    }
    const members = new Map<string, Member>();
    for (const m of memberList) if (m.household && !members.has(m.household)) members.set(m.household, m);
    const households: HouseholdInfo[] = [...members.keys()]
      .map((id) => {
        const r = records.get(id);
        if (r && !r.timezone) console.warn('AuthContext: household has no timezone set; using device tz', deviceTz);
        return { id, name: r?.name || id, timezone: r?.timezone || deviceTz };
      })
      .sort((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));

    let activeId: string | null = null;
    let needsChoice = false;
    if (households.length > 0) {
      const valid = (id: string | null | undefined): id is string => !!id && members.has(id);
      if (valid(prefer)) activeId = prefer;
      else if (valid(saved)) activeId = saved;
      else {
        activeId = households[0].id;
        needsChoice = households.length > 1;
      }
    } else if (memberError && (saved ?? last)) {
      activeId = saved ?? last; // offline: the last household's cache is still the right one to show
    }
    if (activeId && households.length > 0) writeLast(userId, activeId);
    if (prefer && activeId === prefer) writeSaved(userId, prefer);

    // Module state first (see queueScope.ts), then React state.
    setActiveHousehold(activeId);
    setActiveUser(userId);
    resolvedFor.current = userId;
    setResolved({ members, households, activeId, needsChoice });
    return true;
  }, []);

  useEffect(() => {
    void resolve().then((latest) => latest && setReady(true));

    const unsubscribe = pb.authStore.onChange(() => {
      setIsAuthenticated(pb.authStore.isValid);
      const next = pb.authStore.record?.id ?? null;
      if (next && next !== resolvedFor.current) {
        // Someone new signed in: nothing may load for them until their
        // household is known, or it would be fetched unscoped.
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

  const switchHousehold = useCallback(
    async (id: string) => {
      const known = current.current;
      const userId = pb.authStore.record?.id;
      if (userId && known.members.has(id) && resolvedFor.current === userId) {
        // No network needed: the memberships are already listed.
        writeSaved(userId, id);
        writeLast(userId, id);
        setActiveHousehold(id);
        generation.current++;
        setResolved({ ...known, activeId: id, needsChoice: false });
        return;
      }
      await resolve(id);
    },
    [resolve],
  );

  const createHousehold = useCallback(
    async (input: NewHouseholdInput) => {
      const res = await pb.send<{ household: { id: string } }>('/api/vandag/households', { method: 'POST', body: input });
      await resolve(res.household.id);
    },
    [resolve],
  );

  const active = resolved.households.find((h) => h.id === resolved.activeId) ?? null;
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
        householdTimezone: active?.timezone ?? (isAuthenticated && ready ? Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC' : null),
        householdId: resolved.activeId,
        household: active,
        households: resolved.households,
        needsHouseholdChoice: resolved.needsChoice,
        switchHousehold,
        createHousehold,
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
