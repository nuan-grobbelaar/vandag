# Building a new project on this stack

This is a generalized how-to, extracted from this repo's actual architecture,
for starting a **new** project (any domain) on the same stack: Vite + React +
TypeScript + Tailwind, PocketBase as the entire backend, PWA offline support,
realtime data, and a hand-rolled offline write queue. It deliberately avoids
this project's specific domain (tasks/households) — replace those nouns with
your own (posts/workspaces, orders/accounts, whatever).

Read this alongside the concrete example in this repo if you want to see the
pattern applied for real, but everything below is written domain-agnostic.

---

## 1. Why this stack

- **PocketBase** as the entire backend: SQLite + a REST/realtime API + an
  admin UI + auth + file storage, single Go binary, no separate
  ORM/migrations/auth-service to run or deploy. Business logic that must be
  server-side (not client-trustable) lives in `pb_hooks/*.pb.js` — a
  JS-in-Go VM (goja), not Node. Its constraints are severe enough to get
  their own section (§5) — read that before writing your first hook.
- **Vite + React + TypeScript**: fast dev server, no framework server to
  run, ships as a static build (nginx/any static host can serve it).
- **Tailwind v4** via `@tailwindcss/vite`, tokens defined once in an
  `@theme` block, not a `tailwind.config.js` — everything else in the app
  references those tokens instead of ad-hoc colors/spacing.
- **react-router-dom** for client routing — one router, one shell
  component (`App.tsx`) with a persistent header/nav and an `<Outlet/>`.
- **vite-plugin-pwa** for installability + app-shell precaching. Data is
  **not** offline-first by default (see §7) — that's a deliberate,
  separate decision from "the app installs and the shell loads offline."
