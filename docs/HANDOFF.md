# Handoff — Vandag

For a new agent (or human) picking this up cold. `family-day-planner-design.md`
is the original spec/architecture — read that first for *what* this is and
*why*. This file is *current state* + everything that isn't written down
anywhere else: hard-won gotchas, what's actually deployed, how to test
without credentials. Skip nothing in the "Landmines" section — every one of
these cost real debugging time and will bite again if re-discovered from
scratch.

## Status

`main` has M0–M3 and M5 merged (scaffold, core loop, recurrence, PWA/kiosk
polish, offline read cache + write queue), plus:

- **`tui/`** — a Go terminal client (`vandag-tui`), all 10 build steps of
  `docs/tui-design.md` done: day view, drawers, inbox/claim, quick add
  (incl. repeating), task detail/edit, all tasks, updates, help, offline
  queue + cache, realtime, and in-app device-code sign-in. See
  `tui/README.md`.
- **Device-code sign-in** for the TUI: `pb_hooks/device_auth.pb.js` plus the
  web `/link` approve page.
- Fixes to the web offline queue, realtime resync, all-day date handling and
  the recurrence hook (duplicate occurrences, long weekly intervals,
  rotation with multi-assign).

**Open work lives in `docs/LATER.md`**: two DST bugs in the recurrence hook
that need a design decision, and the deploy steps not yet done.

**M4 (push notifications) is the only design-doc milestone left, not
started.** The essentials: a new `push-sidecar/`
Node service (LAN-only, holds VAPID keys, calls `web-push`), `pb_hooks/push.pb.js`
calling it via `$http.send` on task assignment, and switching
`vite-plugin-pwa` from `generateSW` to `injectManifest` so a custom
`src/sw.ts` can add a `push` handler.

Every milestone was built on its own branch (`m0-scaffold`, `m1-core-loop`,
...), merged with `--no-ff`, branch deleted after. Keep doing that.

## Landmines (goja / PocketBase hooks)

`pb_hooks/*.pb.js` run in PocketBase's embedded goja JS VM — **not** Node,
and not full-spec JS. Every one of these was discovered by a hook failing in
production logs, not by reading docs:

1. **Top-level `function` declarations in a hook file are invisible to the
   hook callbacks.** `onRecordCreateRequest((e) => { helperFn() }, "...")`
   throws `ReferenceError: helperFn is not defined` even though `helperFn`
   is declared right above it in the same file. Nest *all* helper logic
   inside the callback body instead — see `pb_hooks/recurrence.pb.js` for
   the pattern (multiple nested `function` declarations inside one
   `onRecordAfterUpdateSuccess` callback).
2. **`record.get()` on a `json`-type field returns raw undecoded bytes**
   (an array of char codes), not the parsed value — confirmed by logging it
   directly and decoding by hand. Use `String.fromCharCode(...bytes)` then
   `JSON.parse()`. Relation/text/date fields don't have this problem, only
   `json`. See `recurrence.pb.js`'s `getJsonField` helper.
3. **goja has zero `Intl` support** (`typeof Intl === "undefined"`,
   confirmed directly). No timezone-aware date math is possible
   server-side, period. The workaround used throughout: the *client* bakes
   the household's UTC offset in minutes into stored data (e.g.
   `recurrence`'s `TZOFFSET=120`), and hooks do arithmetic in
   "household-local-as-if-UTC" space using that fixed offset, converting
   back to a real UTC instant only at the end. See `QuickAdd.tsx`'s
   `floatingDtstart` comment and `recurrence.pb.js` for the full reasoning.
4. **`household` lives on `vandag_members`, not on the `users` auth
   collection** — the original design doc assumed the latter and was wrong.
   Tenancy rules must reach it via an aliased EXISTS-style subquery:
   `@collection.vandag_members:me.user ?= @request.auth.id && @collection.vandag_members:me.household ?= household`.
   The `:me` alias is load-bearing — without it, two separate conditions
   can match two *different* member rows, which would leak cross-household
   data. See `vandag-pb-schema.json` for the actual rules in place.
5. **PocketBase auto-cancels an in-flight request when a newer one to the
   same collection+method supersedes it**, producing a `ClientResponseError`
   with `isAbort: true`. Don't treat an abort as a permanent failure — it
   means "try again," not "this write is broken." See
   `src/data/networkError.ts`'s `isRetryableFailure` vs `isNetworkFailure`.
