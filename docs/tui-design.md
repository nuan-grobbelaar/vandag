# Vandag TUI — design

A terminal client for the same household/task model as the web app
(`family-day-planner-design.md`), talking to the same PocketBase backend.
Stack: `charmbracelet/bubbletea` (Elm-architecture runtime), `lipgloss`
(styling), `bubbles` (textinput/help/viewport primitives). Go module, single
static binary. (`huh` was planned for the chip rows and dropped in step 4 —
see §1.)

Wireframes: https://claude.ai/artifact/ULhCJ37zVN8Kp9s4fNLxpR (9 screens:
Today, Quick add, Quick add — repeating, All tasks, Inbox, Updates, Task,
Edit task, Help). This doc is the spec behind them; where the two disagree,
the wireframes win.

Non-goals for v1: push notifications (M4 isn't done in the web app either),
kiosk-cycling mode, PWA-specific concerns. Realtime sync and the offline
write queue *are* in scope — they're cheap in Go and the household-shared-
device use case (multiple people, same PocketBase) needs them.

## 1. Why these libraries

- **bubbletea** — the app is a state machine driven by external events
  (keypresses, PocketBase realtime pushes, HTTP responses, a clock tick for
  the evening Tomorrow drawer). That's exactly `Model.Update(Msg) (Model,
  Cmd)`. One root model, nested sub-models per screen, same pattern as the
  React `App.tsx` shell + `<Outlet/>`.
- **lipgloss** — box model + colour for the titled boxes, the yellow
  next-up bar, the cursor bar and the chip rows. No border radius, no
  shadows — the terminal version of the web app's neo-brutalist look.
- **bubbles** — `viewport.Model` for scrolling task notes; `textinput` for
  the quick-add title and time; `help.Model` + `key.Binding` for the footer
  and the Help screen, so the footer is generated from the same keymap that
  handles input and can't drift out of sync. Row lists are a small custom
  renderer (`widgets/taskrow.go`) rather than `list.Model`: Today needs no
  filtering, and the cursor has to step onto the next-up bar and into the
  drawers, which `list.Model` doesn't model.
- **Chip rows are custom, not huh.** `huh.NewSelect().Inline(true)` only
  works inside a huh Form/Group, which takes over enter/tab with its own
  keymap and theme; it can't draw the ChipOn/ChipOff pills, clamps instead
  of wrapping, and has no multi-select or exclusive option. So
  `widgets/chips.go` is one small component for every chip row: single,
  multi (with an exclusive option, e.g. INBOX), and ordered (toggle order
  kept, for `rotate`). `←/→` moves, `space` toggles.

## 2. Process architecture

Everything lives in its own Go module under `tui/` (module path `vandag/tui`),
so the Node project at the repo root is untouched.

```
tui/   (everything below is relative to tui/)
cmd/vandag-tui/main.go   # `vandag-tui` runs the app; `vandag-tui login` runs the device flow headless
internal/
  authstore/      # token storage: OS keychain, 0600-file fallback (§9.5)
  browser/        # open a URL in the user's browser, skipped over SSH (§9.5)
  pbapi/          # PocketBase REST + realtime client (plain net/http + SSE)
    client.go      # base URL, auth header, tasks/members CRUD, auth-refresh
    deviceauth.go  # device-code sign-in client (§9)
    realtime.go    # SSE subscription -> chan Event
  domain/
    types.go        # Household, Member, Task — mirrors src/types.ts exactly
    daybucketing.go # port of src/data/dayBucketing.ts (pure, unit-testable)
    mutations.go    # port of src/data/mutations.ts
    rrule.go        # RRULE + TZOFFSET builder, port of NewTaskPage.tsx's floatingDtstart logic
  writequeue/
    queue.go        # on-disk queued-write log + flush-on-reconnect
  cache/
    store.go        # last-synced members+tasks, read at cold start when offline
  ui/
    app.go          # root tea.Model: screen stack, shared state, chrome
    keymap.go       # global key.Map (also feeds help.Model)
    style.go        # lipgloss palette + titled-box helper
    widgets/
      box.go        # titled box: label in the top border, optional key/hint in top-right or bottom-right
      chips.go      # chip-row component (single, multi, ordered)
      taskrow.go    # list.ItemDelegate for task rows
    screens/
      connect.go    # first-run: server URL, then device-code sign-in (§9; not wireframed)
      today.go      # next-up bar + anytime list + drawers + quick-add bar
      quickadd.go   # inline panel, replaces the bottom drawers while open
      alltasks.go
      inbox.go
      updates.go
      task.go       # read-only detail
      edit.go       # edit panel
      help.go