- Small dependency surface on purpose: prefer hand-rolling something small
  (a write queue, a markdown-safe render) over pulling in a library,
  *unless* the library is solving something genuinely hard and
  security-sensitive (e.g. don't hand-roll a markdown parser).

Non-goals this stack is not for: anything needing a real relational
database at scale, complex server-side business logic beyond what a
lightweight hook can express, or a backend team that wants a "real"
language/framework instead of goja JS.

---

## 2. Scaffolding a new project

```bash
npm create vite@latest my-app -- --template react-ts
cd my-app
npm install pocketbase react-router-dom date-fns date-fns-tz
npm install -D @tailwindcss/vite tailwindcss vite-plugin-pwa
```

Add domain-specific deps only as needed — this repo's example pulls in
`rrule` (recurrence) and `markdown-to-jsx` (safe markdown rendering)
because its domain needed them, not because the stack requires them.

**`vite.config.ts`** — three things worth carrying over unconditionally:

```ts
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';
import { VitePWA } from 'vite-plugin-pwa';

export default defineConfig({
  // Some machines' `localhost` doesn't resolve (DNS quirk, not a Vite bug) —
  // bind the literal loopback address so plain `npm run dev` always works.
  server: { host: '127.0.0.1' },
  preview: { host: '127.0.0.1' },
  plugins: [
    react(),
    tailwindcss(),
    VitePWA({
      registerType: 'autoUpdate',
      manifest: {
        id: '/',
        name: 'My App',
        short_name: 'MyApp',
        start_url: '/',
        scope: '/',
        display: 'standalone',
        background_color: '#ffffff',
        theme_color: '#111111',
        icons: [
          { src: '/icons/icon-192.png', sizes: '192x192', type: 'image/png' },
          { src: '/icons/icon-512.png', sizes: '512x512', type: 'image/png' },
          { src: '/icons/icon-512-maskable.png', sizes: '512x512', type: 'image/png', purpose: 'maskable' },
        ],
      },
      workbox: {
        // App shell only — see §7 for why data isn't in this precache.
        globPatterns: ['**/*.{js,css,html,svg,png,ico}'],
      },
      devOptions: { enabled: false },
    }),
  ],
});
```

If you later need a service worker `push` handler (web push), switch
`VitePWA`'s `strategies` from the default `generateSW` to `injectManifest`
so you can write a custom `src/sw.ts` — `generateSW` can't be extended with
custom event listeners.

**`package.json` scripts** — keep it to four:

```json
{
  "scripts": {
    "dev": "vite",
    "build": "tsc --noEmit && vite build",
    "preview": "vite preview",
    "lint": "eslint . --ext ts,tsx",
    "typecheck": "tsc --noEmit"
  }
}
```

`build` running `tsc --noEmit` first means a type error fails the build
loudly instead of shipping.

**ESLint** (flat config, `eslint.config.js`):

```js
import js from '@eslint/js';
import globals from 'globals';
import reactHooks from 'eslint-plugin-react-hooks';
import reactRefresh from 'eslint-plugin-react-refresh';
import tseslint from 'typescript-eslint';

export default tseslint.config(
  { ignores: ['dist', 'dev-dist'] },
  {
    extends: [js.configs.recommended, ...tseslint.configs.recommended],
    files: ['**/*.{ts,tsx}'],
    languageOptions: { ecmaVersion: 2022, globals: globals.browser },
    plugins: { 'react-hooks': reactHooks, 'react-refresh': reactRefresh },
    rules: {
      ...reactHooks.configs.recommended.rules,
      'react-refresh/only-export-components': ['warn', { allowConstantExport: true }],
      '@typescript-eslint/no-unused-vars': ['error', { argsIgnorePattern: '^_', varsIgnorePattern: '^_' }],
    },
  },
);
```

Expect (and ignore) a `react-refresh/only-export-components` warning on
every Context file and your app's entry point — a Context module exporting
both a Provider component and a `useX()` hook is the standard pattern and
trips this rule harmlessly.

---

## 3. Folder structure

```
src/
  auth/            AuthContext (session + "who am I" resolution), LoginPage
  data/            PocketBase client, DataContext (realtime store),
                    per-collection useX() hooks, mutations, offline
                    write queue, toast/error surfacing
  views/            One file per route/screen, plus shared row/list primitives
  pwa/              Service worker registration, push (if used), any
                    PWA-only browser quirks (zoom disabling, etc.)
  styles/           index.css — the Tailwind @theme token block
  types.ts          TS types mirroring your PocketBase schema
  pb.ts             Single PocketBase client instance + collection consts
  App.tsx           Shell: header/nav chrome + <Outlet/>
  main.tsx          Router definition + provider tree + root render

pb_hooks/           Server-side PocketBase hooks (goja JS) — see §5/§6
pb_migrations/      PocketBase schema migrations (or a checked-in schema
                    export you import via the admin UI — either works)
```

Keep `types.ts` as the single place that mirrors your PocketBase schema. If
the backend schema changes, that file (and whatever in `src/data/` reads
it) should be the only thing that needs touching.

---

## 4. PocketBase: auth mechanism and tenancy

### 4.1 Auth collection vs. your domain's "profile"

PocketBase's built-in `users` auth collection is deliberately generic
(email, password, verified, etc.). **Don't try to cram domain fields onto
it.** Instead:

- `users` — auth only (login/session).
- A separate collection, e.g. `profiles` or `members`, with a `user`
  relation field back to `users`, holding everything domain-specific: your
  tenant/workspace id, role, display name, avatar, whatever. One profile
  row can even have `user = null` if you need "a person who exists in the
  system but has no login" (e.g. a managed sub-account).
- Your tenant/workspace id (call it `workspace` or `org` or whatever fits)
  lives **on the profile row**, not on `users`. This one bites people:
  every access rule and every hook needs to resolve tenant via the
  profile, not assume `@request.auth.workspace` exists — it doesn't,
  unless you've actually added a field to the `users` collection itself
  (possible, but then you've reintroduced the "domain fields on the auth
  collection" problem above).

### 4.2 Access rules: the tenancy pattern

Trust model: **within a tenant, members can do everything scoped to that
tenant; across tenants, nothing is visible.** This is enforced entirely by
PocketBase's collection rules — the client never filters by
tenant/workspace itself, and must not rely on any stricter rule than what's
actually configured server-side.

For any tenant-scoped collection (e.g. `items`), the list/view/update/delete
rule needs to reach the tenant id via an aliased subquery through your
profile collection:

```
@request.auth.id != "" &&
@collection.profiles:me.user ?= @request.auth.id &&
@collection.profiles:me.workspace ?= workspace
```

**The `:me` alias is load-bearing.** Without it, PocketBase can satisfy the
two conditions against two *different* profile rows (e.g. if a user
somehow has two profile records), which can leak cross-tenant data. Always
alias when a rule needs two conditions to hold on the *same* related row.

Create is usually looser — a bare auth check — because a **hook** stamps
the real tenant id server-side (next section), so the client physically
cannot spoof or omit it:

```
@request.auth.id != ""
```

### 4.3 Stamping tenant id server-side (tamper-proof creates)

Never trust a client-sent tenant/workspace id on create. Bind a hook that
overwrites it from the authenticated user's resolved profile:

```js
// pb_hooks/stamp.pb.js
onRecordCreateRequest((e) => {
  if (e.auth && e.auth.collection().name === "users") {
    try {
      const profile = $app.findFirstRecordByFilter(
        "profiles",
        "user = {:userId}",
        { userId: e.auth.id }
      );
      e.record.set("workspace", profile.get("workspace"));
      e.record.set("created_by", profile.id);
    } catch (err) {
      // No profile linked — reject rather than let an untenanted row through.
      throw new BadRequestError("No profile linked to this account.");
    }
  }
  e.next();
}, "items");
```

This is *the* mechanism that makes tenancy tamper-proof: the create rule
stays a bare auth check, and these fields can never arrive from the
client — they're overwritten unconditionally when the request comes from
a real `users` session. Admin-UI/superuser creates are left alone (`e.auth`
is null or a different collection), since that's the owner provisioning
data by hand.

### 4.4 The "shared tablet" / no-personal-login problem

If your domain has a device or role that isn't tied to one person (a
kiosk, a shared terminal, a service account), don't build a separate
no-auth code path for it — give it its own `users` row with a
long-lived session, and let your app's "who am I" resolution treat "no
linked profile with a specific person" as its own UI mode. It's simpler
than maintaining two auth flows, and it's naturally tenant-scoped for
free since it's still a normal `users` login.

---

## 5. PocketBase hooks: goja is not Node

`pb_hooks/*.pb.js` run in PocketBase's embedded goja JS VM. It is **not**
Node and not full-spec JS. These are the sharp edges, all discovered by a
hook failing in production, not by reading docs — verify against them
before you burn the same debugging time:

1. **Top-level `function` declarations are invisible to hook callbacks.**
   `onRecordCreateRequest((e) => { helperFn() }, "...")` throws
   `ReferenceError: helperFn is not defined` even though `helperFn` is
   declared right above it, top-level, in the same file. Nest *all* helper
   logic as `function` declarations **inside** the callback body instead —
   they get recreated fresh every invocation, so they can't fall out of
   scope the way a top-level declaration does.
2. **`record.get()` on a `json`-type field returns raw undecoded bytes**
   (a plain array of char codes), not the parsed value. Decode by hand:
   `String.fromCharCode.apply(null, raw)` then `JSON.parse()`.
   Relation/text/date fields don't have this problem — only `json`.
3. **goja has zero `Intl` support** (`typeof Intl === "undefined"`). No
   timezone-aware date math is possible server-side, period. If you need
   "this instant, but in the user's local calendar day," the workaround is:
   the **client** computes and sends a fixed UTC offset (in minutes) as
   part of the payload, and the hook does arithmetic in
   "local-time-as-if-UTC" space using that fixed offset, converting back to
   a real UTC instant only at the very end. This doesn't track DST changes
   after the fact — that's a known, accepted limitation of the approach,
   not a bug.
4. **Verified working JSVM APIs** (confirmed against PocketBase's actual
   source/docs, not memory — always re-verify this way, don't guess):
   - `$http.send({method, url, headers, body})` →
     `{statusCode, headers, body, json, raw}`
   - `$os.getenv(key)`
   - `$app.findFirstRecordByFilter(collection, filter, params)` /
     `$app.findRecordsByFilter(...)`
   - `new Record(collection)` + `$app.save(record)` to create a record
     from inside a hook (this pattern is only documented in the official
     JS-migrations examples, not the general hooks reference — easy to
     miss).
5. **A record created via `$app.save()` inside a hook does not trigger
   `onRecordCreateRequest`.** That hook only fires for requests that came
   in over the HTTP API. If your create-hook stamps fields (§4.3) and you
   also generate follow-up records from another hook (e.g. "create the
   next occurrence of a recurring item"), you must copy those stamped
   fields across manually — they won't be reapplied automatically.

### Testing hooks locally

Run the actual PocketBase binary with `pb_hooks/` mounted
(`./pocketbase serve`), exercise via the client or the admin UI, and read
PocketBase's own logs. Iterate by editing the `.pb.js` files — PocketBase
reloads them on change, though a full restart is more reliable in
practice than trusting the file watcher. For a deployed instance you don't
have shell access to build on, a temporary `console.log` + redeploy +
trigger + read logs + remove the log is a normal, expected loop — not a
sign something's wrong with your setup.

---

## 6. Client architecture

### 6.1 Single PocketBase client (`src/pb.ts`)

```ts
import PocketBase from 'pocketbase';

const PB_URL = import.meta.env.VITE_PB_URL;
if (!PB_URL) {
  console.error('VITE_PB_URL is not set — every request will silently fail.');
}

export const pb = new PocketBase(PB_URL);

export const Collections = {
  profiles: 'profiles',
  items: 'items',
} as const;

export const profilesCollection = pb.collection(Collections.profiles);
export const itemsCollection = pb.collection(Collections.items);
```

Import `pb` from here everywhere. Never construct a second `PocketBase()`
instance — you'll end up with divergent auth state.

### 6.2 Realtime store (`DataContext`)

One `getFullList()` + one `subscribe('*', ...)` per collection, for the
**whole app**, held in a Context and shared. Don't let individual
components each open their own subscription — that produces N duplicate
WebSocket subscriptions and, worse, inconsistent copies of the same data
across components. Rationale for holding everything client-side rather
than paginating/querying per-view: this pattern is only appropriate while
your dataset per tenant is small (tens to low thousands of rows) — if a
single tenant's data can grow unbounded, don't use this pattern, paginate
server-side instead.

```ts
async function resync() {
  const [profiles, items] = await Promise.all([
    profilesCollection.getFullList(),
    itemsCollection.getFullList(),
  ]);
  setProfiles(profiles);
  setItems(items);
}

// then, after the initial fetch:
itemsCollection.subscribe('*', (e) => {
  setItems((prev) => reconcile(prev, e.action, e.record));
});

function reconcile(prev, action, record) {
  if (action === 'create' && !prev.some((r) => r.id === record.id)) return [...prev, record];
  if (action === 'update') return prev.map((r) => (r.id === record.id ? record : r));
  if (action === 'delete') return prev.filter((r) => r.id !== record.id);
  return prev;
}
```

Realtime events are auto-scoped by the same list/view rule as a normal
fetch — `subscribe('*')` only ever delivers rows the current session can
see. No client-side tenant filter needed anywhere, by design (§4.2).

Re-run `getFullList()` on `window.addEventListener('online', ...)` and
`document.visibilitychange` → visible, to heal any events missed while
disconnected — PocketBase's SDK auto-reconnects the socket, but a missed
event during the gap needs this explicit resync to catch up.

### 6.3 Mutations + offline write queue

Every write function follows one shape: try the real request; if it fails
specifically because of a **network** failure (not a validation error, not
a 404), queue it instead of throwing.

```ts
export async function updateItem(id, data) {
  try {
    return await itemsCollection.update(id, data);
  } catch (err) {
    if (!isNetworkFailure(err)) throw err;
    await enqueue({ action: 'update', recordId: id, data });
    return null;
  }
}
```

`isNetworkFailure` — verify this against your installed SDK version's own
source, don't assume:

```ts
export function isNetworkFailure(err) {
  // status === 0 specifically means "never got a response at all"
  // (offline/DNS/connection failure) — any real server response
  // (400, 404, ...) always has a non-zero status.
  return err instanceof ClientResponseError && err.status === 0 && !err.isAbort;
}
```

Separately, treat an **aborted** request as retryable-but-not-broken, not
as a permanent failure:

```ts
export function isRetryableFailure(err) {
  return err instanceof ClientResponseError && (err.status === 0 || err.isAbort);
}
```

PocketBase's SDK auto-cancels an in-flight request when a newer request to
the same collection+method supersedes it (its own request-deduplication
behavior), which surfaces as `isAbort: true`. If you treat every abort as
"this write is broken" and drop it, you will silently lose real queued
writes under totally normal conditions (e.g. two reconnect triggers firing
close together and both attempting to drain the queue).

The queue itself: IndexedDB (survives the app being fully closed, not just
a reload — a plain in-memory array or `localStorage` doesn't). A minimal
hand-rolled version (no dependency needed — the API surface is tiny):
`enqueue(entry)`, `list()`, `remove(id)`. Drain it on `online` and
`visibilitychange`, with a simple boolean guard against overlapping drain
calls. This is foreground-only — there is no cross-platform reliable
Background Sync (notably: not on iOS Safari), so don't design around one.

A read cache (separate from the write queue) is a smaller, optional
addition: persist the last successful `getFullList()` result to
`localStorage`, hydrate from it on mount before the first real fetch
resolves. This is what lets a cold start with no connectivity show *some*
data instead of a blank "loading" state forever.

### 6.4 Retry UX

A write that fails for a real reason (not network — e.g. a validation
error) should surface a retry affordance, not fail silently:

```ts
function attempt(fn, message) {
  fn().catch(() => {
    showToast({ message, retry: () => attempt(fn, message) });
  });
}
```

A write that got *queued* (network failure) is a different UX case —
there's no error to retry against, just a "will sync later" confirmation.
Keep these two toast types visually distinct.

---

## 7. Offline behavior — decide this explicitly, don't default into it

Three separate, independently-optional layers. Pick which ones your app
actually needs; don't build all three just because they're described
together here:

1. **App shell precache** (via `vite-plugin-pwa`) — the HTML/JS/CSS/icons
   load offline. This is almost free and worth doing for any installable
   PWA.
2. **Read cache** — last-synced data persists across a reload with no
   connectivity (§6.3). Worth it once you have real users hitting "no
   signal" states; skip it for an early version if you want to ship
   faster and add it once it's clearly needed.
3. **Write queue** — writes made offline replay once connectivity
   returns (§6.3). This is real complexity (IndexedDB, retry semantics,
   the abort-vs-broken distinction) — don't build it speculatively. Ship
   "writes require connectivity, retry toast on failure" first, and add
   the queue only once actual usage shows that's not enough.

---

## 8. Routing and view conventions

- One router (`createBrowserRouter`), one shell component with persistent
  chrome (header, nav) wrapping an `<Outlet/>` — don't reimplement
  header/nav per-view.
- **No popups/modals for primary flows** (create, edit, delete) if you
  want the app to feel native on mobile/PWA — route to a real page
  instead (`/items/new`, `/items/:id`) so back-button, refresh, and deep
  links all behave correctly. A modal breaks all three.
- A detail page defaults to a **read-only view**, not straight into an
  editable form — tapping a row shouldn't put you one accidental keystroke
  away from mutating data. An explicit "Edit" action switches modes;
  "Cancel" reverts to the last-saved values (re-read from the record, not
  just "whatever's still in local state") rather than persisting a
  half-edited draft.
- Keep the create form and the edit-mode form visually identical (same
  field order, same input styling) — users shouldn't have to relearn the
  layout depending on whether they're adding or editing.
- Style tokens live in one `@theme` block in `index.css`, referenced by
  name everywhere (`bg-accent`, `border-ink`, whatever your token names
  are) — never hardcode a hex value in a component.

---

## 9. Testing without real credentials

Because typing a real password into an agent/automation session is a hard
no (even a throwaway dev account), most client-side testing — auth-gated
UI, the realtime data context, mutations, the write queue — is done
without ever authenticating for real:

1. **Point the PocketBase URL at an unreachable address** in your local
   env file (e.g. `VITE_PB_URL=http://127.0.0.1:1`) to simulate "backend
   unreachable" — **back up your real env file first, restore it after.**
   This is real dev config, not disposable.
2. **Inject a syntactically-valid-but-fake JWT** into
   `localStorage['pocketbase_auth']`. PocketBase's `authStore.isValid`
   only decodes and checks the token **locally** (expiry, shape) — it
   never round-trips to the server to validate it. The storage format
   (verify against your installed SDK version, don't assume):
   ```json
   { "token": "<header>.<payload>.<any-signature>", "record": { "id": "...", "...": "..." } }
   ```
   Build a header/payload with a far-future `exp` and any collection id —
   the signature can be garbage since nothing verifies it locally.
3. **Optionally seed your read-cache `localStorage` keys** with fake
   records so real UI rows render immediately, without needing a
   reachable backend at all.
4. **Drive the actual UI** — click the real buttons/checkboxes in a
   browser automation tool, don't call your data functions directly from
   a console. This exercises the real code path (React re-renders,
   real event handlers) instead of just the underlying logic, and it's
   what actually catches integration bugs (a badge that never re-renders,
   a state update that doesn't propagate) that "the logic looks correct"
   reasoning alone misses.

Server-side hook behavior (§5) is verified separately, against real
PocketBase logs — a temporary `console.log`, deploy, trigger the action,
read the log, remove the log once confirmed.

---

## 10. Deployment shape

- **App**: static build (`vite build` → `dist/`), served by nginx (or any
  static host) in a container. No Node runtime needed at runtime — only at
  build time.
- **`VITE_PB_URL` is baked in at build time**, not read at container
  startup — it's a Vite env var, compiled into the JS bundle. Changing it
  means rebuilding the image, not just restarting the container. This
  trips people up when they edit an `.env` on the server and restart,
  expecting it to take effect.
- **PocketBase runs as its own separate service** — its own container/
  compose project, its own persistent volume for the SQLite file and
  `pb_hooks/`. Don't bundle it into the same image/container as the
  frontend; they have completely different lifecycles (PocketBase holds
  state, the frontend is fully stateless/rebuildable).
- If PocketBase is genuinely shared infrastructure (multiple apps'
  `pb_hooks/` living in the same directory), be extremely careful to only
  ever touch your own app's hook files — never assume you can freely edit
  or delete files you didn't put there.
- PocketBase typically needs an explicit **restart** after a hook file
  change — don't rely on file-watch reload being instant/reliable in
  production.
- If fronting with a tunnel/proxy that supports access gating (e.g.
  Cloudflare Access): gate the **admin UI path only**, not the whole
  domain — your app's own `fetch`/realtime calls to the API can't complete
  an interactive auth challenge, so gating the API path breaks the app
  itself.

Minimal `Dockerfile` shape:

```dockerfile
FROM node:22-alpine AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
ARG VITE_PB_URL
ENV VITE_PB_URL=${VITE_PB_URL}
RUN npm run build

FROM nginx:1.27-alpine AS runtime
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /app/dist /usr/share/nginx/html
EXPOSE 80
```

---

## 11. Git workflow

Build each feature/milestone on its own branch, merge into main with
`--no-ff` (so the feature stays visible as a single mergeable unit in
history even though it's a fast-forward-able history), delete the branch
after:

```bash
git checkout -b feature-name
# ... commits ...
git checkout main
git merge --no-ff feature-name -m "Merge feature-name: <what and why>"
git branch -d feature-name
```

Commit messages: lead with *why*, not *what* — the diff already shows what
changed. Reserve the body for anything not obvious from reading the code:
a bug that was found only by testing (not by reasoning), a constraint that
shaped the design, a tradeoff you deliberately took.

---

## 12. Quick checklist for a new project

- [ ] Vite + React + TS scaffolded, Tailwind v4 via `@tailwindcss/vite`,
      tokens in one `@theme` block
- [ ] `pb.ts` — single PocketBase client, `Collections` const map
- [ ] `types.ts` mirrors the actual PocketBase schema, not the other way
      around
- [ ] Auth collection (`users`) kept generic; domain fields + tenant id on
      a separate profile collection
- [ ] Every tenant-scoped collection's rules use the aliased `:me`
      subquery pattern (§4.2)
- [ ] A stamp hook forces tenant id + created-by server-side on create
      (§4.3) — never trust a client-sent tenant id
- [ ] `DataContext` — one subscription per collection, shared via Context,
      `reconcile()` on realtime events
- [ ] Mutations catch network failures specifically and queue instead of
      throwing (only if you're building the write queue — see §7)
- [ ] Router: one shell, no modals for create/edit/delete, detail pages
      default to view mode
- [ ] `.env.local` backed up before ever pointing it at a fake URL for
      testing
- [ ] Deployment: frontend and PocketBase as separate services, env var
      baked at build time, admin UI gated, API path open
