// Who is signed in and which space they are working in, for the code that
// is not React (mutations.ts, drain.ts). AuthContext sets both synchronously,
// before it sets its own state, so a child's effect never runs against a stale
// value.
//
// Every queue entry carries the user and the space it was made for, and
// only the signed-in user's entries for the active space are shown or
// replayed. Entries from before these fields existed have neither: they belong
// to the first user to open the app after the upgrade, in whichever space
// is active then (`adoptLegacyEntries` stamps both at that moment). A write is
// refused while no space is known, so a new entry always has both.
import type { QueueEntry } from './writeQueue';

let activeSpace: string | null = null;
let activeUser: string | null = null;

export function setActiveSpace(id: string | null): void {
  activeSpace = id;
}

export function getActiveSpace(): string | null {
  return activeSpace;
}

export function setActiveUser(id: string | null): void {
  activeUser = id;
}

export function getActiveUser(): string | null {
  return activeUser;
}

/** Thrown instead of sending or queueing a write when no space is known. */
export class NoSpaceError extends Error {
  constructor() {
    super('Choose a space first');
    this.name = 'NoSpaceError';
  }
}

/** The space and user to stamp on a write, read once when the write starts. Throws NoSpaceError. */
export function writeScope(): { household: string; owner: string | null } {
  if (!activeSpace) throw new NoSpaceError();
  return { household: activeSpace, owner: activeUser };
}

/**
 * The signed-in user's entries for `household`. An entry with no household or
 * no owner counts as the active one's until it is adopted (it is only ever
 * looked at by the user and space that are active). With nothing known,
 * only entries that carry neither.
 */
export function entriesFor(
  entries: QueueEntry[],
  household: string | null = activeSpace,
  user: string | null = activeUser,
): QueueEntry[] {
  return entries.filter((e) => (e.household ?? household) === household && (e.owner ?? user) === user);
}