```

Why REST+SSE over the official PocketBase Go SDK: the SDK is for building a
PocketBase server, not a client. Plain `net/http` against
`/api/collections/vandag_tasks/...` plus `/api/realtime` SSE is small enough
to own outright and keeps the offline/queue handling identical in shape to
`mutations.ts`'s try/catch-and-enqueue pattern.

## 3. The Elm loop, concretely

```go
type Screen int
const (
    ScreenConnect Screen = iota
    ScreenToday
    ScreenAllTasks
    ScreenInbox
    ScreenUpdates
    ScreenTask
    ScreenEdit
    ScreenHelp
)

type Model struct {
    screen        Screen
    history       []Screen        // back-stack, mirrors react-router's navigate(-1)
    members       []domain.Member
    tasks         []domain.Task
    me            string          // logged-in member id
    viewing       string          // member whose day is shown; "" = inbox tab
    quickAddOpen  bool            // quick add is a panel over Today/All/Inbox, not a screen
    offline       bool
    pendingWrites map[string]bool // task id -> queued, drives the SYNC badge
    newSince      []domain.Task   // UpdatesContext.newTasks, drives "● N NEW"
    keys          KeyMap
    help          help.Model
    width, height int
    // per-screen sub-models...
}
```

Messages:

- `tea.KeyMsg` — routed to the open panel first (quick add / edit), then
  the active screen; a small set of keys (`q`, `esc`, `1-9`, `A`, `u`, `a`,
  `?`) are handled at the root, same as the header/footer chrome in
  `App.tsx` living outside `<Outlet/>`.
- `realtimeEventMsg{collection, action, record}` — a goroutine reads the SSE
  stream into a channel, and a re-armed `tea.Cmd` waits on it and returns one
  message per event (testable without a `tea.Program`); updates
  `tasks`/`members` in place and recomputes `newSince` (port of
  `UpdatesContext`: created by someone else, newer than last-seen, assigned
  to me or unassigned). Loads, events and write responses are merged by each
  record's `updated` time, so an older copy never overwrites a newer one.
- `tasksLoadedMsg` / `taskSavedMsg` / `apiErrorMsg{retryable bool}` — results
  of `tea.Cmd`s wrapping HTTP calls. A retryable error (network failure, not
  a 400) enqueues instead of surfacing, exactly like `isNetworkFailure`.
- `tickMsg` (1/min) — re-checks "household-local hour ≥ 18" for the
  Tomorrow drawer and tries a write-queue flush.
- `editorFinishedMsg` — returned by `tea.ExecProcess` after `ctrl+e` hands
  the notes to `$EDITOR`.

## 4. Chrome

Every list screen shares the same frame (see the Today wireframe):

```
ALEX'S DAY                               ● 2 NEW u   WED 25 NOV   [A] ALL TASKS →
[1 ALEX] 2 KIMBERLY  3 INBOX·2
─────────────────────────────────────────────────────────────────────────────────
  …screen body…
┌─────────────────────────────────────────────────────────────────────────── ┐
│ [ + QUICK ADD ]                                                          a │
└────────────────────────────────────────────────────────────────────────────┘
j/k move  space done  e edit  1-3 person  a add  A all tasks  w/t drawers  ? help  q quit
```

- **Header**: screen title left (`ALEX'S DAY`, `ALEX'S TASKS`, `INBOX`).
  Right: `● N NEW u` in accent when `len(newSince) > 0` (the web app's
  shaking "New" link), the household-local date, and the `A` toggle between
  Today and All tasks. Pushed screens (Updates, Task, Edit) swap the tabs
  for a breadcrumb title (`ALEX'S DAY / TASK`) and show `[esc] ← BACK`.
- **Tabs**: one per member plus `INBOX·N` (unassigned open count, same
  filter as `AvatarSwitcher.tsx`). `1`-`9` jump straight to a tab. Active
  tab is a reversed block.
