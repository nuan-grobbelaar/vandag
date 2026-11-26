# Vandag

Multi-tenant family day-planner PWA. Design source of truth:
[`docs/family-day-planner-design.md`](./docs/family-day-planner-design.md).

Client (this repo) talks only to a PocketBase instance the owner runs and
schemas (`vandag_households`, `vandag_members`, `vandag_tasks` — see
`vandag-pb-schema.json`). This repo does **not** create PocketBase collections;
it codes against the contract in design doc §4 and ships the `pb_hooks/*.pb.js`
files the owner deploys into PocketBase.

## Stack (pinned exact versions)

| Package | Version |
|---|---|
| react / react-dom | 18.3.1 |
| react-router-dom | 6.30.4 |
| pocketbase (JS SDK) | 0.27.0 |
| date-fns | 4.4.0 |
| date-fns-tz | 3.2.0 |
| rrule | 2.8.1 (client-side date preview only, §4.3) |
| vite | 5.4.21 |
| @vitejs/plugin-react | 4.7.0 |
| vite-plugin-pwa | 0.21.2 |
| tailwindcss / @tailwindcss/vite | 4.3.3 |
| typescript | 5.9.3 |
| eslint | 9.39.5 (flat config, `typescript-eslint` 8.46.0) |

All installed with `--save-exact`; see `package.json` for the full list.

## Visual design system — "neo-brutalist"

Established from an approved wireframe ("Maya's Day - Neo-Brutalist Phone
View") and applied to every view so far (shell, tabs, day view, inbox,
login). Tokens live in [`src/styles/index.css`](src/styles/index.css)
(`@theme` block): `bg-ink`/`text-ink`/`border-ink` (black), `bg-paper`
(cream card), `bg-canvas` (page background), `bg-accent` (yellow — marks the
next-up timed row), `text-danger` (coral — marks an overdue open task),
`shadow-hard` (flat 8px offset shadow, no blur), `font-display` vs
`font-mono` (Courier New, times only). Hard 2–3px black borders, no border
radius anywhere. The shell is edge-to-edge on phone widths and a bordered,
shadowed card centered on wider viewports (`sm:` breakpoint in `App.tsx`).
`TaskRow`/`AnytimeRow` in [`src/views/TaskRow.tsx`](src/views/TaskRow.tsx)
are the reusable row primitives — reuse them rather than inventing new row
markup. Apply the same tokens to new views (QuickAdd, kiosk) rather than
introducing new colors/shadows.

## `[?]` decisions taken (per design doc, recorded here)

- **Styling: Tailwind v4** via `@tailwindcss/vite` (no PostCSS config needed at
  this version) — matches the doc's stated default.
- **Icons:** initials-only avatar deferred to M1; app icons are a generated
  placeholder (`public/icons/icon*.svg` rasterized with macOS `sips`) — swap
  before real deployment.
- Everything else `[?]` in the doc (tablet kiosk auth, kiosk interval, backlog
  visibility) is unresolved until the milestone that needs it (M1/M3).

## Dev loop

```bash
npm install
cp .env.example .env.local   # set VITE_PB_URL to your PocketBase instance
npm run dev                  # Vite dev server
npm run build                # tsc --noEmit && vite build
npm run preview              # serve the production build locally
npm run typecheck
npm run lint
```

Requires a running PocketBase reachable at `VITE_PB_URL` with the collections
in `vandag-pb-schema.json` / design doc §4. For hook development, run the
PocketBase binary with this repo's `pb_hooks/` mounted (`./pocketbase serve`)
and verify realtime by mutating records in the Admin UI while watching the
client update.

## File layout

Matches design doc §3.3. `src/pb.ts` + `src/auth/AuthContext.tsx` are the only
places allowed to import the PocketBase client directly — views consume
`src/data/*` hooks.

## M0 status — done

- Vite + React 18 + TS scaffold, full §3.3 file layout (stub components where
  logic lands in M1+).
- `pb.ts` (PB client singleton, `VITE_PB_URL`) + `types.ts` (mirrors §4,
  `vandag_*` collection names).
- `vite-plugin-pwa` wired: manifest, icons (192/512/maskable), installable,
  service worker registers in both dev and the production build.
- Empty app shell (avatar-switcher placeholder + router: `/login`, `/inbox`,
  `/day/:memberId`) renders and connects to a live PocketBase instance with no
  console errors.

**Accept criteria:** `npm run build` succeeds. PWA installability criteria
verified directly (manifest with name/icons/standalone display + a registered
service worker) — the Lighthouse CLI itself couldn't run in this environment
(no headless Chrome binary present), so a numeric Lighthouse score was not
captured; re-run `npx lighthouse <preview-url> --only-categories=pwa` wherever
Chrome is available to get one.

## Next: M1 — Core loop

- `pb_hooks/stamp.pb.js`: force `household` + `created_by` on task/member
  create.
- Real login (`AuthContext` resolving "me" from `users` → `vandag_members`).
- `DayView` (timed slots + "anytime today"), `TaskRow` done toggle.
- `QuickAdd`, `InboxView` + claim, `AvatarSwitcher` with live inbox badge.
- `useMembers` / `useTasks` wired to realtime; flows A and C from §3.4 working
  end-to-end across two devices.
