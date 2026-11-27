import { ClientResponseError } from 'pocketbase';

/**
 * M5: `ClientResponseError.status` is 0 specifically when the request never
 * got a response at all (offline/DNS/connection failure) — confirmed
 * against the SDK's own source (node_modules/pocketbase/dist/pocketbase.es.js),
 * not assumed. Any real server response (400, 404, ...) always has a
 * non-zero status, so this reliably distinguishes "queue it" from "it's a
 * genuine error, surface it normally."
 */
export function isNetworkFailure(err: unknown): boolean {
  return err instanceof ClientResponseError && err.status === 0 && !err.isAbort;
}

/**
 * Should a *replay* attempt be left in the queue for next time, rather than
 * dropped as permanently broken? Broader than isNetworkFailure — also true
 * for an aborted request, which the PocketBase SDK produces on its own
 * (auto-cancellation: a newer request to the same collection+method
 * supersedes an in-flight older one). Found by testing: overlapping drain()
 * calls (e.g. from rapid remounts) can abort an earlier replay attempt —
 * that's "try again," not "this write is broken," and dropping it there
 * silently discarded a real queued write.
 *
 * Also true for the HTTP statuses that mean "the server (or something in
 * front of it) is struggling, not that this write is wrong": 408, 429 and
 * every 5xx. A proxy returning 503 for a minute must not delete the queue.
 */
export function isRetryableFailure(err: unknown): boolean {
  if (!(err instanceof ClientResponseError)) return false;
  const s = err.status;
  return s === 0 || err.isAbort || s === 408 || s === 429 || s >= 500;
}

/**
 * Did a create fail because the client-chosen id is already taken? That means
 * an earlier attempt with the same id reached the server (its answer was lost)
 * and the record should be adopted, not created again.
 */
export function isAlreadyExists(err: unknown): boolean {
  if (!(err instanceof ClientResponseError) || err.status !== 400) return false;
  const code = (err.response?.data as { id?: { code?: string } } | undefined)?.id?.code;
  return code === 'validation_not_unique' || (typeof code === 'string' && code.startsWith('validation_pk'));
}

/** What to do with a queued entry whose replay just failed. */
export type ReplayVerdict =
  /** Keep the entry and stop draining; try again at the next trigger. */
  | 'retry'
  /** Keep the entry, stop draining and block further drains until sign-in. */
  | 'auth'
  /** The server refused this write: drop it, revert it, tell the user. */
  | 'refused';

/**
 * Judge a failed replay. 401 is always an auth problem. Any other 4xx is one
 * only when the local session is no longer valid (`authValid` false); with a
 * valid session it is a refusal (403 rule, 404 gone, ...) and drops. Anything that
 * isn't a ClientResponseError is an unexpected local error and is treated as
 * a refusal (as before the fix) so one broken entry can't wedge the queue.
 */
export function classifyReplayFailure(err: unknown, authValid: boolean): ReplayVerdict {
  if (err instanceof ClientResponseError) {
    // PocketBase treats an expired token as anonymous, and the tasks rules
    // require auth: the denial can come back as 404 (update/delete) or 403
    // (create), not 401. With no valid session, any 4xx is "sign in again".
    if (!authValid && err.status >= 400 && err.status < 500) return 'auth';
    if (err.status === 401) return 'auth';
    if (err.status === 403 && !authValid) return 'auth';
    if (isRetryableFailure(err)) return 'retry';
  }
  return 'refused';
}

/** Human-readable reason for a toast: the server's message when it gave one. */
export function failureReason(err: unknown): string {
  if (err instanceof ClientResponseError) {
    const msg = err.response?.message;
    if (typeof msg === 'string' && msg) return msg;
    if (err.status) return `server said ${err.status}`;
  }
  return err instanceof Error && err.message ? err.message : 'unknown error';
}
