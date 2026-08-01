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
 */
export function isRetryableFailure(err: unknown): boolean {
  return err instanceof ClientResponseError && (err.status === 0 || err.isAbort);
}
