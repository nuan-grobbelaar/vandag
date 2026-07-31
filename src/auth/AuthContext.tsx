import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from 'react';
import { pb, membersCollection, householdsCollection } from '../pb';
import type { Member } from '../types';

/**
 * §5.1: `household` is never stamped by the client (stamp.pb.js does it server-side),
 * so this context only needs to resolve "who is logged in" -> their Member record.
 * It also resolves the household's IANA timezone (§6 constraints: day bucketing
 * uses the household tz, not the device tz), since every view needs it.
 */
interface AuthContextValue {
  /** The logged-in person's Member profile. Null in kiosk mode or while unresolved. */
  me: Member | null;
  /** True when running as the wall tablet (§5.1a): no "me", cycles everyone. */
  isKiosk: boolean;
  /** True once the initial auth/member resolution attempt has finished. */
  ready: boolean;
  /** True while a valid PocketBase auth session exists. */
  isAuthenticated: boolean;
  /** The household's IANA timezone (e.g. "Europe/Amsterdam"). Null until resolved. */
  householdTimezone: string | null;
  login: (email: string, password: string) => Promise<void>;
  logout: () => void;
}

const AuthContext = createContext<AuthContextValue | undefined>(undefined);

function detectKiosk(): boolean {
  return new URLSearchParams(window.location.search).get('kiosk') === '1';
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [me, setMe] = useState<Member | null>(null);
  const [householdTimezone, setHouseholdTimezone] = useState<string | null>(null);
  const [ready, setReady] = useState(false);
  const [isAuthenticated, setIsAuthenticated] = useState(pb.authStore.isValid);
  const isKiosk = detectKiosk();

  const resolveMe = useCallback(async () => {
    const authRecord = pb.authStore.record;
    if (!authRecord) {
      setMe(null);
      setHouseholdTimezone(null);
      return;
    }

    // The tenant key lives on the member, not the auth user record, so
    // resolve the member first and read `household` off it.
    let member;
    try {
      member = await membersCollection.getFirstListItem(
        pb.filter('user = {:id}', { id: authRecord.id }),
      );
      setMe(member);
    } catch {
      // No linked member yet (or it was removed) — "me" stays null.
      setMe(null);
    }

    // Day bucketing should use the household's IANA tz (§6). If the household
    // record can't be read (misconfigured rule) or has no tz set, fall back to
    // the device tz so the day view still renders instead of hanging — a
    // wrong-tz day beats no day. Misconfig is surfaced via the console warn.
    const deviceTz = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
    const householdId = member?.household;
    if (householdId) {
      try {
        const household = await householdsCollection.getOne(householdId);
        if (!household.timezone) {
          console.warn('AuthContext: household has no timezone set; using device tz', deviceTz);
        }
        setHouseholdTimezone(household.timezone || deviceTz);
      } catch (err) {
        console.warn('AuthContext: could not read household (check its view rule); using device tz', err);
        setHouseholdTimezone(deviceTz);
      }
    } else {
      setHouseholdTimezone(deviceTz);
    }
  }, []);

  useEffect(() => {
    resolveMe().finally(() => setReady(true));

    const unsubscribe = pb.authStore.onChange(() => {
      setIsAuthenticated(pb.authStore.isValid);
      resolveMe();
    });
    return () => unsubscribe();
  }, [resolveMe]);

  const login = useCallback(async (email: string, password: string) => {
    await pb.collection('users').authWithPassword(email, password);
  }, []);

  const logout = useCallback(() => {
    pb.authStore.clear();
  }, []);

  return (
    <AuthContext.Provider
      value={{ me, isKiosk, ready, isAuthenticated, householdTimezone, login, logout }}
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
