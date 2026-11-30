# Vandag TUI — design

A terminal client for the same space/task model as the web app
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
write queue *are* in scope — they're cheap in Go and the space-shared-
device use case (multiple people, same PocketBase) needs them.

## 1. Why these libraries

- **bubbletea** — the app is a state machine driven by external events
  (keypresses, PocketBase realtime pushes, HTTP responses, a clock tick for
  the evening Tomorrow drawer). That's exactly `Model.Update(Msg) (Model,
  Cmd)`. One root model, nested sub-models per screen, same pattern as the
  React `App.tsx` shell + `<Outlet/>`.
- **lipgloss** — box model + colour for the titled boxes, the yellow
  next-up bar and now line, the cursor bar and the chip rows. No border radius, no
  shadows — the terminal version of the web app's neo-brutalist look.
- **bubbles** — `viewport.Model` for scrolling task notes; `textinput` for
  the quick-add title and time; `help.Model` + `key.Binding` for the footer
  and the Help screen, so the footer is generated from the same keymap that
  handles input and can't drift out of sync. Row lists are a small custom
  renderer (`widgets/taskrow.go`) rather than `list.Model`: Today needs no
  filtering, and the cursor has to step over the now line and divider and into the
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
    types.go        # Space, Member, Task — mirrors src/types.ts exactly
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
- `tickMsg` (1/min) — re-checks "space-local hour ≥ 18" for the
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

- **Header**: screen title left (`MY DAY` / `MY TASKS` for your own, `ALEX'S DAY`
  / `ALEX'S TASKS` for another member, `INBOX`). The web app does the same,
  except in kiosk mode, which is shared and always uses names.
  Right: `● N NEW u` in accent when `len(newSince) > 0` (the web app's
  shaking "New" link), the space-local date, and the `A` toggle between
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
- **Keys named on screen** (`[esc]`, the `a` on the bar, `[A]`, the drawer
  corners, the footer) are the configured ones, not literals (§12).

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

1. **TODAY box** — one titled box holding the whole day for this member,
   top to bottom (the web `DayView` still has the old ANYTIME layout, on
   purpose):

   ```
   ┌─ TODAY ───────────────────────────────────────────────────────────────┐
   │  28 Nov  Leave for the zoo                                       [ ]  │
   │  25 Sep  Fix light switch                                        [ ]  │
   │  20:15   Leave for the park was 28 Nov 09:45                     [x]  │
   │  20:00   Christmas tree                                          [x]  │
   │  ── 20:28 ──────────────────────────────────────────────────────────  │
   │▌ 21:30   Book club                                               [ ]  │
   │  ───────────────────────────────────────────────────────────────────  │
   │          Buy milk                                                [ ]  │
   └───────────────────────────────────────────────────────────────────────┘
   ```

   (Illustrative: the rules below decide placement.) The time column is 6
   cells wide (`TimeWidth`), so it can hold `20:15` or a short date.

   - **Late tasks first**: every *open* task due on an earlier day (the
     `DaysOverdueFor > 0` test, space zone; timed and all-day alike) leads the
     list, above today's timed rows and above the now line, oldest due first
     (an all-day task leads its day, then by time of day). Its time column
     shows the due **date** (`28 Nov`, `5 Dec`: day without a leading zero,
     three-letter month) in coral instead of a time, and there is no `Nd`
     badge: the date says it. Late rows are not in the untimed section.
   - **Today's timed section**: the timed tasks of today, plus every task the
     viewed member ticked today that was due on an earlier day (all-day ones
     too, `DoneLateDaysFor > 0`). Each sits at the time its row shows, so the
     column reads in order top to bottom: a task not ticked late shows its
     scheduled due (never its completion time, so ticking it never moves it);
     a task ticked late shows when it was *completed* (the member's own
     completion for a shared task, `EffectiveDueFor`), dim like any done row.
     A task ticked late carries, in coral right after its struck-through
     title, when it was due: `was 28 Nov 09:45` (timed) or `was 28 Nov`
     (all-day). Under width pressure the title is cut first (it keeps about
     10 cells), then the suffix shortens to `was 28 Nov`, then it drops; the
     row is always exactly the box's width.
   - Only the viewed member's own tasks get this: an observer row (created
     by the member, assigned to someone else: WATCHING drawer, All tasks)
     never shows a late date or `was ...`. A legacy done task with an empty
     `done_at` falls back to its due for the day it belongs to, so it is never
     "done late today".
   - Then a plain dim divider rule, then the untimed tasks (today's open or
     done-on-time all-day tasks) in the anytime bucket's order. Untimed rows
     have a blank time column. With only late and untimed tasks there is no
     now line (late rows are not timed-today rows) and the late rows come
     first, then the divider.
   - Rows: title, then right-aligned badges — `2/3` for shared-task progress,
     `SYNC` for a queued write — then `[ ]` / `[x]`; done rows are struck
     through and dim. All of this is shared with All tasks (§5.3). The web
     keeps its own layout (`DayView.tsx` still shows `62d` badges).
   - **Now line**: an accent rule `── HH:MM ───` between the timed-today
     tasks before now and those at or after it (by the time shown in the
     column, space timezone, also when viewing another member). It is the
     first line before the first timed-today task (below any late rows) and
     sits just above the divider after the last one. It moves on the minute
     tick. No timed-today tasks: no now line. No untimed tasks: no divider.
     Nothing above the divider (no late and no timed tasks): no divider
     either. An empty day shows `Nothing planned for today.`
   - **Next up** is the first undone task below the now line. It is a normal
     row, drawn with an accent `▌` on its left edge and accent time and
     title (there is no separate pinned bar). The **cursor** is a thick
     accent left edge `┃` plus a slightly lighter background; on the next-up
     row the cursor edge replaces the `▌` and the accent text stays, so both
     are legible.
   - **Cursor and scrolling**: `j/k` and `g/G` visit task rows only, never the
     now line or divider. The cursor opens on the next-up task (else the
     first). When the list is taller than the box it opens scrolled so the
     now line is near the top (the first line, or one task below it if there
     is room), and the same on first load and when switching member or back
     from All tasks; after that the window follows the cursor. At tiny
     heights the now line and divider are scrolled out before task rows are.
     `↑ N more` / `↓ N more` count tasks, not rules.
   The layout priority is header, tabs, list, rule, drawers (which are only
   drawn while the list keeps a line more than its minimum), then every spare
   line goes to the list.
2. **Drawers** — two titled boxes side by side, `▾ WATCHING` (key `w`) and
   `▾ TOMORROW` (key `t`), shown in the box's top-right corner. Watching =
   tasks this member created that are assigned elsewhere, with the assignee
   (or `INBOX`) where the checkbox would be — read-only, as in the web app.
   Tomorrow lists tomorrow's tasks from 18:00 space-local time (before
   that it shows `after 18:00`). `w`/`t` move the cursor into that drawer;
   `esc` goes back to the main list.
3. Quick-add bar + footer (§4).