6. Verified working APIs for hooks that need them (checked against
   PocketBase's actual docs/source, not memory — always re-verify JSVM APIs
   this way, don't guess): `$http.send({method,url,headers,body})` →
   `{statusCode,headers,body,json,raw}`; `$os.getenv(key)`;
   `$app.findFirstRecordByFilter`/`findRecordsByFilter`; `new
   Record(collection)` + `$app.save(record)` to create a record from a hook
   (confirmed via the official JS-migrations docs example, not the hooks
   reference, which doesn't show it).

## Landmines (this dev environment specifically)

- **`localhost` doesn't resolve on this Mac** (DNS quirk, not a Vite bug).
  `vite.config.ts` binds `server.host`/`preview.host` to `127.0.0.1`
  explicitly so plain `npm run dev` works without extra flags.
- **Docker contexts: the default is local Docker Desktop, and a `pi`
  context points at the real Raspberry Pi over SSH.** Deploy with
  `docker --context pi compose build` / `up -d`. Check `docker context show`
  first: the active context has been `pi` in the past, which caused an
  unintended live deploy once. Treat anything aimed at the `pi` context as
  touching production; the user runs builds/restarts themselves — ask before
  running `docker compose build`/`up`/`restart` against it.
- **PocketBase is shared infrastructure**, not vandag's own. It's a
  separate, pre-existing `docker compose` project
  (`pocketbase-pocketbase-1`, network `pocketbase_default`) on the same Pi,
  and its `pb_hooks/` directory has *other apps'* hooks living alongside
  vandag's (`full_sync.pb.js`, `releasing_today.pb.js`, `sync_worker.pb.js`,
  `clear_terminal_sync_items.pb.js` — an unrelated game-release-tracker
  app). Never touch those files. Deploy vandag's hooks with
  `scripts/copy-files-to-pi.sh user@host` (the user's own script — don't
  modify it without asking), which copies only `pb_hooks/*.pb.js` from this
  repo. PocketBase reads `VANDAG_WEB_URL` from its compose `.env`
  (`env_file: .env`); after changing it, recreate the container with
  `docker compose up -d` in that project — a plain restart keeps the old env.
  PocketBase needs a restart after deploying a hook change (file-watch
  reload is unreliable in practice) — ask the user to do this rather than
  running it yourself, same reasoning as above.
- **Never type a password**, even for a throwaway dev/test PocketBase
  account, even if the user offers credentials directly. This is a hard
  rule, not a judgment call — say so and ask the user to do it themselves
  if a real login is genuinely required.

## Testing without real credentials

Because passwords are off-limits, most client-side testing (auth-gated UI,
`DataContext`, `mutations.ts`, the write queue) is done by:
1. Pointing `VITE_PB_URL` (`.env.local`) at an unreachable address (e.g.
   `http://127.0.0.1:1`) — **always back up `.env.local` first and restore
   it after**, this is real dev config, not a throwaway.
2. Injecting a syntactically-valid-but-fake JWT into
   `localStorage['pocketbase_auth']` (see any of the M3/M5 commits for the
   exact snippet — header/payload with a far-future `exp`, PocketBase's
   `authStore.isValid` only checks the JWT locally, no server round-trip).
3. Optionally seeding `localStorage['vandag_cache_members']` /
   `vandag_cache_tasks'` with fake data so real UI rows render to interact
   with.
4. Driving the actual UI (click real buttons/checkboxes) rather than
   calling functions from the console — this exercises the real code path,
   including React re-renders, not just the underlying logic.

This has caught real bugs that reasoning-through-the-code alone missed
(e.g. M5's missing badge-refresh signal, and the auto-cancellation-as-
permanent-failure bug) — always prefer this over "the logic looks right."

Hook logic is first covered by the in-process PocketBase tests in
`pb_hooks/test/` (`go test ./...`), which load the real hooks and
`vandag-pb-schema.json`. Live behaviour is verified via `ssh <pi> "docker
logs pocketbase-pocketbase-1"` — add a temporary `console.log` to a hook,
deploy, ask the user to trigger the action (or trigger it yourself if you
can reach a real record id), read the log line, remove the debug log once
confirmed. This was the pattern for every `pb_hooks` bug found this project.

## Deployment (current, real)

- App: `vandag.<domain>` → Cloudflare Tunnel → Docker container (root
  `Dockerfile`/`docker-compose.yml`, nginx serving the static build, port
  from `VANDAG_PORT` env, currently `8081`).
- PocketBase: `pb.<domain>` → Cloudflare Tunnel → `pocketbase-pocketbase-1`
  (separate compose project, see above). Admin UI (`/_/*`) is gated behind
  Cloudflare Access (email OTP); `/api/*` is open (needed for the app's own
  live `fetch`/realtime calls — gating the whole domain would break those,
  since a JS `fetch` can't complete an interactive OTP challenge).
- `VITE_PB_URL` is a Vite build-time env var — baked into the JS bundle at
  `docker compose build` time, not read at container startup. Changing it
  means rebuilding, not just restarting.
- Icons/manifest use the actual neo-brutalist palette (`#111111` /
  `#ffe14d` / `#f0eee9`) — not the M0 scaffold's leftover navy/sky-blue
  placeholder, if you see references to that in old context it's stale.

## Design system

Neo-brutalist per an approved wireframe: hard black borders, no border
radius anywhere, flat offset shadow (`shadow-hard`), cream card on canvas
background, yellow accent for "next up," coral for "overdue." Tokens live in
`src/styles/index.css`'s `@theme` block. `TaskRow`/`AnytimeRow` in
`src/views/TaskRow.tsx` are the reusable row primitives — reuse them, don't
invent new row markup for a new view.

## Things that look like bugs but aren't

- Lint warnings about "Fast refresh only works when a file only exports
  components" on every Context file (`AuthContext`, `DataContext`,
  `ToastContext`, `WriteQueueContext`) and `main.tsx` are expected and
  harmless — standard React context/entry-point pattern, not a real issue.
