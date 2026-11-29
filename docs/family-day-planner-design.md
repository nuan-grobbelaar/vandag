> Note: the UI now calls a household a "space" (the database keeps the name `household`). See `docs/tui-design.md` §11.11.

# Family Day Planner — Design Document

**Audience:** a Claude coding agent (Claude Code / Cowork) implementing the app.
**Scope split:**
- **Agent writes:** the **React PWA client** *and* the **PocketBase hooks** (`pb_hooks/*.pb.js` — recurrence generation, server-side field stamping, and the M4 push trigger). The hooks live in this repo; the owner deploys them by dropping them into PocketBase's `pb_hooks/` directory.
- **Owner creates:** the PocketBase **collections, fields, and API rules** (the "schema") via the Admin UI, following the contract in §4. The agent does *not* create collections — it codes against §4 and authors hooks that assume those collections exist.

Assumptions the agent should treat as decided unless told otherwise are marked `[?]`.

---

## 1. Context & goals

A shared household planner where **anyone can add a task and assign it to anyone**, and each person gets a **focused, single-person day view** showing only their slice. It replaces the "one shared calendar everyone has to mentally filter" failure mode with *loose input, strict output*.

Two surfaces from one codebase:
- **Phones** — per-person, installed PWA, quick capture + own day view.
- **Wall tablet (kitchen)** — installed PWA in kiosk mode, cycling through each person's day view.

### Goals
- Zero-friction capture: add a task in under three taps, assignment optional.
- A per-person day view that is the primary product surface.
- An **unassigned inbox pool** anyone can add to and anyone can claim from.
- Live updates across devices (phone claim → tablet reflects it within ~1s).
- Installable PWA, offline-tolerant for *reads*, kiosk-capable.
- **Multi-tenant from day one.** Nothing about "which family" is hardcoded: all data is scoped to a `household`, and the codebase is generic enough to share. Supports both *self-host per family* (each runs its own PocketBase) and *one shared instance, many households* — see §5.5.

### Non-goals (v1)
- Mailbox / email scanning (explicitly dropped).
- **Signup / invite flow and a signup UI.** Multi-tenancy itself is *in scope* (see below) — but households, users, and members are created by hand in the PocketBase Admin UI for now. A self-serve signup/invite flow is a later phase.
- Offline *writes* / conflict resolution in v1 — deferred to M5, see §6 + §5.3.
- Push notifications in v1 — deferred to M4, see §6 + §5.4.
- Native apps. PWA only.

---

## 2. Requirements

### Functional
0. **Tenancy:** every record belongs to a `household`. An authenticated user only ever reads or writes records in their own household; realtime events are likewise scoped. The client never sees another household's data because the *server rules* enforce it (§4.4), not client-side filtering.
1. Auth: each family member signs in `[?]` (see §5.1 for the tablet exception).
2. Create a task: title (required), optional due date/time, optional assignee, optional notes, optional recurrence.
3. Leave a task unassigned → it lands in the shared **inbox pool**.
4. Claim an inbox task (assign to self) or assign/reassign to anyone.
5. Per-person **day view**: timed items in chronological slots + an "anytime today" bucket for untimed items.
6. Mark done / undo; completed items show struck-through and de-emphasised for the rest of the day.
7. **Recurring chores** with optional rotation (e.g. dishwasher alternates between two members). Completing an occurrence generates the next and advances the rotation.
8. Person switcher (avatar row) + inbox tab with an unclaimed-count badge.
9. Kiosk mode: auto-cycle day views on a timer, screen-wake-friendly.

### Non-functional
- Realtime propagation < ~1s on home LAN (PocketBase realtime subscriptions).
- App shell loads offline; last-synced data readable offline.
- Cheap to run on existing infra (Raspberry Pi + Cloudflare Tunnel).
- Small dependency surface; owner is a TS/Node engineer and will maintain this solo.

