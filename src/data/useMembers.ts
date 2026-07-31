// Realtime members list (§5.2). Wired in M1: seed via getFullList(), reconcile
// on create/update/delete, re-run getFullList() on reconnect.
import type { Member } from '../types';

export function useMembers(): { members: Member[]; loading: boolean } {
  return { members: [], loading: true };
}