Keys: `j/k` move over tasks, `space` toggles done (`toggleTaskDoneFor`; a no-op with a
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

Rows are the Today rows (§5.2): an open late task shows its due date in coral
in the 6-cell time column and no `Nd` badge; a task ticked late today shows
its completion time and `was 28 Nov 09:45` / `was 28 Nov` after the struck
title; other rows show their time (a done task its completion time, as
before). The grouping and order by date are unchanged, so an open late task
stays under its own (past) day heading. The web keeps its own layout.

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
- `notes` — an in-app multi-line editor (`bubbles/textarea`: no prompt, no
  line numbers, soft wrap at the box width) that fills the notes box and
  scrolls with the cursor; when the box shrinks to one line it is a one-line
  editor. Inside it `enter` is a newline, the arrows (up/down between lines),
  `home`/`end`, backspace and bracketed paste work as usual, and `tab` /
  `shift+tab` still move to the next / previous field. `ctrl+e` still opens
  the current text in `$EDITOR` via `tea.ExecProcess` and puts the result
  back (cursor at the end). Unfocused, the row is the read-only raw-markdown
  preview of the current (possibly edited) text. Text is sanitised
  (`SanitizeText`) when rendered and before saving; tabs become four spaces.

`tab` next field, `←/→` change, `space` toggle, `enter` save (a newline
inside `notes`), `ctrl+s` save from any field, `esc` cancel (fields reload
from the live record, like `loadFieldsFromTask`). While `notes` is focused the
footer is `enter newline  ctrl+s save  ctrl+e $EDITOR  tab next  esc cancel`
and the panel's corner hint reads `ctrl+s save`. Recurring occurrences get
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
keymap, plus a one-line legend for the badges (`25 Sep` overdue since, `2/3` shared
progress, `SYNC` waiting to upload). `?` or `esc` closes it. The key column shows
the configured keys, so the rows follow a rebinding (§12.4).

## 6. Styling (`ui/style.go`)

```go
var (
    bg      = lipgloss.Color("#121212")
    fg      = lipgloss.Color("#e8e6e1")
    dim     = lipgloss.Color("#8a8a8a") // labels, secondary text, help descriptions
    line    = lipgloss.Color("#3a3a3a") // box borders
    accent  = lipgloss.Color("#f3dc7f") // next-up bar, now line, cursor bar, focused panels, selected chips
    late    = lipgloss.Color("#e0785a") // days-late badge, delete confirm
    cursorBg = lipgloss.Color("#1e1d19")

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
  takes whatever height is left after the fixed rows (header, tabs, drawers,
  quick-add bar, footer). Below ~70 columns the drawers stack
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
  `vandag_members` once authenticated. Two terminals in one space stay
  in sync, and `● N NEW` lights up without a refresh.

## 8. Build order

1. `pbapi` + `domain` (types, daybucketing port, mutations), unit-tested
   against the same cases as `dayBucketing.ts` (shared-task done-for-member,
   effectiveDue grouping, floating-date recurrence).
2. Root model + chrome (header, tabs, footer from keymap) + `widgets/box.go`
   + Today read-only (the day's list with cursor).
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
space. Per-device revoke (a `vandag_cli_sessions` collection checked by a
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

## 11. Contexts, local mode and the account screen

A **context** is a named place where tasks live: a space on a PocketBase
server ("home"), or a file on this machine ("work"). The TUI, the MCP server
and every subcommand work on exactly one context at a time. Contexts let one
person keep a shared family context and a solo work context side by side, and
the local kind runs with no server at all, which suits a work machine.

**Naming: a space, stored as a household.** The UI, the CLI, the MCP tools and
every message call a group of people and their tasks a *space*. The database
keeps its original names, and so does any code that builds a PocketBase filter
or body: a space is stored as a `vandag_households` record; tasks and members
point at it through `household`. Where this section says "`household`" in code
formatting it means that field or collection; prose says "space". (Steps 3 and 4
were first built and shipped as v0.3.0 under the name "household"; §11.11 lists
what the rename changed and what it left alone.)

Built in four steps (§11.6). Only step 1 is specified in full here; the later
sections fix the shape so step 1 does not paint them into a corner.

### 11.1 The contexts file (`internal/contexts`)

`os.UserConfigDir()/vandag/contexts.json`, written atomically (temp file +
rename) with mode 0600 in a 0700 directory, the same pattern as
`serverstate`. It holds names and URLs, never a credential.

```json
{
  "version": 1,
  "current": "home",
  "contexts": {
    "home": { "kind": "server", "server": "https://pb.example.com" },
    "work": { "kind": "local" }
  }
}
```

- **Names** match `^[a-z0-9][a-z0-9-]{0,31}$`. Anything else is refused with
  the rule in the error, so a name is always safe in paths, headers and
  terminal output.
- **Kinds.** `server` needs `server`, normalised with the existing
  `normalizeServer` rules (https, or http only for loopback). `local` is
  the file kind of step 2 (§11.8). Step 1 parsed and listed it but refused to
  open it, with "local contexts are not supported in this version yet". An
  unknown kind, a missing server or an unknown version is a load error that
  names the file; the file is never rewritten to "fix" it.
- **`space`** (optional, server kind; v0.3.0 called the key `household`, still read, §11.11) is reserved for step 3. Step 1 keeps
  it when rewriting the file and otherwise ignores it.
- **No file** is not an error. Until something writes the file, the contexts
  are derived: if `serverstate` has a `last_server`, there is one context,
  `default`, of kind server on that URL, and it is current. Reading never
  creates the file.
- **Sign-ins stay per server** (`authstore`, unchanged), and caches, queues
  and seen-stores stay per server + user (unchanged). Two contexts on the same
  server therefore share one sign-in; the account screen and `logout` say so.
- **No duplicates.** Two server contexts may not point at the same server and
  the same space (an unset space counts as a value, so two space-less
  contexts on one server are duplicates; contexts for different spaces on one
  server are fine). `Store.Update` refuses any change that would make a new
  such pair, naming both; pairs an older file already has still load, and
  `context rm` tidies them. A sign-in on Connect with a new name for a server
  and space that already have a context opens that context instead, with a
  notice.

### 11.2 Choosing the context

Every entry point (TUI, `mcp`, `login`, `logout`) resolves one context, first
match wins:

1. `--server URL` or `$VANDAG_SERVER`: an ad-hoc server context named after
   nothing, exactly today's behaviour. It is never written to the file. A flag
   beats the other one's environment variable (`--context` ignores
   `$VANDAG_SERVER`, `--server` ignores `$VANDAG_CONTEXT`); `--server` together
   with `--context`, or `$VANDAG_SERVER` together with `$VANDAG_CONTEXT` and no
   flag, fails with a usage error.
2. `--context NAME`, then `$VANDAG_CONTEXT`. An unknown name fails and lists
   the known names.
3. `current` from the file (or the derived `default`).
4. Nothing: the TUI opens Connect with an empty server field, `mcp` starts and
   its tools say to sign in, as today.

`serverstate` keeps prefilling the Connect screen's server field when the
resolved context has no server.

### 11.3 Subcommands

```
vandag-tui context                      # list; * marks current, shows kind and server
vandag-tui context use NAME             # set current
vandag-tui context add NAME --server URL
vandag-tui context rm NAME              # refuses to remove current; never signs out
vandag-tui login  [--context NAME] [--server URL]
vandag-tui logout [--context NAME] [--force]
```

- **`login`** with `--context` and `--server` creates or updates that context
  and makes it current after a successful sign-in. With only `--server` it
  behaves as today and, if the file has no context on that server, adds one
  named `default` (or `default-2`, ... if taken) and makes it current. With
  only `--context` it signs in to that context's server.
- **`logout`** deletes the server's token from `authstore`, then the cache file
  for that server + user. The seen stamp is kept: it is only a time, and
  removing it flagged every task by someone else as new after signing back in. The write queue holds changes that
  never reached the server, so when it is non-empty `logout` refuses, prints
  the count and says to go online first or pass `--force` (which deletes it).
  It prints which other contexts share the server and are signed out too. The
  JWT stays valid until it expires (§9.6); logout says "signed out on this
  machine", never "revoked".
- **Errors** are one line on stderr with exit code 1; usage errors exit 2.

### 11.4 Account screen (`screens/account.go`)

Opened with `,` from any tab (listed in the footer and in Help), closed with
`esc`. Read-only rows, then actions:

```
 ACCOUNT
 Context        home  (server)            [2 contexts]
 Signed in as   alex@example.com
 Server         https://pb.example.com
 Space      Home · 3 members
 Status         Live | Offline | Reconnecting
 Pending        2 changes waiting to send
 Last synced    14:02

 s switch context   o sign out   esc back
```

- **Values from the server are sanitised** (`SanitizeText`) and truncated to
  the width like every other screen. The token is never shown.
- **`s` switch context** opens a picker of the file's contexts (arrow keys,
  `enter`, `esc`). Choosing one writes `current` and restarts the session on
  it: the model returns a `switchContextMsg`, the program exits with that
  context, and `runTUIWith` loops back through start-up (token, refresh,
  Today or Connect) without the user re-running anything. A local context in
  the list was shown but not selectable in step 1; from step 2 it is (§11.8). With the write queue
  non-empty, switching is still allowed: queues are per server + user and are
  picked up again on return.
- **`o` sign out** asks `y/n`. The prompt names the shared-server contexts and,
  when changes are queued, says "2 unsent changes will be lost". `y` does
  exactly what `logout --force` does, then shows Connect for the same context
  with its server prefilled. Ad-hoc `--server` sessions can sign out too.
- **Header**: when the file has more than one context, the header shows the
  context name next to the app name.
- **`New…`**, the picker's last row, makes a space or a context from inside
  the TUI (§11.12). Its word "New" is in the accent colour, as is the "New" of
  Connect's `New local context`, so the action stands out from the contexts.
- **Rows** in the picker and on Connect are aligned columns (`name  kind
  server`), the name and kind padded to the widest of each.

### 11.5 Later steps (shape only)

- **Step 2, local backend.** A `Backend` interface behind `ui` and
  `mcpserver`, with the PocketBase client and a local JSON store
  (`os.UserDataDir()`-equivalent `.../vandag/local/<name>.json`, flock +
  atomic rename, the same record shape and 15-character ids as the server).
  Recurrence runs in Go, ported from `recurrence.pb.js` and tested against
  the same cases. The local member is "you"; no realtime, no queue.
- **Step 3, several spaces per account.** `stamp.pb.js` accepts a
  client-sent `household` only if the caller has a member in it, and sets
  `created_by` to that member; with none sent it keeps today's behaviour for
  one membership and rejects for several. A `POST /api/vandag/spaces`
  route creates a space plus the caller's owner member. Clients filter
  lists and subscriptions by the context's `space`.
- **Step 4, web.** An `/account` page with the same rows and sign out, a
  space switcher, and a one-time "import local tasks" that copies a local
  context into a space, keeping ids so a rerun is harmless.

### 11.6 Build order

1. `internal/contexts`, resolution (§11.2), the `context`/`login`/`logout`
   subcommands, `--context` on the TUI and `mcp`, and the account screen.
   No server changes.
2. Local backend.
3. Several spaces per account (server hooks; deployed by hand).
4. Web account page, switcher and import.

### 11.7 Step 1 as built

Where the build had to settle something the sections above leave open:

- **Exit codes.** Usage errors (exit 2): `--server` with `--context`, or
  `$VANDAG_SERVER` with `$VANDAG_CONTEXT` and no flag (the message names the
  sources; a flag otherwise beats the other one's variable, see §11.2), an
  unusable explicit `--server`, a missing `NAME` or `--server` for `context
  add`, a bad name given to `context add` or `login --context ... --server`.
  Everything else is exit 1, including an unknown context name (the error lists
  the known names), a local context, and a contexts file that cannot be loaded
  (the error names the file). An ad-hoc `--server` session never reads the file
  for its own sake (it only fills the account screen's list), so a bad file does
  not stop it.
- **A `current` whose server is unusable** (derived `default` included) only
  prefills Connect, as a remembered server always did; the same context asked
  for by `--context` is an error.
- **`context add`** makes the first context of an empty file current and leaves
  `current` alone otherwise. Updates to the file take a file lock
  (`contexts.json.lock`), like the write queue. The first write after a derived `default` keeps it
  in the file.
- **`login`** with neither flag signs in to the resolved context (environment,
  then `current`); `--server` alone adds `default` only when no context is on
  that server and does not rewrite the file when one is. A `--context` that
  names a local context with `--server` is refused before the sign-in.
- **`logout`** also accepts `--server` (an ad-hoc session) and deletes the queue
  file whether or not it held changes. The queue is checked and deleted in one
  step under its lock, before anything else is touched: a queue with changes in
  it, or one that cannot be read (corrupt, written by a newer version), is
  refused and kept unless `--force`. Run `logout --force` with the TUI closed:
  a running TUI keeps its queue in memory. When the token names no user it
  signs out and says the per-user files could not be found.
- **Account screen.** `,` also closes it. Status is `Offline` when the last
  load or send found no server or the sign-in was refused, `Reconnecting` while
  the live stream is lost, else `Live`. "Signed in as" falls back to the member's
  name when the email is not known (an offline start from the cache). The header
  shows `home · ALEX'S DAY`; on a tight line the context name goes first.
- **Sign out and switch both end the program** and `runTUIWith` runs start-up
  again (`--server`/`--context` of the first run are not kept; the choice, or
  the same context after a sign-out, is). Before the sign-out deletes anything
  the session is quiesced: the refresher is halted (halt waits for a refresh
  that holds the lock between its check and its save, and none saves after), a
  running drain finishes and the queue is closed so later changes fail rather
  than recreate the file, and the cache stops writing. If the sign-out fails the
  question closes and the error shows; if only the clean-up of this machine's
  data fails, the problem is shown as a notice on the Connect screen that
  follows.
- **Connect on a named context.** After a successful sign-in to a different
  server typed on the Connect screen, that context's server is updated in the
  file (not for an ad-hoc `--server` session, and not for a derived `default`,
  which follows the remembered server).

## 11.8 Step 2: local backend

A context of kind `local` works in the TUI and in `vandag-tui mcp` with no
server, no token and no network. Its tasks live in one JSON file on this
machine. The file behaves like the server at the seam below, so the screens,
the task operations and the MCP tools are the same code on both kinds.

### 11.8.1 The seam (`internal/backend`)

Every `pbapi.Client` method that a session calls in `internal/ui`,
`internal/taskops`, `internal/mcpserver` and `cmd/vandag-tui` was listed. The
data calls are exactly seven: `ListMembers`, `ListTasks` and `GetHousehold`
(`ui.APILoader`, `mcpserver` `loadAll`/`loadMeta`) and `GetTask`, `CreateTask`,
`UpdateTask` and `DeleteTask` (`ui.APIWriter`, which is a `taskops.Writer`, and
the `mcpserver` write tools). Everything else the client does is the server's
own business and stays outside the seam: the device sign-in, `Refresh`, the
token methods and `NewDataRealtime`, used only by `cmd/vandag-tui`'s
`connect`/`refresher` and by `ui`'s `Config.Realtime`.

```go
package backend

type Tasks interface {
    ListMembers(ctx context.Context) ([]domain.Member, error)
    ListTasks(ctx context.Context) ([]domain.Task, error)
    GetHousehold(ctx context.Context, id domain.HouseholdID) (domain.Household, error)
    GetTask(ctx context.Context, id domain.TaskID) (domain.Task, error)
    CreateTask(ctx context.Context, payload map[string]any) (domain.Task, error)
    UpdateTask(ctx context.Context, id domain.TaskID, patch map[string]any) (domain.Task, error)
    DeleteTask(ctx context.Context, id domain.TaskID) error
}
```

`*pbapi.Client` and `*localstore.Store` implement it (each has a compile-time
assertion). `ui.APILoader`, `ui.APIWriter` and `mcpserver.Session.Client` take a
`backend.Tasks` instead of a `*pbapi.Client`; nothing else in `ui`, `taskops`
or `mcpserver` changes its logic for the data path.

Error semantics are the server's: `localstore` returns `*pbapi.APIError`. A
missing task, or a space id that is not the file's, is status 404; a refused
body is status 400 with `Fields` (`title` `validation_required`, a bad `status`,
`type` or `source` `validation_invalid_option`, an unknown assignee
`validation_missing_rel_records`, an unreadable date `validation_invalid_date`,
an id that is not 15 characters of `[a-z0-9]` `validation_match_invalid`, and a
client id already taken `validation_not_unique`, which `APIError.IDExists`
recognises). A client-chosen 15-character id on create is honoured, as on the
server. A file that cannot be read or written is a plain error (never a
network failure, so nothing is queued). No local call is ever 401.

### 11.8.2 The file (`internal/localstore`)

`os.UserConfigDir()/vandag/local/<context-name>.json` (durable data, not a
cache), mode 0600 in 0700 directories:

```json
{ "version": 1,
  "household": { "id": "...", "name": "work", "timezone": "Europe/London", "created": "...", "updated": "..." },
  "members": [ { "id": "...", "household": "...", "name": "Me", "initial": "M", "role": "adult", "sort": 1, ... } ],
  "tasks": [ { "id": "...", "household": "...", "title": "...", ... } ] }
```

Records have the same field names and value formats as the server's
(`domain.Household`, `domain.Member`, `domain.Task`); dates are written as
PocketBase does, `2026-11-26 09:15:04.123Z`, whatever form the client sent.

- **Reads never create anything.** With no file, the store shows an empty
  space with its one member (below); the first write creates the
  directory, the lock file and the file.
- **Every write** takes an exclusive flock on `<file>.lock` (plus an in-process
  mutex, for platforms without flock: `lock_other.go` is a no-op as for the
  write queue), re-reads the file, applies the change, writes a temp file in
  the same directory and renames it over the file. Another process's change
  made between this process's last read and its write is therefore kept.
- **Bad files are never touched.** Invalid JSON, a missing or other `version`,
  or a document with no member is an error that names the file
  (`local tasks file <path>: ...`), on reads and on writes; the file is not
  rewritten, set aside or "fixed". A newer version is the same refusal.
- **The one member and the space.** The local member's id and the
  space's id are valid 15-character ids that are fixed for the life of the
  file. Because the TUI needs the member id before the first write and reads
  must not create the file, they are derived, not random: the first 15
  characters of `[a-z0-9]` taken from SHA-256 of `vandag-local:member:<name>`
  and `vandag-local:space:<name>`. They are written into the file on
  creation, and from then on the file's ids win. The member's display name is
  the optional `name` field of the context in `contexts.json` (default `Me`);
  the space name is the context name; the timezone is the optional
  `timezone` field (an IANA name), default the machine's (`$TZ`, else the
  target of `/etc/localtime`, else `UTC`). Reads show these three from
  `contexts.json` (so editing it takes effect at once) and each write stores
  them in the file as well.