### Constraints
- Backend is **PocketBase** (owner-managed). No separate API tier in v1.
- Deployment reuses existing Raspberry Pi + Cloudflare Tunnel + GitHub Actions → Watchtower pipeline.
- Timezone: per-household, stored on `households.timezone` (IANA, e.g. `Europe/Amsterdam`). Day bucketing uses the household tz, not the device tz, so a phone abroad still shows the household's day correctly.

---

## 3. Proposed design

### 3.1 Architecture

```
┌─────────────────────────┐         ┌──────────────────────────┐
│  React PWA (this build)  │  HTTPS  │  PocketBase (owner-run)   │
│  Vite + TS               │◄───────►│  - collections (§4)       │
│  - app shell (SW cached) │  + WS   │  - auth (users)           │
│  - PocketBase JS SDK     │ realtime│  - realtime subscriptions │
│  - realtime hooks        │         │  - pb_hooks (recurrence,  │
│  - kiosk cycler          │         │    push) — owner-provided │
└─────────────────────────┘         └──────────────────────────┘
        Cloudflare Tunnel ── Raspberry Pi
```

The client talks **only** to PocketBase via its JS SDK. No custom backend in v1. Recurrence generation and (later) push are PocketBase-side concerns the owner implements; the client codes against their observable effects (new records appearing, records mutating), which arrive over the same realtime channel.

### 3.2 Frontend stack (decided)

| Concern | Choice | Why |
|---|---|---|
| Build | **Vite + React 18 + TypeScript** | Owner's stack; fast; PWA plugin support. |
| PWA | **`vite-plugin-pwa`** (Workbox under the hood) | Manifest + SW generation with minimal config. |
| Backend SDK | **`pocketbase`** (official JS SDK) | Auth, CRUD, realtime in one client. |
| Routing | **React Router v6** | `/day/:memberId`, `/inbox`, `/login`. Small, familiar. |
| Server state | **PocketBase realtime + a thin custom store** (React Context + hooks). **No TanStack Query / Redux.** | Realtime subscriptions make a fetch-cache layer redundant and add ceremony. |
| Dates | **`date-fns`** + **`date-fns-tz`** | Timezone-correct day bucketing without a heavy lib. |
| Recurrence (client display only) | **`rrule`** | Parse/expand RRULE strings for preview; generation is server-side. |
| Styling | `[?]` **Tailwind** (assumed) | Fast, matches a utility workflow. Swap if owner prefers CSS modules. |

Pin exact versions at scaffold time and record them in §6 acceptance for M0.

### 3.3 Module / file layout (the agent should create exactly this)

```
src/
  main.tsx                  # entry, router mount, PWA register
  App.tsx                   # shell: avatar switcher + <Outlet/>
  pb.ts                     # PocketBase client singleton + typed helpers
  types.ts                  # TS types mirroring the §4 schema
  auth/
    AuthContext.tsx         # current user/member, login/logout
    LoginPage.tsx
  data/
    useMembers.ts           # realtime members list
    useTasks.ts             # realtime tasks, filtered selectors
    mutations.ts            # createTask, assign, toggleDone, claim
    dayBucketing.ts         # split a member's tasks into timed[] + anytime[]
  views/
    DayView.tsx             # per-person day (the core surface)
    InboxView.tsx           # unassigned pool
    QuickAdd.tsx            # bottom-sheet add form
    TaskRow.tsx             # single task line (checkbox, time, title)
    AvatarSwitcher.tsx      # top row incl. inbox tab + badge
  kiosk/
    KioskCycler.tsx         # auto-rotate day views; wake lock
  pwa/
    manifest config lives in vite.config.ts
  styles/ …

pb_hooks/                   # agent-authored, owner-deployed into PocketBase
  stamp.pb.js               # force household + created_by on create
  recurrence.pb.js          # generate next occurrence on chore/recurring done
  push.pb.js                # (M4) fire push on assignment — calls the sidecar
```

Keep components dumb; put all PocketBase interaction in `data/`. Views consume hooks, never import `pb.ts` directly (except `AuthContext`).

### 3.4 Key flows (end-to-end)

