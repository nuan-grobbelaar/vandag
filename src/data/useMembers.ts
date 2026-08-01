import { useData } from './DataContext';
import type { Member } from '../types';

/**
 * Realtime members list (§5.2), read from the shared DataProvider store —
 * see DataContext.tsx for the single subscription behind this.
 */
export function useMembers(): { members: Member[]; loading: boolean; offline: boolean } {
  const { members, loadingMembers, offline } = useData();
  return { members, loading: loadingMembers, offline };
}
