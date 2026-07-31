# pb_hooks

Empty at M0 by design. Hooks land here on schedule:

- `stamp.pb.js` — M1 (§4.3 Hook 1): force `household` + `created_by` on create.
- `recurrence.pb.js` — M2 (§4.3 Hook 2): generate next occurrence on chore done.
- `push.pb.js` — M4 (§5.4): fires push via the `push-sidecar/` on assignment.

Dev loop: run `./pocketbase serve` from repo root with this directory present;
PocketBase reloads `.pb.js` files on change. See §6 of the design doc.