- **Stamps** are set by the store, as `stamp.pb.js` does for the web: `id` (the
  client's, else a new one), `household`, `created_by` (the member; a client's
  value is ignored on create and on update), `created`, and `updated` on every
  write. `updated` is strictly increasing per task (at least 1 ms after the
  old one), so the TUI's newer-wins comparison never ties.
- **Updates** apply any field of a PATCH body (`null` clears), ignoring the
  stamped ones, then validate the whole record as for a create. Unknown keys
  are ignored, as PocketBase does. Text fields follow PocketBase v0.40: a
  required `title` means non-empty (a title of spaces is accepted, as there) and
  every text field is at most 5000 characters. Unknown top-level keys of the
  file are kept when it is rewritten (unknown fields inside records are not).

### 11.8.3 Recurrence

Completing a repeating task creates the next occurrence exactly as
`pb_hooks/recurrence.pb.js` does, in `localstore` after the update has been
saved and in the same locked write. It fires on the open-to-done edge of a task
with a `recurrence` and a `due`:

- The next `due` is `domain.HookNextDue`: the rule is parsed as the hook parses
  it, `due` is moved by the fixed `TZOFFSET` into floating time, advanced
  (DAILY, WEEKLY with the BYDAY scan limited to `7*|interval|+7` days,
  MONTHLY on `BYMONTHDAY`) and moved back. `due` is first truncated to whole
  seconds, as the hook's `unix()` does. An unsupported FREQ spawns nothing and
  does not fail the update. So does a rule the app never writes
  (`domain.HookRuleUsable`): an INTERVAL (as the hook reads it, so absent, 0 or
  not a number is 1) outside 1..366, or for MONTHLY a BYMONTHDAY outside 1..31.
  The hook itself would loop ~7*interval times in the BYDAY scan or overflow on
  such a rule under the file lock, which local writes must not do (docs/LATER.md
  records the same flaw in the server hook, left as is).
- With a `series_id`, nothing is created when any task of the series (open or
  done) has a `due` later than this task's own; a deleted next occurrence is
  created again on the next completion.
- The new task is open, takes `household`, `title`, `notes`, `created_by`,
  `all_day`, `type`, `recurrence`, `series_id`, `rotation` and `source` from
  the completed one (never `completed_by` or `done_at`), has a new id and fresh
  stamps, and its assignee is the rotation's next member after the first
  assignee (rotation[0] when that one is not in it or there is none). With no
  rotation the assignee list is copied whole.
- The hook's own tests are ported to Go against `localstore`
  (`pb_hooks/test/recurrence_test.go`, case for case), with extra cases for
  monthly, `TZOFFSET`, a missing series id, an unsupported FREQ and the copied
  fields.

### 11.8.4 Session

No auth, no refresher, no write queue (a local write succeeds or returns an
error; `ui` keeps its in-memory queue empty), no SSE.

- **Start-up** of a local context skips Connect and the token store entirely:
  `Config{Me, Load, Write, Seen}` with `Connect`, `Realtime`, `Refresh`, `Queue`
  and `Cache` unset. `Load` is `APILoader` on the store, `Seen` a `seenstore`
  scope keyed `local/<name>` and the member's id. A file that cannot be read
  stops start-up with the error and exit code 1.
- **Changes made elsewhere.** The store remembers the size and modification
  time of the file as of the start of its last full load (`MarkSeen`, called
  by the local loader) and `Changed()` compares the file now with that. `ui`
  has `Config.Changed func() bool`; on every tick, and right after a write has
  been saved (so that the next occurrence of a repeating task shows at once),
  a true answer starts a reload. The reload goes through the same newer-wins
  machinery as any load. For a local context main sets the tick to 2 seconds
  (one minute is far too slow to notice the MCP server writing) and the tick
  does nothing else that costs anything: a `stat`.
- **Account screen.** Rows are `Context  work  (local)`, `File  <path>`,
  `Status  Local` and nothing else: no Signed in, Server, Space, Pending or
  Last synced. `o` is not offered (nothing to sign out of). `s` lists local
  contexts as selectable; choosing one restarts the session on it as for a
  server context. The header is unchanged (context name when the file has more
  than one).
- **MCP.** `vandag-tui mcp --context work` builds a `mcpserver.Session` with
  `Client` the store, `Me` the local member, `Space` its id and
  `Local: true` (no queue, no cache; the seen stamp is kept as above), so
  every tool runs the server path against the file. `whoami` returns the local
  member and the space; `server` is empty. Each call re-reads the file, so
  a running TUI's changes are seen at once. `--read-only` registers the read
  tools only and nothing it does creates a file. A file that cannot be read is
  the error of every tool.

### 11.8.5 Command line

- `context add NAME --local [--name N] [--timezone TZ]` creates a local context
  (`--server` and `--local` together, or `--name`/`--timezone` without
  `--local`, are usage errors, exit 2). `--timezone` must be an IANA name that `time.LoadLocation` knows (`Local`
  and an empty value are refused, as in `contexts.json`) and `--name` must be 1 to 64 printable characters after trimming, so `--name "  "` is refused (usage
  errors, exit 2). `contexts.json` gets
  `"work": {"kind": "local", "name": "N", "timezone": "TZ"}`; the tasks file
  is not created until the first write. `context rm` of a local context never
  deletes its tasks file and says where it is. `context` lists the file path.
- `login` and `logout` on a local context (by `--context`, `$VANDAG_CONTEXT` or
  `current`) fail with one line, `context "work" is local: there is nothing to
  sign in to` (or `sign out of`), exit 1.
