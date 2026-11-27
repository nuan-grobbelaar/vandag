import type { Member, MemberId, Task } from '../types';

/** Someone else claimed the task first (live or at replay). Not a server error, so it is never retried. */
export class ClaimConflictError extends Error {
  constructor(public readonly by: MemberId[]) {
    super('already claimed');
    this.name = 'ClaimConflictError';
  }
}

/**
 * Judge a claim against the server's current copy of the task: 'claim' when
 * nobody holds it, 'mine' when I already do (nothing left to send), and a
 * ClaimConflictError when another member does.
 */
export function judgeClaim(fresh: Pick<Task, 'assignee'>, me: MemberId): 'claim' | 'mine' {
  const assignee = fresh.assignee ?? [];
  if (assignee.includes(me)) return 'mine';
  if (assignee.length > 0) throw new ClaimConflictError(assignee);
  return 'claim';
}

/** Toast text for a lost claim, e.g. "Already claimed by Sam". */
export function claimConflictMessage(err: ClaimConflictError, members: Pick<Member, 'id' | 'name'>[]): string {
  const names = err.by.map((id) => members.find((m) => m.id === id)?.name).filter((n): n is string => !!n);
  return `Already claimed by ${names.length > 0 ? names.join(', ') : 'someone else'}`;
}