**A. Quick-add → inbox → claim → appears on day**
1. User taps Quick add, types "Order acoustic panels", leaves assignee empty, submits.
2. `createTask()` writes `{ title, assignee: null, status: 'open' }`. `stamp.pb.js` server-side sets `household` and `created_by` from the auth record — the client sends neither.
3. Record appears via realtime on every device; `InboxView` badge increments.
4. Partner opens inbox, taps Claim → `claim(taskId, partnerMemberId)` sets `assignee`.
5. Realtime update removes it from inbox, `DayView` for the partner shows it in "anytime today".

**B. Complete a rotating chore**
1. Chore occurrence `{ type:'chore', assignee:A, recurrence:'FREQ=DAILY', series_id, rotation:[A,B] }` shown on A's day.
2. A taps done → `toggleDone()` sets `status:'done', done_at`.
3. **`recurrence.pb.js` (agent-authored, owner-deployed, §4.3):** on the open→done edge of a recurring task, PB creates the next occurrence with `assignee` advanced per `rotation` and `due` advanced per `recurrence`.
4. New occurrence arrives via realtime and lands on B's day. Client did nothing special beyond marking done — it just renders what appears.

**C. Live cross-device**
1. Tablet is on `DayView` for Alex (kiosk).
2. Partner adds a timed task for Alex on their phone.
3. Realtime `create` event → `useTasks` updates → tablet slots it in without reload.

---

## 4. Data model contract (owner creates in PocketBase; agent codes against this)

The agent does **not** create these. It mirrors them in `src/types.ts` and treats the field names/types below as fixed. If the owner's final schema differs, only `types.ts` and the `data/` layer should need touching.

**Tenancy key:** `household` is the tenant. `members` and `tasks` each carry a `household` relation, and the authenticated `users` record carries its own `household`. Every access rule (§4.4) reduces to "this record's household equals the caller's household." The client stamps `household` onto anything it creates (from `pb.authStore.record.household`); the rules reject a mismatch.

### 4.0 `households`
| field | type | notes |
|---|---|---|
| `id` | auto | the tenant id |
| `name` | text | e.g. "Alex's household" |
| `timezone` | text | IANA tz, e.g. `Europe/Amsterdam`. Day bucketing uses this, not the device tz. |

### 4.0b `users` (auth collection)
Standard PocketBase auth fields **plus**:
| field | type | notes |
|---|---|---|
| `household` | relation → `households` | the tenant this login belongs to. Source of truth for `@request.auth.household` in every rule. |

> A login is linked to a person via `members.user`. `users.household` and that member's `household` must match — set both when creating the pair in the Admin UI.

### 4.1 `members`
| field | type | notes |
|---|---|---|
| `id` | auto | |
| `household` | relation → `households` | tenant. Required. |
| `name` | text | display name |
| `color` | text | hex, drives avatar/accent |
| `initial` | text | 1–2 chars for avatar fallback `[?]` (or an `avatar` file field) |
| `role` | select | `adult` \| `child` |
| `user` | relation → `users` | nullable; links a member to a login. Null = a profile with no own login (young child). |
| `sort` | number | avatar row order |

### 4.2 `tasks`
| field | type | notes |
|---|---|---|
| `id` | auto | |
| `household` | relation → `households` | tenant. Required. Set server-side by `stamp.pb.js` on create, not by the client. |
| `title` | text | required |
| `notes` | text | optional |
| `assignee` | relation → `members` | **nullable → null means it's in the inbox pool** |
| `created_by` | relation → `members` | set server-side by `stamp.pb.js` on create. |
| `due` | date (datetime) | nullable. Null = no date (backlog); dated but `all_day` = untimed "anytime". |
| `all_day` | bool | true = show in "anytime today", false = timed slot |
| `type` | select | `task` \| `chore` \| `event` |
| `status` | select | `open` \| `done` |
| `done_at` | date | set when marked done |
| `recurrence` | text | RRULE string, nullable |
| `series_id` | text | groups occurrences of one recurring series, nullable |
| `rotation` | json | ordered array of `member.id` for rotating chores, nullable |
| `source` | select | `manual` \| `calendar` (calendar reserved for a later phase) |

