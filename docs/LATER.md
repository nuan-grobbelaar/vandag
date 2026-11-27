# Later — non-TUI work parked during the TUI build

Found while building `tui/` (see `tui-design.md`). Each item affects the web
app and/or the PocketBase server, not just the TUI. Repros come from reviews
that ran the real code (hook functions in node, web logic in Vitest).
Items marked **FIXED** are done in the repo; hook fixes still need copying to
the Pi by hand.

## Server hook — `pb_hooks/recurrence.pb.js`

A ready-made task card ("Fix recurrence hook bugs") exists in the Claude
session; it expires a week after 2026-11-26.

1. **Weekly INTERVAL ≥ 58 with BYDAY lands on the wrong weekday.** The BYDAY
   scan stops at 400 days, then falls back to the completed task's weekday.
   Repro: `FREQ=WEEKLY;INTERVAL=60;BYDAY=MO;TZOFFSET=60`, due Wed
   2026-11-25 → next is Wed 2028-01-19. The TUI caps weekly `every` at 52
   until this is fixed (lift the cap after).
2. **FIXED (2026-11-27, not yet deployed).** ~~Done → undo → done spawns a
   duplicate next occurrence.~~ The hook now skips the spawn when the series
   already has a later task (any status), which also covers a moved next
   occurrence. A deleted next occurrence respawns on re-completion, by design.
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

1. **FIXED (2026-11-27).** ~~A rejected queued write is dropped silently,
   including on an expired session.~~ Refusals toast and revert; an invalid
   session (which PocketBase answers with 404 on update/delete) keeps the
   queue and asks the user to sign in; stuck server errors back off and offer
   Discard.
2. **FIXED (2026-11-27).** ~~A newer write overtakes an older queued one.~~
   Writes are serialised per record and queue behind pending entries.
3. **FIXED (2026-11-27).** ~~A queued shared toggle wipes other members'
   completions.~~ Live and queued toggles rebuild from a fresh GET; old-shape
   entries merge rather than overwrite.
4. A queued create has no `recordId`, so it gets no overlay or pending badge —
   an offline create vanishes from the UI until it syncs.
5. **Partly fixed.** `queuedAt` is now strictly increasing within a tab; two
   tabs queuing in the same millisecond can still tie.
6. **Partly fixed.** Creates now carry a client-generated id, so a queued
   create replayed after a lost response is adopted, not duplicated (the TUI
   does the same). A live create that fails with a 5xx and is retried from
   the form still gets a new id.
7. Drain only runs on `online` / `visibilitychange` / mount / queue change —
   no periodic retry, so a flaky connection that never fires `online` never
   drains.
8. A queued `claim` replays `assignee: [me]` unconditionally, overwriting a
   claim another member made in the meantime (the live `claim` has the same
   race). Check the task is still unassigned first.
9. **FIXED (2026-11-27).** ~~5xx and 429 on replay are dropped.~~ Network,
   408, 429 and 5xx keep the entry and retry with backoff.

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

Also waiting to deploy (from the 2026-11-27 fixes):

6. Copy the fixed `pb_hooks/recurrence.pb.js` (duplicate-occurrence guard).
7. Rebuild and redeploy the web app so the offline-queue fixes reach users.
   Queued entries already in browsers are compatible.

## Schema file drift

`vandag-pb-schema.json` doesn't import as a whole: the access rules on
households, members and tasks reference `vandag_members.user`, which isn't in
the file (the live server has it, added by hand). Add the field to the file.
