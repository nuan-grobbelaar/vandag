# pb_hooks

vandag's PocketBase JSVM hooks. PocketBase only loads `*.pb.js` files from
this folder; `test/` holds Go tests that run them in-process.

**Naming.** The UI, the CLI and error messages call a group of people and their
tasks a *space*. The database keeps its original names: a space is stored as a
`vandag_households` record; tasks and members point at it through `household`.
The hooks therefore still read and write `household` on `vandag_tasks` and
`vandag_members`.

- `stamp.pb.js` — M1 (§4.3 Hook 1): force `household` + `created_by` on create;
  with several spaces (§11.9) a client-sent `household` is accepted only for
  a space the caller is a member of, assignees must belong to the task's
  space, and a task or member cannot be moved to another space.
- `spaces.pb.js` — `POST /api/vandag/spaces` (users auth): create a
  space plus the caller's member in one transaction, at most 10 per user
  (§11.9.3). Suggested rate limit: label `/api/vandag/spaces`, 10 requests
  per 60 s.
- `recurrence.pb.js` — M2 (§4.3 Hook 2): generate the next occurrence when a
  recurring task is completed (skips the spawn if the series already has a
  later occurrence; rotates `assignee` through `rotation`).
- `device_auth.pb.js` — device-code sign-in for the TUI (`docs/tui-design.md` §9):
  `POST /api/vandag/device/start`, `POST …/token`, `GET …/lookup`,
  `POST …/approve`. Backed by the `vandag_device_codes` collection (all API
  rules `null`; import it from `vandag-pb-schema.json`).
- `push.pb.js` — M4 (§5.4), not written yet: fires push via a
  `push-sidecar/` on assignment.

Deploy: `scripts/copy-files-to-pi.sh user@host` copies only the `*.pb.js`
files, then restart PocketBase (its file-watch reload is unreliable).
`spaces.pb.js` was never deployed under its earlier name `households.pb.js`, so
there is nothing to remove; if you did deploy that file, delete it from the Pi
by hand (otherwise both register routes and PocketBase may refuse to start).

Dev loop: run `./pocketbase serve` from repo root with this directory present;
PocketBase reloads `.pb.js` files on change. See §6 of the design doc.

## device_auth.pb.js: config

- `VANDAG_WEB_URL` (env on the PocketBase container): public base URL of the
  web app, e.g. `https://vandag.example.com`. Used to build `verification_uri`
  (`<url>/link`). If unset, falls back to PocketBase `settings.meta.appURL`.
  The request's `Host` header is never used. If neither is set, `/start`
  returns `500 {"error":"server_misconfigured"}`.
- Recommended rate-limit rules (admin UI: Settings, Application, Rate limiting;
  enable rate limiting, then add rules; labels are path prefixes):

  | label | max requests | interval |
  |---|---|---|
  | `/api/vandag/device/start` | 10 | 60 s |
  | `/api/vandag/device/token` | 30 | 60 s |
  | `/api/vandag/device/lookup` | 20 | 60 s |
  | `/api/vandag/device/approve` | 20 | 60 s |

  `/token` is also throttled by the handler itself (`slow_down` if polled
  within 5 s of the previous poll). Behind a reverse proxy, make sure
  PocketBase sees the real client IP (Settings, Application, Trusted
  proxy headers), or all clients share one bucket.

## Tests

`pb_hooks/test/` is a Go module that boots PocketBase in-process with these
hooks and the schema file: `cd pb_hooks/test && go test ./...`.
