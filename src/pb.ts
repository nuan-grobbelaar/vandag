import PocketBase, { type RecordModel } from 'pocketbase';
import type { AuthUser, Household, Member, Task } from './types';

const PB_URL = import.meta.env.VITE_PB_URL;

if (!PB_URL) {
  // Fail loud in dev; a missing URL means every request silently 404s otherwise.
  console.error(
    'VITE_PB_URL is not set. Add it to .env.local, e.g. VITE_PB_URL=http://127.0.0.1:8090',
  );
}

/** Single PocketBase client for the whole app. Import this, never `new PocketBase()` elsewhere. */
export const pb = new PocketBase(PB_URL);

// Collection name constants — keep in sync with the owner's schema (§4).
export const Collections = {
  households: 'vandag_households',
  members: 'vandag_members',
  tasks: 'vandag_tasks',
} as const;

export const householdsCollection = pb.collection<Household & RecordModel>(Collections.households);
export const membersCollection = pb.collection<Member & RecordModel>(Collections.members);
export const tasksCollection = pb.collection<Task & RecordModel>(Collections.tasks);

/** The logged-in users record, typed. Null when logged out (or in kiosk mode pre-login). */
export function currentAuthUser(): AuthUser | null {
  const record = pb.authStore.record;
  return record ? (record as unknown as AuthUser) : null;
}