- A local context with an unknown `timezone` in the file is an error when it
  is opened (`context "work": unknown time zone ...`), not a load error of
  the whole contexts file. The step 1 refusals ("not supported in this
  version yet") are gone.

### 11.8.6 Deviations from the brief

- The member and space ids are derived from the context name (not random)
  until the file exists, for the reason given in 11.8.2.
- The Account screen of a local context has no Space row (it would repeat
  the context name).
- An MCP refusal from the file is worded "the local file refused it: ...", not
  "the server refused it (HTTP 400)".

## 11.9 Step 3: several spaces

One PocketBase user can be a member of several spaces (a shared "home" and
a solo "work", say). A server context in `contexts.json` names the one it works
on in its `space` field. The TUI and `vandag-tui mcp` read and write that
space only. The web app learns about several spaces in step 4 (§11.10).
Out of scope here: web changes, importing a local context into a space,
inviting other users into a space.

### 11.9.1 Server: `pb_hooks/stamp.pb.js`

`onRecordCreateRequest("vandag_tasks")`, users auth only (superuser and
anonymous creates are untouched, as before; goja rules as in the file's
comment, nothing shared at top level). The caller's memberships are
`vandag_members` rows with `user = caller`.

- **`household` sent**: accepted only when the caller has a member in it,
  else `403` "You are not a member of that space." `created_by` is that
  member's id (a client-sent `created_by` is always overwritten).
- **Nothing sent**: one membership is today's behaviour; none is `400` "No
  member profile linked to this account."; several is `400` "This account
  belongs to several spaces: choose one by sending `household`."
- **Assignees and member ids in JSON.** Every `assignee` id must be a member of
  the task's space, else `400` ("Assignee is not a member of this
  space."). `rotation` must be null, empty or an array of member-id strings
  (what the web and the TUI write), each in the space; `completed_by` must be
  null, empty or an array of `{member, done_at}` objects, each `member` in the
  space. Any other shape (a string, an object, numbers, ids without the
  object) is refused with `400` too, so these fields cannot carry another
  space's ids. None of this was enforced before. It is checked after the
  stamp, on create.

### 11.9.2 Server: other rules and hooks, checked

- **Task update** (`onRecordUpdateRequest`, users auth only, new in
  `stamp.pb.js`): the rule only looks at the stored `household`, so a PATCH
  could move a task to any space. The hook refuses a changed `household`
  (`400` "A task cannot be moved to another space."), and applies the
  assignee/rotation/`completed_by`/`created_by` membership and shape rules above
  to ids that are new compared with the stored record (an unchanged value is not
  looked at) (so an old record that already holds a bad id
  can still be edited).
- **Member update** (new in `stamp.pb.js`, `vandag_members`): the rule lets any
  member of a space update any member of it, including `household` and
  `user`. With several spaces that would let a member re-point a profile at
  a space they do not belong to. The hook refuses a changed `household` or
  `user` (`400`). Name, colour, initial, role and sort stay editable.
- **Task create rule** stays the bare auth check; the hook is the tenancy
  check. **Delete rule** is membership of the stored space: correct.
- **List/view rules** (`me.user ?= auth && me.household ?= household`): both
  conditions use one alias, so they are matched on the same `vandag_members` row.
  A user sees records of exactly the spaces they have a member in, and
  never others (tested with two users, three spaces). Members of a shared
  space are visible to each other, which is the point.
- **`recurrence.pb.js`** copies `household` and `created_by` from the completed
  task and saves with `$app.save`, so the request hooks do not run: the spawn
  lands in the same space. One change: the "later occurrence in this series"
  lookup is now also filtered by `household`, so a `series_id` shared with
  another space cannot suppress a spawn.
- **`device_auth.pb.js`** deals with the user only: unaffected.
- **Spaces and members** have no create rule for users (null): the new route
  is the only way they create them. Space update/delete stay null.

### 11.9.3 Server: `POST /api/vandag/spaces`

Authenticated `users` only (`$apis.requireAuth("users")`), JSON body:

| field | rule |
|---|---|
| `name` | string, trimmed, 1..64 characters, no control characters |
| `timezone` | required string, at most 64 characters, matching `^(UTC|[A-Z][A-Za-z_]*(/[A-Za-z0-9_+-]+){1,2})$` |
| `member_name` | string, trimmed, 1..64, no control characters |
| `color` | optional `#rrggbb` |

goja has no `Intl` and the hook runtime exposes no zone database, so the zone
is checked by shape only (the pattern admits every IANA name, `UTC` and
`Etc/GMT+5`, and refuses `Local`, paths with dots and anything odd); an
unknown but well-formed name is stored and clients already fall back to the
device zone for one they cannot load. The Go client checks with
`time.LoadLocation` before it sends.

One transaction (`$app.runInTransaction`): count the caller's members and refuse
the 11th space (`400` `too_many_spaces`, cap 10), create the space
(auto id, `name`, `timezone`), create the caller's member (`household`, `user`
= caller, `name` = `member_name`, `initial` = first character of the name
upper-cased, `role` `adult`, `sort` 1, `color` if given). A failure at any step
rolls both back. Success is `200 {"space": {...}, "member": {...}}` with
the records as the API shows them. Validation errors are `400`
`{"error": "<code>", "message": "..."}` with codes `invalid_name`,
`invalid_timezone`, `invalid_member_name`, `invalid_color`,
`too_many_spaces`; no auth is the router's `401`.

The count is read inside the transaction. PocketBase runs a transaction on its
single write connection, so concurrent creates by one user are serialised and
the cap holds (a test fires 16 at once and gets exactly 10).

### 11.9.4 Schema

No change. The route and the hooks use `vandag_households`, `vandag_members`
and `vandag_tasks` as they are.

### 11.9.5 The contexts file and the scope key

- `space` on a server context is a 15-character `[a-z0-9]` id, checked when
  the file is loaded (a bad one is a load error naming the file; on a local
  context it is one too). `File.Set` keeps it while the server stays the same and
  clears it when the server changes (it belongs to the old server);
  `File.SetSpace(name, id)` sets it and keeps every other field.
- **Scope key.** A context with a space keys its files by
  `scope = server + "\x01" + household`; one without (`space` unset) keeps the
  plain server, so every file written before this step is still read by such a
  context and nobody loses a queue. The cache, the write queue and the seen
  store hash `scope` where they hashed the server. A context that gains a
  space (picker, `context add --space`) starts on its keyed files,
  adopting the legacy ones once: when the keyed cache file does not exist and the
  legacy cache's space is this one, the cache is copied, the seen entry is
  copied and the queue file is moved (so queued changes are replayed against the
  space they were made in). The space that adopts is the one the old
  cache is *of*, not necessarily the one picked: picking B while the old files
  are A's moves them to A's scope and shows a notice ("N changes queued from
  before are waiting for space A: open its context to send them"). With no
  old cache nobody can say whose a queue is: it is kept where it is, with a
  notice giving the count and what to do (open a context with no space, or
  `logout --force`). A queue is never dropped or left unannounced.

### 11.9.6 TUI and MCP

**Resolving "me".** After the sign-in the client lists the members the server
shows it (every space it is in) and takes those with `user = me`:

- the context has a `space`: the member in it; none is an error "you are not
  a member of space ID" naming the spaces the account is in;
- no `space`, one membership: that space, nothing is written to the file;
- no `space`, several: a `ChoiceError` carrying `{id, name}` for each
  (the name is read from `vandag_households`, sanitised).
- none at all is the existing "not linked to a space member" error.

**Scoping (`pbapi.Scoped`).** Every data call of a session goes through a
`backend.Tasks` that wraps the client and the resolved space: members and
tasks are listed with the filter `household = "ID"` AND each returned record is
checked client-side (a record of another space is dropped); `GetTask` /
`UpdateTask` refuse a record of another space; `CreateTask` adds
`household` to the body (so a queued create replays into the right space);
`UpdateTask` removes `household` from a patch. Realtime events whose record has
another space are dropped before the UI sees them (`pbapi.OnlyHousehold`).

**Picker.** With several memberships and no `space`, the Connect screen shows
a stage "CHOOSE A SPACE" after sign-in, or straight away at start-up when a
stored sign-in works (arrow keys / `j` `k`, `enter`, `esc` goes back to the server
field). The choice is saved to the context (`File.SetSpace`; an ad-hoc
`--server` session has no context, so the choice lasts for the run) and the
session starts on it.

**MCP and the CLI** never prompt. With several memberships and no `space`
they fail with one line: `this account is in several spaces: NAME (ID), NAME
(ID); choose one: vandag-tui context add NAME --server URL --space ID (or
open vandag-tui and pick one)`. The MCP tools return that error on each call.

**Commands.**

```
vandag-tui context add NAME --server URL [--space ID]
vandag-tui space list   [--context NAME | --server URL]
vandag-tui space create NAME --member-name N [--timezone TZ] [--context NAME | --server URL] [--add-context CTX]
```

- `space list` prints the spaces the account has a member in, `*`
  marking the resolved context's, and the account's member name there.
- `space create` calls the new route (timezone default: this machine's, as
  for local contexts), prints the new id and the exact `context add` command for
  it. It adds a context only with `--add-context CTX`, which writes a server
  context on the same server with that space (an existing name is an error
  reported after the space was made, with the command to run).
- Both need a stored sign-in (`vandag-tui login`), never start a device flow, and
  work against a server context (a local one: "context is local").

**Account screen.** The Space row shows the space's name, as before; it
is now the context's space. Nothing else changes.

### 11.9.7 Deploy notes (by hand, never by an agent)

- Copy `pb_hooks/stamp.pb.js`, `pb_hooks/recurrence.pb.js` and the new
  `pb_hooks/spaces.pb.js` (`scripts/copy-files-to-pi.sh user@host`), then
  restart PocketBase.
  (The route's file was written as `households.pb.js` and renamed before it was
  ever deployed, so there is nothing to remove. Had it been copied to the Pi,
  delete it there by hand: two files registering the same route is a start-up
  error, and the old path would linger. `scripts/copy-files-to-pi.sh` copies
  every `*.pb.js` and never deletes.)
- No schema import.
- Rate limit (Settings, Application, Rate limiting), label `/api/vandag/spaces`,
  suggested 10 requests per 60 s. The cap of 10 spaces per user is in the
  route.
- **Deploy these hooks before creating a second space for any user.** The
  route and the guards are what make a second space safe; and once someone
  has two memberships the web app cannot create tasks for them until step 4.
- Order: hooks first, then the new `vandag-tui`. An old `vandag-tui` keeps
  working against the new hooks for a one-membership account; for a
  several-membership one it gets the "choose one by sending `household`" refusal on create.

### 11.9.8 Deviations

The route lives in its own file, `spaces.pb.js`, rather than `stamp.pb.js`
(it is a different concern; the update-request hooks stay in `stamp.pb.js`
beside the create hook). The context's `space` is set with
`File.SetSpace`, not by passing it to `File.Set` (its signature is the
server's). See the end of this section for anything the build had to change.

Built as specified, with these differences and additions:

- `File.Set` also clears a context's `space` when the server changes (it
  belongs to the old server), which an earlier test had pinned the other way; the
  test now says so. A connector whose context moves to another server starts
  without a space.
- `pbapi.Scoped` also looks a task up before `UpdateTask` and `DeleteTask` (one
  extra GET per write) so a task of another space that the account is also a
  member of (an id from a model or a stale queue entry) is never touched.
- `ui.Identity` gained `Space` (the key space: empty for a context that
  has none) so "same account" means same server, user and space.
- A server answer's `message` is kept on `pbapi.APIError` (`Message`), used for
  the spaces route's refusals.
- `logout` removes the files of every space that a context on the server
  names, plus the unkeyed ones; others are not found (docs/LATER.md).


## 11.10 Step 4: web account page, space switcher, import

The web app learns about several spaces (§11.9), gets an account page, and
`vandag-tui` gets an `import` command that copies a local context into a
space. Out of scope: inviting other users into a space, editing a
space's name or timezone, leaving a space.

### 11.10.1 Web: choosing the active space (`src/auth/AuthContext.tsx`)

`AuthContext` lists the caller's member rows (`vandag_members`, filter
`user = {:id}` through `pb.filter`; the list rule already limits them to the
spaces the account is in) and the spaces they point at, then picks the
active one:

