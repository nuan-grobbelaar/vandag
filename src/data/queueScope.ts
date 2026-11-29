// Who is signed in and which household they are working in, for the code that
// is not React (mutations.ts, drain.ts). AuthContext sets both synchronously,
// before it sets its own state, so a child's effect never runs against a stale
// value.
//
// Every queue entry carries the user and the household it was made for, and
// only the signed-in user's entries for the active household are shown or
// replayed. Entries from before these fields existed have neither: they belong
// to the first user to open the app after the upgrade, in whichever household
// is active then (`adoptLegacyEntries` stamps both at that moment). A write is
// refused while no household is known, so a new entry always has both.
import type { QueueEntry } from './writeQueue';

let activeHousehold: string | null = null;
let activeUser: string | null = null;

export function setActiveHousehold(id: string | null): void {
  activeHousehold = id;
}

export function getActiveHousehold(): string | null {
  return activeHousehold;
}

export function setActiveUser(id: string | null): void {
  activeUser = id;
}

export function getActiveUser(): string | null {
  return activeUser;
}

/** Thrown instead of sending or queueing a write when no household is known. */
export class NoHouseholdError extends Error {
  constructor() {
    super('Choose a household first');
    this.name = 'NoHouseholdError';
  }
}

/** The household and user to stamp on a write, read once when the write starts. Throws NoHouseholdError. */
export function writeScope(): { household: string; owner: string | null } {
  if (!activeHousehold) throw new NoHouseholdError();
  return { household: activeHousehold, owner: activeUser };
}

/**
 * The signed-in user's entries for `household`. An entry with no household or
 * no owner counts as the active one's until it is adopted (it is only ever
 * looked at by the user and household that are active). With nothing known,
 * only entries that carry neither.
 */
export function entriesFor(
  entries: QueueEntry[],
  household: string | null = activeHousehold,
  user: string | null = activeUser,
): QueueEntry[] {
  return entries.filter((e) => (e.household ?? household) === household && (e.owner ?? user) === user);
}