- **Quick-add bar**: always visible on list screens, outlined in accent;
  `a` opens the panel (§5.7) and the bar fills solid while it's open.
- **Footer**: `help.Model.ShortHelpView` over the active screen's
  `key.Binding`s — key bright, description dim. It changes with context
  (the quick-add footer is `tab next field  ←/→ change  …  esc cancel`).
- **Back**: `esc` pops `history`, like `navigate(-1)`. `q` quits from any
  list screen.

## 5. Screens

### 5.1 Connect (`screens/connect.go`, first run and signed-out; not wireframed)
The TUI never asks for a password: sign-in happens in the browser, using the
device-code flow in §9. The screen has two parts.

1. **Server field.** A titled `SERVER` box with a text input, prefilled from
   `--server`, else `$VANDAG_SERVER`, else the last server signed in to (kept in
   `os.UserConfigDir()/vandag/state.json`, `0600`, written atomically). The URL is
   checked as for `login` (https only, plain http for loopback); an error shows
   inline under the field. `enter` continues.
2. **Code box.** A titled `SIGN IN` box with the user code (`WDJB-MJHT`, as a
   highlighted chip), the verification link, a spinner with "waiting for approval
   in your browser…" and a countdown to expiry. The app tries to open
   `verification_uri_complete` (skipped over SSH or with no display, see
   `browser.Open`); when it did not open anything the full link is shown too. The
   device code and the token are never shown. The start response is validated first: the user code must match `[A-Z0-9-]{4,16}` and both links must be plain http(s) URLs with a host, no credentials and no control characters (they need not be on the API host, since the server builds them from `VANDAG_WEB_URL`); anything else is refused. `esc` cancels the poll (its context
   is cancelled) and returns to the field.

A failure (denied, expired, unknown code, network, or a login with no linked
member) replaces the box with `SIGN-IN FAILED` and a plain message; `enter`
starts a new code, `esc` goes back to the field. The footer comes from the
keymap and follows the step: `enter continue  ctrl+c quit` on the field,
`esc cancel  ctrl+c quit` while waiting, `enter new code  esc back  ctrl+c quit`
after a failure. The screen lays out down to 20×6.

On success the token goes to `authstore`, is set on the client, and the app
resolves the member linked to the login (same logic as at start). If no member
is linked it shows the error on this screen and stops. Otherwise it opens that
account's own queue, cache and seen stores, loads, starts the stream and the
token refresher, and lands on Today.

**Start.** The program always starts the bubbletea app:

| stored token | start |
| --- | --- |
| none | Connect, field prefilled |
| refresh succeeds | Today |
| refresh gives 401 | the token is deleted, Connect with a "signed out" notice |
| server unreachable, cache exists | Today from the cache, marked OFFLINE |
| server unreachable, no cache | Connect with an "offline" notice; `enter` retries the stored sign-in (refresh and resolve again), and asks for a device code only if that sign-in is gone or rejected |
| (`--demo`) | Today on sample data; never Connect |

`vandag-tui login --server URL` stays as the plain-text sign-in.

**Mid-session expiry.** A 401 from the queue drain, from a token refresh, or an
auth error from the realtime stream after its own refresh failed, pushes Connect
over the current screen: "signed out — sign in again; N queued changes are kept",
prefilled with the server. Sync stops (a running drain is cancelled before its next entry; queued changes stay on disk). After
signing in again:

- *as the same user on the same server*: Connect pops, the queue is drained, the
  stream is restarted if it had stopped, and the person is back where they were.
  Unsaved text in an open Edit or quick-add panel is kept (nothing was lost by
  signing out).
- *as another user, or on another server*: the old account's queue is not
  replayed. The app switches to the new account's own queue, cache and seen
  stores, lands on Today, and says so in one line; an open Edit or quick-add panel
  is dropped. The old queue file stays on disk for when that user signs in again.

### 5.2 Today (`screens/today.go`)
Port of `DayView.tsx`, top to bottom:

1. **Next-up bar** — the next undone timed task for this member, as a
   full-width accent bar: `23:19  Test  [ ]`. It's pinned above the list,
   not a list row, so it stays visible however far you scroll. The cursor can still sit on it: `k` from the top list row moves up onto the bar (shown with a thick left edge), so `space`/`enter`/`e` act on it like on any row; with no next-up task the cursor stops at row 0.