1. an explicit choice made now (a switch, a created space);
2. else the saved choice, `localStorage["vandag_household_<userId>"]`, when it
   is still one of the memberships (per user, so two people on one browser do not
   share it);
3. else the only membership;
4. else the first by space name (then id), with `needsSpaceChoice`
   true: the shell shows a banner and the account page explains, until the user
   picks one. Only an explicit choice is saved, so this stays true until they do.

The context value gains `spaceId`, `space` (`{id, name, timezone}`),
`spaces`, `needsSpaceChoice`, `email`, `switchSpace(id)` and
`createSpace(input)`. `me` and `spaceTimezone` are those of the active
space. A space whose record cannot be read keeps the old fallbacks (its
id as name, the device timezone, a console warning).

- **Switching** needs no network (the memberships are already listed): it saves
  the choice, updates the module-level scope (below) and re-renders; the account
  page then navigates to `/`, since the old space's `/day/:memberId` does not
  exist in the new one.
- **`ready`** is false until the first resolution has finished, and again while a
  different user's resolution runs after a sign-in, so nothing is ever fetched
  unscoped for an account with several spaces. `isAuthenticated` is as before.
- **Offline or failed refresh.** A failed first load keeps the saved choice, else
  the space last resolved for this user (`vandag_household_last_<userId>`,
  written on every resolution, used for nothing else), active: its cache is the
  right one to show, writes can still queue, `me` stays null as before. A failed refresh never forgets memberships already known.
- **No membership, or offline on a first load with nothing saved**: `spaceId`
  is null and the data layer behaves exactly as before this step (unscoped lists),
  which is only ever reachable by an account with at most one space.
- **Module scope** (`src/data/queueScope.ts`): the active space and user, for
  the code that is not React (`mutations.ts`, `drain.ts`). `AuthContext` sets them
  synchronously, before its own state, because a child's effect runs before its
  parent's.
- A resolution that was superseded by a newer one (a quick switch, a different
  user signing in) never marks the app `ready`; only the latest one does.

### 11.10.2 Web: the account page and the shell

`/account` (`src/views/AccountPage.tsx`, in `main.tsx`'s routes, titled
ACCOUNT, with the header's Back link). Linked from the footer ("Account", under
Quick add). Not available in kiosk mode: the link is hidden and the route
redirects to `/`. Mobile-first, in the existing neo-brutalist style (bordered
rows, `bg-ink` active state, `text-danger` errors).

| Row | Value |
|---|---|
| Signed in as | the user's email |
| Space | name and member count (`N members`); the active space's members |
| Connection | `Live`, or `Offline` (the same flag as the lists' offline marker) |
| Pending writes | queued writes of the active space; a second line "+N in other spaces" when others have some |

Below the rows:

- **Switch space** (only with more than one): one button per space
  (`aria-pressed` marks the active one; none is marked while the choice is
  pending, and a note says so). Clicking the active one does nothing.
- **+ Create space**: a form with the space name, your name there
  (default: your name in the active space) and the time zone (default
  `Intl.DateTimeFormat().resolvedOptions().timeZone`). Checked before sending
  as the route will: names 1 to 64 characters without control characters, the
  zone against the route's pattern and `Intl`. Then `POST /api/vandag/spaces`
  (`pb.send`) with `{name, member_name, timezone}`, the memberships are listed
  again, the new space becomes the active one (saved), a toast says so and the
  app goes to `/`. A refusal shows the server's `message` (`too_many_spaces`
  and the rest); no connection and anything else get one generic line each.
  The form stays filled.
- **Sign out.** With nothing pending it signs out. With writes pending (in any
  space: the queue is per browser) it asks first, inline: "N unsent changes
  will be lost." with "Sign out anyway" and "Cancel". "Sign out anyway" deletes
  the queue (`clearQueue`) and then signs out, so the sentence is true. If the
  queue cannot be deleted it stays signed in and says so. A sign-out that is
  deliberate (the provider is torn down, or nothing is left) shows no "queued
  changes are kept" toast. (The
  401 path is different and unchanged: an expired session keeps the queue and
  asks the user to sign in again.)

Shell (`App.tsx`): the footer link; when `needsSpaceChoice` (and not kiosk,
not on `/account`) a yellow strip under the header, "Showing NAME — you are in
several. Choose →", linking to `/account`.

### 11.10.3 Web: scoping data and the write queue

Everything below follows the active space.

- **Lists** (`DataContext.tsx`): `getFullList` for members and tasks carry
  `filter: pb.filter('household = {:id}', {id})`, and every fetched record is
  also checked client-side. **Realtime** events whose record has another
  space are dropped (the server sends an account the events of all its
  spaces), for create, update and delete alike. Nothing is fetched or
  subscribed until `ready`. With `spaceId` null nothing is filtered.
- **Caches.** The in-memory lists and the `localStorage` read cache
  (`vandag_cache_members` / `_tasks`, still one pair, plus `vandag_cache_scope`)
  are scoped: the cache records `<userId>:<spaceId>` and is hydrated only
  when that is the current scope, so another space's, or another user's (a
  direct re-login), cached data is never shown; with no space known nothing is
  hydrated. The effect re-runs on a switch, clears the lists and the first
  successful load rewrites the cache (not before: the lists of the space just
  left are never saved under the new scope). The provider also filters by the
  active space when it hands out the lists, and reports loading until the
  lists have been loaded for the active space, so the commit between a switch
  and that effect shows nothing of the old one.
- **Creates** send `household` (`createTask`; harmless with one membership,
  required with several, §11.9.1), also in a queued create's body. Updates never
  send it (the server refuses a changed `household`; the adopt-and-patch path of a
  retried create skips it). **A write is refused while no space is known**
  (`NoSpaceError`, "Choose a space first": the new-task form says so, the
  retry toast says so), so a new queue entry always has a space. The space
  and user are read **once, when the write starts** (`writeScope`), before any
  await, and used for the body and the queue entry: a switch while the write is in
  flight or waiting behind another cannot move it to the other space.
- **Queue entries** (`writeQueue.ts`) carry `household` and `owner` (the user's
  id). The provider's badges and retry timer, and the drain (`drain.ts`), see only
  `entriesFor(entries)`: the signed-in user's entries of the active space.
  Everything else stays in IndexedDB untouched until that user and space are
  active again. So an entry queued by one user is never shown, replayed or counted
  for another user on the same browser (an expired session keeps the queue, §11.10.2;
  the next sign-in is not necessarily the same person).
- **Old entries** (queued before these fields existed) have neither. The first
  user to open the app after the upgrade, in whichever space is active then,
  adopts them: the provider stamps `owner` and `household` on every entry that has
  no owner (`adoptLegacyEntries`, one IndexedDB transaction). An entry that has an
  owner is never touched, so a second user cannot take them. A create replayed
  from such an entry gets `household` in its body from the entry. The first user to
  mount is whoever signs in first, which on a shared browser can be the wrong
  person; before this step only one space existed per account, and the queue
  was already per browser, so this is no worse than before.
- Switching mid-drain: the provider's effect re-runs (`spaceId` is a
  dependency), the old drain's `shouldStop` fires between entries and the new one
  starts on the new space's entries.

### 11.10.4 Web: users with one membership

Nothing visible changes except the footer's Account link: no switcher, no banner,
the same lists (now filtered, which returns the same records), creates that carry
the one space. The suite from before this step passes unmodified apart from
three test mocks of `useAuth` gaining `ready` and `spaceId`.

### 11.10.5 TUI: `vandag-tui import`

```
vandag-tui import --from LOCALCTX [--into SERVERCTX] [--dry-run]
```

The browser cannot read local files, so the one-time copy of a local context into
a space is a command (`cmd/vandag-tui/importcmd.go`).

- **Contexts.** `--from` must name a local context (a server one is a usage error,
  exit 2). `--into` is a server context, default the current one (through the
  same `$VANDAG_CONTEXT` / `current` resolution as every command); a local one is
  a usage error. An unknown name is an error that lists the known ones (exit 1).
  The space is that context's; with none chosen and several memberships it
  fails with the same one-line "choose one" advice as `mcp` (§11.9.6). It needs a
  stored sign-in (`vandag-tui login`), never starts a device flow, and goes
  through the existing seams: `refreshSignIn`, `identify`, and `pbapi.Scoped` as a
  `backend.Tasks`, with `localstore.Store` on the other side.
- **What is copied.** Every task of the local file, with its id (a valid
  15-character id already), title, notes, due, all_day, type, status, done_at,
  recurrence, series_id, rotation, completed_by and source. The local member's id
  is replaced by the caller's member in the space in `assignee`, `rotation`
  and `completed_by[].member`; `created_by` is not sent (the server stamps the
  caller, §11.9.1). Fields a task does not use are left out. `created` and
  `updated` are the server's.
