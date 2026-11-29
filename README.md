# Vandag

A multi-tenant family day-planner: a React PWA, a Go terminal client, and a
few PocketBase hooks, all talking to one PocketBase backend.

| Part | Where | What |
|---|---|---|
| Web app | `src/` | React 18 + Vite PWA: day view, inbox, all tasks, updates, offline write queue, realtime |
| Terminal client | `tui/` | `vandag-tui`, a bubbletea client with the same features plus device-code sign-in — see [`tui/README.md`](tui/README.md) |
| Server hooks | `pb_hooks/` | PocketBase JSVM hooks: tenancy stamping, recurring tasks, device-code sign-in — see [`pb_hooks/README.md`](pb_hooks/README.md) |
| Schema | `vandag-pb-schema.json` | Export of the `vandag_*` collections the code is written against |
| Docs | `docs/` | Design docs, handoff notes and the open backlog (below) |

This repo does **not** create PocketBase collections on its own; import them
from `vandag-pb-schema.json` and deploy the hooks to your PocketBase.

## Docs

- [`docs/family-day-planner-design.md`](docs/family-day-planner-design.md) —
  original design: data model, flows, architecture.
- [`docs/tui-design.md`](docs/tui-design.md) — terminal client spec, including
  the device-code sign-in flow (§9).
- [`docs/HANDOFF.md`](docs/HANDOFF.md) — current state, deploy notes and the
  landmines (goja quirks, testing without credentials). Read before changing
  hooks or deploying.
- [`docs/LATER.md`](docs/LATER.md) — open bugs and deploy steps still to do.
- [`docs/new-project-guide.md`](docs/new-project-guide.md) — how to start a new
  project on this stack.

## Web app

```bash
npm install
cp .env.example .env.local   # set VITE_PB_URL to your PocketBase
npm run dev                  # Vite dev server
npm test                     # Vitest
npm run typecheck
npm run lint
npm run build                # tsc --noEmit && vite build
```

A **space** is a group of people and their tasks (a shared "Home", a solo
"Work"). An account can belong to several spaces. The web app picks one (your saved
choice, else the only one, else the first by name), shows a switcher on the
**Account** page (footer link; not shown in kiosk mode), and can create another
space there. Members, tasks, realtime and the offline queue follow the
active space. It needs the step-3 server hooks (`docs/tui-design.md` §11.9
and §11.10: deploy the hooks first, then this web build). To copy a local
`vandag-tui` context into a space, use `vandag-tui import`
([`tui/README.md`](tui/README.md#import-a-local-context-into-a-space)).

`VITE_PB_URL` is baked into the bundle at build time. Only `src/pb.ts` and
`src/auth/AuthContext.tsx` import the PocketBase client directly; views use
the `src/data/*` hooks. Styling is a neo-brutalist Tailwind v4 theme (tokens in
`src/styles/index.css`, row primitives in `src/views/TaskRow.tsx`).

## Terminal client

Install with Homebrew (private repo, over https; see
[`tui/README.md`](tui/README.md#install-homebrew-private-repo-over-https) for the
one-time credential setup):

```bash
brew tap nuan-grobbelaar/tap https://github.com/nuan-grobbelaar/homebrew-tap.git
brew install nuan-grobbelaar/tap/vandag-tui
```

From source:

```bash
cd tui
go run ./cmd/vandag-tui --demo     # try it on built-in sample data
go test -short ./...               # quick suite (~15 s); drop -short for the full one
```

`vandag-tui mcp` is also an MCP server, so Claude Code can read and change your
tasks (`claude mcp add vandag -- vandag-tui mcp`); see
[MCP server and skills](tui/README.md#mcp-server-and-skills).

## Server hooks

```bash
cd pb_hooks/test && go test ./...  # boots PocketBase in-process with the hooks + schema
```

Deploy with `scripts/copy-files-to-pi.sh user@host` (copies only
`pb_hooks/*.pb.js`), then restart PocketBase.

## Make

`make help` lists the shortcuts: `make test` (web + TUI + hooks), `make lint`,
`make build`, `make demo`, `make tui`, `make deploy-hooks HOST=user@host`.

## Deploy (web)

The root `Dockerfile` / `docker-compose.yml` build a static nginx image.
`VITE_PB_URL` comes from `.env` at build time, so changing it means a rebuild.
See `docs/HANDOFF.md` for the current deployment and `docs/LATER.md` for
pending steps.

## License

MIT — see [`LICENSE`](LICENSE).
