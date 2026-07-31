import { createContext, useContext, useEffect, useState, type ReactNode } from 'react';
import { pb } from '../pb';
import type { Member } from '../types';

/**
 * §5.1: `household` is never stamped by the client (stamp.pb.js does it server-side),
 * so this context only needs to resolve "who is logged in" -> their Member record.
 *
 * M0: tracks auth validity + kiosk flag only. Resolving `me` from the auth user's
 * linked `vandag_members` record, and the login/logout actions, land in M1.
 */
interface AuthContextValue {
  /** The logged-in person's Member profile. Null in kiosk mode or while unresolved. */
  me: Member | null;
  /** True when running as the wall tablet (§5.1a): no "me", cycles everyone. */
  isKiosk: boolean;
  /** True once the initial auth/member resolution attempt has finished. */
  ready: boolean;
}

const AuthContext = createContext<AuthContextValue | undefined>(undefined);

function detectKiosk(): boolean {
  return new URLSearchParams(window.location.search).get('kiosk') === '1';
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [ready, setReady] = useState(false);
  const [me] = useState<Member | null>(null);
  const isKiosk = detectKiosk();

  useEffect(() => {
    // M0: just confirm the authStore is loaded (it's synchronous/local, but this
    // keeps the shape ready for M1's async member lookup).
    setReady(true);

    const unsubscribe = pb.authStore.onChange(() => {
      // M1 will re-resolve `me` here on login/logout.
    });
    return () => unsubscribe();
  }, []);

  return (
    <AuthContext.Provider value={{ me, isKiosk, ready }}>{children}</AuthContext.Provider>
  );
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error('useAuth must be used within AuthProvider');
  return ctx;
}