- **Idempotent.** A create answered with `IDExists` (`validation_not_unique`) is
  "skipped" if the task is visible in this space (a `GetTask` through `Scoped`
  succeeds). Only a 404 from that lookup (not found, or not in this space) is
  reported as "its id is taken by a record outside this space"; any other
  answer is reported as what it is ("its id is taken, and checking whether it is
  ours failed: ... (HTTP 500)"), and a 401 stops the import. A rerun therefore
  imports only what failed before.
- **Unknown members.** A local file has one member by design. A task naming any
  other member id (assignee, rotation, completed_by) is refused up front with
  "assigned to an unknown local member ID; nothing sent", counted as failed.
- **Sign-in lost mid-run.** A 401 on a create (or on the lookup above) stops the
  run: "stopped: not signed in any more", exit 1; the tasks not reached are not
  counted, and a rerun after `vandag-tui login` skips what was done.
- **Output.** One line per task on stdout (`imported`, `skipped`), a failure line
  on stderr (`failed   TITLE: reason`, server text sanitised), then
  `Imported N, skipped M (already there), failed K. The local file was not
  changed.` Exit 0 when nothing failed, 1 otherwise. A failure does not stop the
  rest.
- **`--dry-run`** signs in and lists the space's tasks (read only), prints
  `import` / `skip` per task and `Dry run: would import N, skip M (already there),
  fail 0. Nothing was sent.`; no create is sent.
- The local file is only read, never changed or deleted. Recurring tasks are
  copied as they are, including their already spawned next occurrence; the hook
  runs on updates only, so a copy does not spawn anything.
- Not copied: nothing else lives in a local file.

### 11.10.6 Kiosk mode

Unchanged. It uses whatever space its sign-in resolves (saved choice, only
membership, or the first by name), with no switcher, no account link, no banner,
and `/account` redirects to `/`. Its choice is never written down (only explicit
choices are saved).

### 11.10.7 Deploy notes (by hand, never by an agent)

- **The web app must be redeployed together with, or after, the step-3 hooks
  (§11.9.7).** Hooks first is the safe order. The new web app sends `household`
  on creates; hooks from before step 3 stamp the space themselves and
  overwrite it, so that is harmless there, but an account with several spaces
  only works once the step-3 hooks are live (they are what make a second
  space safe, and the route the account page calls). The old web app against
  the step-3 hooks keeps working for one membership and cannot create tasks for an
  account with several until this web app is live: the gap recorded in
  `docs/LATER.md` is closed by this step.
- Rebuild and redeploy the web app (the usual image build); no schema import, no
  hook change in this step, no server restart.
- Browsers carry no migration: queued entries from before are adopted by the first
  space they open (§11.10.3); the saved choice appears once someone picks.
- The new `vandag-tui` (for `import`) is a release like any other (`tui/README.md`).

### 11.10.8 Tests

Web (vitest): `src/auth/AuthContext.test.tsx` (selection: saved, only, several,
stale saved, per user, offline; switching without the network; creating;
sign-out and a second user), `src/data/DataContext.space.test.tsx` (list
filters, other-space records and events dropped, switching clears and
resubscribes, cache hydration, waiting for `ready`),
`src/data/queue.space.test.ts` (creates and entries carry the space,
drain scope, adoption), `src/data/WriteQueueContext.space.test.tsx`,
`src/views/AccountPage.test.tsx` (rows, switcher, sign-out confirm, create form:
success, validation, server and network errors, kiosk), `src/App.test.tsx`
(account link, banner, kiosk unaffected). Go: `cmd/vandag-tui/importcmd_test.go`
(`httptest` server: copy and member mapping, idempotent rerun, named `--into`,
id taken by another space, dry run, partial failure counts and exit codes,
refusals, sign-in and space-choice errors, empty file).

### 11.10.9 Deviations and notes

- **Sign out discards the queue** (the brief's confirmation says "will be lost";
  the web previously kept the queue across a sign-out, so without this the
  sentence would be false). The queue is cleared only after the confirmation,
  and only by this button.
- **Only explicit choices are saved**, so "show the switcher prominently" stays
  true until the user picks. Consequence: offline on a first load with several
  spaces and nothing saved, the app has no space and shows the cache of
  whichever space was last loaded (the cache holds one at a time).
- **Reviewed and tightened after the first build:** queue entries carry the user
  as well as the space, and a write is refused without a space (§11.10.3);
  space and user are read once per write; superseded resolutions do not mark
  `ready`; the read cache is scoped by user and space; sign-out stops when the
  queue cannot be cleared; the import refuses foreign member ids and no longer
  misreports lookup errors (§11.10.5). The offline-start fallback uses the last
  resolved space so that refusing writes without a space does not lock out
  an offline single-space user.
- **`ready` gates the data layer** and goes false again when a different user
  signs in, so a login never fetches unscoped. The three older test mocks of
  `useAuth` gained `ready: true, spaceId: null`.
- The space switcher does not refetch the memberships (a space created or
  left on another device appears after the next page load or sign-in).
- Realtime has no server-side space filter (still `docs/LATER.md`), so other
  spaces' events arrive and are dropped client-side.


## 11.11 Rename: household to space

The user-facing word for a group of people and their tasks became **space** (a
shared "Home", a solo "Work"). v0.3.0 had shipped "household" hours earlier, so
§11.9 and §11.10 above were rewritten in the new word, with the history kept
(what was built in which step, and why, is unchanged).

**The mapping (also in `pb_hooks/README.md`).** A space is stored as a
`vandag_households` record; tasks and members point at it through `household`.
Nothing in the database changed: collection `vandag_households`, the
`household` field on `vandag_tasks` and `vandag_members`, `vandag-pb-schema.json`,
and every PocketBase filter, body and rule that mentions them. Go and TypeScript
types that mirror those records keep their names (`domain.Household`,
`HouseholdID`, `GetHousehold`, `ListHouseholds`, `Task.household`, `Scoped`,
`OnlyHousehold`, the web `Household` type and `householdsCollection`).

**Renamed**

- Web: the Account page ("Space", "Switch space", "Create space", the
  "+N in other spaces" line), the banner, toasts and errors; the `useAuth`
  value (`space`, `spaces`, `spaceId`, `spaceTimezone`, `needsSpaceChoice`,
  `switchSpace`, `createSpace`, `SpaceInfo`, `NewSpaceInput`) and
  `NoSpaceError`.
- TUI: Connect ("CHOOSE A SPACE"), the account row, notices, CLI help and
  errors; `vandag-tui space list|create` and `context add --space`;
  `ui.SpaceOption`, `ui.Identity.Space`, `contexts.Context.Space`,
  `File.SetSpace`, `pbapi.CreateSpace`.
- MCP: tool descriptions, the server instructions, error text and the result
  key (`whoami` returns `space`, not `household`); the embedded skills.
- Server: hook error messages ("You are not a member of that space.", "This
  account belongs to several spaces: choose one by sending `household`." the
  body field is still `household`), and the route (below).

**The route.** `POST /api/vandag/households` became `POST /api/vandag/spaces`
and `pb_hooks/households.pb.js` became `pb_hooks/spaces.pb.js`; neither had been
deployed anywhere. The request body is unchanged (`name`, `timezone`,
`member_name`, `color`); the answer is `{"space": {...}, "member": {...}}`, and
the cap's error code is `too_many_spaces`. The rate-limit label is
`/api/vandag/spaces`. Deploy: copy `spaces.pb.js` with the other hooks
(§11.9.7); there is no `households.pb.js` to remove unless someone copied the
old file to a server by hand, in which case delete it there.

**Deprecated aliases (v0.3.0 users).** `vandag-tui household list|create` and
`context add --household ID` still work, are not in any usage text, and print a
one-line note on stderr ("renamed to `space`"). `contexts.json` is written with
`"space"`; a file with `"household"` is read as `space`; a file with both that
differ is a load error naming the file; rewriting a file that had `household`
writes `space` and drops `household`.

**Kept on purpose**

- Web `localStorage` keys `vandag_household_<userId>` and
  `vandag_household_last_<userId>`: renaming them would lose every saved choice.
  The IndexedDB queue entries keep their `household` field for the same reason.
- TUI files on disk: cache, write queue and seen stamp (keyed by
  `server + "\x01" + <household id>`), and the local tasks file, whose keys
  stay `household`, `members`, `tasks` (including the derivation seed
  `vandag-local:household:<name>` of a local context's ids). Renaming would
  strand queued changes.
- `docs/family-day-planner-design.md` is the original design and is untouched
  apart from a one-line note at its top.

## 11.12 Creating spaces and contexts in the TUI

Until now a space or a context could only be made with the command line
(`context add`, `context add --local`, `space create --add-context`). From
v0.4 the TUI makes them too: from the account screen's context picker, and from
the Connect screen. This section fixes the screens, the rows, the keys, the
validation, the order of the writes and what an error does. It adds no server
route and no file format: it uses `POST /api/vandag/spaces` (§11.9.3), the
contexts file (§11.1) and the local kind (§11.8) as they are.

### 11.12.1 Entry points

1. **The account screen's picker** (`,` then `s`, §11.4). After the file's
   contexts the picker has one more row, `New…`, always last. It is there
   whenever the running session can write the file (the real program always;
   a test or `--demo` that gives no `Contexts.New` has no row, and the picker is
   as before). `enter` on it opens the New screen; the picker stays as it was
   underneath, so `esc` on the New screen's first step comes back to it. With no
   contexts at all the picker is just that row (the old "no contexts yet: run
   `vandag-tui context add`" line is shown only where there is no `New`).
2. **The Connect screen at start** (first run, or signed out, §5.1): the screen
   gets a contexts list and a context-name field, §11.12.6. The mid-session
   sign-in that is pushed over a running session (§5.1, "Mid-session expiry")
   stays as it was: it is about getting back to the same account, not about
   choosing a place.

The New screen is a pushed screen (`ScreenNewContext`) like Help; over Connect
it is a mode of Connect (the same view model, local form only, `esc` back to the
field) because Connect has no screen under it to pop to.

### 11.12.2 The New screen (`screens/newcontext.go`)

Header `VANDAG / NEW CONTEXT` with `[esc] ← BACK`, one titled box, an error line
under it (wrapped, at most three lines, sanitised) and the footer from the
keymap. It lays out down to 20×6 like the other screens.

**Step 1, kind** (box `NEW CONTEXT`), arrow keys / `j` `k`, `enter`, `esc`.
Rows, in this order, each only when it applies:

| row | offered when |
| --- | --- |
| `Local (this computer only)` | always |
| `Space on <server>` | the session is signed in to a server (`account.Server` is set: a server context or an ad-hoc `--server` session; not a local one, not signed out) and `New.CreateSpace` is wired |
| `Existing space on <server>` | the same, and the account has at least one space with no context on this server yet (below) |

`<server>` is the normalised URL, cut with an ellipsis to the width. The
account's spaces are listed when the screen opens, in the background
(`New.ListSpaces`, the `spaceOptions` of the CLI: the spaces the account has a
member in, with the account's member in each). Until the answer comes the box
says `checking your spaces…` under the rows; if the listing fails it says
`could not list your spaces: <sanitised error>` and the third row is simply not
offered (the first two work without it). The cursor stays where it was when the
list arrives.

*No context on this server yet*: a space is **covered** when a server context on
this server has that `space`, or has none while the account is in exactly one
space (such a context resolves to that space, §11.9.6). The third row lists
the spaces that are not covered. This only avoids offering the same thing twice;
nothing stops `context add` from making two contexts on one space.

`enter` on a row goes to step 2 for that kind; `esc` leaves the screen (back to
the picker, or, over Connect, to the field).

**Step 1b, which space** (kind *existing* only; box `EXISTING SPACE`): the
uncovered spaces by name (sanitised), same keys. `enter` goes to the form,
`esc` to step 1.

**Step 2, form** (box `LOCAL CONTEXT`, `NEW SPACE` or `NEW CONTEXT`). Single-line
text inputs, one per field, in this order:

| kind | fields |
| --- | --- |
| local | `Context name`, `Your name` (optional), `Time zone` (optional) |
| new space | `Space name`, `Your name`, `Time zone`, `Context name` |
| existing | `Context name`, under a read-only `Space  <name>` line |

Keys: `tab` / `down` next field (`tab` wraps), `shift+tab` / `up` previous
(`shift+tab` wraps), `enter` creates from any field, `esc` goes back one level
(to step 1b for an existing space, else step 1; from step 1 it leaves the
screen), and every other key is typed into the focused field (so `s`, `o`, `q`
and `,` are letters here; only `ctrl+c` quits). The footer is
`tab next field  enter create  esc back`, the list steps' is
`j/k move  enter choose  esc back`. Labels sit left of the input from 44
columns up, above it below that; when the box is shorter than the form it
scrolls to keep the focused field in view. `Time zone` of a local context shows
the machine's zone as its placeholder (`blank = Europe/London`).

**Working.** `enter` with a valid form shows `creating…` (a space) or `saving…`
in the box and ignores every key but `ctrl+c`, until the answer comes. The only
call that can wait is `CreateSpace`, which has a 30 s timeout. There is no
`esc` here on purpose: once the request is out, going back would leave a space
the form no longer knows about.

### 11.12.3 Defaults and validation

All of it is checked on `enter` before any call, and the first problem found
(in field order) is shown under the box with the field focused; typing clears
it. The form keeps every value.

- **Context name** is the contexts rule (§11.1: `^[a-z0-9][a-z0-9-]{0,31}$`,
  `contexts.ValidName`, its message quoted and sanitised), and must not be taken:
  `context "work" already exists` (checked against the file as it is now, and
  again by the write itself under the file lock, so another process cannot make
  it a race).
- **Default context name**: `contexts.Slug` of the space name (existing: the
  chosen space's name; new space: what is typed, live): lower-case, every run of
  anything but `a-z0-9` becomes one hyphen, hyphens trimmed from both ends, cut
  to 28 characters (so that `-2` ... `-999` still fit in 32), `space` if nothing
  is left; then made free with `-2`, `-3`, ... (`contexts.FreeIn`, which
  `File.FreeName` and `space create`'s suggestion now share). A local context's
  default is `local`, uniqued the same way. The default follows the space name
  while the context field has not been edited; the first key typed in the context
  field stops that.
- **Space name** and **Your name**: after trimming, 1 to 64 characters, printable
  (`SanitizeText` leaves it unchanged, no newline or tab), the rule of
  `space create`. For a local context `Your name` may be empty (the context then
  has no `name`; it opens as `Me`); if not empty it has the same rule. The default
  `Your name` of a new space is the running member's name (blank when there is
  none, e.g. the server list is not loaded, and then it is required).
- **Time zone**: an IANA name that `localstore.ValidZone` accepts (so not
  `Local`, not a path), the rule of `--timezone`. New space: blank means the
  machine's zone (`localstore.LocalZone()`, injected as `New.Zone`), which is
  also what the field starts with; when there is no machine zone either, a zone
  is required (`enter a time zone ...`). Local: blank stays blank in the file
  (defaults apply when it is opened, as for `context add --local`).

### 11.12.4 What `enter` does, and in which order

Nothing is written before the last step succeeds; an error shows under the box
and the form keeps its values and focus.

- **Local.** `New.AddLocal(name, member, zone)`: one `contexts.Store.Update` that
  does `File.AddLocal` then `File.Use` (the new context becomes current, in the
  same write). The tasks file is **not** created: it appears with the first
  task (§11.8.2). On success the screen asks main to start over on the new context
  (`switchContextMsg`, the path `s` uses), which opens straight on Today.
- **New space.** `New.CreateSpace(ctx, server, {name, timezone, member_name})`
  (`pbapi.CreateSpace`), then `New.AddServer(name, server, space.ID)`: one
  `Store.Update` doing `File.Add`, `File.SetSpace`, `File.Use`. Then the same
  restart. If `CreateSpace` fails, nothing at all is written (no context is left
  behind); the error is the CLI's: `the server refused it: <message>` for a 400
  or 403 with a message (a full account says `too_many_spaces`'s text), else `could
  not create the space: <error>`. If the space was made but the context could not
  be written (name taken meanwhile, disk), the screen says `space "Home" was
  created but its context was not saved: <error>; enter tries again` and
  remembers the space: `enter` then skips `CreateSpace` and only writes the
  context (the space fields are not used again; the context name may be
  changed first). The root keeps the made space per server for the rest of the
  session, so leaving the screen and choosing "Space on <server>" again resumes
  it (the form says `space "Home" was already created: enter saves its
  context`, with the context name defaulted from it) instead of making a second
  space for one intent; another server forgets it. "Existing space" lists it as
  well, since the server has it. This is the one place a space can exist without a context, and
  the CLI has the same one (`space create` then `context add`).
- **Existing space.** `New.AddServer(name, server, space.ID)` as above, then
  the restart.

The restart is `Contexts.Switch(name)`; `runTUIWith` loops back through
start-up on `--context name`, so a server context finds its stored sign-in (the
sign-in is per server, §11.1) and lands on Today, with no new sign-in. A write
that fails never reaches the restart.

### 11.12.5 Sessions that this works in

- **No contexts file** (contexts derived, `default` from `serverstate`, or none):
  the picker lists the derived `default` as before and `New…` works. The
  first write keeps the derived `default` in the file (§11.7, `Store.Update`),
  then the new context is added and made current.
- **Ad-hoc `--server URL`** (no context name): the server kinds use that
  server, and saving writes a named context on it, made current; the restart is
  on that context (the ad-hoc run is over).
- **Local session**: only `Local` is offered (there is no server to be signed in
  to).
- **Signed out / Connect**: see below.

### 11.12.6 Connect: contexts, new local context, context name

Start-up Connect (`ConnectFirst`, with `Config.Contexts` set) shows, besides the
`ADD SERVER` box (titled so because it is for a new connection; the plain screen of §5.1 keeps `SERVER`), a field `context name` inside that box (one line under the
address) and a box `CONTEXTS`: the file's contexts as rows (`name  kind
server`, from `Contexts.Rows`, else `All`), then `New local context`. The
screen needs 14 rows and 30 columns for this; on a smaller terminal it is the
screen of §5.1 as before (a server field only), so nothing is unreachable by
keys, only by a very small window.

**Focus.** One order: server field, name field, each context row,
`New local context`. `tab` / `down` move on (`tab` wraps from the last row to
the server field), `shift+tab` / `up` move back (`shift+tab` wraps; `up` stops at
the server field), and `enter` acts on the focused item. Only the two fields
take text (letters type there); on a row, letters do nothing. The footer is
`enter continue  tab contexts  ctrl+c quit` on a field and
`enter open  tab next  ctrl+c quit` on a row. Everything else of §5.1
(`enter` starts the code, `esc` cancels a running sign-in, the failure screen,
the space picker) is unchanged.

**`enter` on a field** is the sign-in of §5.1 for the typed server, plus the
context:

- *Name field.* Prefilled live while it has not been edited, from the host of
  what is typed: `contexts.Slug` of the host (`https://pb.example.com` gives
  `pb-example-com`, `http://localhost:8090` gives `localhost-8090`), made free in
  the file. It is **empty** while the typed server is the one the field started
  with (the remembered or the running context's server): signing back in to the
  same place must not make a second context. The person may type any name or
  clear it. A suggested name is replaced by the first character typed into it
  (backspace and arrows edit it instead); the New screen's context name field
  behaves the same.
- *Empty name*: exactly today's behaviour (the running named context follows
  the server, §11.7; an ad-hoc session and a derived `default` write nothing).
- *Name given*: checked as in §11.12.3 (the rule), and against the file: a local
  context of that name is refused (`context "solo" is local`), and so is a server
  context that points at another server than the one typed (`context "work"
  points at <server>: choose another name, or leave the name empty`): a sign-in
  never moves a context behind the person's back. The name of a server context
  on the typed server is allowed and only makes it current. Otherwise a new
  server context is made. Nothing is written before the sign-in has worked, and
  for an account in several spaces, not before the space has been chosen (the
  choice is then part of the same write, §11.9.6). A sign-in that fails, or is
  cancelled with `esc`, writes nothing: the token is saved only after the member
  has been resolved, and `ctx` is checked before the token is saved, before the
  session is built and before the file is written. The file write is one
  `Store.Update` (add or set, space, current), so a failing part leaves no
  half-made (space-less) context.
- *How the connector knows.* `Connector.Target(name)` is called on **every**
  `enter` on the server or name field (an empty name when the field is not shown
  or empty, which restores the run's own context) and on every `esc` that
  cancels (so a hidden or stale name is never reused). `Connector.Begin(ctx)` is
  called as an attempt starts and returns `ctx` carrying a snapshot of that
  state (name, explicit, space, server); `Finish`, `Restore` and `Pick` read the
  snapshot from their `ctx`, never the live fields, so an attempt that was
  cancelled cannot write under the name chosen for the next one.
- After the sign-in the running context is the named one: the session carries
  its name (`Session.Context`), so the account screen and the header show it
  and a later sign-out comes back to it.

**`enter` on a context row** opens that context: it is `Contexts.Use(name)` and
a restart on it, the same as the picker's choice.

- a *local* context opens directly, no sign-in;
- a *server* context: the restart goes through start-up, which uses the stored
  sign-in of its server if there is one (so it opens on Today, no code asked) and
  otherwise lands on Connect with the server filled in **and the code requested at
  once** (`Config.Connect.AutoStart`, set by `Contexts.SwitchSignIn(name)` for the
  next run only). Its server address is checked first (`Normalize`); an unusable
  one is shown under the field and nothing is written.

**`enter` on `New local context`** opens the form of §11.12.2 at step 2 for the
local kind (no step 1); `esc` goes back to Connect with the focus where it was.
On success it writes as *Local* in §11.12.4 and the restart opens it. It is
offered when `New.AddLocal` is wired.

### 11.12.7 Wiring (`ui.Config`)

Every side effect is injected, like `Contexts.Use` and `SignOut`, so tests use
fakes:

```go
type ContextConfig struct {
    ...
    SwitchSignIn func(name string)  // Switch, and the next run starts its sign-in at once if it lands on Connect
    New *NewContextConfig            // nil: no "New…" row, no Connect list actions beyond picking
}
type NewContextConfig struct {
    Zone        string // the machine's zone
    ListSpaces  func(ctx context.Context, server string) ([]SpaceOption, error)
    CreateSpace func(ctx context.Context, server string, in pbapi.NewSpace) (SpaceOption, error)
    AddLocal    func(name, member, zone string) error   // add + make current, one write
    AddServer   func(name, server, space string) error  // add + SetSpace + make current, one write
}
type Connector struct {
    ...
    Target    func(name string)  // see 11.12.6
    AutoStart bool
}
```

`screens.ContextRow` gains `Space` (so "covered" can be computed) and
`ui.Session` gains `Context`. In `cmd/vandag-tui` the two writers are
`contexts.Store.Update` closures (so they share the file lock and the derived
`default` rule), `CreateSpace` and `ListSpaces` use the connector's signed-in
client for the server (`sessionClient`), and `session` takes the context a
sign-in on Connect made (`connector.name()`) as the context the next run is on
after a sign-out only if the contexts file has it (a sign-in that never wrote
its context is not reopened).

### 11.12.8 Keys, Help, tests

- Keymap: contexts `CtxNewKind`, `CtxNewForm`, `CtxNewWorking`; `ConnMove`
  (`tab`, `shift+tab`, `up`, `down`) is Connect-only and listed in `helpOnly`.
  The Help screen's `,` row now reads `account/context` (it is as wide as the
  VIEW column may get before Help stops fitting three columns at 80 columns),
  which is where the keys of this section start. The Connect and New screens own
  every key, so Help cannot be opened there; their footers carry the hints.
- Goldens: `newcontext_{picker,kind,form}_{60x24,80x24}`,
  `connect_contexts_{,list_}{60x24,80x24}`; `help_*.golden` change by the renamed row. Existing Connect goldens do not
  change (no `Contexts` in those tests means the plain screen).

### 11.12.9 Deviations from the brief, and doubts

- **Picking a server context on Connect restarts rather than filling the field in
  place.** The brief says it fills the server and starts the sign-in. Doing that
  in the running Connect would ignore a stored sign-in the other context's server
  already has (it would ask for a new code for nothing) and would have to retarget
  the running connector; a restart reuses start-up, and `AutoStart` gives the
  same visible result when a code really is needed.
- **No `esc` while `CreateSpace` is out** (§11.12.2).
- **Connect's name field and list are absent below 14 rows or 30 columns.**
- **A space that was created but whose context failed to save is remembered** by
  the screen for a retry (§11.12.4); the brief only said no context is left
  behind when `CreateSpace` fails.
- **A Connect name naming a server context on another server is refused**, not
  moved (the review's simpler option). The run's own context still follows its
  server as in §11.7; only a name typed in the field is held to this.

## 12. Custom keys

The keybindings are the user's to change. One file, read-only for the TUI,
checked once at start-up. Nothing else about the app knows a key by name: the
screens ask the keymap, and the keymap is built from the defaults plus the file.

### 12.1 The file (`internal/keysfile`)

`os.UserConfigDir()/vandag/keys.json` (`vandag-tui keys path`), the same
atomic, `0600`-in-`0700` pattern as the contexts file, but the TUI never writes
it: `vandag-tui keys init [--force]` is the only writer (it refuses to replace a
file without `--force`).

```json
{ "version": 1, "bindings": { "<action>": ["key", ...] } }
```

Only the listed actions change. The file is read only if it is a regular file
(a symlink to one is followed) of at most 64 KiB; a FIFO, a device or a bigger
file is "ignored whole" like a corrupt one. `keys init` makes the `vandag`
directory `0700` even if it already existed looser. A list replaces that action's keys as a whole;
`[]` unbinds it. Key strings are what `tea.KeyMsg.String()` gives
(`a`, `A`, `ctrl+s`, `enter`, `esc`, `tab`, `shift+tab`, `up`, `f1`, `alt+x`);
`space` (or `" "`) is the spacebar. Names other than single characters are
lower-cased; a name bubbletea does not have is refused (`NormalizeKey`).

### 12.2 Actions (`keymap.Actions`)

An action is a stable kebab-case name for one or more `Map` bindings that
always carry the same keys, so a rebinding cannot leave one of them behind
(`open` drives `Open`, the `enter` of the All tasks footer and the Account/New
list's `AcctChoose`; `back` drives `Back`, `MarkSeenBack` and `HelpEsc`;
`submit` drives `QASave` and `ConnEnter`; `cancel` drives `QACancel` and
`ConnBack`; `confirm-yes`/`confirm-no` the delete and sign-out questions;
`filter-clear` the typing and the applied filter; `field-next`/`field-prev` the
panels, the Connect fields and the New form). The registry is in
`keymap/actions.go`; its defaults are held equal to `Default` by a test, and the
README lists every action with its keys. `person-1`..`person-9` are the tab
keys. `ConnQuit` (ctrl+c) is not an action.

Required (rebind, never unbind): `up`, `down`, `help`, `open`, `back`,
`confirm-yes`, `confirm-no`, `filter-keep`, `filter-clear`, `submit`, `cancel`,
`field-next`, `chip-left`, `chip-right`, `chip-toggle`. Each is the only way to
leave, answer or move through some screen. `quit` is not one of them: `ctrl+c` always quits, so `q` can be unbound (`"quit": []`; the footer and Help then say `ctrl+c quit`).

### 12.3 Checking (`keymap.Resolve`)

It never fails. Each binding is checked on its own, and one that fails is
ignored whole (that action keeps its defaults) with a `Problem`:

1. unknown action, unknown or garbled key, a list that is not a list of strings;
2. an empty list for a required action;
3. `ctrl+c` for any action but `quit` (for `quit` it is dropped, it is always
   there: `quit`'s keys are the list plus `ctrl+c`);
   (a key name with a control, C1 or format/bidi character is unknown too);
4. text: where a text field has the focus (`CtxQuickAdd`, `CtxEdit`,
   `CtxFilter`, `CtxConnect`, `CtxNewForm`) every printable key is typed, so an
   action live there that is checked before the field gets the key
   (`submit`, `cancel`, `field-next`, `field-prev`, `repeat`, `edit-notes`,
   `edit-save`) may not be a printable key. The chip and date actions
   (`chip-*`, `day-*`, `week-*`) only act on rows that are not text and are
   exempt; `day-next`/`day-prev` also refuse digits and `:` (the `every N`
   row). `For(CtxFilter)` drops the printable keys of `up`/`down`, as it always
   dropped `j`/`k` there. This is how the existing keymap already disabled
   bindings in text contexts, made checkable;
5. conflicts: after (1)-(4) the overrides are applied together and every
   context is scanned. Two actions *live in the same context* on the same key
   clash; the later override of the pair (registry order) is dropped and the
   default stays, so a swap (`up`<->`down` keys) works and a clash with a
   default always costs the override. "Live in" is computed from `For(ctx)` at
   its most permissive (`WithClaim`, `WithFilterOff`, ...) rather than listed by
   hand, plus `all-tasks`, which the root handles on every list context before
   the context's own keys. `person-1`..`9` are always reserved. A test holds
   the defaults themselves to the same scan.

An override that equals the default is not an override (`keys` does not mark
it), so the starter file reads as "no change".

### 12.4 Where the keys show

`Config.Map(tabs)` builds the `Map`. `finish` then sets the help text of every
binding from its first key (`space` is written `space`) and rebuilds the
combined footer entries: `j/k` is `first(down)/first(up)`, `g/G`, `w/t`, `←/→`,
the person range (`1-3`, or `f2/f3/f4`), and on the Help screen `j/k ↑/↓`
becomes the other keys then the arrows. The footer, the Help rows and the
`For` texts (`esc back`, `w/esc back`, `enter create`) all come from there.

Screens that draw a key outside the footer (`[esc] ← BACK` of the pushed
screens, `[A] ALL TASKS →`, `● N NEW u`, the `a` on the quick add bar, the
`w`/`t` drawer corners, `enter add`/`enter save`/`ctrl+s save`/`ctrl+e` hints
of the panels, the `space toggles` hint of the `for` row, Connect's `enter`/`esc`
lines, New's "enter saves its context") take a `Keys keymap.Map` in their props
(or `SetKeys`) and call `Label(action)`. A zero `Map` labels the defaults, so a
screen built without keys looks as it always did; an unbound action draws no
hint at all. The matching moved the same way: the Connect and New screens, the
Edit notes stop (`field-next`/`field-prev`, never the down/up arrow, which are
lines in the notes) and the root's person keys (`Map.PersonIndex`) no longer
compare key names.

On the Edit notes stop the arrow bound to `field-next`/`field-prev` is a line in
the text; it leaves the stop only when it is the action's only key and the
cursor is on the last (first) row (any other bound key always leaves).

Not configurable: `ctrl+c`; `pgup`/`pgdown` on the Task screen; the text
fields' own editing keys.

### 12.5 Start-up and `vandag-tui keys`

`runTUIWith` loads the file once (`keysfile.Load`), puts the checked
`keymap.Config` in `ui.Config.Keys` and the one-line notice
(`keys.json: ignored 2 bindings — see vandag-tui keys`, or
`keys.json: is not valid JSON, using the default keys — see vandag-tui keys`)
on the first screen of the run, after any notice already there (the Connect
screen's when it opens first). A context switch does not repeat it. An absent
file is silent. The MCP server does not read the file.

`vandag-tui keys` prints every action, its keys, the default of an overridden
one (`*`), and what was ignored; exit 0, or 1 when the file as a whole cannot be
used (not JSON, unreadable, wrong or missing `version`), with the defaults
printed all the same. `keys path` prints the path; `keys init [--force]`
writes the starter.

### 12.6 Tests

`keymap/actions_test.go` (resolving, conflicts per context, text safety,
ctrl+c, required, labels in the footer and Help), `keysfile` (absent, partial,
unknown action/key, wrong version, corrupt, starter round trip, `init`
permissions, refusal, `--force`), `cmd/vandag-tui/keys_test.go` (the commands,
the notice) and `ui/keys_run_test.go`, which drives navigation, toggle, quick
add, Edit, delete confirm, Help, Account, New, Connect, All tasks and the filter,
drawers and Updates with a key set in which no default key is left, and checks
that the old keys do nothing and a typed character still reaches every field.