> **Timed vs untimed:** a task is "timed" iff `due != null && all_day == false`. Bucketing logic (`dayBucketing.ts`) depends on `due`, `all_day`, `status`, and the household's `timezone` (to decide which day a `due` falls on).

### 4.3 Server-side hooks (agent writes in `pb_hooks/`; owner deploys)
PocketBase hooks are JS files in `pb_hooks/` executed by PocketBase's embedded JS VM (goja) — **not** Node. That VM has no npm/native modules and only a subset of JS builtins, so hooks must be written in plain, dependency-light JS using the PocketBase JS hook API (`onRecordCreate`, `onRecordAfterUpdateSuccess`, `$app`, etc.). Do not `require()` Node packages. If a pure-JS lib (e.g. `rrule`) is needed, first verify it runs under goja; otherwise hand-roll the small amount of logic (preferred here — see below).

**Hook 1 — `stamp.pb.js` (needed from M1).** On create of `tasks` and `members`, force-set from the authenticated user, ignoring whatever the client sent:
- `household` = the auth record's `household`.
- `tasks.created_by` = the `members` record linked to the auth user (look up `members` where `user = @request.auth.id`).

This makes tenancy tamper-proof (client can't spoof `household`) and lets the create rule stay trivial (§4.4). The client therefore does **not** send `household` on create.

**Hook 2 — `recurrence.pb.js` (M2).** On a `tasks`/`chore` record transitioning to `status:'done'` where `recurrence` is set, create the next open occurrence:
- `due` advanced per the `recurrence` rule.
- `assignee` advanced per `rotation` (next id, wrapping) if `rotation` is non-empty; else unchanged.
- same `series_id`, `title`, `type`, `recurrence`, `rotation`, `household`; `status:'open'`, `done_at` cleared.
- Bind to `onRecordAfterUpdateSuccess("tasks")` and compare old vs new `status` to fire only on the open→done edge (guard against re-entrancy / repeated saves).

Recurrence math: support a pragmatic subset — `FREQ=DAILY|WEEKLY|MONTHLY` with optional `INTERVAL`, and `BYDAY` for weekly — computed directly with date arithmetic in the hook. This covers household chores. Don't pull in a full RRULE engine server-side unless the subset proves insufficient; the client uses `rrule` only to *preview* upcoming dates, which is a display concern and stays client-side.

**Testing hooks locally (agent):** run the PocketBase binary with this repo's `pb_hooks/` mounted (`./pocketbase serve`), exercise via the client or Admin UI, watch PB logs. See the dev loop in §6.

### 4.4 PocketBase access rules (owner-defined; agent assumes)
Trust model: **within a household, everyone can do everything; across households, nothing is visible.** Isolation is enforced entirely by these rules — the client does no household filtering and must not rely on any stricter per-field ACL.

Concrete rule expressions the owner sets (the agent assumes these hold):

```
# members  — list/view/create/update/delete
household = @request.auth.household

# tasks — list / view
household = @request.auth.household

# tasks — create  (hook stamps household + created_by; rule only checks auth)
@request.auth.id != ""

# tasks — update / delete
household = @request.auth.household
```

Two consequences the agent must respect:
- **The client does not send `household` on create.** `stamp.pb.js` (§4.3) force-sets it from the auth record, so the client can't spoof or forget it, and the create rule stays a bare auth check. Sending `household` from the client is unnecessary and would be overwritten.
- **Realtime is auto-scoped.** PocketBase applies the list/view rule to realtime events, so `subscribe('*')` only delivers this household's records. No client-side household filter is needed anywhere.

---

## 5. Deep dives

### 5.1 Auth & the tablet problem
Phones: per-person email/password login via PocketBase `users`; `AuthContext` resolves the logged-in `user` → its `members` record and sets "me" (drives default day view + which member is highlighted). `household` is *not* something the client stamps — the `stamp.pb.js` hook handles it server-side — so `AuthContext` only needs `me: Member | null`. The kiosk account belongs to a household too, so kiosk mode is scoped for free.

The wall tablet isn't one person. Two options — **decision: (a) for v1** `[?]`:
- **(a) Dedicated kiosk account** — a single `users` record ("Kitchen") auto-logs-in on the tablet (long-lived token in the SW/localStorage). Kiosk mode ignores "me" and cycles all members. Simplest; the tablet can read/write for anyone, which matches the household trust model.
- (b) No-auth local read-only build — more work, loses write capability at the tablet. Rejected for v1.

`AuthContext` therefore exposes `me: Member | null` (null in kiosk) and `isKiosk: boolean` (from a build flag or a `?kiosk=1` install URL).

### 5.2 Realtime & the store
`useTasks` subscribes to the `tasks` collection on mount (`pb.collection('tasks').subscribe('*', …)`) and maintains an in-memory array reconciled on `create`/`update`/`delete` events, seeded by one initial `getFullList()`. Selectors derive per-member and inbox views. Same pattern for `useMembers`. Rationale: dataset is tiny (tens–hundreds of rows), so hold it all client-side and filter in memory rather than per-view queries. Reconnect: PocketBase SDK auto-reconnects; on reconnect, re-run `getFullList()` to heal any missed events.

### 5.3 Offline behaviour (v1: reads only via retry toast; M5: real read cache + write queue)
Workbox precaches the app shell (HTML/JS/CSS/icons). Through M3, data is **not** offline-first: on cold start with no network, show an offline placeholder (no persisted last-known data yet — that's M5). **Writes require connectivity** — if a mutation fails, surface a retry toast; do not silently queue. An IndexedDB write-queue was deferred for v1 (iOS Safari lacks Background Sync, so it needs foreground-retry plumbing, not true background sync) but is now planned for M5 once real usage showed the retry-toast-only approach isn't enough — see M5 in §6 for scope (localStorage read cache + IndexedDB write queue, foreground-retry only, last-write-wins).

### 5.4 Push notifications (deferred to M4 — design only)
The constraint: PocketBase's JS VM can't run the Node `web-push` library, so VAPID signing can't happen inside a hook. Split it: a tiny **Node push sidecar** (agent-authored, in `push-sidecar/` in the repo) owns the VAPID keys and `web-push`; a hook `push.pb.js` fires on assignment and makes an HTTP call to the sidecar with the assignee + payload. The owner deploys both (sidecar as a small container alongside PocketBase; hook into `pb_hooks/`). Client side (M4): register a push subscription in the SW, persist it (a `push_subs` collection keyed by member), handle `push` events to notify the assignee. **v1 relies on realtime + the always-on tablet instead.** Leave a `pwa/push.ts` seam but don't wire it until M4.

### 5.5 Multi-tenancy & sharing the code
Isolation is a single invariant: **a record is visible iff its `household` equals the caller's `household`**, enforced by the §4.4 rules and inherited automatically by realtime. The client is written as if it's the only household in the world — it never filters by household, never displays a household picker, and reads its own `householdId` only to stamp creates. This keeps the multi-tenant machinery almost entirely in the rules, so the frontend stays simple whether one family or fifty share the instance.

The isolation is now tamper-proof: `stamp.pb.js` sets `household` from the auth record on every create, so a malicious or buggy client can't place a record in another household, and the read/update/delete rules confine visibility. The remaining care is server-side: the stamp hook must resolve `household` and the caller's `members` record correctly from `@request.auth`, and the recurrence hook must fire only on the open→done edge. The client is written as if it's the only household in the world — it never filters by household, never shows a household picker, and doesn't send `household` at all.

Two supported deployment shapes, same codebase:
- **Self-host per family** — each family runs its own PocketBase + static build; typically one household per instance. Multi-tenancy is inert but harmless. Sharing = share the repo.
- **One shared instance** — many households on one PocketBase. Multi-tenancy is load-bearing. Sharing = share a URL. This is the mode that will eventually need the deferred signup/invite flow (see §6 open questions); until then, households are provisioned in the Admin UI.

Because nothing is hardcoded to a specific family, the repo is publishable as-is (no secrets in the client; the PB URL is an env var).

### 5.6 Kiosk mode
`KioskCycler` renders `DayView` for each member in `sort` order, advancing on a timer (default 20s `[?]`). Uses the **Screen Wake Lock API** to keep the tablet awake while visible; re-acquires the lock on `visibilitychange`. Manifest `display: fullscreen`. Entered via `?kiosk=1` on the installed URL or a build flag. No login UI in kiosk; uses the §5.1(a) kiosk account.

---

## 6. Implementation plan

Phased so each milestone is independently demoable. Acceptance criteria are the definition of done.

**M0 — Scaffold**
- Vite + React + TS project, `vite-plugin-pwa`, `pocketbase`, router, `date-fns(-tz)`, `rrule` installed and **exact versions recorded in README**.
- `pb.ts` connects to a configurable PB URL (env var). `types.ts` mirrors §4.
- Dev loop documented (below). App builds and installs as a PWA (passes an install prompt on Chrome/Android).
- *Accept:* `npm run build` succeeds; Lighthouse PWA installability check passes; app renders an empty shell against a running PocketBase.

**M1 — Core loop**
- `pb_hooks/stamp.pb.js`: force `household` + `created_by` on create (required for creates to be correctly scoped).
- Login (phone) + `AuthContext` resolving "me".
- `DayView` with timed slots + "anytime today", `TaskRow` with done toggle.
- `QuickAdd` (title, optional due/time, optional assignee, notes).
- `InboxView` + claim; `AvatarSwitcher` with inbox badge count.
- Realtime wired (`useTasks`, `useMembers`); cross-device create/claim reflected < ~1s.
- *Accept:* Flows A and C from §3.4 work end-to-end on two devices against real PocketBase; a created task lands in the creator's household and nowhere else.

**M2 — Recurrence + chores**
- Create chores with a recurrence rule + optional rotation in QuickAdd; `rrule` used client-side to preview upcoming dates.
- `pb_hooks/recurrence.pb.js`: on open→done of a recurring task, generate the next occurrence with `due` and `assignee` (rotation) advanced (§4.3). Handle the supported FREQ subset.
- Render recurring occurrences; completing one marks it done and (via the hook) spawns the next.
- *Accept:* Flow B works end-to-end — a rotating chore, when completed, reappears on the next member's day with the correct next date, driven by the deployed hook.

**M3 — PWA polish + kiosk**
- Manifest (icons, name, theme, `display`), offline app-shell caching, failed-write retry toast.
- `KioskCycler` with wake lock and `?kiosk=1` entry; kiosk account auto-login.
- *Accept:* installs on iOS + Android + tablet; shell loads offline; tablet cycles members and stays awake.

**M4 — Push (later)**
- `push-sidecar/` (Node + `web-push`) and `pb_hooks/push.pb.js` that calls it on assignment (§5.4).
- `pwa/push.ts` subscription + SW `push` handler; persist subscription in a `push_subs` collection.
- *Accept:* assignee receives a notification when a task is assigned to them while backgrounded, end-to-end through the deployed sidecar + hook.

**M5 — Offline reads + writes (later)**

Reverses §5.3's original "no offline-first, no write queue" stance — that was the right default for v1, but real usage (phone data off, spotty wifi) showed it's worth building. Read caching and write queueing are separable; land read caching first.

- **Read cache:** on every successful `members`/`tasks` fetch, persist the list to `localStorage` (dataset is tiny per §5.2 — no need for IndexedDB just for this). On load, hydrate initial state from that cache immediately, then reconcile with a live fetch/realtime as usual. Turns the current "offline placeholder" (M3) into "last-synced data" for the common case where a device *has* loaded data before.
- **Write queue:** an IndexedDB-backed queue for failed mutations (`createTask`, `claim`, `toggleDone`) — persist the intended write, retry automatically on reconnect (`online` event / visibilitychange), surface queued-but-not-yet-synced state in the UI rather than just the current retry toast (M3). Needs to actually solve what §5.3 flagged as the reason this was deferred: iOS Safari has no Background Sync API, so retry has to be foreground-only (on app open/reconnect), not a true background sync — set that expectation up front rather than silently promising more than it delivers.
- Conflict handling: last-write-wins is fine at this scale (small household, low write concurrency) — no operational-transform/CRDT complexity needed.
- *Accept:* turning off phone data, reopening the app, still shows the last-synced day view; marking a task done while offline queues it, shows a "will sync" state, and actually syncs once connectivity returns without user action.

### Dev loop (for the agent)
- Install: `npm install`. Run: `npm run dev` (Vite dev server). Build: `npm run build`. Preview built PWA: `npm run preview`.
- Requires a running PocketBase reachable at `VITE_PB_URL` with the §4 collections. If unavailable, the agent may run PocketBase locally (download the binary) with this repo's `pb_hooks/` present, or mock the `data/` layer behind its hook interfaces — but must not diverge the interfaces from §4.
- **Hooks:** develop and test them against a local PocketBase (`./pocketbase serve` with `pb_hooks/` in place). Iterate by editing the `.pb.js` files and letting PocketBase reload them; verify via the client or Admin UI and PB logs. The owner deploys the same files unchanged.
- Logs: browser console for client; PocketBase Admin UI + PB logs for server state (including hook `console.log`). Verify realtime by mutating in the Admin UI and watching the client update.
- Type-check in CI (`tsc --noEmit`); lint with the project ESLint config.

### Open questions
- **Signup / invite flow (deferred, future phase).** Multi-tenancy is built in, but self-serve onboarding isn't. Until then, a household + its users/members are created in the Admin UI, and the app is handed a working login. When built, this needs: a signup that creates a `household` + first `user` + `member` atomically, and an invite mechanism to add users to an *existing* household (token link, or Admin-created). Likely wants a small server-side hook to keep `users.household` and `members.household` consistent. Out of scope for M0–M4.
- `[?]` Tailwind vs CSS modules — pick at M0, note in README.
- `[?]` Tablet auth: confirm the kiosk-account approach (5.1a) is acceptable to the owner.
- `[?]` Avatar: initials-only, or an uploaded image `avatar` file field on `members`?
- `[?]` Kiosk cycle interval and whether it should pause on touch.
- `[?]` "Backlog" (dated-but-no-day / undated) tasks: shown anywhere in v1, or hidden until dated? Assumed hidden from day views until they have a `due`.

---

## 7. Rollout & "is it working"

- **Deploy:** static build served via the existing Raspberry Pi + Cloudflare Tunnel; CI on push to `main` (GitHub Actions build → image → Watchtower pulls). PocketBase runs alongside as today.
- **Health signals (informal, household-scale):** app installs and opens on all three devices; a task added on any device appears on the correct day view within ~1s elsewhere; the inbox badge count matches unassigned open tasks; completing a chore (post-M2 hook) advances the rotation.
- **Rollout:** no feature flags needed at this scale. Ship per milestone; the tablet is the "canary" — if kiosk mode misbehaves it's visible immediately without affecting phone use.
- **Rollback:** Watchtower pins to the previous image tag; PocketBase data is unaffected by client rollbacks.

---

### Handoff note for the implementing agent
Build **M0 → M3** as the v1 (M4 push is later). You write both the React client *and* the `pb_hooks/*.pb.js` files; the owner creates the collections/fields/rules (§4) and deploys your hooks. Keep all PocketBase coupling in the client inside `src/data/` and `AuthContext`. Do **not** create collections — code against §4 and write hooks that assume those collections exist. Write hooks in dependency-light JS for PocketBase's goja VM (no Node modules). When a `[?]` blocks you, pick the stated default, note the assumption in the README, and keep moving.