2. **ANYTIME box** — titled box holding a `list.Model` of the rest of the
   day's tasks (timed ones show their time on the left, untimed don't).
   Rows: title, then right-aligned badges — `62d` in coral for days late,
   `2/3` for shared-task progress, `SYNC` for a queued write — then `[ ]` /
   `[x]`. The **cursor** is an accent bar on the row's left edge plus a
   slightly lighter background; it's separate from the next-up highlight on
   purpose.
3. **Drawers** — two titled boxes side by side, `▾ WATCHING` (key `w`) and
   `▾ TOMORROW` (key `t`), shown in the box's top-right corner. Watching =
   tasks this member created that are assigned elsewhere, with the assignee
   (or `INBOX`) where the checkbox would be — read-only, as in the web app.
   Tomorrow lists tomorrow's tasks from 18:00 household-local time (before
   that it shows `after 18:00`). `w`/`t` move the cursor into that drawer;
   `esc` goes back to the main list.
4. Quick-add bar + footer (§4).

Keys: `j/k` move, `space` toggles done (`toggleTaskDoneFor`; a no-op with a
status message on read-only rows), `enter` opens the task, `e` edits it,
`A` goes to All tasks.

### 5.3 All tasks (`screens/alltasks.go`)
One titled box (`ALL · N`) with dim day headings inside — `NO DATE` first,
then `THU 24 SEP` … `YESTERDAY`, `TODAY` (in accent), `TOMORROW` — grouped
and sorted by `effectiveDue` exactly like `AllTasksView.tsx`. Headings are
list items that the cursor skips. On open, `list.Model.Select` puts the
cursor on the first task of today (else nearest upcoming, else latest
past) — the equivalent of the web's `scrollIntoView`. Extra keys: `g/G`
top/bottom, `/` filter (bubbles list's built-in filtering).

### 5.4 Inbox (`screens/inbox.go`)
Titled box `UNCLAIMED · ANYONE CAN TAKE`. Rows show the due date on the
right; the row under the cursor also shows a `c CLAIM` chip so the action
is visible where you're looking. `c` → `claim(taskID, me)`. A row with a
queued write shows `SYNC` instead and can't be claimed until it syncs.

### 5.5 Updates (`screens/updates.go`)
Pushed screen (`u` from anywhere). Two-line rows: title, then
`due · for you|inbox · by <creator>`, with a relative time on the right,
newest first. `enter` opens, `c` claims an inbox item in place, `esc` goes
back **and marks everything seen** — opening a task and coming back must
not empty the list (same rule as `App.tsx`).

### 5.6 Task and Edit (`screens/task.go`, `screens/edit.go`)
**Task**: title + checkbox; a box of label/value rows (`DUE` with
`62d late` in coral, `FOR`, `ADDED BY`; plus a per-person `COMPLETION` box
for shared tasks you created, same `showBreakdown` rule as the web); a
`NOTES` box rendering markdown with `glamour` inside a `viewport` (`j/k`
scroll). Keys: `space` done (disabled for a non-assignee on a shared task,
same `canToggle` rule), `e` edit, `d` delete → footer turns into
`y confirm  n cancel` in place, no modal.

**Edit**: an accent-bordered panel titled `EDIT TASK` with `enter save` in
the bottom-right corner. Rows, label column on the left, focused row marked
with `>`:

- `title` — `textinput`.
- `for` — multi chip row (several people = each does their own part). For
  a recurring task it becomes single-select, matching the web.
- `when` — `NONE / TODAY / TOMORROW / <date>` chip row, plus `at --:--`.
- `notes` — shown as raw markdown; `ctrl+e` opens it in `$EDITOR` via
  `tea.ExecProcess` instead of an in-terminal textarea.

`tab` next field, `←/→` change, `space` toggle, `esc` cancel (fields reload
from the live record, like `loadFieldsFromTask`). Recurring occurrences get
a one-line note: edits apply to this occurrence only.

### 5.7 Quick add (`screens/quickadd.go`)
Replaces the web app's full-page New Task form. `a` opens an accent panel
titled `QUICK ADD` where the drawers were; the list above stays visible but
dimmed. `> Buy lightbulbs █`, then one line of chip rows:

- `for` — `ALEX / KIMBERLY / INBOX`, defaulting to whoever's tab is active
  (`INBOX` = unassigned).
- `when` — `ANYTIME / TODAY / TOMORROW` (+ a typed date).
- `at` — optional time; only meaningful with a date.

`enter` adds, `esc` cancels. The common case is type title + `enter`.

**Repeating** (`ctrl+r`): the panel title becomes `QUICK ADD · REPEATING`
and grows rows:

- `repeat` — `OFF / DAILY / WEEKLY / MONTHLY`, plus `every N`.
- `on` — weekday chips, WEEKLY only.
- `rotate` — ordered chip row: members are numbered in the order you toggle
  them (`1 ALEX  2 KIMBERLY`). It replaces `for`, since recurring tasks stay
  single-assignee and the rotation advances server-side.
- `next` — preview of the next three dates with whose turn each is
  (display only, computed with the same RRULE code).

`when` must be a date while repeating. On submit, build `recurrence` with
the same floating-date + `TZOFFSET` approach as `NewTaskPage.tsx`, set
`type: chore` and a fresh `series_id`. Offline → enqueue, toast
"Will add once back online".

### 5.8 Help (`screens/help.go`)
`?` replaces the body with an accent box titled `KEYS`: three columns
(`MOVE`, `ACT`, `VIEW`) generated from `help.Model.FullHelpView` over the
keymap, plus a one-line legend for the badges (`62d` late, `2/3` shared
progress, `SYNC` waiting to upload). `?` or `esc` closes it.

## 6. Styling (`ui/style.go`)

```go
var (
    bg      = lipgloss.Color("#121212")
    fg      = lipgloss.Color("#e8e6e1")
    dim     = lipgloss.Color("#8a8a8a") // labels, secondary text, help descriptions
    line    = lipgloss.Color("#3a3a3a") // box borders
    accent  = lipgloss.Color("#f3dc7f") // next-up bar, cursor bar, focused panels, selected chips
    late    = lipgloss.Color("#e0785a") // days-late badge, delete confirm
    cursorBg = lipgloss.Color("#1e1d19")

    NextUp    = lipgloss.NewStyle().Background(accent).Foreground(bg).Bold(true).Padding(0, 1)
    CursorRow = lipgloss.NewStyle().Background(cursorBg).
                    Border(lipgloss.ThickBorder(), false, false, false, true).BorderForeground(accent)
    ActiveTab = lipgloss.NewStyle().Background(fg).Foreground(bg).Bold(true).Padding(0, 1)
    ChipOn    = lipgloss.NewStyle().Background(accent).Foreground(bg).Bold(true).Padding(0, 1)
    ChipOff   = lipgloss.NewStyle().Foreground(dim).Padding(0, 1)
    Done      = lipgloss.NewStyle().Strikethrough(true).Foreground(lipgloss.Color("#6a6a6a"))
    Late      = lipgloss.NewStyle().Foreground(late)
)
```

- **Titled boxes**: lipgloss has no border titles, so `widgets/box.go`
  renders the box normally and then splices ` LABEL ` into the top border
  string (and an optional hint like `w` or `enter add` into the top-right or
  bottom-right). Thin single-line borders in `line`, or `accent` for
  whatever has focus (quick add, edit, help).
- **Labels** (box titles, day headings, field labels) are uppercase, dim,
  one size step down in spirit — in a terminal that just means dim + caps.
- **Layout** fills the terminal: boxes stretch to `width`, the main list
  takes whatever height is left after the fixed rows (header, tabs, next-up
  bar, drawers, quick-add bar, footer). Below ~70 columns the drawers stack
  instead of sitting side by side.
- Checkboxes stay ASCII `[ ]` / `[x]`; no Nerd Font glyphs.
- Light terminals: swap the palette via `lipgloss.HasDarkBackground()`
  (paper `#f0eee9` / ink `#111111`, the web app's own colours).

## 7. Offline + realtime

- **Read cache**: every successful fetch writes `tasks.json` /
  `members.json` to `$XDG_CACHE_HOME/vandag-tui/`. Cold start with no
  server loads from there and sets `offline=true`; empty cache shows
  "Offline — no data to show yet".
- **Write queue**: append-only JSON log of `{action, recordID?, data,
  queuedAt}`, flushed in order on `tickMsg` or reconnect. Same three actions
  as `writeQueue.ts`. `pendingWrites` drives the `SYNC` badge.
- **Realtime**: subscribe to `/api/realtime` for `vandag_tasks` and
  `vandag_members` once authenticated. Two terminals in one household stay
  in sync, and `● N NEW` lights up without a refresh.

## 8. Build order

1. `pbapi` + `domain` (types, daybucketing port, mutations), unit-tested
   against the same cases as `dayBucketing.ts` (shared-task done-for-member,
   effectiveDue grouping, floating-date recurrence).
2. Root model + chrome (header, tabs, footer from keymap) + `widgets/box.go`
   + Today read-only (next-up bar, anytime list with cursor).
3. Toggle done, drawers, Inbox + claim.
4. Quick add (non-repeating) + chip-row field.
5. Task detail + Edit (incl. `$EDITOR` notes).
6. All tasks, Updates, Help.
7. Quick add repeating (rotate field, RRULE builder, next-dates preview).
8. Write queue + read cache.
9. Realtime SSE.
10. Connect screen on top of the §9 device flow (§5.1): the server field and
    code box, the start-up decision (token → refresh → Today, else Connect),
    and a return to Connect when the token is lost mid-session, with the queue
    kept and per-account stores. The server hook, the web `/link` page and the
    Go client landed first, independently.

Each step is demoable on its own with `go run ./cmd/vandag-tui`.

## 9. Sign-in: device-code flow

Same pattern as `gh auth login` (RFC 8628). Three pieces:

- a PocketBase hook that issues codes and tokens;
- a `/link` page in the web app where a signed-in user approves a code;
- the TUI client, which polls for the token.

**Why this flow:**

- The TUI never handles a password.
- The browser's token never leaves the browser.
- It works over SSH and on headless machines: the code can be approved on a phone.

Why not a localhost callback with PKCE: it breaks over SSH and on headless
machines.

### 9.1 Invariants (security — tests must cover each)

1. **New token, never a copy.** The hook mints a fresh token with
   `record.newAuthToken()` for the approving user. The web app's own token
   never leaves the browser and never appears in a URL.
2. **Only the user code goes in a URL.** The user code can't be exchanged
   for a token without the `device_code`, which only the TUI holds.
3. **Single use, short-lived.** A row lives at most 600 s. The token is
   handed out once, and the row is deleted in the same request. Expired
   rows are deleted when found and swept on every `/start`.
4. **Hashes at rest.** The row stores `sha256(device_code)`, never the raw
   value. The collection's API rules are all `null` (superuser only), so
   only hooks can read or write it.
5. **The approve page shows the device name and code** and says "only
   approve if you started this". This blocks phishing with a link for
   someone else's terminal.
6. **Approve requires a signed-in `users` record.** `/start` and `/token`
   are unauthenticated but rate-limited (§9.2).
7. **TUI storage:** OS keychain first, then a `0600` file. Never env
   vars, argv or logs. The token is never printed, even with debug logging.
8. **No URL from the Host header.** `verification_uri` comes from server
   config (`VANDAG_WEB_URL` env, else PocketBase `settings.meta.appURL`).
   The request's `Host` header is never used, so an attacker can't make
   the server hand out a phishing link.

### 9.2 Server: `pb_hooks/device_auth.pb.js` + `vandag_device_codes`

**Collection `vandag_device_codes`** (base). Add it to
`vandag-pb-schema.json`. List/view/create/update/delete rules are all
`null`.

| field | type | notes |
|---|---|---|
| `device_code_hash` | text, required | hex sha256 of device_code; unique index |
| `user_code` | text, required | `XXXX-XXXX`, unique index |
| `device_name` | text, max 64 | from the client, trimmed; shown on approve page |
| `status` | select `pending`/`approved`/`denied`, required | |
| `user` | relation → `users`, single, optional | set on approve |
| `expires_at` | date, required | now + 600 s |
| `last_poll_at` | date, optional | for `slow_down` |

**Codes.**

- `device_code`: `$security.randomString(43)` (≥256 bits). Store only its hash.
- `user_code`: 8 characters from `BCDFGHJKLMNPQRSTVWXZ` (no vowels, so it
  can't spell words), shown as `XXXX-XXXX`.
- When a user code arrives as input, normalise it first: uppercase it,
  drop anything not in the alphabet, then reinsert the dash.
- Regenerate the user code if it collides with an existing one.

**Routes.** Errors are JSON with this shape: `{"error": "<code>"}`.

| route | auth | body / query | success | errors |
|---|---|---|---|---|
| `POST /api/vandag/device/start` | none | `{device_name}` | `200 {device_code, user_code, verification_uri, verification_uri_complete, expires_in: 600, interval: 5}` | `400 invalid_request` (name missing/too long) |
| `POST /api/vandag/device/token` | none | `{device_code}` | `200 {token, record}` (record = the users record, PocketBase's usual auth response shape); row deleted | `400 authorization_pending`, `400 slow_down` (polled < `interval` s after `last_poll_at`), `400 access_denied` (row deleted), `400 expired_token` (row deleted), `400 invalid_grant` (unknown code) |
| `GET /api/vandag/device/lookup?code=` | `users` | user code | `200 {device_name, user_code, expires_at}` for a pending, unexpired row | `404` |
| `POST /api/vandag/device/approve` | `users` | `{user_code, approve: bool}` | `200 {}`; row → `approved` with `user = e.auth.id`, or `denied` | `404` if missing, expired or not pending |

- `verification_uri` is `<web url>/link`.
- `verification_uri_complete` is `<web url>/link?code=XXXX-XXXX`.
- Rate limiting: add PocketBase rate-limit rules for `/api/vandag/device/`
  (e.g. 10 req / 60 s per IP on `start`). Document them in
  `pb_hooks/README.md`; they're set in the admin settings.
- The handler also enforces `slow_down` from `last_poll_at`.
- Per the goja note in `stamp.pb.js`, every route callback is
  self-contained: no file-level helpers.

**Tests:** a Go module at `pb_hooks/test/` (module `vandag/pbhookstest`).
It boots PocketBase in-process with the `jsvm` plugin pointed at
`pb_hooks/`, imports `vandag-pb-schema.json`, and calls the routes over
HTTP. Required cases:

- the happy path end to end;
- each error code;
- the token works against `auth-refresh`;
- the row is gone after the token is issued;
- the second `/token` call gets `invalid_grant`;
- only the hash is stored;
- the collection is unreadable through the normal records API, even for a signed-in user;
- lookup/approve need auth;
- an expired row gets `expired_token`;
- `verification_uri` ignores a spoofed `Host` header;
- user code normalisation (`wdjb mjht` → `WDJB-MJHT`).

### 9.3 Web: `/link` page (`src/views/LinkDevicePage.tsx`)

- Route `/link`, inside the authenticated layout. If not signed in, the
  existing `/login` redirect keeps `from` (path plus query) and comes back
  after login.
- `?code=` prefills the code input, and the input normalises as you type.
  With a code present it calls `lookup` and shows: "Allow **{device_name}**
  to sign in as **{your name}**? Code **WDJB-MJHT** — only approve if you
  started this on your own device."
- Buttons are Approve and Deny. Both send `pb.send('/api/vandag/device/approve', …)`.
- Results: "Done — you can close this tab and return to the terminal",
  "Denied", or "Code not found or expired".
- Never reads or displays the auth token. Styling matches the existing
  views.

**Tests:** Vitest + Testing Library + jsdom (new dev deps, `npm test`
script). Mock `pb.send`. Required cases:

- prefill and normalisation;
- lookup success and 404;
- approve and deny each send the right body;
- the result states;
- the code is never sent before the user clicks.

### 9.4 Go client: `tui/internal/pbapi/deviceauth.go`

```go
type DeviceStart struct {
    DeviceCode, UserCode, VerificationURI, VerificationURIComplete string
    ExpiresIn, Interval int // seconds
}
type AuthResult struct { Token string; Record json.RawMessage }

var (ErrDenied, ErrExpired, ErrInvalidGrant, ErrUnauthorized error)

func (c *Client) StartDeviceAuth(ctx context.Context, deviceName string) (*DeviceStart, error)
// PollDeviceToken loops until success, error, ctx cancel, or ExpiresIn elapses.
// authorization_pending → wait Interval; slow_down → Interval += 5 (RFC 8628 §3.5).
func (c *Client) PollDeviceToken(ctx context.Context, s *DeviceStart) (*AuthResult, error)
func (c *Client) Refresh(ctx context.Context) (*AuthResult, error) // POST /api/collections/users/auth-refresh; 401 → ErrUnauthorized
```

- The device name defaults to `os.Hostname()`, truncated to 64 characters.
- The poll loop takes an injectable clock/sleep so tests run instantly.

### 9.5 Go: `authstore` and `browser`

**`authstore`:**

```go
type Creds struct { Server, Token string }
type Store interface {
    Load(server string) (Creds, error) // ErrNotFound when absent
    Save(c Creds) error
    Delete(server string) error
}
```

- Use `zalando/go-keyring` with service `vandag-tui` and account = the
  server URL.
- If the keychain is unavailable, fall back to a file at
  `os.UserConfigDir()/vandag/auth.json` (dir `0700`, file `0600`, written
  atomically: temp file then rename).
- If an existing file's permissions are looser than `0600`, the file store
  refuses it and returns an error.
- Tests use `keyring.MockInit()` and `t.TempDir()`.

**`browser.Open(url)`:**

- Runs `open` (darwin) or `xdg-open` (linux) via `exec.Command` with the
  URL as an argument, never through a shell.
- Opens nothing when `SSH_CONNECTION` is set, or on linux when neither
  `DISPLAY` nor `WAYLAND_DISPLAY` is set.
- Only http/https URLs are allowed.
- The TUI prints the URL whether or not a browser opened.

**`vandag-tui login`** is a plain (non-bubbletea) subcommand. It takes
`--server`, which must be `https://`; plain `http://` is refused unless the
host is `localhost`, `*.localhost` or a loopback IP, since it would send
the token in cleartext. Then it prints the code and URL, tries to open the browser, polls,
saves the token, and prints "Signed in as <email>". The token is never
printed. It's the end-to-end demo until the Connect screen exists.

### 9.6 Revocation

PocketBase JWTs are stateless. Revoking means rotating the user's `tokenKey`
in the admin UI, which signs out every device. That's acceptable for a
household. Per-device revoke (a `vandag_cli_sessions` collection checked by a
hook) is deferred.

### 9.7 Deploy notes

- Import the new collection from `vandag-pb-schema.json`.
- Set `VANDAG_WEB_URL` on the PocketBase container.
- Add the rate-limit rules.
- Copy `device_auth.pb.js`.

All of these touch the Pi and are done by hand, not by agents.

## 10. MCP server

`vandag-tui mcp` serves MCP over stdio (official Go SDK) so Claude Code or any
MCP client can read and change the signed-in user's tasks, and
`vandag-tui skills install|list|print` ships four Claude Code skills embedded
in the binary (`internal/skills`, also served as MCP prompts). It is a second
front end on what the TUI already has, not a second implementation: the stored
sign-in is loaded, refreshed and resolved to a member by the same
`connect`/`refresher` code as the TUI (never a device flow, never printing the
token; with no sign-in the server still starts and every tool says to run
`vandag-tui login`); reads use `domain`'s day bucketing and writes its payload
builders (`QuickAddPayload` with a client id, `ToggleDoneForPatch`,
`ClaimPatch`, `TaskEditPatch`); and a write that cannot reach the server goes
into the same flock-protected `writequeue` file the TUI uses, replayed before
each write and on a timer with the TUI's rules, which were moved out of
`internal/ui` into `internal/taskops` for the purpose (a 401 keeps the queue
and returns the not-signed-in error). Because titles, notes and member names
are written by other people and read by a model, control and escape sequences
are stripped from them (`SanitizeText`; printable text such as "ignore previous
instructions" is not and cannot be removed), and they appear only as data in
the `title`, `notes` and `name` fields of structured results, never built into
prose, with the server instructions and every tool description declaring them
untrusted data. Every other server-supplied value is constrained rather than
passed through: ids must be alphanumeric, `type` and `role` are checked against
their enums, a stored repeat rule is parsed against the grammar the app writes
(never returned raw), and server error codes must look like codes. `delete_task`
carries `destructiveHint`, a 404 on delete is only believed when the session is
known to be good (as in queue replay), and `--read-only` registers only the read
tools, never opens the queue file (it peeks at it without side effects) and
never replays it.
