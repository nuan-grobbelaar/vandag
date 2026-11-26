# Later — non-TUI work parked during the TUI build

Found while building `tui/` (see `tui-design.md`). Each item affects the web
app and/or the PocketBase server, not just the TUI. Parked on purpose; pick
up when the TUI is done. Repros come from reviews that ran the real code
(hook functions in node, web logic in Vitest).

## Server hook — `pb_hooks/recurrence.pb.js`

A ready-made task card ("Fix recurrence hook bugs") exists in the Claude
session; it expires a week after 2026-11-26.

1. **Weekly INTERVAL ≥ 58 with BYDAY lands on the wrong weekday.** The BYDAY
   scan stops at 400 days, then falls back to the completed task's weekday.
   Repro: `FREQ=WEEKLY;INTERVAL=60;BYDAY=MO;TZOFFSET=60`, due Wed
   2026-11-25 → next is Wed 2028-01-19. The TUI caps weekly `every` at 52
   until this is fixed (lift the cap after).
2. **Done → undo → done spawns a duplicate next occurrence.** The
   `wasOpen && isDone` trigger fires on every open→done. Skip if an open task
   with the same `series_id` and due already exists.
3. **All-day repeats shift a day after a DST change.** TZOFFSET is fixed at
   creation. All-day DAILY created 1 Jul 2026 (TZOFFSET=120): the 8 Nov
   occurrence is stored as 7 Nov 22:00Z.
4. **Timed repeats drift an hour across DST**, same cause. A 09:00 weekly made
   in winter lands at 10:00 after 29 Mar.

3 and 4 need a design decision: the hook has no `Intl`, so it can't compute
an offset for a new date (options: read the household IANA zone plus an
embedded DST rule table; keep all-day on the calendar date; precompute on
the client).

## Web app — offline queue (M5: `src/data/writeQueue.ts`, `WriteQueueContext.tsx`, `mutations.ts`, `useTasks.ts`)

1. A queued write the server rejects is dropped with only `console.warn`; the
   user is never told. Includes 401/403, so an expired session silently
   discards queued work.
2. A direct write made while an older queued write for the same record exists
   goes straight to the server; the stale queued patch overwrites it when the
   queue drains.
3. A queued `toggleTaskDoneFor` stores `completed_by` built from local state,
   so replay can wipe another member's completion (the live path has no fresh
   GET either).
4. A queued create has no `recordId`, so it gets no overlay or pending badge —
   an offline create vanishes from the UI until it syncs.
5. `list()` sorts by `queuedAt` in ms, but IndexedDB returns rows in UUID key
   order: two writes in the same millisecond can replay out of order.
6. A create that reached the server but timed out is queued and replayed,
   creating a duplicate (creates aren't idempotent). The TUI shares this one.
7. Drain only runs on `online` / `visibilitychange` / mount / queue change —
   no periodic retry, so a flaky connection that never fires `online` never
   drains.
8. A queued `claim` replays `assignee: [me]` unconditionally, overwriting a
   claim another member made in the meantime (the live `claim` has the same
   race). Check the task is still unassigned first.
9. 5xx and 429 on replay are dropped like validation errors; a proxy hiccup
   (503 for a minute) deletes every queued write. Only 4xx validation errors
   should drop.

## Web app — realtime (`src/data/DataContext.tsx`)

1. `reconcile` ignores an update for an id it doesn't hold, and there's no
   resync on realtime reconnect (only on `online` / tab visibility). A missed
   event (stream down, tab hidden) is never repaired until the next resync.
   The TUI reloads on every reconnect.
2. No idle / half-open detection: relies on `EventSource` auto-reconnect, and
   the SDK only sets up reconnection after a first successful connect.

## Web app — day bucketing (`src/data/dayBucketing.ts`)

Kept as-is on purpose so the TUI matches; fix both together.

1. All-day tasks stored at UTC midnight show a day early in zones behind UTC
   (`2025-07-31 00:00Z` shows as 30 Jul in New York). The floating-date
   problem `tui-design.md` already flags. Doesn't affect Amsterdam.
2. `taskProgressFor` counts every `completed_by` entry, including members no
   longer assigned, so it can show more done than assigned (3/2).

## Deploy to the Pi (by hand) — device-code sign-in (`tui-design.md` §9.7)

1. Import only the `vandag_device_codes` collection from
   `vandag-pb-schema.json`.
2. Set `VANDAG_WEB_URL` on the PocketBase container.
3. Add the rate-limit rules from `pb_hooks/README.md`, and make PocketBase
   read the real client IP from Cloudflare's header (otherwise all callers
   share one rate-limit bucket).
4. Copy `pb_hooks/device_auth.pb.js` (`scripts/copy-files-to-pi.sh`).
5. Then test `vandag-tui login --server https://pb.example.com`, including the
   real macOS keychain.

## Schema file drift

`vandag-pb-schema.json` doesn't import as a whole: the access rules on
households, members and tasks reference `vandag_members.user`, which isn't in
the file (the live server has it, added by hand). Add the field to the file.
