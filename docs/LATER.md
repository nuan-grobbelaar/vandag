# Later — non-TUI work parked during the TUI build

Found while building `tui/` (see `tui-design.md`). Each item affects the web
app and/or the PocketBase server, not just the TUI. Repros come from reviews
that ran the real code (hook functions in node, web logic in Vitest).
Items marked **FIXED** are done in the repo; hook fixes still need copying to
the Pi by hand.

## Server hook — `pb_hooks/recurrence.pb.js`

A ready-made task card ("Fix recurrence hook bugs") exists in the Claude
session; it expires a week after 2026-11-26.

1. **FIXED (2026-11-27, not yet deployed).** ~~Weekly INTERVAL >= 58 with
   BYDAY lands on the wrong weekday.~~ The BYDAY scan now covers
   `7*interval + 7` days. The TUI's weekly `every` cap of 52 is lifted.
2. **FIXED (2026-11-27, not yet deployed).** ~~Done → undo → done spawns a
   duplicate next occurrence.~~ The hook now skips the spawn when the series
   already has a later task (any status), which also covers a moved next
   occurrence. A deleted next occurrence respawns on re-completion, by design.
3. **All-day repeats shift a day after a DST change.** TZOFFSET is fixed at
   creation. All-day DAILY created 1 Jul 2026 (TZOFFSET=120): the 8 Nov
   occurrence is stored as 7 Nov 22:00Z.
4. **Timed repeats drift an hour across DST**, same cause. A 09:00 weekly made
   in winter lands at 10:00 after 29 Mar.

5. **FIXED (2026-11-27, not yet deployed).** ~~Rotating chores never rotate.~~
   Since multi-assign, `assignee` is a multi relation, so the hook got an
   array and never matched it against `rotation`; every spawn went back to
   `rotation[0]`. Found when the schema file was replaced with the live
   export. The hook now uses the first assignee id.

3 and 4 need a design decision: the hook has no `Intl`, so it can't compute
an offset for a new date (options: read the household IANA zone plus an
embedded DST rule table; keep all-day on the calendar date; precompute on
the client).

6. **Hand-edited INTERVAL / BYMONTHDAY can hang or corrupt the hook (still
   open; found reviewing the local backend).** The app only writes INTERVAL
   1..366 and BYMONTHDAY 1..31, but `recurrence` is a plain text field. A
   rule outside that is trusted by `pb_hooks/recurrence.pb.js`:
   - `FREQ=WEEKLY;INTERVAL=1000000000000;BYDAY=MO`: the BYDAY scan runs
     `7*interval + 7` iterations (~7e12) inside the record-update hook, so one
     completion ties up the server.
   - `INTERVAL` around 1e12 or more overflows the millisecond arithmetic
     (`interval * DAY_MS` past 2^53) into a wrong `due`; a negative INTERVAL
     gives JS `%` results the scan was not written for.
   - `FREQ=MONTHLY;BYMONTHDAY=32` (or negative) never matches a month, so after
     the 60-step guard the hook returns the *current* due: the spawned task has
     the same `due` as the completed one, and the duplicate guard (`due >`)
     does not stop the next completion from spawning another.
   Fix: in the hook, skip the spawn (log it) unless INTERVAL is 1..366 and, for
   MONTHLY, BYMONTHDAY is 1..31, as `localstore` does (`domain.HookRuleUsable`).
   Not changed here on purpose.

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
4. **FIXED (2026-11-27).** ~~An offline create vanishes until it syncs.~~
   Queued creates show at once with the pending badge and are deduped when
   the server copy arrives.
5. **FIXED (2026-11-27).** ~~Same-millisecond writes can replay out of
   order.~~ Replay order is `queuedAt` then entry id, so it is stable.
6. **FIXED (2026-11-27).** ~~A timed-out create is replayed as a
   duplicate.~~ Creates carry a client id kept across form retries; a
   repeat is adopted (and any edited fields patched on).
7. **FIXED (2026-11-27).** ~~No periodic retry.~~ A 60 s drain runs while
   entries are pending and the tab is visible.
8. **FIXED (2026-11-27).** ~~A claim overwrites another member's claim.~~
   Live and queued claims (including old-shape ones) check the task first
   and show "Already claimed by X".
9. **FIXED (2026-11-27).** ~~5xx and 429 on replay are dropped.~~ Network,
   408, 429 and 5xx keep the entry and retry with backoff.

## Web app — realtime (`src/data/DataContext.tsx`)

1. **FIXED (2026-11-27).** ~~No resync after a realtime reconnect.~~
   Every reconnect (and a retried first connect) reloads, without losing
   events that land mid-reload.
2. **FIXED (2026-11-27).** ~~No half-open detection.~~ A failed first
   connect retries with backoff, and a full resync runs every 5 min while
   the tab is visible.

## Web app — day bucketing (`src/data/dayBucketing.ts`)

Fixed in both the web app and the TUI together.

1. **FIXED (2026-11-27), web and TUI.** ~~All-day tasks stored at UTC
   midnight show a day early behind UTC.~~ An all-day due at exactly
   00:00:00.000Z takes its UTC date everywhere, including the edit form,
   which no longer rewrites `due` on unrelated edits.
2. **FIXED (2026-11-27), web and TUI.** ~~Progress can show 3/2.~~ Only
   current assignees' completions count.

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

6. Copy the fixed `pb_hooks/recurrence.pb.js` (duplicate-occurrence guard,
   weekly INTERVAL >= 58 fix, rotation fix), then restart PocketBase.
7. Rebuild and redeploy the web app so the offline-queue fixes reach users.
   Queued entries already in browsers are compatible.

## Schema file drift

**FIXED (2026-11-27).** `vandag-pb-schema.json` is now the live server's own
export (vandag collections only): `vandag_tasks.assignee` is a multi relation
(maxSelect 20), `vandag_tasks.completed_by` is json, and `vandag_members.user`
has its real definition. The export already includes `vandag_device_codes`, so
deploy step 1 may already be done; check the admin UI before importing.

## Several households per account (step 3, `tui-design.md` §11.9) — left for later

Found while building it; the TUI and the server side are done, these are not. (The cap of 10 and
`completed_by`/`rotation` are no longer open: see §11.9.)

1. **Web app with several memberships (step 4).** `src/auth/AuthContext.tsx`
   resolves `me` as the first member row and the web never sends `household`, so
   for an account in several households the web shows the lists of all of them
   mixed and every task create is refused with "choose one by sending
   `household`". **After step 3 is deployed, a user with several memberships
   cannot create tasks from the web app until step 4.** Fine while nobody has a
   second household; step 4 adds the switcher and makes the web send `household`.
2. **`logout` only finds the files of households that a context names.** The
   cache, queue and seen stamp of a household whose context was removed stay on
   disk until deleted by hand.
3. **Realtime events carry no household filter at the server.** An account in
   several households is sent the record events of all of them; the TUI drops the
   other households' (`pbapi.OnlyHousehold`), but the bytes still arrive.
